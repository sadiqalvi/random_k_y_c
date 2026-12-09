package feed

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Bridge fills, in memory only, the parts of a truth no worker read has filled yet
// from what the worker already recorded of CDC before the canonical truth existed
// (Gate 6b audit, 5.7). It never writes cdc_truth: that stays the worker's alone.
//
// Why: state-backfill gives every application made before migration 0027 a state
// row with an EMPTY truth (cmd/state-backfill), and only a later worker read of
// CDC fills it. With KYC_CANONICAL_JOURNEY on, an applicant already past
// registration (on the form, submitted, opened) would reach canonicalSafeJourney
// with that empty truth: !AuthReady routes them to registration, so reuse,
// sign_in or email_code, where the legacy routing (which reads the same records)
// sends them to the form or review. The same holds for any application whose
// last truth write failed (noteTruth is best effort). Proven by the eight tests
// pinned to KYC_CANONICAL_JOURNEY=off failing with it on at f0017da6, and by
// TestBridgeRoutesAnUnreadTruthLikeTheRecord.
//
// Per source, and only for a source the truth has never read (ReadAt): once the
// worker has read page 50 or home, its reading wins completely.
//
//   - page 50: the newest identity job's page 50 flags (identityStateMap, the
//     worker's own record of CDC's page 50), else the record's position
//     (recordGate's current_page: awaiting_issue_date, awaiting_biometric,
//     identity:*, or past identity).
//   - home: the cdc_profile portal fact (steps/resume.go, CDC's home as read),
//     else the ledger status (submitted, completed, rejected).
//   - AuthReady: either of the above, or a position past sign-up, which recordGate
//     writes only after a sign-in reached CDC. Just registered (signup:complete)
//     is not: no sign-in has happened yet, and the signals route it (reuse or
//     sign_in, as the legacy routing does).
//
// ReadAt stays empty for a bridged source, so cdc_checks (canonicalChecks) still
// say nothing until the worker reads page 50 itself.
func Bridge(ctx context.Context, st store.Store, app store.Application, t kycstate.CDCTruth) kycstate.CDCTruth {
	page50Read := !t.ReadAt[kycstate.SourcePage50].IsZero()
	homeRead := !t.ReadAt[kycstate.SourceHome].IsZero()
	if page50Read && homeRead {
		return t
	}
	pastSignup := app.CurrentPage != "" && !strings.HasPrefix(app.CurrentPage, "signup:") && !strings.HasPrefix(app.CurrentPage, "broker:")
	bridged := false

	if !homeRead {
		if raw, err := st.GetPortalFacts(ctx, app.Tenant, app.ID); err == nil {
			if p, _ := store.FactsFromJSON(raw)["cdc_profile"].(map[string]any); p != nil {
				switch {
				case p["opened_here"] == true:
					t.ProfileStatus = kycstate.ProfileOpened
				case p["corrections"] == true:
					t.ProfileStatus = kycstate.ProfileTBR
				case p["submitted"] == true:
					t.ProfileStatus = kycstate.ProfileSubmitted
				}
				if at, _ := p["account_type"].(string); t.AccountType == "" {
					if at = strings.ToUpper(strings.TrimSpace(at)); at == kycstate.Normal || at == kycstate.Sahulat {
						t.AccountType = at
					}
				}
				bridged = true
			}
		}
		if t.ProfileStatus == kycstate.ProfileUnknown {
			switch ledger.Status(app.Status) {
			case ledger.Submitted:
				t.ProfileStatus = kycstate.ProfileSubmitted
			case ledger.Completed:
				t.ProfileStatus = kycstate.ProfileApproved
			case ledger.Rejected:
				t.ProfileStatus = kycstate.ProfileRejected
			}
			if t.ProfileStatus == kycstate.ProfileUnknown && app.CurrentPage == "submitted" {
				t.ProfileStatus = kycstate.ProfileSubmitted
			}
			bridged = bridged || t.ProfileStatus != kycstate.ProfileUnknown
		}
	}

	normal := t.AccountType == kycstate.Normal || t.AccountType == "" && policy.Of(app.AccountType) == kycstate.Normal
	if !page50Read {
		// Filled into a copy, then only into what the truth does not know: a gate CDC
		// already answered (a truth written without ReadAt included) is never changed.
		known := t.Page50
		b := kycstate.Page50{}
		p := &b
		r, ok, later := newestPage50Record(ctx, st, app)
		if ok {
			applyRecord(p, r, normal)
			bridged = true
		}
		// A press CDC took after that read counts too (the API's cdcChecks, 2026-10-28).
		for _, ch := range later {
			switch ch {
			case "email":
				p.Email = kycstate.GateVerified
			case "mobile":
				p.Mobile = kycstate.GateVerified
			case "iban":
				if p.IBAN != kycstate.GateVerified {
					p.IBAN = kycstate.GatePending // taken; only CDC's own flag proves it (D4)
				}
				// Page 50 is CDC's wizard: 50.4's IBAN press is drawn only after step 1,
				// the email and the mobile were done. Normal's liveness is NOT implied
				// (datePassed, D5).
				p.Step1, p.Email, p.Mobile = kycstate.GateVerified, kycstate.GateVerified, kycstate.GateVerified
				if normal {
					datePassed(p)
				}
			}
			bridged = true
		}
		// The record's position is written by recordGate from the newest read, so it
		// is never behind an older read: past identity, or past step 1, wins.
		if ok || len(later) > 0 {
			if app.IdentityDone() {
				p.Step1, p.Email, p.Mobile = kycstate.GateVerified, kycstate.GateVerified, kycstate.GateVerified
				if p.IBAN != kycstate.GateVerified {
					p.IBAN = kycstate.GatePending
				}
			}
			if app.IdentityDone() || strings.HasPrefix(app.CurrentPage, "identity:") {
				p.Step1 = kycstate.GateVerified
				if normal {
					datePassed(p)
				}
			}
		} else if pastSignup || app.IdentityDone() {
			switch {
			case app.IdentityDone():
				p.Step1, p.Email, p.Mobile = kycstate.GateVerified, kycstate.GateVerified, kycstate.GateVerified
				p.IBAN = kycstate.GatePending // D4: only CDC's own flag proves it verified
				if normal {
					datePassed(p)
				}
			case app.CurrentPage == "awaiting_biometric" || ledger.Status(app.Status) == ledger.BiometricPending:
				// The date is checked; the liveness check in CDC Access is the person's turn.
				p.Step1, p.DateLocked, p.Liveness = kycstate.GateInProgress, boolp(true), kycstate.GateInProgress
			case app.CurrentPage == "awaiting_issue_date":
				p.Step1 = kycstate.GateNotStarted
			case strings.HasPrefix(app.CurrentPage, "identity:"):
				// recordGate writes identity:<channel> only once step 1 is cleared.
				p.Step1 = kycstate.GateVerified
				if normal {
					datePassed(p)
				}
			}
			bridged = true
		}
		t.Page50 = fillUnknown(known, b)
	}
	if bridged || pastSignup {
		t.AuthReady = true
	}
	return t
}

