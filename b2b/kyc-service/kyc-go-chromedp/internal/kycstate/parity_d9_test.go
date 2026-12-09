package kycstate

import "testing"

// D9 (owner, 2026-11-29): the live line on 10bcfca1, needs_correction -> submitted,
// is explained, with canonical right.
func TestCorrectionsLeftAfterResubmitIsExplained(t *testing.T) {
	for _, d := range []struct{ field, legacy, canonical string }{
		{"status", "needs_correction", "submitted"},
		{"stage_key", "action_required", "submitted"},
	} {
		if code := known(d.field, d.legacy, d.canonical, StageSubmitted); code != "corrections_left_after_resubmit" {
			t.Errorf("%s %s->%s: %q", d.field, d.legacy, d.canonical, code)
		}
	}
}
