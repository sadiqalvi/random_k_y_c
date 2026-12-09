package cdcmap

import (
	"strings"
	"testing"
)

// Owner, 2026-10-30: pages that used to show a tick now show it only after
// Proceed is pressed, and CDC then refuses until it is ticked. A render taken
// after that refusal tells a new tick from a known one; the map records it,
// add-only.
func TestTickAfterProceed(t *testing.T) {
	s := Baseline()
	reading := Observation{Version: s.Version(), Page: "54", Step: "54.1", After: AfterProceed, Controls: []ObservedControl{
		{ID: "P54_NEW_UNDERTAKING", Kind: "checkbox", Visible: true, Required: true},
		{ID: "P54_ACCEPTANCE", Kind: "checkbox", Visible: true},
	}}
	got, err := Detect(s, reading)
	if err != nil {
		t.Fatal(err)
	}
	want := map[Change]bool{{Kind: "tick_after_proceed", Control: "P54_NEW_UNDERTAKING"}: true, {Kind: "known_tick_after_proceed", Control: "P54_ACCEPTANCE"}: true}
	for _, c := range got {
		delete(want, c)
	}
	if len(want) != 0 {
		t.Fatalf("missing %v in %v", want, got)
	}
	if Blocking("known_tick_after_proceed") || !Blocking("tick_after_proceed") {
		t.Fatal("a known late tick must not hold the page; a new one must")
	}
	// The same controls on a first render are plain additions, as before.
	reading.After = ""
	got, _ = Detect(s, reading)
	for _, c := range got {
		if strings.Contains(c.Kind, "tick_after") {
			t.Fatalf("first render reported %v", c)
		}
	}
	reading.After = "submit"
	if reading.Validate() == nil {
		t.Fatal("unknown after value accepted")
	}

	// Recorded once, never cleared; a known late tick is not a change again.
	next, _, err := Apply(s, Patch{Base: s.Version(), Ops: []Op{{Op: OpAppearsAfter, Page: "54", Key: "P54_ACCEPTANCE", After: AfterSave}}})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := next.Page("54")
	if p.Fields["P54_ACCEPTANCE"].AppearsAfter != AfterSave {
		t.Fatal("not recorded")
	}
	if _, _, err := Apply(next, Patch{Base: next.Version(), Ops: []Op{{Op: OpAppearsAfter, Page: "54", Key: "P54_ACCEPTANCE", After: AfterProceed}}}); err == nil {
		t.Fatal("a recorded mark was changed")
	}
	reading.After, reading.Version = AfterProceed, next.Version()
	got, _ = Detect(next, reading)
	for _, c := range got {
		if c.Control == "P54_ACCEPTANCE" {
			t.Fatalf("known late tick reported again: %v", c)
		}
	}

	// Every CDC tick is automatic (owner, 2026-10-30): an agreement name may
	// be added as a tick, ticked for everyone or asked, on any page but the
	// account-type pages; never as anything but a tick, never a code field.
	ask := &Answer{Mode: AnswerAsk, Tick: "Y", Label: "I accept", Step: "54.1", Since: "2026-10-30"}
	auto := &Answer{Mode: AnswerDefault, Value: "Y", Tick: "Y", Label: "I accept", Since: "2026-10-30"}
	for name, op := range map[string]Op{
		"automatic late tick": {Op: OpAddField, Page: "54", Key: "P54_NEW_ACCEPTANCE", Name: "P54_NEW_ACCEPTANCE", After: AfterProceed, Answer: auto},
		"automatic tick":      {Op: OpAddField, Page: "54", Key: "P54_NEW_ACCEPTANCE", Name: "P54_NEW_ACCEPTANCE", Answer: auto},
		"asked tick":          {Op: OpAddField, Page: "54", Key: "P54_NEW_ACCEPTANCE", Name: "P54_NEW_ACCEPTANCE", After: AfterProceed, Answer: ask},
		"protected page tick": {Op: OpAddField, Page: "66", Key: "P66_NEW_ACCEPTANCE", Name: "P66_NEW_ACCEPTANCE", Answer: auto},
	} {
		if _, _, err := Apply(s, Patch{Base: s.Version(), Ops: []Op{op}}); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for name, op := range map[string]Op{
		"no answer":         {Op: OpAddField, Page: "54", Key: "P54_NEW_ACCEPTANCE", Name: "P54_NEW_ACCEPTANCE", After: AfterProceed},
		"not a tick":        {Op: OpAddField, Page: "54", Key: "P54_NEW_ACCEPTANCE", Name: "P54_NEW_ACCEPTANCE", Answer: &Answer{Mode: AnswerDefault, Value: "Y", Since: "2026-10-30"}},
		"account-type page": {Op: OpAddField, Page: "113", Key: "P113_NEW_ACCEPTANCE", Name: "P113_NEW_ACCEPTANCE", Answer: auto},
		"code field":        {Op: OpAddField, Page: "54", Key: "P54_OTP_TICK", Name: "P54_OTP_TICK", After: AfterProceed, Answer: auto},
		"bad mark":          {Op: OpAddField, Page: "54", Key: "P54_NEW_TICK", Name: "P54_NEW_TICK", After: "later", Answer: auto},
	} {
		if _, _, err := Apply(s, Patch{Base: s.Version(), Ops: []Op{op}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A tick code belongs to a tick: asked, or ticked with that same code.
	page, _ := s.Page("54")
	for name, a := range map[string]*Answer{
		"empty":         {Mode: AnswerEmpty, Tick: "Y", Since: "2026-10-30"},
		"other default": {Mode: AnswerDefault, Value: "N", Tick: "Y", Since: "2026-10-30"},
	} {
		page.Fields = map[string]Field{"P54_X": {Name: "P54_X", Kind: "input", Answer: a}}
		if validate(page) == nil {
			t.Errorf("tick code with %s answer accepted", name)
		}
	}
}

// A submitted, locked application's page 52 drawn read-only (walk
// 2026-10-30): its names are in the map, so it is not read as removed
// questions; the same fields missing from the editable page still are.
func TestReadOnlyViewIsNotARemoval(t *testing.T) {
	s := Baseline()
	p, _ := s.Page("52")
	editable := Observation{Version: s.Version(), Page: "52", Step: "52.1", Complete: true}
	for _, f := range p.Fields {
		if v, ok := f.Variants["52.1"]; ok && f.Name != "P52_GENDER" {
			editable.Controls = append(editable.Controls, ObservedControl{ID: f.Name, Kind: v.Kind, Required: v.Required, Readonly: v.Readonly, Visible: v.Visible, OptionsDigest: v.OptionsDigest})
		}
	}
	got, _ := Detect(s, editable)
	removed := false
	for _, c := range got {
		removed = removed || c == Change{Kind: "field_removed", Control: "P52_GENDER"}
	}
	if !removed {
		t.Fatalf("a removed question on the editable page was not seen: %v", got)
	}
	locked := editable
	locked.Controls = append(append([]ObservedControl(nil), editable.Controls...), ObservedControl{ID: "P52_GENDER_1", Kind: "text", Visible: true, Readonly: true})
	if got, _ := Detect(s, locked); len(got) != 0 {
		t.Fatalf("read-only view read as changes: %v", got)
	}
	locked.Controls = append(locked.Controls, ObservedControl{ID: "P52_SOMETHING_NEW", Kind: "text", Visible: true})
	if got, _ := Detect(s, locked); len(got) != 1 || got[0].Kind != "field_added" {
		t.Fatalf("a new control on the read-only view was missed: %v", got)
	}
}
