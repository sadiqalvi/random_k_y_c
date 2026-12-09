package reference

import "testing"

func TestLoad_BothAccountTypes(t *testing.T) {
	for _, at := range []string{AccountASN, AccountNOR} {
		s, err := Load(at)
		if err != nil {
			t.Fatalf("load %s: %v", at, err)
		}
		if len(s.Pages) == 0 {
			t.Fatalf("%s: no pages", at)
		}
	}
}

func TestField_Behaviour(t *testing.T) {
	s, _ := Load(AccountASN)
	p52 := s.Pages["52.1"]
	// Marital status is NADRA-owned => read-only (auto-filled/locked) on ASN.
	if f, ok := p52["P52_MARITAL_STATUS"]; !ok {
		t.Fatal("P52_MARITAL_STATUS missing")
	} else if !f.ReadOnly || f.Behaviour() != "auto-filled (locked)" {
		t.Errorf("marital status should be locked, got readonly=%v behaviour=%q", f.ReadOnly, f.Behaviour())
	}
	// Gender is a dropdown.
	if f := p52["P52_GENDER"]; !f.IsDropdown() || f.Behaviour() != "dropdown" {
		t.Errorf("gender should be a dropdown, got %q", f.Behaviour())
	}
	// Full name is free text.
	if f := p52["P52_FULL_NAME"]; f.IsDropdown() || f.Behaviour() != "free text" {
		t.Errorf("full name should be free text, got %q", f.Behaviour())
	}
}

func TestConditionals_Present(t *testing.T) {
	s, _ := Load(AccountASN)
	if len(s.ZakatConditionals) == 0 || len(s.OccupationConditionals) == 0 || len(s.FatcaConditionals) == 0 {
		t.Fatal("expected zakat/occupation/fatca conditionals to be populated")
	}
	// Zakat status 6 reveals the declaration date; 5 does not.
	if got := s.ZakatConditionals["6"].VisibleFields; !contains(got, "P54_ZAKAT_DECLARATION_DATE") {
		t.Errorf("zakat 6 should reveal the declaration date, got %v", got)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
