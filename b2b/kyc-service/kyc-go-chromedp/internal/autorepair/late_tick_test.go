package autorepair

import (
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-10-30: "currently there are pages who dont have a tick box (they
// use to but currently dont) now when you press proceed the tick box appears
// and we are told to proceed we need to tick that box", then "make all cdc
// ticks automatic". A new tick is ticked for everyone, even when its name is an
// agreement or its page is protected; a known tick only gets the mark. The
// account-type pages stay held.
func TestTickAfterProceedIsAskedAndMarked(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "54", "54.1", nil,
		cdcmap.ObservedControl{ID: "P54_FUNDS_ACCEPTANCE", Kind: "checkbox", Visible: true, Required: true},
		cdcmap.ObservedControl{ID: "P54_ACCEPTANCE", Kind: "checkbox", Visible: true})
	o.After = cdcmap.AfterProceed
	o.Details = []cdcmap.ControlDetail{{ID: "P54_FUNDS_ACCEPTANCE", Options: []cdcmap.OptionDetail{{Code: "Y", Label: "I confirm the source of funds declared above"}}}}
	changes, err := cdcmap.Detect(base, o)
	if err != nil {
		t.Fatal(err)
	}
	events := []store.CDCChangeEvent{{ID: "e1", Version: base.Version(), Page: "54", Changes: changes, Blocking: cdcmap.AnyBlocking(changes)}}
	ev := FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	cases := BuildCases(base, ev, nil)
	var decisions []repair.CDCDecision
	for _, c := range cases {
		class := "agreement_text"
		if c.Change == "known_tick_after_proceed" {
			class = "rule_change"
		}
		decisions = append(decisions, repair.CDCDecision{ID: c.ID, Class: class, Answer: "ask"})
	}
	ds := Guard(base, cases, ev, decisions)
	got := map[string]Disposition{}
	for _, d := range ds {
		got[d.Control] = d
	}
	n := got["P54_FUNDS_ACCEPTANCE"]
	if n.Action != ActApply || n.Category != "tickbox_after_proceed" || len(n.Ops) != 1 {
		t.Fatalf("new tick: %+v", n)
	}
	op := n.Ops[0]
	if op.Op != cdcmap.OpAddField || op.After != cdcmap.AfterProceed || op.Answer == nil || op.Answer.Mode != cdcmap.AnswerDefault || op.Answer.Value != "Y" || op.Answer.Tick != "Y" || op.Answer.Label != "I confirm the source of funds declared above" {
		t.Fatalf("new tick op: %+v %+v", op, op.Answer)
	}
	k := got["P54_ACCEPTANCE"]
	if k.Action != ActApply || k.Category != "tickbox_now_after_proceed" || len(k.Ops) != 1 || k.Ops[0].Op != cdcmap.OpAppearsAfter {
		t.Fatalf("known tick: %+v", k)
	}
	next, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: Summarize(ds).Ops})
	if err != nil {
		t.Fatalf("the map refused the guard's ops: %v", err)
	}
	p, _ := next.Page("54")
	if p.Fields["P54_FUNDS_ACCEPTANCE"].AppearsAfter != cdcmap.AfterProceed || p.Fields["P54_ACCEPTANCE"].AppearsAfter != cdcmap.AfterProceed {
		t.Fatal("marks not in the map")
	}
	// Stage 1 proof: the fixed map explains the render after Proceed, and a
	// normal first render (no box yet) is not a removal.
	first := reading(t, base, "54", "54.1", nil)
	if res := Replay(base, next, "54", ev, []cdcmap.Observation{o, first}, func(string) *cdcmap.Snapshot { return base }); !res.Passed {
		t.Fatalf("proof: %s", res.Detail)
	}

	// The same tick on the sign-up page (protected) is ticked too; on the
	// account-type page (Sahulat only) it is held for the owner.
	for page, want := range map[string]string{"66": ActApply, "113": ActOwner} {
		name := "P" + page + "_NEW_ACCEPTANCE"
		o := cdcmap.Observation{Version: base.Version(), Page: page, After: cdcmap.AfterProceed, Controls: []cdcmap.ObservedControl{{ID: name, Kind: "checkbox", Visible: true}}}
		o.Details = []cdcmap.ControlDetail{{ID: name, Options: []cdcmap.OptionDetail{{Code: "Y", Label: "I agree"}}}}
		changes, _ := cdcmap.Detect(base, o)
		events := []store.CDCChangeEvent{{ID: "e" + page, Version: base.Version(), Page: page, Changes: changes, Blocking: true}}
		ev := FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
		cases := BuildCases(base, ev, nil)
		ds := Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "agreement_text"}})
		if len(ds) != 1 || ds[0].Action != want {
			t.Fatalf("page %s: %+v", page, ds)
		}
	}
}

// A tick CDC adds on the first render: an agreement or a required tick is
// ticked for everyone; an optional tick that is a choice about the person
// (a joint account) is left unticked.
func TestTicksAreAutomaticButChoicesAreNot(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "52", "52.1", nil,
		cdcmap.ObservedControl{ID: "P52_INFO_CORRECT", Kind: "checkbox", Visible: true},
		cdcmap.ObservedControl{ID: "P52_JOINT", Kind: "checkbox", Visible: true},
		cdcmap.ObservedControl{ID: "P52_MUST_TICK", Kind: "checkbox", Visible: true, Required: true})
	o.Details = []cdcmap.ControlDetail{
		{ID: "P52_INFO_CORRECT", Options: []cdcmap.OptionDetail{{Code: "Y", Label: "I confirm that the above information is correct"}}},
		{ID: "P52_JOINT", Label: "Joint account", Options: []cdcmap.OptionDetail{{Code: "Y"}}},
		{ID: "P52_MUST_TICK", Options: []cdcmap.OptionDetail{{Code: "1"}}},
	}
	changes, _ := cdcmap.Detect(base, o)
	events := []store.CDCChangeEvent{{ID: "e", Version: base.Version(), Page: "52", Changes: changes, Blocking: true}}
	ev := FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	cases := BuildCases(base, ev, nil)
	var decisions []repair.CDCDecision
	for _, c := range cases {
		decisions = append(decisions, repair.CDCDecision{ID: c.ID, Class: "new_field", Answer: "empty"})
	}
	got := map[string]string{}
	for _, d := range Guard(base, cases, ev, decisions) {
		mode := ""
		if len(d.Ops) == 1 && d.Ops[0].Answer != nil {
			mode = d.Ops[0].Answer.Mode + ":" + d.Ops[0].Answer.Value
		}
		got[d.Control] = d.Action + " " + mode
	}
	want := map[string]string{"P52_INFO_CORRECT": "apply default:Y", "P52_JOINT": "apply empty:", "P52_MUST_TICK": "apply default:1"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}
