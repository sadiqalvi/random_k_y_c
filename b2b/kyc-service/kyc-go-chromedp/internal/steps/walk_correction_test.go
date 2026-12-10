package steps

import "testing"

// The nightly correction path's words (owner, 2026-12-10; known-issues #531): only the
// declaration opening with nothing sent is the expected outcome.
func TestCorrectionOutcome(t *testing.T) {
	for _, c := range []struct {
		fwd  forwardResult
		want string
	}{
		{forwardResult{Kind: ForwardElsewhere, Landed: "info"}, CorrectionOpenedDeclaration},
		{forwardResult{Kind: ForwardAbsent}, "button_absent"},
		{forwardResult{Kind: ForwardDisabled}, "button_disabled"},
		{forwardResult{Kind: ForwardSentRequest, Landed: "info", Blocked: []string{"POST wwv_flow.accept page=56"}}, "tried_to_send"},
		{forwardResult{Kind: ForwardNoEffect}, "nothing_opened"},
		{forwardResult{Kind: ForwardElsewhere, Landed: "cgp-asset-class"}, "opened_cgp-asset-class"},
	} {
		if got := correctionOutcome(c.fwd); got != c.want {
			t.Errorf("%+v: %s, want %s", c.fwd, got, c.want)
		}
	}
}
