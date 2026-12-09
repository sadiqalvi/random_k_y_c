package autorepair

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/fakecdc"
)

// Gate 6b, 5.6: gates 1 and 3 are not tautologies. Each test makes a candidate
// that a reading-only gate would let through and proves the gate stops it.

// editPage is the shipped map with one page file rewritten as JSON.
func editPage(t *testing.T, id string, edit func(p map[string]any)) *cdcmap.Snapshot {
	t.Helper()
	return snapshotWith(t, id, func(raw string) string {
		var p map[string]any
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		edit(p)
		b, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	})
}

func held(t *testing.T, what string, g GateResult) {
	t.Helper()
	if g.Passed || !g.Held {
		t.Fatalf("%s: want held for the owner, got %+v", what, g)
	}
	// A held gate 1 never lets the four gates release (runner.go: !g1.Passed is hold()).
	if gatesBlock([]GateResult{g, {Gate: 2, Passed: true}, {Gate: 3, Passed: true}, {Gate: 4, Passed: true}}) == "" {
		t.Fatalf("%s: a held gate 1 would release", what)
	}
}

// A candidate that removes or reshapes an item a v2 contract reads is held,
// never released: P50_RAAST_CHECK (D4), P50_NADRA_VERIFIED_1 (E1/D5, Normal's
// liveness), P50_BIO_CHECK_NADRA_TABLE (the CNIC date lock).
func TestSchemaGuardGateHoldsV2ProofItems(t *testing.T) {
	for _, item := range []string{"P50_RAAST_CHECK", "P50_NADRA_VERIFIED_1", "P50_BIO_CHECK_NADRA_TABLE"} {
		removed := editPage(t, "50", func(p map[string]any) {
			fields := p["fields"].(map[string]any)
			for k, f := range fields {
				if f.(map[string]any)["name"] == item {
					delete(fields, k)
				}
			}
		})
		g := SchemaGuardGate(cdcmap.Baseline(), removed)
		held(t, "removed "+item, g)
		if !strings.Contains(g.Detail, item) && !strings.Contains(g.Detail, "v2 contract") {
			t.Fatalf("removed %s: the detail does not say why: %s", item, g.Detail)
		}

		reshaped := editPage(t, "50", func(p map[string]any) {
			for _, f := range p["fields"].(map[string]any) {
				fm := f.(map[string]any)
				if fm["name"] != item {
					continue
				}
				for _, v := range fm["variants"].(map[string]any) {
					v.(map[string]any)["readonly"] = !v.(map[string]any)["readonly"].(bool)
				}
			}
		})
		g = SchemaGuardGate(cdcmap.Baseline(), reshaped)
		held(t, "reshaped "+item, g)
		if !strings.Contains(g.Detail, "v2 proof item "+item) {
			t.Fatalf("reshaped %s: %s", item, g.Detail)
		}
	}
}

// A candidate on which contracts.Baseline().CheckAgainst finds a new problem (a
// contract's map action renamed) is held.
func TestSchemaGuardGateRunsTheContractCheck(t *testing.T) {
	c := editPage(t, "52", func(p map[string]any) {
		acts := p["actions"].(map[string]any)
		acts["Next_Personal"].(map[string]any)["request"] = "Next_Personal_X"
	})
	g := SchemaGuardGate(cdcmap.Baseline(), c)
	held(t, "52/Next_Personal renamed", g)
	if !strings.Contains(g.Detail, "v2 contract") {
		t.Fatalf("%s", g.Detail)
	}
}

