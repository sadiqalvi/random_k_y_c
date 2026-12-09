package cdcmap

import "testing"

// A page change that only adds is told apart from one that changes or drops
// anything (cmd/cdcmap-release -changed releases the first without a reading).
func TestAdditiveOnly(t *testing.T) {
	before, _ := Baseline().Page("62")
	after, _ := Baseline().Page("62")
	if !AdditiveOnly(before, after) {
		t.Fatal("an unchanged page is not additive")
	}
	grow := func() Page {
		p, _ := Baseline().Page("62")
		return p
	}
	added := grow()
	added.Fields["P62_NEW_VIEW_ITEM"] = Field{Name: "P62_NEW_VIEW_ITEM", Kind: "state"}
	added.Conditions = append(added.Conditions, Condition{Controller: RequestView, Choice: "other", Reveals: []string{"P62_NEW_VIEW_ITEM"}})
	added.Actions["Extra"] = Action{Request: "Extra"}
	if !AdditiveOnly(before, added) {
		t.Fatal("adding was refused")
	}
	dialog, _ := Baseline().Page("73")
	routed := dialog
	dialog.Path = ""
	if !AdditiveOnly(dialog, routed) {
		t.Fatal("recording a dialog's route where none was recorded was refused")
	}
	for name, change := range map[string]func(*Page){
		"field dropped":    func(p *Page) { delete(p.Fields, "P62_STATUS") },
		"field changed":    func(p *Page) { f := p.Fields["P62_STATUS"]; f.Kind = "input"; p.Fields["P62_STATUS"] = f },
		"action renamed":   func(p *Page) { a := p.Actions["Submit_Update"]; a.Request = "X"; p.Actions["Submit_Update"] = a },
		"condition gone":   func(p *Page) { p.Conditions = nil },
		"address replaced": func(p *Page) { p.Path = "/cdc/cgp/r/centralized-gateway-portal/elsewhere" },
	} {
		p := grow()
		change(&p)
		if AdditiveOnly(before, p) {
			t.Errorf("%s: read as additive", name)
		}
	}
}
