package store

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Gap 4 (owner, 2026-11-24): a flag pyPSX marked before moving it is not a CDC
// change on the next walk; another flag, another account, or the same flag after
// the mark has expired still is. The flags kept for the next night are the new
// ones either way.
func testExpectedFlags(t *testing.T, st interface {
	repairTestStore
	ManagedRepository
}) {
	ctx := context.Background()
	now := time.Date(2026, 11, 24, 0, 10, 0, 0, time.UTC)
	base := cdcmap.Baseline()
	fp, other := TestIdentityFingerprint(NewID()), TestIdentityFingerprint(NewID())
	if err := st.SyncCDCTestIdentities(ctx, []CDCTestIdentity{{Fingerprint: fp, Label: "a", Stage: StageRegistered}, {Fingerprint: other, Label: "b", Stage: StageRegistered}}); err != nil {
		t.Fatal(err)
	}
	walk := func(account string, at time.Time, flags map[string]string) []cdcmap.Change {
		t.Helper()
		expected, err := ExpectedCDCFlags(ctx, st, account, at)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := st.RecordCDCWalkFlags(ctx, account, base.Version(), "50", flags, expected...)
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}
	open := func() int {
		n := 0
		events, err := st.OpenCDCChanges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if e.Page == "50" && len(e.Changes) > 0 && e.Changes[0].Kind == "flag_changed" {
				n++
			}
		}
		return n
	}
	before := map[string]string{"email": "verified", "iban": "verified"}
	after := map[string]string{"email": "verified", "iban": "needed"}
	walk(fp, now, before)
	walk(other, now, before)
	started := open()
	if err := ExpectCDCFlags(ctx, st, fp, now, "iban"); err != nil {
		t.Fatal(err)
	}
	if got := walk(fp, now.Add(24*time.Hour), after); len(got) != 0 || open() != started {
		t.Fatalf("our own IBAN check read as a CDC change: %v", got)
	}
	if got := walk(other, now.Add(24*time.Hour), after); len(got) != 1 || got[0] != (cdcmap.Change{Kind: "flag_changed", Control: "iban"}) {
		t.Fatalf("another account's flag was covered: %v", got)
	}
	// Covered flag and uncovered flag on one night: only the second is a change.
	if got := walk(fp, now.Add(25*time.Hour), map[string]string{"email": "needed", "iban": "verified"}); len(got) != 1 || got[0].Control != "email" {
		t.Fatalf("email moved with the IBAN: %v", got)
	}
	// Two nights later the mark has expired: the same flag is CDC's doing.
	if got := walk(fp, now.Add(ExpectedFlagTTL), after); len(got) != 2 {
		t.Fatalf("after the mark expired: %v", got)
	}
	if err := ExpectCDCFlags(ctx, st, fp, now, "password"); err == nil {
		t.Fatal("a flag page 50 does not have was marked")
	}
}

func TestMemoryExpectedFlags(t *testing.T)   { testExpectedFlags(t, NewMemory()) }
func TestPostgresExpectedFlags(t *testing.T) { testExpectedFlags(t, cdcPostgresForTest(t)) }
