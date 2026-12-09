package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Phase B3 (#312, owner 2026-12-04, Stage 2): on the hosted page an existing CDC
// account's type is switched by the worker on page 113, while nothing is submitted. The
// type on record changes only when CDC's home shows it (the worker's job), so kyc-api
// only queues the job; without the hosted page's job (Elements, H1) it stays refused.
func TestHostedSwitchAfterCDCQueuesPage113(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000012", Status: "IN_PROGRESS", AccountType: "ASN"})
	if err := st.SetOnboardingMode(ctx, "t1", a.ID, store.ModeHosted); err != nil {
		t.Fatal(err)
	}
	a, _ = st.GetApplication(ctx, "t1", a.ID)
	asWorker(t, st, a, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: "ASN",
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified}})

	// Elements' path has no page-113 job: refused as before.
	w := httptest.NewRecorder()
	s.switchAccountType(w, ctx, a, "NOR")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "account_type_locked") {
		t.Fatalf("without the hosted job: %d %s", w.Code, w.Body)
	}
	var asked []string
	queue := func(want string) {
		asked = append(asked, want)
		writeJSON(w, 202, map[string]any{"job_id": "j1"})
	}
	w = httptest.NewRecorder()
	s.switchAccountTypeOn(w, ctx, a, "NOR", queue)
	got, _ := st.GetApplication(ctx, "t1", a.ID)
	if w.Code != 202 || len(asked) != 1 || asked[0] != "NOR" || got.AccountType != "ASN" {
		t.Fatalf("hosted switch: %d %s asked %v, type on record %q (changes only after CDC)", w.Code, w.Body, asked, got.AccountType)
	}
	// The type CDC already holds: nothing queued.
	w = httptest.NewRecorder()
	s.switchAccountTypeOn(w, ctx, a, "ASN", queue)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || len(asked) != 1 || out["complete"] != true {
		t.Fatalf("same type: %d %s asked %v", w.Code, w.Body, asked)
	}
	// Submitted on CDC: refused, nothing queued.
	asWorker(t, st, got, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileSubmitted, AccountType: "ASN"})
	w = httptest.NewRecorder()
	s.switchAccountTypeOn(w, ctx, got, "NOR", queue)
	if w.Code != 409 || len(asked) != 1 {
		t.Fatalf("submitted: %d %s asked %v", w.Code, w.Body, asked)
	}
	if steps.SwitchSubStep != "switch" {
		t.Fatal("the worker's sub-step name changed")
	}
}
