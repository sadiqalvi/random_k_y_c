package kycstate

import (
	"strings"
	"testing"
)

// Every catalog entry says which side is right and why.
func TestDisagreementCatalogIsComplete(t *testing.T) {
	for _, d := range Disagreements {
		if d.Code == "" || d.Field == "" || d.Legacy == "" || d.Canonical == "" || d.Why == "" {
			t.Errorf("incomplete entry %+v", d)
		}
		switch d.Right {
		case "canonical", "legacy", "timing":
		default:
			t.Errorf("%s: right is %q", d.Code, d.Right)
		}
	}
}

func TestCompare(t *testing.T) {
	j := Evaluate(Input{Truth: func() CDCTruth { v := verified(false); v.Page50.IBAN, v.Page50.IBANFlag = GatePending, "N"; return v }(), Draft: fullDraft()})
	l := Legacy{Next: j.Next, Status: j.Status, StageKey: legacyStage(j.Stage), CDCChecks: map[string]string{"email": "verified", "mobile": "verified", "iban": "verified"}}
	diffs := Compare(l, j, CDCTruth{})
	if len(diffs) != 1 || diffs[0].Field != "cdc_checks.iban" || diffs[0].Known != "iban_assumed_verified" {
		t.Fatalf("diffs %+v", diffs)
	}
	// Not given by the legacy path, or not read by the worker: not compared.
	if d := Compare(Legacy{}, j, CDCTruth{}); len(d) != 0 {
		t.Fatalf("empty legacy: %+v", d)
	}
	// A difference nobody explained is counted, never hidden.
	_, words, unknown := Summary(Compare(Legacy{Status: "rejected"}, j, CDCTruth{}))
	if unknown != 1 || !strings.Contains(words, "UNEXPLAINED") {
		t.Fatalf("unexplained: %d %s", unknown, words)
	}
	// A catalog entry for one stage does not explain the same words in another.
	if code := known("next", "personal", "profession", StageApproved); code != "" {
		t.Fatalf("stage-scoped entry matched in another stage: %s", code)
	}
}

// The differences the Gate 4 rehearsal found (fake-cdc journeys 3, 5, 7) are
// explained only in their own stage.
func TestRehearsalDisagreements(t *testing.T) {
	cases := []struct{ field, legacy, canonical, stage, want string }{
		{"next", "form", "personal", StageForm, "journey_vocabulary"},
		{"next", "submitted", "review", StageSubmitted, "journey_vocabulary"},
		{"cdc_profile", "none", "corrections", StageNeedsCorrection, "tbr_profile_unseen"},
		{"next", "form", "personal", StageIdentity, ""},
		{"cdc_profile", "none", "corrections", StageSubmitted, ""},
		// Production 2026-12-01/02: a returned application's status and stage_key (#455).
		{"status", "under_review", "needs_correction", StageNeedsCorrection, "tbr_status_unseen"},
		{"stage_key", "under_review", "action_required", StageNeedsCorrection, "tbr_status_unseen"},
		{"status", "under_review", "needs_correction", StageUnderReview, ""},
		// F17: left unexplained for the owner at Gate 4; decided at Gate 5 (owner,
		// 2026-11-27, Permission 2: form-first is the product rule; ERRATA §4c).
		{"identity_next", "identity", "personal", StageForm, "form_first_before_iban"},
		// Stage 2 (journey 13): step 1 asked again after a page-113 switch (L22, M7);
		// only in the identity stage.
		{"next", "biometric", "issue_date", StageIdentity, "date_asked_again_after_switch"},
		{"identity_next", "biometric", "issue_date", StageIdentity, "date_asked_again_after_switch"},
		{"next", "identity", "issue_date", StageIdentity, "date_asked_again_after_switch"},
		{"identity_next", "identity", "issue_date", StageIdentity, "date_asked_again_after_switch"},
		{"next", "biometric", "issue_date", StageForm, ""},
		{"next", "sign_in", "issue_date", StageIdentity, ""},
	}
	for _, c := range cases {
		if got := known(c.field, c.legacy, c.canonical, c.stage); got != c.want {
			t.Errorf("%s %s->%s in %s: %q, want %q", c.field, c.legacy, c.canonical, c.stage, got, c.want)
		}
	}
}
