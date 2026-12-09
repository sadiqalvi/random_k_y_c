package autorepair

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Gate 3 on the shipped map itself: fake-cdc drawn from it reads clean with the
// worker's parser on every page that is not a MODEL, for both account types.
func TestBehaviourGateOnTheShippedMap(t *testing.T) {
	base := cdcmap.Baseline()
	for _, id := range base.PageIDs() {
		for _, acct := range []string{"ASN", cdcmap.AccountNormal} {
			g := BehaviourGate(context.Background(), base, base, id, acct)
			if g.Held {
				continue // a MODEL page: held, never proven
			}
			if !g.Passed {
				t.Errorf("page %s %s: %s", id, acct, g.Detail)
			}
		}
	}
}

func TestSchemaGuardGateOnTheShippedMap(t *testing.T) {
	if g := SchemaGuardGate(cdcmap.Baseline(), cdcmap.Baseline()); !g.Passed || !strings.Contains(g.Detail, "protected") {
		t.Fatalf("%+v", g)
	}
}

// snapshotWith is the shipped map with one page file replaced.
func snapshotWith(t *testing.T, id string, edit func(string) string) *cdcmap.Snapshot {
	t.Helper()
	base := cdcmap.Baseline()
	var files [][]byte
	for _, pid := range base.PageIDs() {
		raw, _ := base.PageJSON(pid)
		if pid == id {
			raw = []byte(edit(string(raw)))
		}
		files = append(files, raw)
	}
	s, err := cdcmap.Decode(files...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Gate 1 holds a candidate that changes a protected page or action (86's final
// submit, Submit_Update), however it was made.
func TestSchemaGuardGateHoldsProtectedChanges(t *testing.T) {
	c := snapshotWith(t, "86", func(s string) string { return strings.Replace(s, `"Update"`, `"Update_Changed"`, 1) })
	if g := SchemaGuardGate(cdcmap.Baseline(), c); g.Passed || !g.Held || !strings.Contains(g.Detail, "protected page 86") {
		t.Fatalf("86: %+v", g)
	}
	c = snapshotWith(t, "62", func(s string) string { return strings.Replace(s, `"Submit_Update"`, `"Submit_Update_X"`, 1) })
	if g := SchemaGuardGate(cdcmap.Baseline(), c); g.Passed || !g.Held {
		t.Fatalf("62 Submit_Update: %+v", g)
	}
}

// Gate 3 fails a candidate whose page the worker's parser reads worse than the
// base's (an item mapped locked that the parser reads unlocked), and
// holds one resting on a MODEL behaviour of the fake.
func TestBehaviourGateFailsAndHolds(t *testing.T) {
	base := cdcmap.Baseline()
	bad, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpSetVariant, Page: "54", Key: "P54_NAME_OF_EMPLOYER_BUSINESS", Name: "P54_NAME_OF_EMPLOYER_BUSINESS", Step: "54.1",
		Control: &cdcmap.Control{Kind: "textarea", Visible: true, Required: true, Readonly: true}}}})
	if err != nil {
		t.Skipf("the map refuses this edit (%v); gate 3's failure path is covered by readIssues", err)
	}
	if g := BehaviourGate(context.Background(), base, bad, "54", "ASN"); g.Passed || g.Held || !strings.Contains(g.Detail, "P54_NAME_OF_EMPLOYER_BUSINESS") {
		t.Fatalf("a page the parser reads worse: %+v", g)
	}
	for _, page := range []string{"139", "113", "66"} {
		if g := BehaviourGate(context.Background(), base, base, page, "ASN"); !g.Held || g.Passed {
			t.Fatalf("MODEL page %s: %+v", page, g)
		}
	}
	prov := snapshotWith(t, "52", func(s string) string {
		return strings.Replace(s, `"name": "P52_PERMANENT_PROVINCE",`, `"name": "P52_PERMANENT_PROVINCE", "aliases": ["P52_PROVINCE_X"],`, 1)
	})
	if g := BehaviourGate(context.Background(), base, prov, "52", "ASN"); !g.Held {
		t.Fatalf("a province change rests on the M5 model: %+v", g)
	}
}

// Gate 3 runs one at a time.
func TestBehaviourGateIsOneAtATime(t *testing.T) {
	proofSlot <- struct{}{}
	defer func() { <-proofSlot }()
	old := proofTimeout
	proofTimeout = 50 * time.Millisecond
	defer func() { proofTimeout = old }()
	if g := BehaviourGate(context.Background(), cdcmap.Baseline(), cdcmap.Baseline(), "54", "ASN"); g.Passed || !strings.Contains(g.Detail, "another behaviour proof") {
		t.Fatalf("%+v", g)
	}
}

// Nothing is released without gates 1 to 3 passed and gate 4 passed or not
// applicable; a held or missing gate stops it.
func TestGatesBlockTheRelease(t *testing.T) {
	ok := []GateResult{{Gate: 1, Passed: true}, {Gate: 2, Passed: true}, {Gate: 3, Passed: true}, {Gate: 4, Passed: true}}
	if why := gatesBlock(ok); why != "" {
		t.Fatal(why)
	}
	skipped4 := append(append([]GateResult{}, ok[:3]...), GateResult{Gate: 4, Skipped: true})
	if why := gatesBlock(skipped4); why != "" {
		t.Fatalf("gate 4 not applicable: %s", why)
	}
	for name, gs := range map[string][]GateResult{
		"gate 3 missing": ok[:2],
		"gate 3 held":    {ok[0], ok[1], {Gate: 3, Held: true}, ok[3]},
		"gate 3 skipped": {ok[0], ok[1], {Gate: 3, Skipped: true}, ok[3]},
		"gate 1 failed":  {{Gate: 1}, ok[1], ok[2], ok[3]},
	} {
		if gatesBlock(gs) == "" {
			t.Errorf("%s: released", name)
		}
	}
}
