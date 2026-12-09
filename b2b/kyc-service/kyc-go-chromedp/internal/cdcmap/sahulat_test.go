package cdcmap

import (
	"encoding/json"
	"os"
	"testing"
)

// Known-issues #432 (2026-11-20): Sahulat page 50 sub-steps 1 to 3 are in the map
// from the daily walk's readings, as presence only. The readings as CDC drew them
// (their own flags) are no change; a Sahulat 50.3 with no mobile box (no CDC
// account type) holds nobody; the mobile's Belongs To drawn on a Sahulat page (CDC
// may bring it back, owner) is reported and holds nobody; on Normal it is known.
//
// 2026-11-20 15:49 PKT: the first version compared the map with the same file it
// was built from, so it passed while every real reading was "required_changed"
// and held page 50. The readings here keep the flags CDC drew.
func TestSahulatPage50IsMappedAndBelongsToIsReported(t *testing.T) {
	s := Baseline()
	var reads struct {
		Steps map[string][]ObservedControl `json:"steps"`
	}
	raw, err := os.ReadFile("sahulat_reads.json")
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(raw, &reads)
	required := 0
	for _, step := range []string{"50.1", "50.2", "50.3"} {
		if len(reads.Steps[step]) == 0 {
			t.Fatalf("no Sahulat reading for %s", step)
		}
		for _, c := range reads.Steps[step] {
			if c.Required && c.Visible {
				required++
			}
		}
		o := Observation{Version: s.Version(), Page: "50", Step: step, AccountType: "ASN", Complete: true, Controls: reads.Steps[step]}
		if changes, err := Detect(s, o); err != nil || len(changes) != 0 {
			t.Fatalf("%s as the walk read it: %v %v", step, changes, err)
		}
	}
	if required == 0 {
		t.Fatal("the readings lost CDC's own required flags; the test would prove nothing")
	}
	// No mobile box (a profile with no CDC account type): nobody is held.
	without := []ObservedControl{}
	for _, c := range reads.Steps["50.3"] {
		if c.ID != "P50_MOBILE_NUMBER" {
			without = append(without, c)
		}
	}
	o := Observation{Version: s.Version(), Page: "50", Step: "50.3", AccountType: "ASN", Complete: true, Controls: without}
	if changes, _ := Detect(s, o); AnyBlocking(changes) {
		t.Fatalf("a Sahulat 50.3 without the mobile box held the page: %v", changes)
	}
	with := append(append([]ObservedControl{}, reads.Steps["50.3"]...), ObservedControl{ID: "P50_BELONG_TO", Kind: "select-one", Visible: true, Required: true})
	o = Observation{Version: s.Version(), Page: "50", Step: "50.3", AccountType: "ASN", Complete: true, Controls: with}
	changes, err := Detect(s, o)
	if err != nil || len(changes) != 1 || changes[0].Kind != "normal_field_on_sahulat" || changes[0].Control != "P50_BELONG_TO" {
		t.Fatalf("Belongs To on Sahulat: %v %v", changes, err)
	}
	if AnyBlocking(changes) {
		t.Fatal("Belongs To on Sahulat must not hold anyone: pyPSX fills it on either type")
	}
	o.AccountType = AccountNormal
	changes, _ = Detect(s, o)
	for _, c := range changes {
		if c.Control == "P50_BELONG_TO" {
			t.Fatalf("Belongs To on Normal is known: %v", changes)
		}
	}
}
