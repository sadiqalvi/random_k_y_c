package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// A Normal account's form (owner, 2026-11-12): place of birth and marital status
// are asked, the income bands are CDC's six Normal ones, and a business owner is
// asked for proof of profession (page 73). A Sahulat form is unchanged.
func TestNormalAccountForm(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()

	sahulat := formByName(t, s, a.Tenant, a.ID, "personal", "details")
	if f, ok := fieldByKey(sahulat, "place_of_birth"); !ok || !f.Hidden {
		t.Fatalf("Sahulat place of birth: %+v", f)
	}

	if err := st.SetAccountType(ctx, a.Tenant, a.ID, "NOR"); err != nil {
		t.Fatal(err)
	}
	// As CDC's page 52.1 showed them on 9899 (Normal), 2026-11-06 (normal_reads.json).
	live := map[string]cgp.PageSchemaItem{
		"P52_PLACE_OF_BIRTH": {ID: "P52_PLACE_OF_BIRTH", Visible: true, Required: true},
		"P52_MARITAL_STATUS": {ID: "P52_MARITAL_STATUS", Visible: true, Required: true},
	}
	details := hostedForm{Fields: formFieldsFor(hostedForms[0], "NOR", nil, live)}
	finishFields(hostedForms[0], "NOR", details.Fields)
	for _, key := range []string{"place_of_birth", "marital_status"} {
		if f, ok := fieldByKey(details, key); !ok || f.Hidden || !f.Required {
			t.Fatalf("Normal %s: %+v", key, f)
		}
	}
	prof := formByName(t, s, a.Tenant, a.ID, "profession", "answers")
	income, _ := fieldByKey(prof, "GrossAnnualIncome")
	if len(income.Options) != 6 || income.Options[0].Value != "J01" {
		t.Fatalf("Normal income bands: %+v", income.Options)
	}

	answers, _ := json.Marshal(map[string]any{"answers": map[string]any{"SourceOfIncome": "P003"}})
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "profession", answers); err != nil {
		t.Fatal(err)
	}
	model, err := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if model["account_type"] != "NOR" {
		t.Fatalf("account_type = %v", model["account_type"])
	}
	found := false
	for _, d := range model["required_documents"].([]map[string]any) {
		if d["kind"] == "profession_income_proof" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Normal business owner: no proof of profession in %v", model["required_documents"])
	}
}
