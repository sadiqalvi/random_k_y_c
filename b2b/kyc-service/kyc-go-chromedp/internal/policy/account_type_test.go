package policy

import "testing"

func TestAccountTypePayload(t *testing.T) {
	for _, raw := range []string{`{"account_type":"BUS"}`, `{"answers":{"AccountType":"X"}}`, `{"P113_ACCOUNT_TYPE":"CORP"}`, `{"account_type":null}`} {
		if CheckPayload([]byte(raw)) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"account_type":"ASN"}`, `{"answers":{"AccountType":"ASN"}}`, `{"account_type":"NOR"}`, `{"personal":{"account_type":"normal"}}`, `{"P113_ACCOUNT_TYPE":"NOR"}`} {
		if err := CheckPayload([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

func TestNormalizeAndOf(t *testing.T) {
	for in, want := range map[string]string{"": "", "asn": "ASN", "Sahulat": "ASN", "NOR": "NOR", " normal ": "NOR"} {
		if got, err := Normalize(in); err != nil || got != want {
			t.Fatalf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if Of("") != Sahulat || Of("NOR") != Normal || Of("junk") != Sahulat {
		t.Fatal("Of: wrong default")
	}
	if Label("NOR") != "Normal" || Label("") != "Sahulat" {
		t.Fatal("Label")
	}
}
