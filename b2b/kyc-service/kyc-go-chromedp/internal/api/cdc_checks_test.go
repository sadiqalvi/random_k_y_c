package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The partner journey shows what CDC's page 50 last said, as words only.
func TestCDCChecksFromPage50(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	app, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011"})
	if s.cdcChecks(ctx, app) != nil {
		t.Fatal("no page 50 read yet: no checks")
	}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"sign_in"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"email_verified":true,"mobile_verified":false,"iban_verified":false,"issue_date_rejected":true,"liveness_required":false,"email_value":"secret@example.test"}`)
	_ = st.CompleteJob(ctx, j.ID)
	got := s.cdcChecks(ctx, app)
	want := map[string]string{"email": "verified", "mobile": "needed", "iban": "needed", "issue_date": "needed", "liveness": "not_required"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q (%v)", k, got[k], v, got)
		}
	}
	for k, v := range got {
		if k != "read_at" && v != "verified" && v != "needed" && v != "not_required" {
			t.Fatalf("value leaked in %s: %q", k, v)
		}
	}
}

// A verification that succeeded after the last page-50 read counts (2026-10-28:
// the IBAN job said "identity complete" but the page went back to Bank).
func TestCDCChecksCountLaterVerification(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	app, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011"})
	read, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"issue_date"}`)})
	_ = st.SetJobResult(ctx, read.ID, `{"email_verified":true,"mobile_verified":true,"iban_verified":false}`)
	_ = st.CompleteJob(ctx, read.ID)
	iban, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t", ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"iban_verify"}`)})
	_ = st.SetJobResult(ctx, iban.ID, `{"ok":true,"sub_step":"iban_verify","detail":"verified"}`)
	_ = st.CompleteJob(ctx, iban.ID)
	if got := s.cdcChecks(ctx, app); got["iban"] != "verified" {
		t.Fatalf("iban = %q, want verified after its own job succeeded (%v)", got["iban"], got)
	}
}