// page50Record is the worker's own record of one page 50 read in a job result
// (steps.identityStateMap).
type page50Record struct {
	IssueDateVerified bool `json:"issue_date_verified"`
	CNICVerified      bool `json:"cnic_verified"`
	LivenessVerified  bool `json:"liveness_verified"`
	LivenessRequired  bool `json:"liveness_required"`
	EmailVerified     bool `json:"email_verified"`
	MobileVerified    bool `json:"mobile_verified"`
	IBANVerified      bool `json:"iban_verified"`
}

// newestPage50Record is the newest finished identity job whose result carries
// page 50's flags (a read, not a press's outcome alone), and the channels whose
// press CDC took in a completed identity job after it (later; the API's cdcChecks
// reads the same jobs the same way).
func newestPage50Record(ctx context.Context, st store.Store, app store.Application) (page50Record, bool, []string) {
	jobs, err := st.ListJobs(ctx, app.Tenant, app.ID)
	if err != nil {
		return page50Record{}, false, nil
	}
	store.NewestJobs(jobs)
	var later []string
	for _, j := range jobs {
		if j.Step != "identity" || (j.Status != store.JobCompleted && j.Status != store.JobFailed) {
			continue
		}
		var probe map[string]json.RawMessage
		_ = json.Unmarshal([]byte(j.Result), &probe)
		if _, read := probe["email_verified"]; read {
			var r page50Record
			if json.Unmarshal([]byte(j.Result), &r) == nil {
				return r, true, later
			}
			continue
		}
		if j.Status != store.JobCompleted {
			continue
		}
		var pl, res struct {
			SubStep string `json:"sub_step"`
			OK      bool   `json:"ok"`
		}
		_ = json.Unmarshal(j.Payload, &pl)
		_ = json.Unmarshal([]byte(j.Result), &res)
		sub := pl.SubStep
		if sub == "" {
			sub = res.SubStep
		}
		switch sub {
		case "iban_verify", "verify_iban", "iban":
			later = append(later, "iban")
		case "email_verify":
			later = append(later, "email")
		case "sms_verify":
			later = append(later, "mobile")
		}
	}
	return page50Record{}, false, later
}

