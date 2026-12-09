package autorepair

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// 2026-11-12: pages held for the owner on 2026-11-08 stayed held after a newer
// map went live: the release closed only the replaced map's changes, and the
// runner never revisited a hold. Now every older map's changes close on a
// release, a hold whose change is no longer open on the live map is superseded,
// and a hold whose change is still open stays.
func TestHoldsCloseWhenANewerMapGoesLive(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	if err := st.RecordCDCWalkObservation(ctx, cdcmap.Observation{Version: base.Version(), Page: "4321", Controls: []cdcmap.ObservedControl{{ID: "P4321_NEW", Kind: "text", Visible: true}}}); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{decide: func(cases []repair.CDCCase) []repair.CDCDecision {
		var out []repair.CDCDecision
		for _, c := range cases {
			out = append(out, repair.CDCDecision{ID: c.ID, Class: "new_step"})
		}
		return out
	}}
	r := &Runner{Store: st, Model: model.client(t), Reader: &fakeReader{}, Identities: registered(), PR: &fakePR{}, Notify: &fakeNotify{}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if list := repairs(t, st); len(list) != 1 || list[0].Status != store.RepairHeldForOwner {
		t.Fatalf("held: %+v", list)
	}
	// A tick with the hold still open on the live map: it stays held.
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if list := repairs(t, st); list[0].Status != store.RepairHeldForOwner {
		t.Fatalf("a live hold was closed: %s", list[0].Status)
	}

	// Two releases later (the shipped map of a deploy, then another): the hold's
	// map is not the one replaced by the last release.
	next := base
	for _, key := range []string{"P52_NICK1", "P52_NICK2"} {
		fix := cdcmap.Patch{Base: next.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpAddField, Page: "52", Key: key, Name: key, Step: "52.1", Control: &cdcmap.Control{Kind: "text", Visible: true}, Answer: &cdcmap.Answer{Mode: cdcmap.AnswerEmpty, Since: "2026-11-12"}}}}
		fixed, _, err := cdcmap.Apply(next, fix)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveProvenCDCMap(ctx, fixed, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := st.ActivateCDCMap(ctx, next.Version(), fixed.Version()); err != nil {
			t.Fatal(err)
		}
		if key == "P52_NICK1" {
			// A job pinned to the first map records a reading on it after the release
			// (how map e665ec4e kept open changes from 2026-11-03 on).
			if err := st.RecordCDCWalkObservation(ctx, cdcmap.Observation{Version: base.Version(), Page: "4321", Controls: []cdcmap.ObservedControl{{ID: "P4321_NEW", Kind: "text", Visible: true}}}); err != nil {
				t.Fatal(err)
			}
		}
		next = fixed
	}
	if open, _ := st.OpenCDCChanges(ctx); len(open) != 0 {
		t.Fatalf("changes still open after the releases: %+v", open)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "4321", base.Version()); blocked {
		t.Fatal("the change on a map two releases back is still open")
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if list := repairs(t, st); list[0].Status != store.RepairSuperseded {
		t.Fatalf("hold after newer maps: %s", list[0].Status)
	}
}
