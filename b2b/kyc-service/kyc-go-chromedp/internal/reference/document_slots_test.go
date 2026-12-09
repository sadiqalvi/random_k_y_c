package reference

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Phase A3 (owner, 2026-11-30): Predict reads the one rule source (page 56 in the
// map). It must give what the hand-written rules gave, for every answer.
func TestPredictParity(t *testing.T) {
	occs := append([]string{"", " ", "P999"}, OccFundProvider...)
	occs = append(occs, OccEmployer...)
	occs = append(occs, OccBusiness...)
	n := 0
	for _, at := range []string{"", "ASN", "NOR"} {
		for _, occ := range occs {
			for _, other := range []string{"", "Rent"} {
				for _, zakat := range []string{"", "5", "6", "7"} {
					for _, fatca := range []bool{false, true} {
						for _, owner := range []string{"", "Self", MobileBusiness, "Father"} {
							for _, fp := range []string{"", "Father"} {
								a := PredictAnswers{AccountType: at, Occupation: occ, OtherSource: other, Zakat: zakat, Fatca: fatca, MobileOwner: owner, FundProvider: fp}
								if got, want := Predict(a), legacyPredict(a); !reflect.DeepEqual(got, want) {
									t.Fatalf("%+v: Predict %v, hand rules %v", a, got, want)
								}
								n++
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d answer sets equal", n)
}

// Every conditional required row of page 56 has its rule as answers, every slot
// a label, and a condition key is one the form or the mobile owner gives.
func TestDocumentRulesAreComplete(t *testing.T) {
	p, _ := cdcmap.Baseline().Page("56")
	for page, r := range p.Documents {
		if r.Label == "" {
			t.Errorf("page %s (%s) has no label", page, r.Kind)
		}
		for _, acct := range []string{"ASN", "NOR"} {
			if r.ForAccount(acct) == cdcmap.DocumentRequired && r.When != "" && len(r.RequiredWhen) == 0 && r.Ask == "" {
				t.Errorf("page %s (%s): %q has no required_when", page, r.Kind, r.When)
			}
		}
	}
	for _, k := range DocumentConditionKeys() {
		if !strings.HasPrefix(k, "profession.answers.") && !strings.HasPrefix(k, "zakat.answers.") && !strings.HasPrefix(k, "fatca.answers.") && !strings.HasPrefix(k, "nominee.answers.") && k != "mobile_owner.belongs_to" {
			t.Errorf("condition key %q is not an answer the pages give", k)
		}
	}
	// Optional slots are offered on both types (owner, 2026-11-30, Q5).
	for _, acct := range []string{"ASN", "NOR"} {
		var optional []string
		for _, s := range DocumentRules(acct) {
			if s.Optional && !s.RequiredFor(nil) {
				optional = append(optional, s.Kind)
			}
		}
		for _, want := range []string{"mailing_address_proof", "permanent_address_proof", "other1", "other5"} {
			if !strings.Contains(strings.Join(optional, ","), want) {
				t.Errorf("%s: %s not offered as optional (%v)", acct, want, optional)
			}
		}
	}
}

func TestDocumentAnswersFlatten(t *testing.T) {
	d := map[string][]byte{
		"zakat":            []byte(`{"answers":{"Status":"6"}}`),
		"fatca":            []byte(`{"answers":{"IsUSAPerson":true}}`),
		"nominee":          []byte(`{"answers":{"Name":" A "}}`),
		"identity_details": []byte(`{"belongs_to":"Business"}`),
	}
	raw := map[string]json.RawMessage{}
	for k, v := range d {
		raw[k] = v
	}
	got := DocumentAnswers(raw)
	for k, want := range map[string]string{"zakat.answers.Status": "6", "fatca.answers.IsUSAPerson": "true", "nominee.answers.Name": "A", "mobile_owner.belongs_to": "Business"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	kinds := RequiredDocumentKinds("ASN", got)
	if strings.Join(kinds, ",") != "business_pmd_letter,cnic_back,cnic_front,fatca_w9,nominee_cnic_back,nominee_cnic_front,signature,zakat_cz50" {
		t.Errorf("required: %v", kinds)
	}
}
