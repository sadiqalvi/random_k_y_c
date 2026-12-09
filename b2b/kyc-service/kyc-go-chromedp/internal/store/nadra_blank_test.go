package store

import "testing"

// An empty NADRA read (before CDC verified the CNIC) is not cached and does not
// block the real read; a real read stays write-once.
func TestNadraBlankReadDoesNotStick(t *testing.T) {
	blank := map[string]any{"account_type": "ASN", "full_name": "", "personal": map[string]any{"P52_FULL_NAME": "", "P52_COUNTRY_OF_BIRTH": "PAK"}}
	real := map[string]any{"account_type": "ASN", "full_name": "A B", "personal": map[string]any{"P52_FULL_NAME": "A B"}}
	other := map[string]any{"account_type": "ASN", "full_name": "C D"}
	facts := MergePortalFacts(nil, map[string]any{"nadra": blank})
	if _, ok := NadraCacheUsable(facts, "ASN"); ok {
		t.Fatal("blank NADRA used as cache")
	}
	facts = MergePortalFacts(map[string]any{"nadra": blank}, map[string]any{"nadra": real})
	if got, ok := NadraCacheUsable(facts, "ASN"); !ok || got["full_name"] != "A B" {
		t.Fatalf("real read must replace a blank one: %v", got)
	}
	facts = MergePortalFacts(facts, map[string]any{"nadra": other})
	if got, _ := NadraCacheUsable(facts, "ASN"); got["full_name"] != "A B" {
		t.Fatal("a real NADRA read stays write-once")
	}
}
