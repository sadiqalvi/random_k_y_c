package cgp

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Owner, 2026-10-30: nothing is deleted from the map. A submit carries every
// name CDC has used for a field, marks fields CDC may no longer show as
// optional, and sends recorded answers to questions CDC added.
func TestSubmitCarriesTheMapsKnowledge(t *testing.T) {
	base := cdcmap.Baseline()
	s, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpRenameField, Page: "50", Key: "iban", Name: "P50_IBAN_NO"},
		{Op: cdcmap.OpMayBeAbsent, Page: "50", Key: "bank_name", Since: "2026-10-30"},
		{Op: cdcmap.OpAddField, Page: "50", Key: "P50_OPERATION", Name: "P50_OPERATION", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: "S", Step: "50.4", Since: "2026-10-30"}},
		{Op: cdcmap.OpAddField, Page: "50", Key: "P50_PURPOSE", Name: "P50_PURPOSE", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Step: "50.4", Since: "2026-10-30"}},
		{Op: cdcmap.OpAddField, Page: "50", Key: "P50_OTHER_STEP", Name: "P50_OTHER_STEP", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: "X", Step: "50.2", Since: "2026-10-30"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	page, _ := s.Page("50")
	ctx := cdcmap.WithAnswers(context.Background(), map[string]string{"P50_PURPOSE": "savings"})
	bank := page.Fields["bank_name"].Name
	spec := SubmitSpec{PageID: "50", URL: "https://example.test/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=4", Items: map[string]string{"P50_IBAN_NO": "PK00", bank: "B"}}
	addMapKnowledge(ctx, &spec, page)
	if alts := spec.ItemAlternatives["P50_IBAN_NO"]; len(alts) != 1 || alts[0] != "P50_IBAN" {
		t.Fatalf("old name not carried: %+v", spec.ItemAlternatives)
	}
	if spec.Items["P50_OPERATION"] != "S" || spec.Items["P50_PURPOSE"] != "savings" || spec.Items["P50_OTHER_STEP"] != "" {
		t.Fatalf("answers: %+v", spec.Items)
	}
	optional := map[string]bool{}
	for _, n := range spec.OptionalItems {
		optional[n] = true
	}
	if !optional[bank] || !optional["P50_OPERATION"] || !optional["P50_PURPOSE"] || optional["P50_IBAN_NO"] {
		t.Fatalf("optional items: %v", spec.OptionalItems)
	}

	// The baseline map adds nothing: submits are exactly as before.
	plain := SubmitSpec{PageID: "50", URL: spec.URL, Items: map[string]string{"P50_IBAN": "PK00"}}
	basePage, _ := base.Page("50")
	addMapKnowledge(context.Background(), &plain, basePage)
	if len(plain.Items) != 1 || plain.ItemAlternatives != nil || plain.OptionalItems != nil {
		t.Fatalf("baseline changed a submit: %+v", plain)
	}
}
