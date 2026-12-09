package autorepair

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A change only a submitted application showed is kept for a person without
// asking a model, with no map edit, and beside (not inside) the repair of a real
// change on the same page, which is still fixed and released (owner, 2026-11-24).
func TestSubmittedChangeIsHeldApartWithoutAModel(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	only := reading(t, base, "50", "50.4", map[string]string{"P50_BANK_NAME": ""})
	only.Submitted = true
	if err := st.RecordCDCWalkObservation(ctx, only); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }}
	r := &Runner{Store: st, Model: model.client(t), Identities: registered(), PR: &fakePR{}, Notify: &fakeNotify{},
		Reader: &fakeReader{page: func(c *cdcmap.Snapshot) cdcmap.Observation {
			return reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
		}}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if model.calls != 0 || len(list) != 1 || list[0].Status != store.RepairHeldForOwner || len(list[0].Patch) != 0 || list[0].CandidateVersion != "" {
		t.Fatalf("submitted only: %d model call(s), %+v", model.calls, list)
	}
	for _, d := range decodeState(list[0]).Dispositions {
		if d.Action != ActOwner || d.Reason != submittedOnly || len(d.Ops) != 0 {
			t.Fatalf("disposition %+v", d)
		}
	}
	// A real change of the page, on an account still filling it in.
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
		t.Fatal(err)
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	released := 0
	for _, rep := range repairs(t, st) {
		if rep.Status == store.RepairReleased {
			released++
		}
	}
	if released != 1 || model.calls == 0 {
		t.Fatalf("the real change was not fixed beside the submitted one: %+v", repairs(t, st))
	}
}

// Guard never edits the map from a submitted application's drawing, whatever a
// model proposes (2026-11-24: repair db498e57adebe0a0, page 52.2).
func TestGuardNeverEditsFromASubmittedReading(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "52", "52.2", map[string]string{"P52_CURRENT_MAILING_COUNTRY": ""})
	for _, submitted := range []bool{false, true} {
		o.Submitted = submitted
		changes, err := cdcmap.Detect(base, o)
		if err != nil || len(changes) != 1 {
			t.Fatalf("submitted %v: %v %v", submitted, changes, err)
		}
		ev := []Evidence{{Event: store.CDCChangeEvent{Page: "52", Version: base.Version(), Changes: changes}, Change: changes[0], Reading: o, Found: true}}
		cases := BuildCases(base, ev, nil)
		ds := Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "removed"}})
		if edits := len(ds) == 1 && len(ds[0].Ops) > 0; edits == submitted {
			t.Fatalf("submitted %v: %+v", submitted, ds)
		}
	}
}

// A submitted application's reading is no proof (its ledger stage can be stale:
// phone-6301 was saved as form_saved and CDC showed it submitted, 2026-11-24).
func TestSubmittedReadingIsNoProof(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "52", "52.1", nil)
	ids := []Identity{{Label: "stale", Stage: store.StageFormSaved, Password: "x"}}
	ev := []Evidence{{Found: true, Change: cdcmap.Change{Kind: "field_removed", Control: "P52_X"}, Reading: cdcmap.Observation{Step: "52.1"}}}
	if r, _, err := LiveRead(context.Background(), proofReader{o}, ids, base, base, "52", ev); err != nil || !r.Passed {
		t.Fatalf("not submitted: %+v %v", r, err)
	}
	o.Submitted = true
	if r, _, err := LiveRead(context.Background(), proofReader{o}, ids, base, base, "52", ev); err == nil || r.Passed {
		t.Fatalf("a submitted reading proved a fix: %+v %v", r, err)
	}
}

// A submitted account's newest reading neither stops nor stands in for the
// editable page when the shipped map is released.
func TestShippedMapIgnoresSubmittedReadings(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "52", "52.1", nil)); err != nil {
		t.Fatal(err)
	}
	// A submitted application draws none of 52.1's editable questions.
	late := reading(t, base, "52", "52.1", nil)
	late.Controls, late.Submitted = nil, true
	if err := st.RecordCDCWalkObservation(ctx, late); err != nil {
		t.Fatal(err)
	}
	shipped, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpAddField, Page: "52", Key: "P52_NICK", Name: "P52_NICK", Step: "52.1", Control: &cdcmap.Control{Kind: "text", Required: true, Visible: true}, Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Since: "2026-11-24"}}}})
	if err != nil {
		t.Fatal(err)
	}
	// The editable page's newest reading lacks the new required field, so the
	// release is refused; a later submitted reading may not decide it either way.
	_, refused := ReleaseShipped(ctx, st, shipped)
	if refused == nil {
		t.Fatal("a map the editable page's reading contradicts was released")
	}
	// Now CDC draws it on the editable page, and a submitted reading without it
	// comes after: the release goes ahead.
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "52", "52.1", nil, cdcmap.ObservedControl{ID: "P52_NICK", Kind: "text", Required: true, Visible: true})); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCDCWalkObservation(ctx, late); err != nil {
		t.Fatal(err)
	}
	if note, err := ReleaseShipped(ctx, st, shipped); err != nil || note == "" {
		t.Fatalf("the shipped map was not released: %q %v", note, err)
	}
}
