package reference

// Occupations — port of reference/occupations.py.

var (
	// OccFundProvider: student, housewife, household, retired.
	OccFundProvider = []string{"P015", "P006", "P005", "P013"}
	// OccShowsFundProvider: fund-provider group minus RETIRED.
	OccShowsFundProvider = []string{"P015", "P006", "P005"}
	// OccEmployer: service, business exec, govt/public, professional.
	OccEmployer = []string{"P014", "P003", "P019", "P012"}
	// OccBusiness: business, industrialist, agriculturist.
	OccBusiness = []string{"P002", "P007", "P001"}
	OccRetired  = "P013"
	OccStudent  = "P015"
)

// OccupationGroups returns the groups as JSON-stable sorted lists.
func OccupationGroups() map[string][]string {
	return map[string][]string{
		"fund_provider":       append([]string{}, OccFundProvider...),
		"shows_fund_provider": append([]string{}, OccShowsFundProvider...),
		"employer":            append([]string{}, OccEmployer...),
		"business":            append([]string{}, OccBusiness...),
	}
}

func inSet(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
