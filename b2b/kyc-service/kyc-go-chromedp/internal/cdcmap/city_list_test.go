package cdcmap

import (
	"strings"
	"testing"
)

// known-issues #556: CDC wrote Tandlianwala's city code as 401, 0401 or both on
// 2026-12-08, 12-19 and 12-22, and page 52 was held for every applicant.
func TestCityListChangeHoldsNobody(t *testing.T) {
	s := Baseline()
	city := func(account, digest string) []Change {
		t.Helper()
		o := reading(s, "52", "52.2", "P52_CURRENT_MAILING_CITY:select:v:r")
		o.Complete, o.AccountType = false, account
		o.Controls[0].OptionsDigest = digest
		got, err := Detect(s, o)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, account := range []string{"ASN", "NOR"} {
		for _, known := range []string{
			"8a51950c6d1678ceab52a9602e8764d202c66628327f3b87cd8215a6e673afe7", // captured: 401
			"95ffad4cb0444503714bb4c2a5f8566dffdbb1fba0a57174b0363784def95b86", // 0401
			"4935fd03124872fa168e7c906e3e50ed31868f27720dbc03bec857e7c28969be", // both
		} {
			if got := city(account, known); len(got) != 0 {
				t.Errorf("%s: a list CDC has shown (%s) is a change: %v", account, known[:4], got)
			}
		}
	}
	// A list never seen is still reported, and holds nobody.
	got := city("ASN", strings.Repeat("a", 64))
	if len(got) != 1 || got[0].Kind != "options_changed" || AnyBlocking(got) {
		t.Fatalf("a new city list: %v, blocking %v", got, AnyBlocking(got))
	}
	// Only the city lists, and only their choices.
	for _, c := range []Change{{Kind: "options_changed", Control: "P54_ZAKAT_STATUS"}, {Kind: "field_removed", Control: "P52_CURRENT_MAILING_CITY"}, {Kind: "required_changed", Control: "P52_CURRENT_MAILING_CITY"}} {
		if !AnyBlocking(append(got, c)) {
			t.Errorf("%+v no longer holds its page", c)
		}
	}
}
