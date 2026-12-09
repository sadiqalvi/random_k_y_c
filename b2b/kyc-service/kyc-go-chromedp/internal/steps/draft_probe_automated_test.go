package steps

import (
	"context"
	"strings"
	"testing"
)

// B2 guard (owner, 2026-12-04, Stage 2): the automated weekly probe never changes 9899
// (its occupation drafts closed the hub's button, ERRATA L15, L32, L33); 9899 is probed
// by hand only. Refused before any sign-in.
func TestAutomatedProbeRuns2009Only(t *testing.T) {
	t.Setenv("KYC_CDC_DRAFT_PROBE", "on")
	t.Setenv("KYC_CDC_DRAFT_PROBE_RUN", "automated")
	for _, mode := range []string{"probe", "read", "restore", "to-normal"} {
		if _, err := DraftProbe(context.Background(), RuntimeConfig{}, "", "9899", mode, nil); err == nil || !strings.Contains(err.Error(), "by hand") {
			t.Fatalf("automated %s on 9899: %v", mode, err)
		}
	}
	for _, mode := range []string{"to-normal", "to-sahulat", "sms", "page52", "issue-date", "liveness-press", "open-form", "fix-form", "peek"} {
		if err := probeAutomatedRefusal("2009", mode); err == nil {
			t.Fatalf("automated %s on 2009 must be refused", mode)
		}
	}
	for _, mode := range []string{"read", "snapshot", "probe", "restore"} {
		if err := probeAutomatedRefusal("2009", mode); err != nil {
			t.Fatalf("automated %s on 2009: %v", mode, err)
		}
	}
	// By hand, nothing changes: 9899 stays in the list.
	t.Setenv("KYC_CDC_DRAFT_PROBE_RUN", "")
	if err := probeAutomatedRefusal("9899", "probe"); err != nil {
		t.Fatalf("by hand: %v", err)
	}
	if _, ok := probeAccounts["9899"]; !ok {
		t.Fatal("9899 is still probed by hand")
	}
}
