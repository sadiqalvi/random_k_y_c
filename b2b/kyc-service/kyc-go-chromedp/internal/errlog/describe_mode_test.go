package errlog

import (
	"strings"
	"testing"
)

// Partner report #10 (2026-11-30): the correction sentence said the person makes
// them "on pyPSX's page", to partners whose people never see it. Now it follows the
// onboarding mode. Since 2026-12-09 (owner, known-issues #531) corrections are sent
// from the hosted verification page, so every sentence says where, and none says
// sending them is not open.
func TestCorrectionWordsFollowTheMode(t *testing.T) {
	hosted, sealed, plain, none := DescribeFor(CDCCorrection, "hosted"), DescribeFor(CDCCorrection, "sealed"), DescribeFor(CDCCorrection, "plain"), DescribeFor(CDCCorrection, "")
	// White-label since Step 1b (issue #8, owner 2026-12-04): the hosted sentence names the
	// hosted verification page, never pyPSX's.
	if !strings.Contains(hosted, "on the hosted verification page") || !strings.Contains(sealed, "handoff link") || !strings.Contains(plain, "handoff link") {
		t.Fatalf("hosted %q, sealed %q, plain %q", hosted, sealed, plain)
	}
	for _, s := range []string{hosted, sealed, plain, none} {
		if strings.Contains(s, "not open yet") || strings.Contains(s, "pyPSX's page") || !strings.Contains(s, "hosted verification page") {
			t.Fatalf("corrections sentence: %q", s)
		}
	}
	if DescribeFor(Missing, "hosted") != Describe(Missing) {
		t.Fatal("other kinds changed")
	}
}
