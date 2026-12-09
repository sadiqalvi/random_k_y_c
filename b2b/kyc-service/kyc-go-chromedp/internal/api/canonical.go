package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The canonical descriptor (KYC overhaul 4.3, ERRATA D11, G2e, G4d). Every answer
// that routes a person (the partner API's /journey, safeJourney for the sealed UI
// and the admin, the Elements model, the hosted page's state) carries one more key,
// "canonical": kycstate.Evaluate's server-driven description (stage, the drawer
// with the OTP and biometric pills, the gates, sections and documents for the
// account type, the actions with the type switch, CDC's remarks). The legacy keys
// beside it are not changed: safeJourney stays until Gate 6.
//
// Before the worker has read CDC (no state row) it is Evaluate on pyPSX's own
// signals with an empty truth: the registration, the form opened at once
// (form-first) and the type switch. KYC_CANONICAL_DESCRIPTOR=off removes it.

func canonicalOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_CANONICAL_DESCRIPTOR")), "off")
}

// canonicalFor evaluates a. sealed: the answer goes to a partner on the sealed UI.
// Its remarks keep CDC's note, masked (cdcmap.MaskText), since 2026-11-30 (owner,
// Q1): it was dropped there from 2026-11-21 (ERROR_LOG.md), so a person on the
// partner's app could not see what CDC asked to correct.
func (s *Server) canonicalFor(ctx context.Context, a store.Application, _ bool) (j *kycstate.Journey) {
	if !canonicalOn() {
		return nil
	}
	defer func() {
		if r := recover(); r != nil { // the descriptor never breaks an answer
			log.Printf("[state] canonical application=%s panicked: %v", a.ID, r)
			j = nil
		}
	}()
	out := s.evaluateNow(ctx, a)
	if out.Stage == kycstate.StageIdentity && out.Page50Unread && !out.CheckingCDC && s.queuePage50Read(ctx, a) {
		out = s.evaluateNow(ctx, a) // now checking_cdc, so the first answer already waits
	}
	if !verifyChainOn() {
		// codes_coming says pyPSX is registering in the background; with the chain off
		// (KYC_VERIFY_CHAIN=off) nothing would, and the code
		// boxes would wait for codes that never come.
		for i := range out.Verification.Items {
			out.Verification.Items[i].CodesComing = false
		}
	}
	return &out
}

// page50ReadEvery: at most one page 50 read queued by kyc-api per application in
// this time. A read that fails is not queued again at once (the journey then
// shows the steps, kycstate Signals.Page50ReadFailed), so CDC is never polled.
const page50ReadEvery = 10 * time.Minute

// queuePage50Read is the read the hosted page used to queue itself (partner report
// #5, 2026-11-30): signed in on CDC, page 50 never read. Now kyc-api queues it for
// every client alike (D11), when no job runs for the application and no page 50
// read was queued in the last page50ReadEvery. It reads only: identity read_state_full.
func (s *Server) queuePage50Read(ctx context.Context, a store.Application) bool {
	jobs, err := s.st.ListJobs(ctx, a.Tenant, a.ID)
	if err != nil {
		return false
	}
	for _, j := range jobs {
		if activeJob(j.Status) || j.Status == store.JobWaitingCDC {
			return false
		}
		if j.Step == "identity" && feed.Page50ReadSubStep(j.Payload) && time.Since(j.CreatedAt) < page50ReadEvery {
			return false
		}
	}
	if _, err := s.st.EnqueueJob(ctx, store.Job{ApplicationID: a.ID, Tenant: a.Tenant, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)}); err != nil {
		log.Printf("[state] application %s: page 50 read not queued: %v", a.ID, err)
		return false
	}
	return true
}

// withCanonical adds the descriptor to m (a JSON object answer), if there is one.
func (s *Server) withCanonical(ctx context.Context, a store.Application, m map[string]any, sealed bool) {
	if j := s.canonicalFor(ctx, a, sealed); j != nil {
		m["canonical"] = j
	}
}

// partnerView takes pyPSX's internal names out of a partner's answer (PR 2, audit B4): the
// v2 contract names ("50/next", "113/Save") everywhere, and CDC's item ids in the drawer's
// errors (each already names its gate) and mobile fields (each named by its map key,
// without CDC's page). The hosted page reads the whole descriptor through its own route
// (managed.go), so it keeps them.
func partnerView(m map[string]any) {
	j, ok := m["canonical"]
	if !ok || j == nil {
		return
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return
	}
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	scrubInternal(v)
	m["canonical"] = v
}

func scrubInternal(x any) {
	switch t := x.(type) {
	case map[string]any:
		delete(t, "contract")
		if d, ok := t["drawer"].(map[string]any); ok {
			for _, e := range listOfMaps(d["actionable_errors"]) {
				delete(e, "item")
			}
			for _, f := range listOfMaps(d["mobile_fields"]) {
				delete(f, "item") // each keeps its map key (kycstate.FieldDescriptor.Key)
				delete(f, "step")
			}
		}
		for _, v := range t {
			scrubInternal(v)
		}
	case []any:
		for _, v := range t {
			scrubInternal(v)
		}
	}
}

