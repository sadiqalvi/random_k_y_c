package cdcmap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"testing"
)

// 2026-10-29 live, the owner's Sahulat profile: page 52 had no salutation,
// father/husband relationship or marital status on 52.1 and no permanent address
// block on 52.2, and gender had no empty "choose" entry. None of it is a change
// (the map's capture came from another profile); a real removal still is.
func TestSahulatProfileOnPage52IsNotAChange(t *testing.T) {
	s := Baseline()
	digest := func(opts ...string) string { return optionsDigestForTest(RealOptions(opts)) }
	cases := []struct {
		step     string
		controls []ObservedControl
	}{
		{"52.1", []ObservedControl{
			{ID: "P52_FULL_NAME", Kind: "text", Visible: true, Required: true},
			{ID: "P52_FATHER_HUSBAND_NAME", Kind: "text", Visible: true, Required: true},
			{ID: "P52_GENDER", Kind: "select", Visible: true, Required: true, OptionsDigest: digest("M", "F")},
		}},
		{"52.2", []ObservedControl{
			{ID: "P52_CURRENT_MAILING_ADDRESS", Kind: "text", Visible: true, Required: true},
		}},
	}
	for _, c := range cases {
		changes, err := Detect(s, Observation{Version: s.Version(), Page: "52", Step: c.step, Complete: true, Controls: c.controls})
		if err != nil {
			t.Fatal(err)
		}
		for _, ch := range changes {
			switch ch.Control {
			case "P52_SALUTATION", "P52_FATHER_HUSBAND_RELATIONSHIP", "P52_MARITAL_STATUS", "P52_GENDER",
				"P52_PERMANENT_ADDRESS", "P52_PERMANENT_CITY", "P52_PERMANENT_COUNTRY", "P52_PERMANENT_PROVINCE":
				t.Errorf("%s: profile difference reported as a change: %+v", c.step, ch)
			}
		}
	}
	// The mailing address is required on every profile: its absence still holds.
	changes, _ := Detect(s, Observation{Version: s.Version(), Page: "52", Step: "52.2", Complete: true, Controls: []ObservedControl{{ID: "P52_RESIDENT_STATUS", Kind: "select", Visible: true}}})
	found := false
	for _, ch := range changes {
		found = found || (ch.Kind == "field_removed" && ch.Control == "P52_CURRENT_MAILING_ADDRESS")
	}
	if !found {
		t.Fatalf("a real removal is no longer seen: %+v", changes)
	}
}

// optionsDigestForTest is the observer's digest (steps/cdc_observer.go).
func optionsDigestForTest(opts []string) string {
	sorted := append([]string(nil), opts...)
	sort.Strings(sorted)
	b, _ := json.Marshal(sorted)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
