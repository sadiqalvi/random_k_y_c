package autorepair

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func normalEvidence(t *testing.T, page, step string, extra cdcmap.ObservedControl) ([]Evidence, []repair.CDCCase) {
	t.Helper()
	base := cdcmap.Baseline()
	p, _ := base.Page(page)
	o := cdcmap.Observation{Version: base.Version(), Page: page, Step: step, AccountType: cdcmap.AccountNormal, Complete: true}
	for _, f := range p.Fields {
		if c, ok := f.Variants[cdcmap.VariantKey(cdcmap.AccountNormal, step)]; ok {
			o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: f.Name, Kind: c.Kind, Required: c.Required, Readonly: c.Readonly, Visible: c.Visible, OptionsDigest: c.OptionsDigest})
		}
	}
	o.Controls = append(o.Controls, extra)
	changes, err := cdcmap.Detect(base, o)
	if err != nil || len(changes) != 1 {
		t.Fatalf("changes %v %v", changes, err)
	}
	event := store.CDCChangeEvent{Page: page, Changes: changes}
	evidence := FindEvidence(base, []store.CDCChangeEvent{event}, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	return evidence, BuildCases(base, evidence, nil)
}

// A question only a Normal account shows is fixed on that account's shape.
func TestNormalQuestionStaysOnTheNormalShape(t *testing.T) {
	evidence, cases := normalEvidence(t, "52", "52.1", cdcmap.ObservedControl{ID: "P52_NEW_PROOF", Kind: "text", Required: true, Visible: true})
	c := cases[0]
	if c.AccountType != cdcmap.AccountNormal || c.Step != "NOR:52.1" {
		t.Fatalf("case %+v", c)
	}
	ds := Guard(cdcmap.Baseline(), cases, evidence, []repair.CDCDecision{{ID: c.ID, Class: "new_field", Answer: "ask"}})
	if len(ds) != 1 || ds[0].Action != ActApply || len(ds[0].Ops) != 1 || ds[0].Ops[0].Step != "NOR:52.1" {
		t.Fatalf("disposition %+v", ds)
	}
	next, _, err := cdcmap.Apply(cdcmap.Baseline(), cdcmap.Patch{Base: cdcmap.Baseline().Version(), Ops: ds[0].Ops})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := next.Page("52")
	f := p.Fields["P52_NEW_PROOF"]
	if _, ok := f.Variants["52.1"]; ok {
		t.Fatal("a Normal question got a Sahulat shape")
	}
	if f.Answer == nil || f.Answer.Step != "NOR:52.1" {
		t.Fatalf("answer %+v: a Sahulat page would ask it", f.Answer)
	}
}

// Nothing removed from a Normal page is removed for Sahulat: mark_may_be_absent
// would stop the Sahulat page being checked for it.
func TestNormalRemovalIsNotASahulatRemoval(t *testing.T) {
	base := cdcmap.Baseline()
	p, _ := base.Page("52")
	var name string
	o := cdcmap.Observation{Version: base.Version(), Page: "52", Step: "52.1", AccountType: cdcmap.AccountNormal, Complete: true}
	for _, f := range p.Fields {
		c, ok := f.Variants["NOR:52.1"]
		if !ok {
			continue
		}
		if name == "" && c.Required && c.Visible && !strings.Contains(strings.Join(conditionalNames(p), ","), f.Name) {
			name = f.Name
			continue
		}
		o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: f.Name, Kind: c.Kind, Required: c.Required, Readonly: c.Readonly, Visible: c.Visible, OptionsDigest: c.OptionsDigest})
	}
	if name == "" {
		t.Skip("no unconditional required Normal control on 52.1")
	}
	changes, err := cdcmap.Detect(base, o)
	if err != nil || len(changes) != 1 || changes[0].Kind != "field_removed" {
		t.Fatalf("changes %v %v", changes, err)
	}
	event := store.CDCChangeEvent{Page: "52", Changes: changes}
	evidence := FindEvidence(base, []store.CDCChangeEvent{event}, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	cases := BuildCases(base, evidence, nil)
	ds := Guard(base, cases, evidence, []repair.CDCDecision{{ID: cases[0].ID, Class: "removed"}})
	if len(ds) != 1 || len(ds[0].Ops) != 1 || ds[0].Ops[0].Op != cdcmap.OpSetVariant || ds[0].Ops[0].Step != "NOR:52.1" || ds[0].Ops[0].Control.Visible {
		t.Fatalf("disposition %+v", ds)
	}
}

