package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// The form-first merge (overhaul 4.3, refined at Gate 6): NADRA's prefill arrives
// after the person typed answers. An editable answer is kept untouched; a locked
// box shows NADRA's value, the earlier typed one as a note; kyc_drafts is never
// written by the prefill.
func TestNADRAPrefillMerge(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	typed := `{"details":{"full_name":"MY TYPD NAME","father_husband_name":"MY FATHER","place_of_birth":"KARACHI"}}`
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(typed)); err != nil {
		t.Fatal(err)
	}
	st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"nadra": map[string]any{
		"personal": map[string]any{"P52_FULL_NAME": "MY TYPED NAME", "P52_FATHER_HUSBAND_NAME": "My Father", "P52_DATE_OF_BIRTH": "01/02/2000", "P52_PLACE_OF_BIRTH": "LAHORE"},
		"readonly": map[string]any{"P52_FULL_NAME": true, "P52_FATHER_HUSBAND_NAME": true, "P52_DATE_OF_BIRTH": true}}})
	model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	got := map[string]hostedField{}
	for _, f := range model["forms"].([]hostedForm)[0].Fields {
		got[f.Key] = f
	}
	// Locked, typed differently: NADRA's value in the box, the typo as the note.
	if f := got["full_name"]; f.Value != "MY TYPED NAME" || f.DraftValue != "MY TYPD NAME" || !f.Readonly || !f.CDCLocked {
		t.Fatalf("locked name: %+v", f)
	}
	// Locked, the same answer in other case: no note.
	if f := got["father_husband_name"]; f.Value != "My Father" || f.DraftValue != nil || !f.CDCLocked {
		t.Fatalf("same answer: %+v", f)
	}
	// Locked, not typed: NADRA's value.
	if f := got["date_of_birth"]; f.Value != "2000-02-01" || !f.CDCLocked || f.DraftValue != nil {
		t.Fatalf("empty locked field: %+v", f)
	}
	// Not locked, typed: the typed answer stays, whatever NADRA says (form-first).
	if f := got["place_of_birth"]; f.Value != "KARACHI" || f.CDCLocked || f.DraftValue != nil {
		t.Fatalf("editable field: %+v", f)
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	if string(d.Sections["personal"]) != typed {
		t.Fatalf("kyc_drafts changed by the prefill: %s", d.Sections["personal"])
	}
}

// An item CDC's own page draws read-only: CDC's value in the box, the typed one as
// the note. An editable item CDC fills keeps the typed answer.
func TestLiveItemMerge(t *testing.T) {
	fields := formFields(hostedForms[0], map[string]any{"father_husband_name": "TYPED"},
		map[string]cgp.PageSchemaItem{"P52_FATHER_HUSBAND_NAME": {Visible: true, Readonly: true, Value: "CDC VALUE"}})
	if len(fields) != 1 || fields[0].Value != "CDC VALUE" || fields[0].DraftValue != "TYPED" || !fields[0].Readonly {
		t.Fatalf("live lock: %+v", fields)
	}
	fields = formFields(hostedForms[0], map[string]any{"father_husband_name": "TYPED"},
		map[string]cgp.PageSchemaItem{"P52_FATHER_HUSBAND_NAME": {Visible: true, Value: "CDC VALUE"}})
	if len(fields) != 1 || fields[0].Value != "TYPED" || fields[0].DraftValue != nil {
		t.Fatalf("editable live item: %+v", fields)
	}
	fields = formFields(hostedForms[0], map[string]any{},
		map[string]cgp.PageSchemaItem{"P52_FATHER_HUSBAND_NAME": {Visible: true, Readonly: true, Value: "CDC VALUE"}})
	if len(fields) != 1 || fields[0].Value != "CDC VALUE" {
		t.Fatalf("empty field takes CDC's: %+v", fields)
	}
}

func TestMergeCDCValueRules(t *testing.T) {
	cases := []struct {
		typed, cdc        any
		locked            bool
		value, draftValue any
	}{
		{nil, "N", false, "N", nil},      // editable, empty: CDC's
		{"T", "N", false, "T", nil},      // editable, typed: kept
		{"  ", "N", true, "N", nil},      // locked, blank typed: CDC's
		{"T", "N", true, "N", "T"},       // locked, typed differently: CDC's, the typo as the note
		{"t", "T", true, "T", nil},       // locked, same answer: no note
		{"T", "", true, "T", nil},        // locked but CDC empty: what was typed
		{true, false, true, false, true}, // a locked yes/no
	}
	for i, c := range cases {
		f := hostedField{Value: c.typed}
		mergeCDCValue(&f, c.cdc, c.locked)
		if f.Value != c.value || f.DraftValue != c.draftValue || f.CDCLocked != c.locked {
			t.Errorf("case %d: %+v", i, f)
		}
	}
}
