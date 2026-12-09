package kycstate

import (
	"sort"
	"strings"
)

// Shadow parity (KYC overhaul 2.4): what the old state paths answered beside what
// Evaluate says, field by field. Nothing here changes an answer; the API and the
// worker log the differences, and the offline suite checks that every difference is
// one the catalog below explains.

// Legacy is what an old path answered, in its own words. Empty means "not given".
type Legacy struct {
	Source     string            // safe_journey, journey, identity_gate
	Next       string            // safeJourney / journeyFor "next"
	Status     string            // safeApp "status"
	StageKey   string            // safeApp "stage_key"
	CDCChecks  map[string]string // cdcChecks: email, mobile, iban -> verified | needed
	CDCProfile string            // cdcProfile "state": opened, corrections, submitted, checking
	Submission string            // submissionState: running, failed
	// IdentityNext is the worker's identityNext after a page 50 read
	// (identity_gate.go): account_type, issue_date, biometric, identity, form, submitted.
	IdentityNext string
}

// Diff is one field where the two differ. Known is the catalog code that explains
// it, or "" for a difference nobody has explained yet.
type Diff struct {
	Field     string `json:"field"`
	Legacy    string `json:"legacy"`
	Canonical string `json:"canonical"`
	Known     string `json:"known,omitempty"`
}

// Disagreement is a difference the owner has been told about: why it happens, and
// which side is right. Right is "canonical" where the old path guessed (it reads
// pyPSX's own jobs, not CDC), "legacy" where Evaluate lacks an input in Gate 3, and
// "timing" where both are right a few seconds apart.
type Disagreement struct {
	Code      string
	Field     string // a Diff.Field, or a prefix ending in "."
	Legacy    string // "*" for any
	Canonical string // "*" for any
	Stage     string // Evaluate's stage it applies in; "" for any
	Right     string
	Why       string
}