func conditionalNames(p cdcmap.Page) []string {
	var out []string
	for _, c := range p.Conditions {
		out = append(out, c.Reveals...)
		out = append(out, c.Required...)
		out = append(out, c.Readonly...)
	}
	return out
}

// Owner, 2026-11-06: DeepSeek for major tasks, Gemini for minor ones; the split
// changed 2026-11-08 (MajorCases).
func TestMajorCases(t *testing.T) {
	for _, c := range []repair.CDCCase{
		{Change: "new_page"},
		{Change: "field_moved"},
		{Change: "redirect_changed"},
		{Change: "document_added"},
		{Change: "document_rule_changed"},
		{Change: "options_changed", Protected: true},
	} {
		if !MajorCases([]repair.CDCCase{c}) {
			t.Errorf("%s should be major", c.Change)
		}
	}
	for _, c := range []repair.CDCCase{
		{Change: "options_changed"},
		{Change: "address_changed"},
		{Change: "new_message"},
		{Change: "button_changed", Buttons: []string{"Next_X"}},
		{Change: "field_added", After: &repair.CDCShape{Kind: "hidden"}},
		{Change: "field_added", After: &repair.CDCShape{Kind: "text", Visible: true}},
		{Change: "known_tick_after_proceed"},
		// Owner, 2026-11-08: Gemini first for new questions, ticks and buttons on
		// a known page; DeepSeek first for new pages and flow changes.
		{Change: "field_added", After: &repair.CDCShape{Kind: "text", Required: true, Visible: true}},
		{Change: "field_removed", Before: &repair.CDCShape{Kind: "text", Required: true}},
		{Change: "tick_after_proceed"},
		{Change: "button_changed"},
		{Change: "flag_changed"},
	} {
		if MajorCases([]repair.CDCCase{c}) {
			t.Errorf("%s should be minor", c.Change)
		}
	}
}

// A Normal change is proved on a Normal account: a Sahulat reading of the page
// says nothing about it, and neither way round.
func TestProofReadsTheSameAccountType(t *testing.T) {
	base := cdcmap.Baseline()
	evidence, _ := normalEvidence(t, "52", "52.1", cdcmap.ObservedControl{ID: "P52_NEW_PROOF", Kind: "text", Visible: true})
	sahulat := proofReader{cdcmap.Observation{Version: base.Version(), Page: "52", Step: "52.1", Complete: true}}
	ids := []Identity{{Label: "a", Stage: store.StageFormSaved, Password: "x"}}
	r, _, err := LiveRead(context.Background(), sahulat, ids, base, base, "52", evidence)
	if r.Passed || err == nil {
		t.Fatalf("a Sahulat reading proved a Normal change: %+v %v", r, err)
	}
}

type proofReader struct{ o cdcmap.Observation }

func (p proofReader) ReadPages(context.Context, Identity, *cdcmap.Snapshot, []string) ([]cdcmap.Observation, error) {
	return []cdcmap.Observation{p.o}, nil
}

// A held repair says in plain words what it is and what merging does (owner,
// 2026-11-06: two such PRs could not be understood).
func TestHeldNewPageReadsPlainly(t *testing.T) {
	c := repair.CDCCase{ID: "c1", Page: "71", Change: "new_page", Address: "upload-nom-cnic-front"}
	d := owner(c, "a page the map does not know: a new step needs code and a person")
	if d.Control != "upload-nom-cnic-front" {
		t.Fatalf("the record does not name the page: %+v", d)
	}
	text := PRDescription(store.CDCRepair{ID: "x", Page: "71", BaseVersion: "e665ec4e420d30e6"}, State{SeenOn: "2026-11-03", Dispositions: []Disposition{d}}, nil, nil, true)
	for _, want := range []string{"**Nothing changes in the map or on the server by merging this.**", "upload-nom-cnic-front", "nothing. The service stays on `e665ec4e420d`"} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(text, "(none)") || strings.Contains(text, "becomes") {
		t.Error("a held repair must not read as a map change")
	}
}
