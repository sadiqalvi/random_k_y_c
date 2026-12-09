package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Gate 6b, 5.7. The applications in flight at the cutover: state-backfill gave
// them a state row with an EMPTY truth, and no worker read has filled it yet.
// With KYC_CANONICAL_JOURNEY on they must be routed by what the worker already
// recorded of CDC (the newest page 50 read in a job result, the cdc_profile fact,
// the record's position), never sent back to registration (reuse, sign_in,
// email_code). Before the bridge, each "past registration" case below answered
// sign_in or reuse.
func TestBridgeRoutesAnUnreadTruthLikeTheRecord(t *testing.T) {
	ctx := context.Background()
	// A real page 50 read as the worker records it (steps.identityStateMap).
	read := func(step1, email, mobile, iban, complete bool) string {
		b, _ := json.Marshal(map[string]any{"ok": true, "sub_step": "read_state", "cnic_verified": step1, "biometric_verified": step1,
			"issue_date_verified": step1, "email_verified": email, "mobile_verified": mobile, "iban_verified": iban, "complete": complete})
		return string(b)
	}
	cases := []struct {
		name, accountType, page, status string
		result                          string // the newest identity job's result ("" = none)
		facts                           map[string]any
		truth                           *kycstate.CDCTruth // a truth the worker did read (nil = backfilled, empty)
		wantStage, wantNext             string
	}{
		{name: "on the form, identity done before 0027", page: "identity:complete", result: read(true, true, true, false, true),
			wantStage: kycstate.StageForm, wantNext: "personal"},
		{name: "mid-form, position past identity, no read kept", page: "profession:saved",
			wantStage: kycstate.StageForm, wantNext: "personal"},
		{name: "signed in, waiting for the issue date", page: "awaiting_issue_date", result: read(false, false, false, false, false),
			wantStage: kycstate.StageIdentity, wantNext: "issue_date"},
		{name: "step 1 done, email next", page: "identity:email", result: read(true, false, false, false, false),
			wantStage: kycstate.StageIdentity, wantNext: "identity"},
		{name: "Normal, waiting for the liveness check", accountType: kycstate.Normal, page: "awaiting_biometric", status: string(ledger.BiometricPending),
			wantStage: kycstate.StageIdentity, wantNext: "biometric"},
		{name: "account opened with the broker (H29)", page: "identity:complete", result: read(true, true, true, true, true),
			facts:     map[string]any{"cdc_profile": map[string]any{"opened_here": true, "account_type": "ASN"}},
			wantStage: kycstate.StageAccountOpened, wantNext: "review"},
		{name: "submitted, waiting for CDC", page: "submitted", status: string(ledger.Submitted),
			wantStage: kycstate.StageSubmitted, wantNext: "review"},
		{name: "returned for correction", page: "identity:complete", facts: map[string]any{"cdc_profile": map[string]any{"corrections": true, "submitted": true}},
			wantStage: kycstate.StageNeedsCorrection, wantNext: "corrections"},
		// Not bridged: nothing past registration on the record.
		{name: "just registered, no sign-in yet", page: "signup:complete", wantStage: kycstate.StageRegistration, wantNext: "sign_in"},
		{name: "new applicant", page: "", wantStage: kycstate.StageRegistration, wantNext: "register"},
		// The worker's own read wins: an older position never overrides it.
		{name: "worker read page 50 after the deploy", page: "identity:complete", result: read(true, true, true, true, true),
			truth: func() *kycstate.CDCTruth {
				tr := kycstate.CDCTruth{Schema: kycstate.TruthSchema}
				f := false
				tr.ApplyPage50(kycstate.Page50Reading{AccountType: "ASN", Step1Done: &f}, time.Now())
				return &tr
			}(),
			wantStage: kycstate.StageIdentity, wantNext: "issue_date"},
		// A gate CDC answered is never overwritten, even in a truth with no ReadAt.
		{name: "CDC says the mobile is not verified", page: "identity:complete", result: read(true, true, true, true, true),
			truth:     &kycstate.CDCTruth{Schema: kycstate.TruthSchema, Page50: kycstate.Page50{Mobile: kycstate.GateNotStarted}},
			wantStage: kycstate.StageIdentity, wantNext: "identity"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := store.NewMemory()
			a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: fmt.Sprintf("42101000000%02d", i), AccountType: c.accountType})
			if err != nil {
				t.Fatal(err)
			}
			if c.page != "" {
				_ = st.UpdateProgress(ctx, a.Tenant, a.ID, c.page)
			}
			if c.status != "" {
				if _, err := st.TransitionStatus(ctx, a.Tenant, a.ID, ledger.Status(c.status)); err != nil {
					t.Fatal(err)
				}
			}
			if c.result != "" {
				j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)})
				_ = st.SetJobResult(ctx, j.ID, c.result)
				_ = st.CompleteJob(ctx, j.ID)
			}
			if c.facts != nil {
				if _, err := st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, c.facts); err != nil {
					t.Fatal(err)
				}
			}
			// state-backfill: a row with an empty truth.
			if _, err := st.EnsureApplicationState(ctx, a.Tenant, a.ID, a.AccountType, store.ActorBackfill); err != nil {
				t.Fatal(err)
			}
			if c.truth != nil {
				raw := c.truth.Encode()
				if _, err := st.UpdateCDCTruth(ctx, a.Tenant, a.ID, store.ActorWorker, func(json.RawMessage) (json.RawMessage, store.StateEvent, error) {
					return raw, store.StateEvent{Type: "page50_read", Page: "50"}, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			a, _ = st.GetApplication(ctx, a.Tenant, a.ID)
			j, row, ok := Evaluate(ctx, st, a, kycstate.Signals{EmailProved: true}, time.Now())
			if !ok {
				t.Fatal("no state row")
			}
			// Phase B1 (owner, 2026-11-30): on the registration and identity stages the
			// verification step is the drawer's (the header Verify panel) and next is the
			// form; wantNext is that verification step, as before B1.
			step := j.Next
			if j.Stage == kycstate.StageRegistration || j.Stage == kycstate.StageIdentity {
				step = j.Drawer.Step
				if j.Next != "personal" {
					t.Fatalf("form-first: next=%s, want personal (drawer step %s)", j.Next, step)
				}
			}
			if j.Stage != c.wantStage || step != c.wantNext {
				t.Fatalf("stage=%s step=%s, want %s %s", j.Stage, step, c.wantStage, c.wantNext)
			}
			// The bridge is in memory only: cdc_truth is the worker's alone.
			if c.truth == nil && len(row.CDCTruth) > 0 && string(row.CDCTruth) != "{}" && string(row.CDCTruth) != "null" {
				if tr := kycstate.ParseTruth(row.CDCTruth); tr.AuthReady || len(tr.ReadAt) > 0 {
					t.Fatalf("the bridge wrote cdc_truth: %s", row.CDCTruth)
				}
			}
		})
	}
}