// Disagreements is the catalog. A new difference seen in the logs is added here with
// its reason, or fixed; it is never silenced.
var Disagreements = []Disagreement{
	{"iban_assumed_verified", "cdc_checks.iban", "verified", "needed", "", "canonical",
		"The old path counts a finished IBAN step (or identity:complete) as verified; CDC's P50_RAAST_CHECK says N (#453, H53, D4: a warning, not a blocker)"},
	{"channel_assumed_verified", "cdc_checks.", "verified", "needed", "", "canonical",
		"identity:complete marks every channel verified; CDC's own flag says not (root cause 1 of the master plan: assumed state)"},
	{"channel_verified_later", "cdc_checks.", "needed", "verified", "", "timing",
		"The old path reads the newest identity job's result; the truth has a later CDC read"},
	{"identity_assumed_complete", "next", "personal", "*", StageIdentity, "canonical",
		"identity:complete sends the person to the form; CDC's page 50 still shows a check not done (root cause 1: assumed state)"},
	{"identity_assumed_complete", "stage_key", "form", "identity", StageIdentity, "canonical",
		"As next"},
	{"resume_at_first_unsaved_section", "next", "personal", "*", StageForm, "canonical",
		"The old path sends every form visit to the first page; Evaluate goes to the first section not saved, or documents, or review (abandoned mid-form)"},
	{"corrections_step", "next", "*", "corrections", StageNeedsCorrection, "canonical",
		"CDC returned the application (TBR): Evaluate names the corrections step; the old path has none (#455)"},
	{"home_read_pending", "next", "*", "checking", StageRegistration, "legacy",
		"A read of CDC's home is queued: the old path routes on and reports cdc_profile checking; Evaluate waits for the read"},
	// 10bcfca1 (2026-11-29, live, owner D9): CDC returned it once (TBR), it was sent
	// again and CDC says "Approval Pending at Intermediary"; the notes stayed in
	// discrepancies, and the old status read any notes as corrections. Since 2026-12-09
	// (owner, replacing D9) the status reads notes CDC's home lists now as open, as
	// canonical's home reading does (store.Application.CorrectionsOpen), so this line
	// now comes only from a canonical truth older than the stored notes.
	{"corrections_left_after_resubmit", "status", "needs_correction", "submitted", StageSubmitted, "canonical",
		"CDC's status moved past TBR (Approval Pending); the correction notes kept from before are history (remarks history: true), not a request. The old status read any notes as needs_correction"},
	{"corrections_left_after_resubmit", "stage_key", "action_required", "submitted", StageSubmitted, "canonical",
		"As status"},
	{"declared_before_home", "status", "in_progress", "submitted", StageSubmitted, "timing",
		"Page 86 was sent and CDC opened page 87; the application is marked submitted after the next home read"},
	{"declared_before_home", "stage_key", "*", "submitted", StageSubmitted, "timing",
		"As status"},
	{"declared_before_home", "next", "personal", "review", StageSubmitted, "timing",
		"As status: the old path still routes to the form until the home read marks it submitted"},
	{"registration_inputs", "next", "*", "*", StageRegistration, "legacy",
		"Before CDC has a profile the old path reads the sign-up jobs' own results (H26, H28, H31, H32, H42); Evaluate has the sign-in's signals but not every job's timing. To be closed before Gate 6"},
	{"liveness_assumed", "identity_next", "identity", "biometric", StageIdentity, "canonical",
		"CDC moved a Normal account past step 1 while P50_NADRA_VERIFIED_1 is N: Go counts step 1 cleared, D5 does not (Gate 2's shadow agree=no; KYC_CONTRACTS_ENFORCE_P50 decides, F9)"},
	{"liveness_assumed", "next", "identity", "biometric", StageIdentity, "canonical",
		"As identity_next, on the journey"},
	{"identity_vocabulary", "identity_next", "form", "*", StageForm, "timing",
		"The worker says form for the whole form; Evaluate names the section"},
	{"identity_vocabulary", "identity_next", "submitted", "review", "", "timing",
		"Same state, the worker's word and Evaluate's"},
	// Found by the Gate 4 rehearsal (2026-11-27, docs/kyc-overhaul/fake-cdc.md): the partner
	// API's /journey (journeyFor) uses the same words as identity_gate.
	{"journey_vocabulary", "next", "form", "*", StageForm, "timing",
		"journeyFor says form for the whole form; Evaluate names the section (journey 3 of the rehearsal)"},
	{"journey_vocabulary", "next", "submitted", "review", StageSubmitted, "timing",
		"Same state: journeyFor's word for a submitted application and Evaluate's step (journeys 3 and 5)"},
	// Phase B1 (2026-11-30): fake-cdc now names the broker on home's rows as live CDC
	// does (ERRATA §4i I1), so this broker's row is matched and the stage after the
	// submission is under_review, where it was submitted while no row could be matched.
	{"journey_vocabulary", "next", "submitted", "review", StageUnderReview, "timing",
		"Same state: journeyFor's word for a submitted application and Evaluate's step, once CDC's row for this broker is read (journeys 1, 5, 9)"},
	{"home_read_by_submission", "cdc_profile", "none", "submitted", StageUnderReview, "canonical",
		"The submission read CDC's home (recordCDC) and the truth has this broker's row; the old cdcProfile is written only by a home read job (resume), so it has no word yet"},
	{"tbr_profile_unseen", "cdc_profile", "none", "corrections", StageNeedsCorrection, "canonical",
		"CDC returned the application (TBR) and home says so; the old cdcProfile has no word for it (#455, journey 7 of the rehearsal)"},
	// Production, 2026-12-01 and 02 (owner, 2026-12-07: "fix"): one application CDC returned
	// for correction logged 317 safe_journey lines with unexplained=2, these two fields. The
	// rehearsal's journey 7 never showed them (its old status read the stored notes).
	{"tbr_status_unseen", "status", "under_review", "needs_correction", StageNeedsCorrection, "canonical",
		"CDC returned the application (TBR) and home says so; the old status reads the application as under review until correction notes are stored, so it says nothing is asked of the person (#455)"},
	{"tbr_status_unseen", "stage_key", "under_review", "action_required", StageNeedsCorrection, "canonical",
		"As status, on safeApp's stage_key"},
	// F17, decided at Gate 4 (owner, 2026-11-27; ERRATA §4c): form-first is the product rule.
	{"form_first_before_iban", "identity_next", "identity", "*", StageForm, "canonical",
		"Before the IBAN is pressed CDC draws P50_RAAST_CHECK = N (E10), a warning and never a block (D4). The old identity gate holds the person at identity; canonical lets them fill the form at once and verify the IBAN from the drawer (F17, form-first approved)"},
	{"form_first_before_iban", "next", "identity", "*", StageForm, "canonical",
		"As identity_next, on the journey"},
	{"form_first_before_iban", "stage_key", "identity", "form", StageForm, "canonical",
		"As identity_next, on safeApp's stage_key (Phase B1 rehearsal: the IBAN not pressed yet, CDC's flag N, E10)"},
	{"submission_running_unseen", "next", "form", "submitting", StageSubmitting, "canonical",
		"A submission job is running; journeyFor routes by the newest finished flow job, so it still names the form while Evaluate says submitting (Phase B1 rehearsal, the hosted page reading /journey during its submit)"},
	// Found by the Gate 5 rehearsal (journey 8, 2026-11-27; ERRATA §4d F24).
	// Phase A2 (2026-11-30, partner report #5, known issue #512): signed in on CDC, its
	// page 50 not read yet, a read queued or running. The old path names the date step
	// (or identity) from pyPSX's own records; Evaluate does not draw a step until CDC
	// says which check is due, and kyc-api queues the read itself.
	{"page50_read_pending", "next", "*", CheckingCDCStep, StageIdentity, "canonical",
		"Page 50 is being read after the sign-in: Evaluate waits (checking_cdc) instead of guessing the date step, which flashed before (#512)"},
	{"page50_read_pending", "identity_next", "*", CheckingCDCStep, StageIdentity, "canonical",
		"As next"},
	{"liveness_cleared_unseen", "next", "biometric", "identity", StageIdentity, "canonical",
		"The liveness check cleared (CDC's P50_NADRA_VERIFIED_1 = Y after Confirm), but journeyFor routes by the newest identity, signup, reset or submission job and the biometric check is none of them, so it repeats the date job's next: biometric. Evaluate names identity only once liveness is verified on a Normal account. Retired with safeJourney (Gate 6)"},
	// Stage 2 rehearsal, journey 13 (2026-12-04): an existing account switched on page
	// 113 to Normal and back. CDC resets step 1 and the date's lock on a switch to Normal
	// (ERRATA L4, L22; the state follows it at once, M7); the old paths decide step 1
	// from the biometric item and the date still in its box, so they skip it.
	{"date_asked_again_after_switch", "next", "biometric", "issue_date", StageIdentity, "canonical",
		"After a page-113 switch to Normal CDC resets step 1 and the date's lock, keeping the date (L22, M7): CDC asks step 1 again. The old path sees the date in its box and goes on to liveness; Evaluate reads CDC's step 1 flag. The hosted page fills the date in, so the person only confirms it"},
	{"date_asked_again_after_switch", "identity_next", "biometric", "issue_date", StageIdentity, "canonical",
		"As next"},
	{"date_asked_again_after_switch", "next", "identity", "issue_date", StageIdentity, "canonical",
		"As next, after the switch back to Sahulat with step 1 still reset (fake-cdc MODEL: CDC's own answer to NOR then ASN before step 1 is pressed again was never read): page 50 draws no biometric item, so the old path skips step 1 altogether"},
	{"date_asked_again_after_switch", "identity_next", "identity", "issue_date", StageIdentity, "canonical",
		"As next"},
}

