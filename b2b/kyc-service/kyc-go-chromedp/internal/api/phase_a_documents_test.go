package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Phase A3 (owner, 2026-11-30, Q5, partner report #7): the forms model gives every
// document slot, required and optional, with its rule as data, from page 56 in
// the CDC map; the canonical journey gives the same slots.
func TestFormsModelGivesDocumentSlots(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	slots := func() map[string]map[string]any {
		t.Helper()
		model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
		if e != nil {
			t.Fatal(e)
		}
		out := map[string]map[string]any{}
		for _, r := range model["document_slots"].([]map[string]any) {
			out[r["kind"].(string)] = r
		}
		if _, ok := model["document_answers"].(map[string]string)["zakat.answers.Status"]; !ok {
			t.Fatalf("document_answers lacks the zakat status: %v", model["document_answers"])
		}
		return out
	}
	got := slots()
	for _, k := range []string{"cnic_front", "cnic_back", "signature"} {
		if got[k]["required"] != true || got[k]["always"] != true {
			t.Errorf("%s not always required: %v", k, got[k])
		}
	}
	for _, k := range []string{"mailing_address_proof", "permanent_address_proof", "other1", "other2", "other3", "other4", "other5"} {
		if got[k]["required"] != false || got[k]["optional"] != true || got[k]["label"] == "" {
			t.Errorf("%s not offered as optional: %v", k, got[k])
		}
	}
	z := got["zakat_cz50"]
	if z["required"] != false || z["required_when"] == nil {
		t.Fatalf("zakat CZ-50 before the answer: %v", z)
	}
	raw, _ := json.Marshal(z["required_when"])
	if !strings.Contains(string(raw), `"key":"zakat.answers.Status","in":["6"]`) {
		t.Fatalf("zakat rule: %s", raw)
	}
	if w := call("save_form", `{"section":"zakat","group":"answers","fields":{"Status":"6","DeclarationDate":"01/01/2026"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if got = slots(); got["zakat_cz50"]["required"] != true || got["zakat_cz50"]["label"] != "Zakat declaration (CZ-50 form)" {
		t.Fatalf("zakat 6 saved: %v", got["zakat_cz50"])
	}
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	j := s.evaluateNow(ctx, app)
	var cz, other bool
	for _, d := range j.DocumentSlots {
		cz = cz || d.Kind == "zakat_cz50" && d.Required
		other = other || d.Kind == "other5" && d.Optional && !d.Required
	}
	if !cz || !other {
		t.Fatalf("canonical document_slots: cz50 required %v, other5 optional %v", cz, other)
	}
}
