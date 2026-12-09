package api

import (
	"context"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// uiSteps are the step names safeJourney's next is one of (with submitting and
// waiting_for_cdc_update), sent as its steps.
var uiSteps = []string{"contact", "path", "email_code", "register", "register_codes", "sign_in", "reuse", "recover", "issue_date", "biometric", "identity", "personal", "address", "profession", "nominee", "zakat", "fatca", "sdd", "extra_questions", "documents", "review"}

// safeJourney is the masked journey a partner and the admin read (KYC overhaul 5.4,
// owner 2026-11-27): a projection of kycstate.Evaluate onto the keys and words
// partners already read: next (one of uiSteps, or submitting / waiting_for_cdc_update),
// action, steps, status, email_verified, contact_of_record, detail, submission,
// cdc_checks, cdc_profile, and canonical. No job result is read to route: the
// routing is Evaluate's.
//
// The routing by job results it replaced (legacySafeJourney) and its switch
// KYC_CANONICAL_JOURNEY=off were removed in HOSTED_ROADMAP Step 2b (owner H9,
// 2026-12-08); the switch is no longer read.
func (s *Server) safeJourney(ctx context.Context, a store.Application) map[string]any {
	return s.canonicalSafeJourney(ctx, a)
}

func (s *Server) canonicalSafeJourney(ctx context.Context, a store.Application) map[string]any {
	j := s.evaluateNow(ctx, a)
	signIn := custody.AppSignIn{}
	if s.managed != nil {
		signIn = s.managed.SignIn(ctx, a.Tenant, a.ID)
	}
	view := s.safeApp(ctx, a)
	next, action := projectNext(j)
	out := map[string]any{"application_id": a.ID, "next": next, "action": action, "steps": uiSteps,
		"status": view["status"], "email_verified": signIn.Verified, "contact_of_record": view["contact_of_record"]}
	switch j.Stage {
	case kycstate.StageWaiting:
		out["detail"] = cdcmap.WaitingDetail
	case kycstate.StageSubmissionFailed:
		out["submission"] = "failed"
	}
	if checks := canonicalChecks(ctx, s, a, j); checks != nil {
		out["cdc_checks"] = checks
	}
	if p := s.cdcProfile(ctx, a); p != nil {
		out["cdc_profile"] = p
	}
	// CDC's correction note, masked (cdcmap.MaskText: no digits, no emails), is kept
	// on the sealed view too (owner, 2026-11-30, Q1: both test1 and test2 show what CDC
	// asked for). It was removed here since 2026-11-21 (ERROR_LOG.md).
	if canonicalOn() {
		out["canonical"] = &j
	}
	return out
}

// projectNext maps Evaluate's step onto safeJourney's words: a uiSteps name, or
// submitting / waiting_for_cdc_update with action wait. CDC's corrections are
// reviewed on the review step, as before (cdc_profile says corrections).
func projectNext(j kycstate.Journey) (next, action string) {
	switch j.Stage {
	case kycstate.StageWaiting:
		return "waiting_for_cdc_update", "wait"
	case kycstate.StageSubmitting:
		return "submitting", "wait"
	}
	// Phase B1 (owner, 2026-11-30): canonical.next is the form while the verification
	// is the drawer's step (the header's Verify panel). The legacy key next keeps its
	// meaning until it is retired with safeJourney (G4d: legacy keys unchanged): the
	// verification step still to do, which partners' own pages route by.
	if (j.Stage == kycstate.StageRegistration || j.Stage == kycstate.StageIdentity) && j.Drawer.Step != "" {
		for _, s := range uiSteps {
			if j.Drawer.Step == s {
				return s, "continue"
			}
		}
	}
	for _, s := range uiSteps {
		if j.Next == s {
			return s, "continue"
		}
	}
	return "review", "continue"
}

// canonicalChecks is cdc_checks from CDC's page 50 flags in the canonical truth,
// with the words partners already read; nil until the worker has read page 50.
func canonicalChecks(ctx context.Context, s *Server, a store.Application, j kycstate.Journey) map[string]string {
	ss, ok := s.st.(store.ApplicationStates)
	if !ok {
		return nil
	}
	row, err := ss.GetApplicationState(ctx, a.Tenant, a.ID)
	if err != nil {
		return nil
	}
	t := kycstate.ParseTruth(row.CDCTruth)
	at := t.ReadAt[kycstate.SourcePage50]
	if at.IsZero() {
		return nil
	}
	gate := func(k string) kycstate.Gate {
		for _, g := range j.Gates {
			if g.Key == k {
				return g
			}
		}
		return kycstate.Gate{Key: k}
	}
	word := func(k string) string {
		if gate(k).Status == kycstate.GateVerified {
			return "verified"
		}
		return "needed"
	}
	out := map[string]string{"email": word("email"), "mobile": word("mobile"), "iban": word("iban"), "issue_date": word("issue_date"),
		"liveness": "not_required", "read_at": at.UTC().Format(time.RFC3339)}
	if gate("iban").Status == kycstate.GatePending {
		out["iban"] = "unconfirmed" // CDC took it; its own check has not confirmed it (D4, #453)
	}
	if l := gate("liveness"); l.Required && l.Status != kycstate.GateVerified {
		out["liveness"] = "needed"
	}
	return out
}
