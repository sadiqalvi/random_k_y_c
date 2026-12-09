package journey

import (
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// A tick CDC shows only after Proceed is not on the page read for our form, so
// the map's copy of CDC's words asks it (owner, 2026-10-30). Once the page
// shows the box itself, it is asked once, from the page.
func TestLateTickIsAskedBeforeCDCShowsIt(t *testing.T) {
	base := cdcmap.Baseline()
	m, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpAddField, Page: "54", Key: "P54_FUNDS_ACCEPTANCE", Name: "P54_FUNDS_ACCEPTANCE", After: cdcmap.AfterProceed,
		Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Tick: "Y", Label: "I confirm the source of funds declared above", Step: "54.1", Since: "2026-10-30"}}}})
	if err != nil {
		t.Fatal(err)
	}
	read := []cgp.PageSchemaItem{{ID: "P54_SOURCE_EARNING_INCOME", Kind: "select", Visible: true, Required: true, Value: "SAL", Options: []cgp.PageSchemaOption{{Code: "SAL"}}}}
	snap := Fields("schema:54:1", read, m)
	var tick *Requirement
	for i := range snap.Items {
		if snap.Items[i].ID == "P54_FUNDS_ACCEPTANCE" {
			tick = &snap.Items[i]
		}
	}
	if tick == nil || tick.Kind != "checkbox" || !tick.NeedsInput || !tick.Required || tick.Label != "I confirm the source of funds declared above" || len(tick.Options) != 1 || tick.Options[0].Code != "Y" {
		t.Fatalf("late tick not asked: %+v", snap.Items)
	}
	if other := Fields("schema:54:2", read, m); len(other.Items) != 1 {
		t.Fatalf("asked on another step: %+v", other.Items)
	}
	read = append(read, cgp.PageSchemaItem{ID: "P54_FUNDS_ACCEPTANCE", Kind: "checkbox", Visible: true, Required: true, Label: "I confirm", Options: []cgp.PageSchemaOption{{Code: "Y"}}})
	n := 0
	for _, it := range Fields("schema:54:1", read, m).Items {
		if it.ID == "P54_FUNDS_ACCEPTANCE" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("asked %d times", n)
	}
	if len(Fields("schema:54:1", read[:1], base).Items) != 1 {
		t.Fatal("the shipped map asks something new")
	}
}