// Gate 1's narrowed Submit rule: on a protected page (and on the hub, 62) any
// modification of an action, and any new action, whatever its name, is held.
func TestSchemaGuardGateHoldsEveryActionChangeOnProtectedPages(t *testing.T) {
	for _, id := range []string{"62", "63", "65", "66", "86", "94", "113", "139", "146", "9999"} {
		if _, ok := cdcmap.Baseline().Page(id); !ok {
			t.Fatalf("page %s is not in the shipped map", id)
		}
		basePage, _ := cdcmap.Baseline().Page(id)
		for _, name := range []string{"Go", "Submit", "Next_Plain"} {
			if _, has := basePage.Actions[name]; has {
				name += "_New" // a new action: a name the page does not have yet
			}
			added := editPage(t, id, func(p map[string]any) {
				acts, _ := p["actions"].(map[string]any)
				if acts == nil {
					acts = map[string]any{}
					p["actions"] = acts
				}
				acts[name] = map[string]any{"request": name, "redirect": true}
			})
			held(t, "page "+id+" new action "+name, SchemaGuardGate(cdcmap.Baseline(), added))
		}
		base, _ := cdcmap.Baseline().Page(id)
		for key := range base.Actions {
			changed := editPage(t, id, func(p map[string]any) {
				a := p["actions"].(map[string]any)[key].(map[string]any)
				a["alternatives"] = []string{key + "_Alt"}
			})
			held(t, "page "+id+" action "+key+" changed", SchemaGuardGate(cdcmap.Baseline(), changed))
			removed := editPage(t, id, func(p map[string]any) { delete(p["actions"].(map[string]any), key) })
			held(t, "page "+id+" action "+key+" removed", SchemaGuardGate(cdcmap.Baseline(), removed))
		}
	}
	// The narrowing itself stays: a new dialog's own Submit on a page that is not
	// protected (an agent page) is not 86's final submit, and passes gate 1.
	c := editPage(t, "90", func(p map[string]any) {
		acts, _ := p["actions"].(map[string]any)
		if acts == nil {
			acts = map[string]any{}
			p["actions"] = acts
		}
		acts["Go_Forward"] = map[string]any{"request": "Go_Forward", "redirect": true}
	})
	if g := SchemaGuardGate(cdcmap.Baseline(), c); !g.Passed {
		t.Fatalf("a plain new action on page 90: %+v", g)
	}
}

// Gate 3 presses the form for real: the draft and forward buttons of every form
// sub-step reach fake-cdc as wwv_flow.accept POSTs and are taken.
func TestBehaviourGatePressesTheFormOverHTTP(t *testing.T) {
	for _, acct := range []string{"ASN", cdcmap.AccountNormal} {
		for _, page := range []string{"52", "54", "55"} {
			fake := fakecdc.NewForMap(nil, cdcmap.Baseline())
			mux := http.NewServeMux()
			mux.Handle("/", fake)
			srv := httptest.NewServer(mux)
			sid := fake.ProofSignIn(acct)
			p, _ := cdcmap.Baseline().Page(page)
			steps := 0
			for _, step := range pageSteps(p, acct) {
				if _, ok := fakecdc.ProofFormPath(step, ""); !ok {
					continue
				}
				steps++
				if is := pressIssues(context.Background(), srv.Client(), srv.URL, p, page, step, sid); len(is) > 0 {
					t.Errorf("%s %s: %v", acct, step, is)
				}
			}
			res, err := srv.Client().Get(srv.URL + "/_admin/events")
			if err != nil {
				t.Fatal(err)
			}
			var events []fakecdc.Event
			_ = json.NewDecoder(res.Body).Decode(&events)
			res.Body.Close()
			srv.Close()
			drafts, saves := 0, 0
			for _, e := range events {
				if e.Kind == "accept" && strings.HasPrefix(e.Outcome, "draft_") {
					drafts++
				}
				if e.Kind == "accept" && strings.HasPrefix(e.Outcome, "saved_") {
					saves++
				}
			}
			if steps == 0 || drafts != steps || saves != steps {
				t.Fatalf("%s page %s: %d steps, %d drafts and %d saves taken by fake-cdc", acct, page, steps, drafts, saves)
			}
		}
	}
}

// Gate 3 fails a candidate whose action request CDC's drawn button does not
// match (the worker would press a request CDC does not have), and one whose list
// lost its option source (nothing to choose, the press refused).
func TestBehaviourGateFailsBrokenActionsAndOptions(t *testing.T) {
	base := cdcmap.Baseline()
	renamed := editPage(t, "52", func(p map[string]any) {
		acts := p["actions"].(map[string]any)
		a := acts["Next_Personal"].(map[string]any)
		delete(acts, "Next_Personal")
		a["request"] = "Next_Personal_X"
		acts["Next_Personal_X"] = a
	})
	g := BehaviourGate(context.Background(), base, renamed, "52", "ASN")
	if g.Passed || g.Held || !strings.Contains(g.Detail, "Next_Personal") {
		t.Fatalf("a broken action request: %+v", g)
	}

	broken := snapshotWith(t, "54", func(s string) string {
		return strings.Replace(s, "e8c640661b74", "000000000000", 1) // 54.1 P54_GROSS_ANNUAL_INCOME's digest
	})
	g = BehaviourGate(context.Background(), base, broken, "54", "ASN")
	if g.Passed || g.Held || !strings.Contains(g.Detail, "P54_GROSS_ANNUAL_INCOME") {
		t.Fatalf("a broken option source: %+v", g)
	}
}
