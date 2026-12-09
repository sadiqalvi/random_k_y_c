package custody

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestBackgroundRegistrationContactFences(t *testing.T) {
	m, _, a, _, now := fixture(t)
	ctx := context.Background()
	start := func() BackgroundRegistration {
		g, created, e := m.BackgroundStart(ctx, a.Tenant, a.ID, "owner@example.test", "03000000000")
		if e != nil || !created {
			t.Fatal("start", e)
		}
		return g
	}
	advance := func(g BackgroundRegistration, p string) error {
		return m.BackgroundAdvance(ctx, a.Tenant, a.ID, g.ID, g.Email, g.Mobile, p)
	}
	g := start()
	if e := advance(g, "awaiting_otp"); e == nil {
		t.Fatal("skipped write fence")
	}
	if e := advance(g, "identity_inflight"); e != nil {
		t.Fatal(e)
	}
	if e := m.BackgroundContactChange(ctx, a.Tenant, a.ID, "new", "other@example.test", ""); e != nil {
		t.Fatal(e)
	}
	if e := advance(g, "password_inflight"); e == nil {
		t.Fatal("cancelled job submitted password")
	}
	g = start()
	if e := advance(g, "identity_inflight"); e != nil {
		t.Fatal(e)
	}
	if e := advance(g, "password_inflight"); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(advance(g, "identity_inflight"), ErrBackgroundLocked) {
		t.Fatal("retry unlocked pending write")
	}
	*now = now.Add(11 * time.Minute)
	if !errors.Is(m.BackgroundContactChange(ctx, a.Tenant, a.ID, "new", "other@example.test", ""), ErrBackgroundLocked) {
		t.Fatal("expired password write unlocked contact")
	}
	if e := advance(g, "awaiting_otp"); e != nil {
		t.Fatal(e)
	}
	if _, created, e := m.BackgroundStart(ctx, a.Tenant, a.ID, g.Email, g.Mobile); e != nil || created {
		t.Fatal("duplicate pending registration")
	}
}
func TestBackgroundPasswordContactRaceHasOneWinner(t *testing.T) {
	for i := 0; i < 30; i++ {
		m, _, a, _, _ := fixture(t)
		ctx := context.Background()
		g, _, _ := m.BackgroundStart(ctx, a.Tenant, a.ID, "owner@example.test", "03000000000")
		if e := m.BackgroundAdvance(ctx, a.Tenant, a.ID, g.ID, g.Email, g.Mobile, "identity_inflight"); e != nil {
			t.Fatal(e)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		var password, contact error
		go func() {
			defer wg.Done()
			password = m.BackgroundAdvance(ctx, a.Tenant, a.ID, g.ID, g.Email, g.Mobile, "password_inflight")
		}()
		go func() {
			defer wg.Done()
			contact = m.BackgroundContactChange(ctx, a.Tenant, a.ID, "new", "other@example.test", "")
		}()
		wg.Wait()
		if (password == nil) == (contact == nil) {
			t.Fatal("both writes won or neither won")
		}
	}
}
func TestBackgroundQueueFailureAndUntrustedContact(t *testing.T) {
	m, _, a, token, _ := fixture(t)
	ctx := context.Background()
	g, _, _ := m.BackgroundStart(ctx, a.Tenant, a.ID, "owner@example.test", "03000000000")
	if e := m.Prepare(ctx, token, "another-tenant", a.ID, "new", "changed@example.test", ""); e == nil {
		t.Fatal("wrong scope allowed")
	}
	if e := m.BackgroundAdvance(ctx, a.Tenant, a.ID, g.ID, g.Email, g.Mobile, "identity_inflight"); e != nil {
		t.Fatal("wrong tenant cancelled job", e)
	}
	// Only an unqueued local job is retryable; an in-flight job cannot be cancelled by enqueue cleanup.
	m.BackgroundQueueFailed(ctx, a.Tenant, a.ID, g.ID)
	if e := m.BackgroundAdvance(ctx, a.Tenant, a.ID, g.ID, g.Email, g.Mobile, "password_inflight"); e != nil {
		t.Fatal(e)
	}
}