func applyRecord(p *kycstate.Page50, r page50Record, normal bool) {
	gate := func(ok bool) kycstate.GateStatus {
		if ok {
			return kycstate.GateVerified
		}
		return kycstate.GateNotStarted
	}
	step1 := r.CNICVerified || r.IssueDateVerified
	p.Step1 = gate(step1)
	if normal {
		p.DateLocked = boolp(r.IssueDateVerified || step1)
		switch {
		case r.LivenessVerified: // CDC's P50_NADRA_VERIFIED_1 = Y, as read (D5)
			p.Liveness = kycstate.GateVerified
		case *p.DateLocked:
			p.Liveness = kycstate.GateInProgress
		default:
			p.Liveness = kycstate.GateNotStarted
		}
	}
	p.Email, p.Mobile = gate(r.EmailVerified), gate(r.MobileVerified)
	// As ApplyPage50 reads a page 50 state: an IBAN not shown verified is pending
	// (D4: a warning, never a block).
	p.IBAN = kycstate.GatePending
	if r.IBANVerified {
		p.IBAN = kycstate.GateVerified
	}
}

// datePassed is what a Normal account's position past step 1 proves: CDC
// checked the CNIC date (DateLocked). It never proves the liveness check
// (Gate 6c, D5): only a recorded read of P50_NADRA_VERIFIED_1 = Y does
// (applyRecord). Until then the gate is the person's turn (in_progress), which
// routes to the biometric step, whose confirm re-reads CDC's page 50; so a
// Normal account in flight at the cutover never submits on a guessed liveness.
func datePassed(p *kycstate.Page50) {
	p.DateLocked = boolp(true)
	if p.Liveness != kycstate.GateVerified {
		p.Liveness = kycstate.GateInProgress
	}
}

// fillUnknown is known with every gate it does not know taken from b.
func fillUnknown(known, b kycstate.Page50) kycstate.Page50 {
	pick := func(k, v kycstate.GateStatus) kycstate.GateStatus {
		if k == kycstate.GateUnknown {
			return v
		}
		return k
	}
	known.Step1, known.Liveness = pick(known.Step1, b.Step1), pick(known.Liveness, b.Liveness)
	known.Email, known.Mobile, known.IBAN = pick(known.Email, b.Email), pick(known.Mobile, b.Mobile), pick(known.IBAN, b.IBAN)
	if known.DateLocked == nil {
		known.DateLocked = b.DateLocked
	}
	return known
}

func boolp(b bool) *bool { return &b }
