package reference

import "testing"

// Page 56 as read on 9899 and 2009 in Stage 1 (owner, 2026-12-03, ERRATA L15, L20, L29):
// Retired needs 74 and not 73; student, household and housewife need no 73 (with or
// without a fund provider); a Sahulat account never lists 73 or 74; a business SIM needs
// its letter (75) on both types, and a person's own SIM does not.
func TestStage1DocumentRules(t *testing.T) {
	req := func(at, kind string, answers map[string]string) bool {
		for _, s := range DocumentRules(at) {
			if s.Kind == kind {
				return s.RequiredFor(answers)
			}
		}
		return false
	}
	occ := func(code, fund string) map[string]string {
		return map[string]string{"profession.answers.SourceOfIncome": code, "profession.answers.FundProvider": fund}
	}
	if !req("NOR", "retirement_proof", occ(OccRetired, "")) || req("NOR", "profession_income_proof", occ(OccRetired, "")) {
		t.Fatal("L15: Retired -> 74 required, 73 off")
	}
	for _, code := range []string{"P015", "P005", "P006"} {
		for _, fund := range []string{"", "Father"} {
			if req("NOR", "profession_income_proof", occ(code, fund)) || req("NOR", "retirement_proof", occ(code, fund)) {
				t.Fatalf("L15: %s (fund provider %q) -> no 73, no 74", code, fund)
			}
		}
	}
	if !req("NOR", "profession_income_proof", occ("P001", "")) {
		t.Fatal("an earning occupation on Normal needs 73")
	}
	for _, code := range []string{OccRetired, "P015", "P001"} {
		if req("ASN", "profession_income_proof", occ(code, "")) || req("ASN", "retirement_proof", occ(code, "")) {
			t.Fatalf("L20: Sahulat %s lists no 73 or 74", code)
		}
	}
	for _, at := range []string{"ASN", "NOR"} {
		if !req(at, "business_pmd_letter", map[string]string{"mobile_owner.belongs_to": MobileBusiness}) || req(at, "business_pmd_letter", map[string]string{"mobile_owner.belongs_to": "Self"}) {
			t.Fatalf("L29: %s business SIM -> 75", at)
		}
	}
}
