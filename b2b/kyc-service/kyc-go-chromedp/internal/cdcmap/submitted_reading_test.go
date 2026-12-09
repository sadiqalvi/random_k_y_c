package cdcmap

import "testing"

// D2 (owner, 2026-11-24): what only a submitted application's reading shows is
// recorded and holds nobody; the same reading from an application still being
// filled in holds the page, as before.
func TestSubmittedReadingIsRecordedAndHoldsNobody(t *testing.T) {
	s := Baseline()
	// Drawn in a way the map does not know, on a page with no read-only view (54).
	o := reading(s, "54", "54.1", "P54_PROFESSION_OCCUPATION_0:radio:v:r:ro P54_SOMETHING_NEW:text:v:r")
	open, err := Detect(s, o)
	if err != nil || len(open) < 2 || !AnyBlocking(open) {
		t.Fatalf("not submitted: %v %v", open, err)
	}
	o.Submitted = true
	submitted, err := Detect(s, o)
	if err != nil || len(submitted) != len(open) || AnyBlocking(submitted) {
		t.Fatalf("submitted: %v %v (want %d changes, none blocking)", submitted, err, len(open))
	}
	for i, c := range submitted {
		if !c.Submitted || c.Kind != open[i].Kind || c.Control != open[i].Control {
			t.Fatalf("change %d: %+v, want %+v marked submitted", i, c, open[i])
		}
	}
	if ChangeID(s.Version(), "54", submitted) == ChangeID(s.Version(), "54", open) {
		t.Fatal("a submitted account's change and an applicant's share one record: the second would be lost")
	}
	// One real change beside a submitted one still holds.
	if !AnyBlocking(append(submitted, open[0])) {
		t.Fatal("a real change beside a submitted one holds nobody")
	}
}
