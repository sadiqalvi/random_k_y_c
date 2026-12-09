package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The D11 descriptor is additive (overhaul 4.3, G4d): every legacy key of the
// partner's /journey and of safeJourney is byte-for-byte what it was without it;
// only "canonical" is added, and only once the worker has read CDC.
func TestCanonicalDescriptorIsAdditive(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	h := s.Router()
	app := createApp(t, h, "good")
	a, _ := st.GetApplication(ctx, "t1", app.ID)

	journey := func(off bool) map[string]json.RawMessage {
		if off {
			t.Setenv("KYC_CANONICAL_DESCRIPTOR", "off")
		} else {
			t.Setenv("KYC_CANONICAL_DESCRIPTOR", "")
		}
		rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/journey", "", "good", "s3cret")
		if rec.Code != 200 {
			t.Fatalf("journey %d %s", rec.Code, rec.Body)
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}
	// Before the worker has read CDC: registration, the form open, the switch allowed.
	var pre kycstate.Journey
	if err := json.Unmarshal(journey(false)["canonical"], &pre); err != nil || pre.Stage != kycstate.StageRegistration || !pre.FormOpen {
		t.Fatalf("no state row yet: %+v %v", pre, err)
	}

	tr := verifiedTruth()
	tr.AccountType = kycstate.Normal
	tr.Page50 = kycstate.Page50{Step1: kycstate.GateVerified, DateLocked: func() *bool { b := true; return &b }(), Liveness: kycstate.GateInProgress}
	tr.Submission.Remarks = []kycstate.Remark{{Section: "Documents", Field: "CNIC Back", Note: "blurry image"}}
	asWorker(t, st, a, tr)

	on, off := journey(false), journey(true)
	if _, ok := off["canonical"]; ok {
		t.Fatal("KYC_CANONICAL_DESCRIPTOR=off must remove it")
	}
	for k, v := range off {
		if string(on[k]) != string(v) {
			t.Fatalf("legacy key %q changed: %s vs %s", k, v, on[k])
		}
	}
	if len(on) != len(off)+1 {
		t.Fatalf("more than one key added: %d vs %d", len(on), len(off))
	}
	var j kycstate.Journey
	if err := json.Unmarshal(on["canonical"], &j); err != nil {
		t.Fatal(err)
	}
	if j.Version != kycstate.Version || !j.Drawer.BiometricRequired || j.Drawer.BiometricHelp == nil || !j.Drawer.BiometricHelp.CanConfirmNow || j.Drawer.Step != "biometric" {
		t.Fatalf("drawer: %+v", j.Drawer)
	}

	// The sealed partner view gets the descriptor with CDC's note, masked (owner,
	// 2026-11-30, Q1; it had no CDC words from 2026-11-21, ERROR_LOG.md).
	a, _ = st.GetApplication(ctx, "t1", app.ID)
	t.Setenv("KYC_CANONICAL_DESCRIPTOR", "")
	sj := s.safeJourney(ctx, a)
	c, ok := sj["canonical"].(*kycstate.Journey)
	if !ok || len(c.Remarks) != 1 || c.Remarks[0].Note != "blurry image" || c.Remarks[0].Field != "CNIC Back" {
		t.Fatalf("sealed canonical: %+v", sj["canonical"])
	}
	t.Setenv("KYC_CANONICAL_DESCRIPTOR", "off")
	legacy := s.safeJourney(ctx, a)
	delete(sj, "canonical")
	x, _ := json.Marshal(sj)
	y, _ := json.Marshal(legacy)
	if string(x) != string(y) {
		t.Fatalf("safeJourney's legacy keys changed:\n%s\n%s", y, x)
	}
}

// The drawer's switch (hosted "account_type", Elements "account-type/{type}") is
// allowed exactly while Evaluate's switch_account_type action is: before CDC holds
// an account. It records the type only (F16) and answers with the new descriptor.
func TestSwitchAccountTypeFollowsTheServersAction(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", AccountType: "ASN"})
	_ = st.SaveDraftSection(ctx, "t1", a.ID, "personal", []byte(`{"details":{"full_name":"TYPED"}}`))

	w := httptest.NewRecorder()
	s.switchAccountType(w, ctx, a, "NOR")
	var out struct {
		Complete  bool              `json:"complete"`
		Canonical *kycstate.Journey `json:"canonical"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	got, _ := st.GetApplication(ctx, "t1", a.ID)
	if w.Code != 200 || !out.Complete || got.AccountType != "NOR" || got.CurrentPage != "" || out.Canonical == nil || !out.Canonical.Drawer.BiometricRequired {
		t.Fatalf("pre-CDC switch: %d %s (type %q page %q)", w.Code, w.Body, got.AccountType, got.CurrentPage)
	}
	if d, _ := st.GetDraft(ctx, "t1", a.ID); string(d.Sections["personal"]) != `{"details":{"full_name":"TYPED"}}` {
		t.Fatalf("the switch touched the draft: %s", d.Sections["personal"])
	}
	// CDC holds the account now: refused with the server's state, the type unchanged.
	asWorker(t, st, got, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: "NOR"})
	w = httptest.NewRecorder()
	s.switchAccountType(w, ctx, got, "ASN")
	if got2, _ := st.GetApplication(ctx, "t1", a.ID); w.Code != 409 || !strings.Contains(w.Body.String(), "account_type_locked") || got2.AccountType != "NOR" {
		t.Fatalf("post-CDC switch: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	s.switchAccountType(w, ctx, got, "XYZ")
	if w.Code != 422 {
		t.Fatalf("unknown type: %d", w.Code)
	}
}

// Cross-gate audit fix 4: a draft or document change through kyc-api refreshes
// kyc_application_state's current_stage and evaluated snapshot for the truth
// version it read, and never writes cdc_truth (the worker's alone).
func TestDraftChangesKeepCurrentStageFresh(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	h := s.Router()
	app := createApp(t, h, "good")
	a, _ := st.GetApplication(ctx, "t1", app.ID)
	asWorker(t, st, a, verifiedTruth())
	var ss store.ApplicationStates = st
	before, _ := ss.GetApplicationState(ctx, "t1", app.ID)
	rec := do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/draft/personal", `{"details":{"full_name":"A"},"address":{"permanent_city":"0332"}}`, "good", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	after, _ := ss.GetApplicationState(ctx, "t1", app.ID)
	if string(after.CDCTruth) != string(before.CDCTruth) || after.StateVersion != before.StateVersion {
		t.Fatalf("kyc-api wrote cdc_truth: v%d -> v%d", before.StateVersion, after.StateVersion)
	}
	var j kycstate.Journey
	_ = json.Unmarshal(after.Evaluated, &j)
	if after.CurrentStage != kycstate.StageForm || j.Next != "profession" || after.EvaluatedVersion != after.StateVersion {
		t.Fatalf("the evaluation was not refreshed: stage %q next %q (evaluated v%d, state v%d)", after.CurrentStage, j.Next, after.EvaluatedVersion, after.StateVersion)
	}
}