func listOfMaps(x any) []map[string]any {
	var out []map[string]any
	if l, ok := x.([]any); ok {
		for _, e := range l {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

// evaluateNow is Evaluate for a, also before the worker has read CDC (no state
// row): then CDC's truth is empty and only pyPSX's own signals count.
func (s *Server) evaluateNow(ctx context.Context, a store.Application) kycstate.Journey {
	now := time.Now()
	if j, _, ok := feed.Evaluate(ctx, s.st, a, kycstate.Signals{}, now); ok {
		return j
	}
	// No state row yet: the same input, from the record alone (feed.Bridge, Gate 6b).
	in := kycstate.Input{ApplicationID: a.ID, RequestedType: a.AccountType, Signals: feed.Signals(ctx, s.st, a, now), Now: now,
		Truth: feed.Bridge(ctx, s.st, a, kycstate.CDCTruth{})}
	if d, err := s.st.GetDraft(ctx, a.Tenant, a.ID); err == nil {
		in.Draft = map[string]json.RawMessage{}
		for k, v := range d.Sections {
			in.Draft[k] = v
		}
	}
	return kycstate.Evaluate(in)
}

// switchAccountType is the drawer's type switch (G4a, G4c): allowed exactly when
// Evaluate's switch_account_type action is enabled (CDC holds no account yet), so
// the hosted page and Elements draw and send it from the server's word alone. It
// records the type only, as the account-type job does before CDC (F16): nothing
// the person typed is touched, and Normal's fields and documents follow the type.
func (s *Server) switchAccountType(w http.ResponseWriter, ctx context.Context, a store.Application, raw string) {
	s.switchAccountTypeOn(w, ctx, a, raw, nil)
}

// switchAccountTypeOn is switchAccountType with the hosted page's page-113 path (Phase
// B3, #312, owner 2026-12-04, Stage 2): when the action's contract is 113/Save (CDC holds
// the account, nothing is submitted: kycstate.postCDCSwitch), onCDC queues the worker's
// account_type "switch" job, which records the type only after CDC's home shows it
// (steps.switchOnCDC). Without onCDC (no hosted session), the 113 path is refused.
func (s *Server) switchAccountTypeOn(w http.ResponseWriter, ctx context.Context, a store.Application, raw string, onCDC func(want string)) {
	want, err := policy.Normalize(raw)
	if err != nil || want == "" {
		writeErr(w, 422, "PYPSX-2422", "account_type must be ASN (Sahulat) or NOR (Normal)")
		return
	}
	var sw kycstate.Action
	for _, act := range s.evaluateNow(ctx, a).Actions {
		if act.Key == "switch_account_type" {
			sw = act
		}
	}
	if !sw.Enabled || (sw.Contract == "113/Save" && onCDC == nil) {
		refuse(w, 409, "PYPSX-2425", "account_type_locked", "CDC already holds your account type, so it cannot be changed here.")
		return
	}
	if sw.Contract == "113/Save" {
		if want == sw.Current {
			out := map[string]any{"complete": true, "account_type": want}
			s.withCanonical(ctx, a, out, false)
			if onCDC == nil {
				partnerView(out)
			}
			writeJSON(w, 200, out)
			return
		}
		onCDC(want)
		return
	}
	if want != policy.Of(a.AccountType) {
		if err := s.st.SetAccountType(ctx, a.Tenant, a.ID, want); err != nil {
			writeErr(w, 503, "PYPSX-2901", "Could not save the account type. Try again in a minute.")
			return
		}
		a.AccountType = want
		s.refreshEvaluation(ctx, a.Tenant, a.ID)
	}
	out := map[string]any{"complete": true, "account_type": want}
	s.withCanonical(ctx, a, out, false)
	if onCDC == nil { // the partner's call; the hosted page's has onCDC
		partnerView(out)
	}
	writeJSON(w, 200, out)
}

// refreshEvaluation keeps kyc_application_state's current_stage and evaluated
// snapshot fresh after kyc-api changes what Evaluate reads (a draft section, a
// document, the account type on record): cross-gate audit fix 4, owner 2026-11-27.
// It writes only the evaluation, never cdc_truth (the worker's alone), and only for
// the truth version it read: a worker write in between wins (ErrConflict), and an
// application the worker has not read yet has no row to refresh. Best effort: the
// answer to the person never waits on it.
func (s *Server) refreshEvaluation(ctx context.Context, tenant, id string) {
	ss, ok := s.st.(store.ApplicationStates)
	if !ok {
		return
	}
	a, err := s.st.GetApplication(ctx, tenant, id)
	if err != nil {
		return
	}
	in, _, ok := feed.Load(ctx, s.st, a, kycstate.Signals{}, time.Now())
	if !ok {
		return
	}
	j := kycstate.Evaluate(in)
	b, _ := json.Marshal(j)
	if err := ss.SaveEvaluation(ctx, tenant, id, in.TruthVersion, j.Stage, kycstate.Version, b); err != nil && err != store.ErrConflict && err != store.ErrNotFound {
		log.Printf("[state] application %s: evaluation not refreshed: %v", id, err)
	}
}

// onboardingModeFor is the mode an application starts in (F21): sealed when the
// sealed partner UI creates it, plain for the partner's own API calls.
func onboardingModeFor(p Principal) string {
	if p.PartnerUI {
		return store.ModeSealed
	}
	return store.ModePlain
}

// setOnboardingMode moves the mode on (sealed UI turned on, the hosted handoff);
// a store without modes (a test fake) keeps none. Best effort, logged.
func (s *Server) setOnboardingMode(ctx context.Context, tenant, id, mode string) {
	if ms, ok := s.st.(store.OnboardingModes); ok {
		if err := ms.SetOnboardingMode(ctx, tenant, id, mode); err != nil {
			log.Printf("[state] application %s: onboarding mode not recorded: %v", id, err)
		}
	}
}
