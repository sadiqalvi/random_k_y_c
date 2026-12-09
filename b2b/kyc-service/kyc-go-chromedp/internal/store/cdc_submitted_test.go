package store

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// A walk's reading of a submitted application is kept as an open change and
// blocks no page; the same reading from an application being filled in does
// (owner, 2026-11-24; known-issues #465).
func testCDCSubmittedReading(t *testing.T, st repairTestStore) {
	ctx := context.Background()
	base := cdcmap.Baseline()
	o := cdcmap.Observation{Version: base.Version(), Page: "54", Step: "54.1", AccountType: "ASN", Complete: true, Submitted: true,
		Controls: []cdcmap.ObservedControl{{ID: "P54_SUBMITTED_VIEW", Kind: "radio", Required: true, Readonly: true, Visible: true}}}
	if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
		t.Fatal(err)
	}
	if blocked, err := st.CDCPageBlocked(ctx, "54"); err != nil || blocked {
		t.Fatalf("a submitted application's drawing holds page 54: %v %v", blocked, err)
	}
	recorded := func(submitted, blocking bool) bool {
		t.Helper()
		events, err := st.OpenCDCChanges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if e.Page == "54" && e.Blocking == blocking {
				for _, c := range e.Changes {
					if c == (cdcmap.Change{Kind: "field_added", Control: "P54_SUBMITTED_VIEW", Submitted: submitted}) {
						return true
					}
				}
			}
		}
		return false
	}
	if !recorded(true, false) {
		t.Fatal("the submitted change is not on record")
	}
	readings, err := st.LatestCDCObservations(ctx, "54", 5)
	if err != nil || len(readings) == 0 || !readings[0].Submitted {
		t.Fatalf("the reading lost its mark: %v %v", readings, err)
	}
	o.Submitted = false
	if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "54"); !blocked || !recorded(false, true) || !recorded(true, false) {
		t.Fatal("the same difference on an application being filled in must hold the page, beside the submitted record")
	}
}

func TestMemoryCDCSubmittedReading(t *testing.T)   { testCDCSubmittedReading(t, NewMemory()) }
func TestPostgresCDCSubmittedReading(t *testing.T) { testCDCSubmittedReading(t, cdcPostgresForTest(t)) }
