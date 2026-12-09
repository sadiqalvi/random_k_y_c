package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func baseline() Definition {
	return Definition{AccountType: "ASN", Rules: []Rule{{ID: "personal-next", Page: "personal", Selector: "#btn_Next", Success: "profession"}}}
}

// Thirty independent fixture variants include a plausible but wrong control.
// The verifier simulates the portal's actual transition, not selector presence.
func TestThirtySelectorMutations(t *testing.T) {
	for i := 0; i < 30; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			base := baseline()
			correct := fmt.Sprintf("Proceed_%d", i)
			evidence := Evidence{base.Version(), "personal-next", []string{"Cancel", correct}}
			verify := func(d Definition) error {
				if d.Rules[0].Selector != "#"+correct || d.Rules[0].Success != "profession" {
					return errors.New("did not advance to profession")
				}
				return nil
			}
			bad, _ := json.Marshal(Patch{base.Version(), "personal-next", "#Cancel"})
			if _, err := Candidate(base, evidence, bad, verify); err == nil {
				t.Fatal("wrong control passed")
			}
			good, _ := json.Marshal(Patch{base.Version(), "personal-next", "#" + correct})
			fixed, err := Candidate(base, evidence, good, verify)
			if err != nil {
				t.Fatal(err)
			}
			if fixed.Version() == base.Version() || base.Rules[0].Selector != "#btn_Next" {
				t.Fatal("version isolation broken")
			}
		})
	}
}
func TestRejectUnsafePatches(t *testing.T) {
	d := baseline()
	e := Evidence{d.Version(), "personal-next", []string{"Proceed"}}
	for _, raw := range []string{
		`{"base_version":"stale","rule_id":"personal-next","selector":"#Proceed"}`,
		fmt.Sprintf(`{"base_version":%q,"rule_id":"personal-next","selector":"#Proceed","account_type":"NOR"}`, d.Version()),
		fmt.Sprintf(`{"base_version":%q,"rule_id":"personal-next","selector":"#Proceed","success":"skip_verification"}`, d.Version()),
		fmt.Sprintf(`{"base_version":%q,"rule_id":"personal-next","selector":"javascript:alert(1)"}`, d.Version()),
	} {
		if _, err := Candidate(d, e, []byte(raw), func(Definition) error { return nil }); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
