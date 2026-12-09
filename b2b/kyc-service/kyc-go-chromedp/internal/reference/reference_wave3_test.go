package reference

import "testing"

func TestFieldRules_ASN(t *testing.T) {
	rules, err := FieldRules(AccountASN)
	if err != nil {
		t.Fatal(err)
	}
	if rules["account_type"] != AccountASN {
		t.Fatalf("%v", rules["account_type"])
	}
	always, _ := rules["always"].([]string)
	if len(always) == 0 {
		t.Fatal("expected always-required fields")
	}
}

func TestPredict_Basics(t *testing.T) {
	kinds := Predict(PredictAnswers{AccountType: "ASN"})
	if len(kinds) != 3 {
		t.Fatalf("ASN baseline = %v", kinds)
	}
	kinds = Predict(PredictAnswers{AccountType: "NOR", Occupation: OccRetired, Zakat: "6", Fatca: true, MobileOwner: MobileBusiness})
	joined := stringsJoin(kinds)
	for _, want := range []string{"retirement_proof", "zakat_cz50", "fatca_w9", "business_pmd_letter"} {
		if !containsStr(kinds, want) {
			t.Errorf("missing %s in %s", want, joined)
		}
	}
}

func TestDeclarations_Applies(t *testing.T) {
	doc, err := RenderDeclaration(DeclSourceOfIncome, map[string]any{
		"source_of_income": OccStudent, "full_name": "Ada", "cnic": "1",
		"father_husband_relationship": "FATHER", "gender": "F", "father_husband_name": "X",
		"fund_provider": "FATHER",
	}, "NOR")
	if err != nil || doc == nil {
		t.Fatalf("err=%v doc=%v", err, doc)
	}
	if doc["complete"] != true {
		t.Fatalf("missing=%v", doc["missing"])
	}
}

func TestLoadCatalog(t *testing.T) {
	b, err := LoadCatalog("gender")
	if err != nil || len(b) == 0 {
		t.Fatalf("err=%v len=%d", err, len(b))
	}
}

func stringsJoin(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

func containsStr(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
