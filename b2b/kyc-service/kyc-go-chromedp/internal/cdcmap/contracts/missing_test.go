package contracts

import (
	"reflect"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func TestExpectedProofItems(t *testing.T) {
	s := Baseline()
	cases := []struct {
		step, account string
		want          []string
	}{
		{"50.1", "ASN", []string{"P50_ACC_TYPE_CODE"}},
		{"50.1", "NOR", []string{"P50_ACC_TYPE_CODE", "P50_BIO_CHECK_NADRA_TABLE", "P50_NADRA_VERIFIED_1"}},
		{"50.2", "", []string{"P50_EMAIL_VERIFIED"}},
		{"50.3", "NOR", []string{"P50_PMD_VERIFIED"}},
		{"50.4", "ASN", []string{"P50_RAAST_CHECK"}},
		{"50.4", "NOR", []string{"P50_RAAST_CHECK"}},
	}
	for _, c := range cases {
		if got := s.ExpectedItems("50", c.step, c.account); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s: %v, want %v", c.step, c.account, got, c.want)
		}
	}
}

func TestMissingProofItems(t *testing.T) {
	s := Baseline()
	reading := func(ids ...string) cdcmap.Observation {
		o := cdcmap.Observation{Page: "50", Step: "50.4", Complete: true}
		for _, id := range ids {
			o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: id, Kind: "hidden"})
		}
		return o
	}
	if got := s.MissingProofItems(reading("P50_IBAN", "P50_RAAST_CHECK")); len(got) != 0 {
		t.Fatalf("flag drawn: %v", got)
	}
	if got := s.MissingProofItems(reading("P50_IBAN")); !reflect.DeepEqual(got, []string{"P50_RAAST_CHECK"}) {
		t.Fatalf("flag gone: %v", got)
	}
	for name, o := range map[string]cdcmap.Observation{
		"partial":       {Page: "50", Step: "50.4"},
		"submitted":     {Page: "50", Step: "50.4", Complete: true, Submitted: true},
		"after a press": {Page: "50", Step: "50.4", Complete: true, After: cdcmap.AfterProceed},
		"no step":       {Page: "50", Complete: true},
	} {
		if got := s.MissingProofItems(o); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}
