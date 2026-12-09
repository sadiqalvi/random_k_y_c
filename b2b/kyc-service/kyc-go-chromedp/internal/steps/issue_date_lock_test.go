package steps

import (
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// #471 regression: the date step's later read across the sub-steps shows CDC's lock
// (drawn after the press); the read made before the press said unlocked. The merged
// state keeps the lock. When the later read does not draw the date, step 1's own
// fields are kept, and a lock seen by either read is never dropped.
func TestIssueDateLockNotOverwrittenByThePrePressRead(t *testing.T) {
	before := cgp.VerificationState{IssueDate: "01/01/2015", IssueDateRendered: true, IssueDateLocked: false}
	after := cgp.VerificationState{IssueDate: "01/01/2015", IssueDateRendered: true, IssueDateLocked: true}
	if got := mergeIssueDate(after, before); !got.IssueDateLocked {
		t.Fatalf("the post-press lock was overwritten: %+v", got)
	}
	moved := cgp.VerificationState{} // step 1 not drawn any more
	if got := mergeIssueDate(moved, after); !got.IssueDateRendered || !got.IssueDateLocked || got.IssueDate != "01/01/2015" {
		t.Fatalf("step 1's fields when the later read does not draw them: %+v", got)
	}
	if got := mergeIssueDate(before, after); !got.IssueDateLocked {
		t.Fatalf("a lock seen by either read stays: %+v", got)
	}
	if got := mergeIssueDate(before, before); got.IssueDateLocked {
		t.Fatalf("no read saw a lock: %+v", got)
	}
}
