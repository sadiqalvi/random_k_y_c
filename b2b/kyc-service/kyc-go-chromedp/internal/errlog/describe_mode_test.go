package errlog

import (
	"strings"
	"testing"
)

// Partner report #10 (2026-11-30): the correction sentence said the person makes
// them "on pyPSX's page", to partners whose people never see it, and sending them
// is not open (Submit_Update is protected). Now it follows the onboarding mode.
func TestCorrectionWordsFollowTheMode(t *testing.T) {
	hosted, sealed, plain, none := DescribeFor(CDCCorrection, "hosted"), DescribeFor(CDCCorrection, "sealed"), DescribeFor(CDCCorrection, "plain"), DescribeFor(CDCCorrection, "")
	// White-label since Step 1b (issue #8, owner 2026-12-04): the hosted sentence names the
	// hosted verification page, never pyPSX's.
	if !strings.Contains(hosted, "on the hosted verification page") || strings.Contains(sealed, "verification page") || strings.Contains(plain, "verification page") || strings.Contains(none, "verification page") {
		t.Fatalf("hosted %q, sealed %q, plain %q, none %q", hosted, sealed, plain, none)
	}
	for _, s := range []string{hosted, sealed, plain, none} {
		if strings.Contains(s, "makes them") || !strings.Contains(s, "not open yet") {
			t.Fatalf("says corrections can be sent: %q", s)
		}
	}
	if DescribeFor(Missing, "hosted") != Describe(Missing) {
		t.Fatal("other kinds changed")
	}
}