// #510 (Phase B1, owner 2026-11-30): an application with another broker is stopped
// (pending) or connected (opened) where the old paths route to the form.
func init() {
	for _, st := range []string{StagePendingElsewhere, StageBrokerConnect} {
		why := "#510 (Phase B1): CDC's home shows an application with another broker and none with this one; Evaluate stops a pending one early and connects an opened one, where the old paths route to the form and fail at submit"
		Disagreements = append(Disagreements,
			Disagreement{"prior_application_elsewhere", "next", "*", st, st, "canonical", why},
			Disagreement{"prior_application_elsewhere", "identity_next", "*", st, st, "canonical", why},
			Disagreement{"prior_application_elsewhere", "status", "*", "*", st, "canonical", why},
			Disagreement{"prior_application_elsewhere", "stage_key", "*", "*", st, "canonical", why},
			// The home read job writes the truth (recordCDC) a moment before the old
			// cdc_profile fact (steps.Resume); a read in between sees none (journey 12).
			Disagreement{"prior_application_elsewhere", "cdc_profile", "none", "*", st, "timing", why+"; the old cdc_profile fact is written just after the truth"})
	}
}

// legacyStage maps Evaluate's stage onto safeApp's stage_key words.
func legacyStage(stage string) string {
	switch stage {
	case StageNeedsCorrection:
		return "action_required"
	case StageWaiting:
		return ""
	}
	return stage
}

