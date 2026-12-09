package api

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"io"
	"net/http"
	"strings"
	"testing"
)

type receiptTransport func(*http.Request) (*http.Response, error)

func (f receiptTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSubmissionReceiptVerifiedContactAndDeduplication(t *testing.T) {
	h, st, _ := newRetainingServer(t)
	app := createApp(t, h, "good")
	repo := st.(store.ManagedRepository)
	srv := New(st, stubAuth{}).WithManaged(&custody.Manager{Repo: repo}, "https://example.test")
	t.Setenv("EMAIL_STUDIO_URL", "")
	t.Setenv("KYC_VERIFICATION_RESEND_KEY", "kyc-only")
	t.Setenv("KYC_VERIFICATION_FROM", "KYC <kyc@pypsx.com>")
	calls := 0
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = receiptTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var msg struct {
			To   []string
			Text string
		}
		json.NewDecoder(r.Body).Decode(&msg)
		if r.Header.Get("Authorization") != "Bearer kyc-only" || len(msg.To) != 1 || msg.To[0] != "verified@example.test" || !strings.Contains(msg.Text, "submission to pyPSX") {
			t.Error("wrong receipt owner, contact or milestone")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"mock"}`)), Header: make(http.Header)}, nil
	})
	ctx := context.Background()
	srv.submissionEmail(ctx, "t1", app.ID)
	if calls != 0 {
		t.Fatal("unverified contact was emailed")
	}
	if err := repo.ManagedUpdate(ctx, "custody", func(raw *json.RawMessage) error {
		*raw, _ = json.Marshal(custody.State{People: map[string]custody.Person{app.CNIC: {Email: "verified@example.test"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv.submissionEmail(ctx, "t1", app.ID)
	srv.submissionEmail(ctx, "t1", app.ID)
	if calls != 1 {
		t.Fatalf("expected one receipt, got %d", calls)
	}
}
