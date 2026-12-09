package cgp

import (
	"context"
	"testing"
)

func TestYesNo(t *testing.T) {
	yes, no := true, false
	if YesNo(nil) != "" {
		t.Error("nil must be \"\" (unknown → dropped)")
	}
	if YesNo(&yes) != "Y" || YesNo(&no) != "N" {
		t.Error("true→Y, false→N")
	}
}

func TestFatcaItems_NonUSAPerson(t *testing.T) {
	no := false
	items := FatcaItems(FatcaAnswers{
		IsUSAPerson: &no, BornInUSA: &no, TaxResidenceCountry: "PAK", TIN: "N/A",
		// USATIN/passport set but must be dropped for a non-US person
		USATIN: "123", USAPassportNumber: "P1",
	})
	if items["P55_USA_PERSON"] != "N" {
		t.Errorf("USA_PERSON = %q, want N", items["P55_USA_PERSON"])
	}
	if items["P55_TAX_RESIDENCE_COUNTRY"] != "PAK" || items["P55_TIN"] != "N/A" {
		t.Errorf("tax residence/tin wrong: %v", items)
	}
	if _, ok := items["P55_USA_TIN"]; ok {
		t.Error("USA_TIN must be dropped when not a US person (CGP hides the field)")
	}
	if _, ok := items["P55_USA_PASSPORT_NUMBER"]; ok {
		t.Error("USA passport must be dropped when not a US person")
	}
}

func TestFatcaItems_USAPersonRevealsConditionals(t *testing.T) {
	yes := true
	items := FatcaItems(FatcaAnswers{IsUSAPerson: &yes, USATIN: "12-3456789", USAPassportNumber: "US99"})
	if items["P55_USA_PERSON"] != "Y" {
		t.Error("USA_PERSON should be Y")
	}
	if items["P55_USA_TIN"] != "12-3456789" || items["P55_USA_PASSPORT_NUMBER"] != "US99" {
		t.Errorf("US-person conditionals not sent: %v", items)
	}
}

func TestFatcaItems_ConditionalsGateOnUSAPersonOnly(t *testing.T) {
	// usa_telephone=Y but is_usa_person=No: the conditionals must stay dropped
	// (they are revealed ONLY by P55_USA_PERSON='Y', not the other four flags).
	yes, no := true, false
	items := FatcaItems(FatcaAnswers{IsUSAPerson: &no, USATelephone: &yes, USATIN: "x"})
	if _, ok := items["P55_USA_TIN"]; ok {
		t.Error("USA_TIN must not be revealed by usa_telephone alone")
	}
	if items["P55_USA_TELEPHONE_NUMBER"] != "Y" {
		t.Errorf("telephone flag should still be sent: %v", items)
	}
}

func TestFatcaItems_UnknownFlagsDropped(t *testing.T) {
	// All nil: no USA flags on the wire (unknown → keep CGP's), and no conditionals.
	items := FatcaItems(FatcaAnswers{})
	for _, k := range []string{"P55_USA_PERSON", "P55_USA_BIRTH", "P55_USA_MAIL_ADDRESS", "P55_USA_ADDRESS", "P55_USA_TELEPHONE_NUMBER", "P55_TIN", "P55_TAX_RESIDENCE_COUNTRY"} {
		if _, ok := items[k]; ok {
			t.Errorf("unknown/blank %s must be dropped, got %q", k, items[k])
		}
	}
	if _, ok := items["P55_USA_TIN"]; ok {
		t.Error("no conditionals when is_usa_person is unknown")
	}
}

func TestFatcaItems_NeverSubstitutesNAForMissingTIN(t *testing.T) {
	// test_kyc_pages.test_fatca_never_substitutes_na_for_a_tin_it_does_not_have
	if _, ok := FatcaItems(FatcaAnswers{})["P55_TIN"]; ok {
		t.Error("missing TIN must be omitted, never defaulted to N/A")
	}
	if FatcaItems(FatcaAnswers{TIN: "N/A"})["P55_TIN"] != "N/A" {
		t.Error("explicit N/A is a real answer and must travel")
	}
	if FatcaItems(FatcaAnswers{TIN: "12345"})["P55_TIN"] != "12345" {
		t.Error("explicit TIN must travel")
	}
}

type fakeFatcaSession struct{ submits []SubmitSpec }

func (f *fakeFatcaSession) Get(context.Context, string) (string, error) { return "", nil }
func (f *fakeFatcaSession) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	return SubmitResult{OK: true, NextQuery: map[string]string{"p55_current_step": "2"}}, nil
}
func (f *fakeFatcaSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (f *fakeFatcaSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeFatcaSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (f *fakeFatcaSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (f *fakeFatcaSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestFatcaFlow_SubmitFatca(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := FatcaFlow{S: fs}
	no := false
	res, err := flow.SubmitFatca(context.Background(), "42101", "S1", FatcaAnswers{IsUSAPerson: &no, TIN: "N/A"})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_FATCA" || fs.submits[0].PageID != "55" {
		t.Fatalf("want Next_FATCA on page 55, got %+v", fs.submits)
	}
	// The response carries the next-query for the SDD step to consume.
	if res.NextQuery["p55_current_step"] != "2" {
		t.Errorf("next-query for SDD not returned: %v", res.NextQuery)
	}
}
