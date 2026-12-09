package steps

import (
	"slices"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// Known issue #522 (owner, 2026-12-08): on zakat status 7 (not applicable) CDC hides the
// declaration date and shows the religion (CDC_PROTECTED.md Z1, read live 2026-11-07 on 9899
// Normal and 2509 Sahulat; again on 2009 by hand on 2026-12-03, ERRATA L12, and by the first
// weekly probe, O15). The shipped map and Sahulat's schema said 7 reveals and requires the
// date, so the probe reported it as drift on every run. Status 6 still asks for it.
func TestZakat7HidesTheDeclarationDate(t *testing.T) {
	const date, status = "P54_ZAKAT_DECLARATION_DATE", "P54_ZAKAT_STATUS"
	p, ok := cdcmap.Baseline().Page("54")
	if !ok {
		t.Fatal("no page 54 in the shipped map")
	}
	condition := func(choice string) cdcmap.Condition {
		t.Helper()
		for _, c := range p.Conditions {
			if c.Controller == status && c.Choice == choice {
				return c
			}
		}
		t.Fatalf("no zakat condition for %s", choice)
		return cdcmap.Condition{}
	}
	if c := condition("7"); slices.Contains(c.Reveals, date) || slices.Contains(c.Required, date) || !slices.Contains(c.Required, status) {
		t.Fatalf("the map's zakat 7: %+v", c)
	}
	if c := condition("6"); !slices.Contains(c.Reveals, date) || !slices.Contains(c.Required, date) {
		t.Fatalf("the map's zakat 6 no longer asks the date: %+v", c)
	}

	s, err := reference.Load("ASN")
	if err != nil {
		t.Fatal(err)
	}
	if c := s.ZakatConditionals["7"]; slices.Contains(c.VisibleFields, date) || slices.Contains(c.RequiredVisible, date) {
		t.Fatalf("Sahulat's schema, zakat 7: %+v", c)
	}
	if c := s.ZakatConditionals["6"]; !slices.Contains(c.RequiredVisible, date) {
		t.Fatalf("Sahulat's schema, zakat 6 no longer asks the date: %+v", c)
	}

	// The probe on CDC's page as 2009 showed it: the date hidden (CDC keeps its own required
	// flag on the hidden item), the religion shown, the affidavit (82) asked. No drift.
	base := hubOf(req("67"), req("69"), opt("70"), opt("79"), opt("80"))
	hidden := ProbeField{ID: date, Required: true}
	after := map[string][]ProbeField{"54.4": append(zakatPage("7", hidden)["54.4"], ProbeField{ID: "P54_ZAKAT_RELIGION", Visible: true, Required: true})}
	rep := driftReport("P54_ZAKAT_STATUS=7", with(base, req("82")), zakatPage("5", shownDate), after)
	if d := probeDrift(cdcmap.Baseline(), rep, []ProbeTrigger{trig(t, "zakat:7")}); len(d) != 0 {
		t.Fatalf("drift on CDC's zakat 7 page: %v", d)
	}
}