// Gate 6c (D5): for a Normal account with an empty (backfilled) truth, nothing
// the bridge infers ever makes the liveness gate verified: not an IBAN press
// after a read (page 50's wizard order, H42), not a position past step 1, not a
// read that did not ask for liveness. Only a recorded read of
// P50_NADRA_VERIFIED_1 = Y (liveness_verified) does. Before the fix each
// inferred case below answered liveness verified and can_submit's identity part
// open; now each stops at the biometric step, whose confirm re-reads CDC.
func TestBridgeNeverInfersNormalLiveness(t *testing.T) {
	ctx := context.Background()
	read := func(liveness, required bool) string {
		b, _ := json.Marshal(map[string]any{"ok": true, "sub_step": "read_state", "cnic_verified": true, "issue_date_verified": true,
			"liveness_verified": liveness, "liveness_required": required, "email_verified": true, "mobile_verified": true, "iban_verified": false})
		return string(b)
	}
	cases := []struct {
		name, page   string
		jobs         []string // identity job results, oldest first ("press:<sub_step>" = a press CDC took)
		wantVerified bool
	}{
		{name: "IBAN press after a read without liveness", page: "identity:iban", jobs: []string{read(false, true), "press:iban_verify"}},
		{name: "IBAN press with no read kept", page: "identity:iban", jobs: []string{"press:iban_verify"}},
		{name: "read that did not ask for liveness", page: "identity:complete", jobs: []string{read(false, false)}},
		{name: "position past identity, no read", page: "identity:complete"},
		{name: "position past step 1, no read", page: "identity:email"},
		{name: "a real read of P50_NADRA_VERIFIED_1 = Y", page: "identity:iban", jobs: []string{read(true, true), "press:iban_verify"}, wantVerified: true},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := store.NewMemory()
			a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: fmt.Sprintf("42201000000%02d", i), AccountType: kycstate.Normal})
			if err != nil {
				t.Fatal(err)
			}
			_ = st.UpdateProgress(ctx, a.Tenant, a.ID, c.page)
			base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
			for k, res := range c.jobs {
				st.SetClock(func() time.Time { return base.Add(time.Duration(k) * time.Minute) })
				payload := `{"sub_step":"read_state"}`
				if sub, press := strings.CutPrefix(res, "press:"); press {
					payload, res = `{"sub_step":"`+sub+`"}`, `{"ok":true}`
				}
				j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(payload)})
				_ = st.SetJobResult(ctx, j.ID, res)
				_ = st.CompleteJob(ctx, j.ID)
			}
			if _, err := st.EnsureApplicationState(ctx, a.Tenant, a.ID, a.AccountType, store.ActorBackfill); err != nil {
				t.Fatal(err)
			}
			a, _ = st.GetApplication(ctx, a.Tenant, a.ID)
			j, _, ok := Evaluate(ctx, st, a, kycstate.Signals{EmailProved: true}, time.Now())
			if !ok {
				t.Fatal("no state row")
			}
			var live kycstate.Gate
			for _, g := range j.Gates {
				if g.Key == "liveness" {
					live = g
				}
			}
			if live.Key != "liveness" {
				t.Fatalf("Normal account without a liveness gate: %+v", j.Gates)
			}
			if got := live.Status == kycstate.GateVerified; got != c.wantVerified {
				t.Fatalf("liveness %s (want verified=%v), next=%s", live.Status, c.wantVerified, j.Next)
			}
			if !c.wantVerified {
				// The verification step is the drawer's since Phase B1 (next is the form).
				if !live.BlocksSubmit || j.CanSubmit || j.Drawer.Step != "biometric" {
					t.Fatalf("unproved liveness must block and route to biometric: blocks=%v can_submit=%v drawer step=%s", live.BlocksSubmit, j.CanSubmit, j.Drawer.Step)
				}
				if j.Drawer.BiometricHelp == nil || !j.Drawer.BiometricHelp.CanConfirmNow {
					t.Fatalf("the biometric confirm (which re-reads CDC) must be offered: %+v", j.Drawer.BiometricHelp)
				}
			}
		})
	}
}
