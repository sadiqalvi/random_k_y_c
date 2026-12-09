package reference

import "sort"

// legacyPredict is Predict as it was written by hand before Phase A3 (2026-11-30),
// kept for TestPredictParity.
func legacyPredict(a PredictAnswers) []string {
	at := trimSpace(a.AccountType)
	occ := trimSpace(a.Occupation)
	if at == "" {
		return nil
	}
	kinds := map[string]bool{"cnic_front": true, "cnic_back": true, "signature": true}
	switch a.Zakat {
	case "6":
		kinds["zakat_cz50"] = true
	case "7":
		kinds["zakat_declaration"] = true
	}
	if a.Fatca {
		kinds["fatca_w9"] = true
	}
	if at == "NOR" && occ != "" {
		if !inSet(OccFundProvider, occ) || trimSpace(a.OtherSource) != "" {
			kinds["profession_income_proof"] = true
		}
	}
	if at == "NOR" && occ == OccRetired {
		kinds["retirement_proof"] = true
	}
	if trimSpace(a.MobileOwner) == MobileBusiness {
		kinds["business_pmd_letter"] = true
	}
	for _, d := range namedDocsFor(at, occ, a.FundProvider) {
		if d.Slot != "" {
			kinds[d.Slot] = true
		}
	}
	out := make([]string, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

