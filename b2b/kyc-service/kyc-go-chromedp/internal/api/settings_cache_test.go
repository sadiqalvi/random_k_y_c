package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// flakySettings fails the embed origins read while down is set.
type flakySettings struct {
	*store.Memory
	down bool
}

func (f *flakySettings) EmbedOrigins(ctx context.Context, tenant string) ([]string, bool, error) {
	if f.down {
		return nil, false, errors.New("connection refused")
	}
	return f.Memory.EmbedOrigins(ctx, tenant)
}

// A failed read of a partner's embed origins is not "none registered" (2026-12-06: right
// after a restart the first read failed, and every handoff for 30 s came without embed_url).
func TestFailedSettingsReadIsNotCachedAsNone(t *testing.T) {
	ctx := context.Background()
	f := &flakySettings{Memory: store.NewMemory(), down: true}
	if err := f.SetEmbedOrigins(ctx, "t1", []string{"https://app.example.test"}); err != nil {
		t.Fatal(err)
	}
	s := New(f, stubAuth{})
	if got := s.tenantEmbedOrigins(ctx, "t1"); len(got) != 0 {
		t.Fatalf("a failed read gave %v", got)
	}
	f.down = false
	// Tried again after 2 s, not after the 30 s of a good read.
	time.Sleep(2100 * time.Millisecond)
	if got := s.tenantEmbedOrigins(ctx, "t1"); strings.Join(got, ",") != "https://app.example.test" {
		t.Fatalf("after the database came back: %v", got)
	}
	// Once read, a later failure keeps the last good list.
	c := s.brandState()
	c.mu.Lock()
	v := c.embeds["t1"]
	v.at = time.Now().Add(-brandTTL) // the good read has aged out
	c.embeds["t1"] = v
	c.mu.Unlock()
	f.down = true
	if got := s.tenantEmbedOrigins(ctx, "t1"); strings.Join(got, ",") != "https://app.example.test" {
		t.Fatalf("a failure dropped the last good list: %v", got)
	}
}
