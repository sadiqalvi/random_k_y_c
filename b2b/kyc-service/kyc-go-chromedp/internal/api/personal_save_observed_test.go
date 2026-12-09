package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Application 10bcfca1, 2026-11-21: "Save and continue" on Personal information
// was refused with 422 every time. CDC's own page 52.1 for this Sahulat account
// (read 2026-11-21 18:06 PKT) has 11 items and no Salutation or Father/Husband
// Relationship. The secure frame sends every key of the public form (built from
// the static specs), "" for a question it does not show; the save is checked
// against the form built from CDC's page. The names and dates here are synthetic.
func TestPersonalSaveWithCDCsOwnPage(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", AccountType: "ASN", Status: "IN_PROGRESS"})
	_ = st.UpdateProgress(ctx, "t1", a.ID, "personal:prefilled:ASN")
	opt := func(pairs ...string) []cgp.PageSchemaOption {
		out := []cgp.PageSchemaOption{}
		for i := 0; i+1 < len(pairs); i += 2 {
			out = append(out, cgp.PageSchemaOption{Code: pairs[i], Label: pairs[i+1]})
		}
		return out
	}
	page := []cgp.PageSchemaItem{
		{ID: "P52_FULL_NAME", Kind: "text", Label: "Full Name of Applicant", Value: "SYNTHETIC NAME", Visible: true, Required: true},
		{ID: "P52_FATHER_HUSBAND_NAME", Kind: "text", Label: "Father's/Husband's Name", Value: "SYNTHETIC FATHER", Visible: true, Required: true},
		{ID: "P52_UIN_DOC_TYPE", Kind: "select", Label: "Identification Document Type", Value: "smartid", Visible: true, Required: true, Options: opt("smartid", "SNIC", "idcard", "CNIC")},
		{ID: "P52_UIN", Kind: "text", Label: "CNIC", Value: "4210100000011", Visible: true, Readonly: true, Required: true},
		{ID: "P52_UIN_DATE_OF_ISSUANCE", Kind: "text", Label: "Date of Issuance", Value: "01/01/2018", Visible: true, Required: true},
		{ID: "P52_UIN_DATE_OF_EXPIRY", Kind: "text", Label: "Date of Expiry", Value: "01/01/2028", Visible: true, Required: true},
		{ID: "P52_UIN_LIFETIME", Kind: "checkbox", Label: "Lifetime", Visible: true, Options: opt("Y", "Lifetime")},
		{ID: "P52_COUNTRY_OF_BIRTH", Kind: "select", Label: "Country of Birth", Value: "PAK", Visible: true, Required: true, Options: opt("PAK", "PAKISTAN", "AF", "AFGHANISTAN")},
		{ID: "P52_DATE_OF_BIRTH", Kind: "text", Label: "Date of Birth", Value: "01/01/2001", Visible: true, Required: true},
		{ID: "P52_GENDER", Kind: "select", Label: "Gender", Value: "M", Visible: true, Required: true, Options: opt("M", "MALE", "F", "FEMALE")},
		{ID: "P52_PLACE_OF_BIRTH", Kind: "text", Label: "Place of Birth", Required: true},
	}
	raw, _ := json.Marshal(map[string]any{"ok": true, "sub_step": "form_pages", "reader": 2, "pages": map[string]any{"52.1": page}})
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "schema"})
	_ = st.SetJobResult(ctx, j.ID, string(raw))
	_ = st.CompleteJob(ctx, j.ID)

	// What the hosted page sends: each field of its form, CDC's value for a locked one,
	// the person's answer (here: the value shown) for the rest. (The secure frame also
	// sent "" or null for every key of its public form until Step 2b, 2026-12-08.)
	model, err := s.hostedFormModel(ctx, "t1", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]json.RawMessage{}
	for _, form := range model["forms"].([]hostedForm) {
		if form.Section != "personal" || form.Group != "details" {
			continue
		}
		for _, f := range form.Fields {
			v := f.Value
			if f.Kind == "checkbox" || f.Kind == "boolean" {
				if v == nil {
					v = false
				}
			} else if v == nil {
				v = ""
			}
			values[f.Key] = rawValue(v)
		}
	}
	values["cnic_doc_type"] = rawValue("idcard") // the person chose CNIC, as in the screenshot
	if err := s.saveHostedForm(ctx, "t1", a.ID, "personal", "details", values, ""); err != nil {
		private := map[string]bool{}
		for _, form := range model["forms"].([]hostedForm) {
			if form.Section == "personal" && form.Group == "details" {
				for _, f := range form.Fields {
					private[f.Key] = true
				}
			}
		}
		extra := []string{}
		for k := range values {
			if !private[k] {
				extra = append(extra, k)
			}
		}
		t.Fatalf("the personal details of this account cannot be saved: %v (keys sent that CDC's page does not have: %v)", err, extra)
	}
	// Still refused: a real answer to a question CDC's page does not have, and a
	// key that is on no form.
	for key, v := range map[string]any{"salutation": "Mr", "not_a_question": ""} {
		bad := map[string]json.RawMessage{}
		for k, x := range values {
			bad[k] = x
		}
		bad[key] = rawValue(v)
		if err := s.saveHostedForm(ctx, "t1", a.ID, "personal", "details", bad, ""); err == nil {
			t.Fatalf("%s=%v was accepted", key, v)
		}
	}
	// H43 (2026-11-22): a refusal names its questions, as keys and fixed words.
	for _, tc := range []struct{ key, value, state string }{
		{"gender", "", "missing"},
		{"gender", "X", "not_a_choice"},
	} {
		bad := map[string]json.RawMessage{}
		for k, x := range values {
			bad[k] = x
		}
		bad[tc.key] = rawValue(tc.value)
		err := s.saveHostedForm(ctx, "t1", a.ID, "personal", "details", bad, "")
		var refusal *formRefusal
		if !errors.As(err, &refusal) || len(refusal.Fields) != 1 || refusal.Fields[0] != (fieldRefusal{Key: tc.key, State: tc.state}) {
			t.Fatalf("%s=%q: %v %+v, want %s %s", tc.key, tc.value, err, refusal, tc.key, tc.state)
		}
	}
}
