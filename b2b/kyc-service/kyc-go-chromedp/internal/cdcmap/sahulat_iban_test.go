package cdcmap

import "testing"

// ERRATA E10 (read 2026-11-24): CDC draws P50_RAAST_CHECK and P50_IBAN_DISABLE_CHECK
// hidden on Sahulat 50.4 as on Normal, and the status image P50_RAAST_VERIFIED1 there
// too. The map had them on NOR:50.4 only, so a contract reading the IBAN flag on a
// Sahulat account had no shape to check against. Presence only: never required,
// never visible, so a reading without them holds nobody.
func TestSahulat504HasTheIBANFlagShapes(t *testing.T) {
	p, _ := Baseline().Page("50")
	for _, key := range []string{"raast_check", "iban_disable_check", "raast_verified1"} {
		c, ok := p.Fields[key].Variants["50.4"]
		if !ok || c.Kind != "hidden" || c.Required || c.Visible || c.Readonly {
			t.Errorf("%s on 50.4: %+v, %v", key, c, ok)
		}
	}
	// #469 guardrail: the builder also adds these two names on sub-steps 1 to 3 of
	// both types. Those shapes are not reviewed and stay out until #469 is fixed.
	for _, key := range []string{"raast_check", "iban_disable_check"} {
		for _, step := range []string{"50.1", "50.2", "50.3", "NOR:50.1", "NOR:50.2", "NOR:50.3"} {
			if _, ok := p.Fields[key].Variants[step]; ok {
				t.Errorf("%s has an unreviewed shape on %s (#469)", key, step)
			}
		}
	}
}

// The new shapes change nothing Detect reports: a complete Sahulat 50.4 reading
// with the three hidden items, or without them, is no change.
func TestSahulat504FlagShapesHoldNobody(t *testing.T) {
	s := Baseline()
	base := []ObservedControl{
		{ID: "P50_IBAN", Kind: "text", Required: true, Visible: true},
		{ID: "P50_BANK_NAME", Kind: "text", Required: true, Readonly: true, Visible: true},
		{ID: "P50_IBAN_STATUS", Kind: "textarea", Readonly: true},
		{ID: "P50_IBAN_STATUS_NON_VER", Kind: "textarea", Readonly: true, Visible: true},
	}
	with := append(append([]ObservedControl{}, base...),
		ObservedControl{ID: "P50_RAAST_CHECK", Kind: "hidden"},
		ObservedControl{ID: "P50_IBAN_DISABLE_CHECK", Kind: "hidden"},
		ObservedControl{ID: "P50_RAAST_VERIFIED1", Kind: "hidden"})
	for name, controls := range map[string][]ObservedControl{"with": with, "without": base} {
		got, err := Detect(s, Observation{Version: s.Version(), Page: "50", Step: "50.4", Controls: controls, Complete: true})
		if err != nil {
			t.Fatal(err)
		}
		if AnyBlocking(got) {
			t.Errorf("%s the flags: %+v", name, got)
		}
	}
}