// legacyProfile maps the truth's profile status onto cdcProfile's words.
func legacyProfile(t CDCTruth) string {
	switch t.ProfileStatus {
	case ProfileOpened:
		return "opened"
	case ProfileTBR:
		return "corrections"
	case ProfileSubmitted, ProfileApproved:
		return "submitted"
	}
	switch t.Elsewhere { // #510: the API's cdcProfile words (Phase B1)
	case ElsewherePending:
		return "pending_elsewhere"
	case ElsewhereOpened:
		return "opened_elsewhere"
	}
	return ""
}

func checkWord(s GateStatus) string {
	switch s {
	case GateVerified:
		return "verified"
	case GateUnknown:
		return ""
	}
	return "needed"
}

// Compare lists where l and j differ. A field the legacy path did not give, or
// that Evaluate has no reading for, is not compared.
func Compare(l Legacy, j Journey, t CDCTruth) []Diff {
	var out []Diff
	add := func(field, legacy, canonical string) {
		if legacy == "" || canonical == "" || legacy == canonical {
			return
		}
		out = append(out, Diff{Field: field, Legacy: legacy, Canonical: canonical, Known: known(field, legacy, canonical, j.Stage)})
	}
	step := parityStep(j)
	add("next", l.Next, step)
	add("status", l.Status, j.Status)
	add("stage_key", l.StageKey, legacyStage(j.Stage))
	for _, ch := range []string{"email", "mobile", "iban"} {
		add("cdc_checks."+ch, l.CDCChecks[ch], checkWord(gateOf(j.Gates, ch).Status))
	}
	if l.CDCProfile != "checking" && !t.ReadAt[SourceHome].IsZero() {
		add("cdc_profile", orNone(l.CDCProfile), orNone(legacyProfile(t)))
	}
	if l.IdentityNext != "" {
		add("identity_next", l.IdentityNext, step)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Field < out[b].Field })
	return out
}

// parityStep is the step Evaluate names in the old paths' words. Since Phase B1
// (owner, 2026-11-30) next is the form on the registration and identity stages and
// the verification due is the drawer's step; the old paths (and the legacy key next,
// api.projectNext) name the verification, so that is what they are compared with:
// a real disagreement about which check is due (liveness_assumed, D5) stays seen.
// checking_cdc while page 50 is read and no step is drawn (#512).
func parityStep(j Journey) string {
	if j.Stage == StageRegistration || j.Stage == StageIdentity {
		if j.Drawer.Step != "" {
			return j.Drawer.Step
		}
		if j.CheckingCDC && j.Page50Unread {
			return CheckingCDCStep
		}
	}
	return j.Next
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func known(field, legacy, canonical, stage string) string {
	for _, d := range Disagreements {
		match := d.Field == field || strings.HasSuffix(d.Field, ".") && strings.HasPrefix(field, d.Field)
		if match && (d.Legacy == "*" || d.Legacy == legacy) && (d.Canonical == "*" || d.Canonical == canonical) && (d.Stage == "" || d.Stage == stage) {
			return d.Code
		}
	}
	return ""
}

// Summary words a comparison for one log line: agree, and each diff as
// field:legacy->canonical(code). Step names and status words only.
func Summary(diffs []Diff) (agree bool, words string, unknown int) {
	var parts []string
	for _, d := range diffs {
		code := d.Known
		if code == "" {
			code, unknown = "UNEXPLAINED", unknown+1
		}
		parts = append(parts, d.Field+":"+d.Legacy+"->"+d.Canonical+"("+code+")")
	}
	return len(diffs) == 0, strings.Join(parts, ","), unknown
}
