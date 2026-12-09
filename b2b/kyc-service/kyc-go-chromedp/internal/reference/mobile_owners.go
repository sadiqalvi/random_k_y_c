package reference

// Mobile owners — port of reference/mobile_owners.py.

const (
	MobileSelf     = "Self"
	MobileBusiness = "Business"
)

// FamilyBelongsTo are close-family P50_BELONG_TO values.
var FamilyBelongsTo = []string{"Father", "Husband", "Mother", "Son", "Daughter"}

// IsFamily reports whether mobile_owner is a close family member's number.
func IsFamily(mobileOwner string) bool {
	return inSet(FamilyBelongsTo, trimSpace(mobileOwner))
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}
