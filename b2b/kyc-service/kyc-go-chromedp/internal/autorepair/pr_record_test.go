package autorepair

import (
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A later repair of the same page names the earlier ones, with their PRs and
// map versions, so a fix CDC undid or one that stopped working can be traced.
func TestPRDescriptionNamesEarlierRepairs(t *testing.T) {
	now := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	all := []store.CDCRepair{
		{ID: "old-1", Page: "62", Status: store.RepairConfirmed, BaseVersion: "aaaaaaaaaaaa1111", CandidateVersion: "bbbbbbbbbbbb2222", PRURL: "https://github.com/pypsx/pypsx-cleaned/pull/90", UpdatedAt: now.Add(-48 * time.Hour)},
		{ID: "other-page", Page: "52", UpdatedAt: now},
		{ID: "this", Page: "62"},
	}
	history := pageHistory(all, "62", "this")
	if len(history) != 1 || history[0].ID != "old-1" {
		t.Fatalf("history %+v", history)
	}
	rep := store.CDCRepair{ID: "this", Page: "62", BaseVersion: "bbbbbbbbbbbb2222", CandidateVersion: "cccccccccccc3333", UpdatedAt: now}
	st := State{SeenOn: "2026-11-02", Blocking: true, Dispositions: []Disposition{{Change: "field_added", Control: "P62_NEW", Category: "question_added", Action: ActOwner, Decision: "ask", Reason: "required question"}}}
	text := PRDescription(rep, st, nil, history, true)
	for _, want := range []string{"## What you need to do", "by merging this", "## What CDC changed", "P62_NEW", "held for the owner", "nothing. The service stays on `bbbbbbbbbbbb`", "pull/90", "Nothing was applied", `"earlier_repairs"`} {
		if !strings.Contains(text, want) {
			t.Errorf("held description lacks %q", want)
		}
	}
	// A released repair says what moved and how to undo it.
	released := PRDescription(rep, st, nil, history, false)
	for _, want := range []string{"`bbbbbbbbbbbb` becomes `cccccccccccc`", "git revert"} {
		if !strings.Contains(released, want) {
			t.Errorf("released description lacks %q", want)
		}
	}
	if strings.Contains(released, "## What you need to do") {
		t.Error("a released repair asks the owner for nothing")
	}
	row := IndexRow(rep, st, "kyc/agent-this", true)
	if !strings.HasPrefix(row, "| 2026-11-02 | `this` | 62 | field_added P62_NEW |") || !strings.Contains(row, "held for the owner") {
		t.Errorf("index row %q", row)
	}
	if !appendPath.MatchString(indexPath) || repoPath.MatchString(indexPath) {
		t.Error("the index may only be appended to, never rewritten")
	}
}
