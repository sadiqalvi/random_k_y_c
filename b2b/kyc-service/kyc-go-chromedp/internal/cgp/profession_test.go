package cgp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNormaliseIndustry(t *testing.T) {
	if v, err := NormaliseIndustry(""); v != "" || err != nil {
		t.Errorf(`empty should be "" (none apply), got %q %v`, v, err)
	}
	// case/spacing drift maps to the exact value
	if v, _ := NormaliseIndustry("  jeweller "); v != "Jeweller" {
		t.Errorf("drift not normalised: %q", v)
	}
	if v, _ := NormaliseIndustry("others (please specify)"); v != industryOther {
		t.Errorf("other not matched: %q", v)
	}
	// unknown must error, never pass through (regulator free-text field)
	if _, err := NormaliseIndustry("Crypto Mining"); err == nil {
		t.Error("unknown industry must error")
	}
}

func TestProfessionItems_FundProviderGroup(t *testing.T) {
	yes := true
	// STUDENT (P015): shows fund provider + acceptance; industry suppressed.
	items, err := ProfessionItems(ProfessionAnswers{
		SourceOfIncome: "P015", GrossAnnualIncome: "J07",
		FundProvider: "FATHER", UndertakingAccepted: &yes,
		ProfessionIndustry: "Jeweller", // must be IGNORED for fund-provider group
	})
	if err != nil {
		t.Fatal(err)
	}
	if items["P54_FUND_PROVIDER"] != "FATHER" {
		t.Errorf("fund provider not sent: %v", items)
	}
	if items["P54_ACCEPTANCE"] != "Y" {
		t.Errorf("acceptance should be Y for shown occupations: %v", items)
	}
	if _, ok := items["P54_PROFESSION_OCCUPATION_INDUSTRY"]; ok {
		t.Error("industry must be suppressed for the fund-provider group")
	}
	if _, ok := items["P54_NAME_OF_EMPLOYER_BUSINESS"]; ok {
		t.Error("no employer block for fund-provider group")
	}
}

func TestProfessionItems_FundProviderNotBlanked(t *testing.T) {
	// Empty fund provider must NOT be sent (never blank what CGP holds).
	items, _ := ProfessionItems(ProfessionAnswers{SourceOfIncome: "P015", FundProvider: ""})
	if _, ok := items["P54_FUND_PROVIDER"]; ok {
		t.Error("blank fund provider must be dropped, not sent as \"\"")
	}
}

func TestProfessionItems_RetiredNoFundProviderNoAcceptance(t *testing.T) {
	yes := true
	// RETIRED (P013): in fund-provider group (no employer/industry) but NOT shown
	// a fund-provider field, and NOT shown the acceptance tick.
	items, _ := ProfessionItems(ProfessionAnswers{
		SourceOfIncome: "P013", OtherSource: "Pension", FundProvider: "SON",
		UndertakingAccepted: &yes,
	})
	if _, ok := items["P54_FUND_PROVIDER"]; ok {
		t.Error("retired must not send a fund provider")
	}
	if _, ok := items["P54_ACCEPTANCE"]; ok {
		t.Error("retired must not send acceptance")
	}
	if _, ok := items["P54_PROFESSION_OCCUPATION_INDUSTRY"]; ok {
		t.Error("retired (fund-provider group) suppresses industry")
	}
	if items["P54_OTHER_SOURCE_EARNING_INCOME"] != "Pension" {
		t.Errorf("other source should be sent: %v", items)
	}
}

func TestProfessionItems_EmployerBlock(t *testing.T) {
	// SERVICE (P014): employer block required; industry sent.
	items, err := ProfessionItems(ProfessionAnswers{
		SourceOfIncome: "P014", GrossAnnualIncome: "J09",
		EmployerOrBusinessName: "Acme", JobTitle: "Engineer", Department: "R&D",
		EmployerCity: "0332", EmployerCountry: "PAK",
		ProfessionIndustry: "Jeweller",
	})
	if err != nil {
		t.Fatal(err)
	}
	if items["P54_NAME_OF_EMPLOYER_BUSINESS"] != "Acme" || items["P54_JOB_TITLE"] != "Engineer" {
		t.Errorf("employer block wrong: %v", items)
	}
	if items["P54_EMPLOYER_CITY"] != "0332" {
		t.Errorf("employer city should be sent for PAK: %v", items)
	}
	if items["P54_PROFESSION_OCCUPATION_INDUSTRY"] != "Jeweller" {
		t.Errorf("industry should be sent for employer group: %v", items)
	}
	if _, ok := items["P54_FUND_PROVIDER"]; ok {
		t.Error("employer group must not send fund provider")
	}
}

func TestProfessionItems_EmployerCityDroppedForNonPAK(t *testing.T) {
	items, _ := ProfessionItems(ProfessionAnswers{
		SourceOfIncome: "P014", EmployerCity: "London", EmployerCountry: "GBR",
	})
	if _, ok := items["P54_EMPLOYER_CITY"]; ok {
		t.Error("employer city must be dropped for a non-PAK country (field is hidden)")
	}
	if items["P54_EMPLOYER_COUNTRY"] != "GBR" {
		t.Errorf("employer country should be sent: %v", items)
	}
}

func TestProfessionItems_IndustryOther(t *testing.T) {
	items, _ := ProfessionItems(ProfessionAnswers{
		SourceOfIncome: "P002", ProfessionIndustry: "Others (Please specify)", IndustryOther: "Widgets",
	})
	if items["P54_INDUSTRY_OTHER"] != "Widgets" {
		t.Errorf("industry_other should be sent for Others: %v", items)
	}
}

func TestProfessionItems_AccountTypeNeverSent(t *testing.T) {
	items, _ := ProfessionItems(ProfessionAnswers{SourceOfIncome: "P014", AccountType: AccountAsaan})
	if _, ok := items["P54_ACCOUNT_TYPE"]; ok {
		t.Error("P54_ACCOUNT_TYPE is SSP-protected and must never be sent")
	}
}

func TestProfessionItems_UndertakingTickOccupations(t *testing.T) {
	// test_undertaking_tick — P54_ACCEPTANCE="Y" only for OCC_SHOWS_FUND_PROVIDER.
	yes := true
	for _, occ := range []string{"P015", "P006", "P005"} {
		items, err := ProfessionItems(ProfessionAnswers{
			AccountType: AccountNormal, SourceOfIncome: occ,
			GrossAnnualIncome: "J01", UndertakingAccepted: &yes,
		})
		if err != nil {
			t.Fatal(err)
		}
		if items["P54_ACCEPTANCE"] != "Y" {
			t.Errorf("%s must send P54_ACCEPTANCE=Y, got %v", occ, items)
		}
	}
	for _, occ := range []string{"P013", "P014", "P002", "P003", "P019", "P012", "P001", "P007", ""} {
		items, _ := ProfessionItems(ProfessionAnswers{
			SourceOfIncome: occ, UndertakingAccepted: &yes,
		})
		if _, ok := items["P54_ACCEPTANCE"]; ok {
			t.Errorf("%s must not send P54_ACCEPTANCE (CDC hides+clears it)", occ)
		}
	}
	// Unticked / unknown: omit, never send N (flow/items.py).
	no := false
	for _, answer := range []*bool{&no, nil} {
		items, _ := ProfessionItems(ProfessionAnswers{
			SourceOfIncome: "P015", UndertakingAccepted: answer,
		})
		if _, ok := items["P54_ACCEPTANCE"]; ok {
			t.Errorf("unticked/unknown must omit acceptance, answer=%v items=%v", answer, items)
		}
	}
	// Sahulat also gets the tick (declaration text differs; checkbox does not).
	asn, _ := ProfessionItems(ProfessionAnswers{
		AccountType: AccountAsaan, SourceOfIncome: "P015",
		GrossAnnualIncome: "J01", UndertakingAccepted: &yes,
	})
	if asn["P54_ACCEPTANCE"] != "Y" {
		t.Errorf("ASN must still send acceptance: %v", asn)
	}
}

func TestProfessionItems_EmptyEmitsNoBlanks(t *testing.T) {
	items, err := ProfessionItems(ProfessionAnswers{})
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range items {
		if strings.TrimSpace(v) == "" {
			t.Errorf("profession builder must not emit blank %s=%q", k, v)
		}
	}
}

func TestProfessionItems_UnknownIndustryErrorsEvenForFundProvider(t *testing.T) {
	// industry is normalised at the top, so an unknown value errors regardless of
	// whether it would ultimately be sent.
	if _, err := ProfessionItems(ProfessionAnswers{SourceOfIncome: "P015", ProfessionIndustry: "Nope"}); err == nil {
		t.Error("unknown industry must error")
	}
}

// --- flow driver -----------------------------------------------------------

type fakeProfSession struct{ submits []SubmitSpec }

func (f *fakeProfSession) Get(context.Context, string) (string, error) { return "", nil }
func (f *fakeProfSession) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	return SubmitResult{OK: true}, nil
}
func (f *fakeProfSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (f *fakeProfSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeProfSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (f *fakeProfSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (f *fakeProfSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestProfessionFlow_EitherOrGuard_NoSubmit(t *testing.T) {
	fs := &fakeProfSession{}
	flow := ProfessionFlow{S: fs}
	// fund-provider occupation with BOTH other-source and fund-provider blank.
	_, err := flow.SubmitProfession(context.Background(), "42101", "S1", ProfessionAnswers{SourceOfIncome: "P015"})
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError, got %v", err)
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit when the either/or guard fails")
	}
}

func TestProfessionFlow_SubmitsWithChangeCascade(t *testing.T) {
	fs := &fakeProfSession{}
	flow := ProfessionFlow{S: fs}
	_, err := flow.SubmitProfession(context.Background(), "42101", "S1", ProfessionAnswers{
		SourceOfIncome: "P014", GrossAnnualIncome: "J09", EmployerOrBusinessName: "Acme", JobTitle: "Eng", Department: "R&D",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("want 1 submit, got %d", len(fs.submits))
	}
	sp := fs.submits[0]
	if sp.Request != "Next_profession" {
		t.Errorf("request = %q", sp.Request)
	}
	if len(sp.FireChangeFor) != 1 || sp.FireChangeFor[0] != "P54_SOURCE_EARNING_INCOME" {
		t.Errorf("occupation change cascade must fire: %v", sp.FireChangeFor)
	}
}

// undertakingSession refuses the first Next as CDC did on 2026-10-29 (the box is
// not on the page until a student occupation is saved).
type undertakingSession struct{ fakeProfSession }

func (f *undertakingSession) Submit(ctx context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	if s.Request == "Next_profession" && len(f.submits) == 1 {
		return SubmitResult{}, &StepError{Page: "54", Request: s.Request, Message: "cgp validation 54/Next_profession: Undertaking and Declaration/ Disclaimer/ Terms & Conditions must be checked"}
	}
	return SubmitResult{OK: true}, nil
}

func TestProfessionFlow_UndertakingNotOnPage_DraftThenNext(t *testing.T) {
	yes := true
	fs := &undertakingSession{}
	_, err := ProfessionFlow{S: fs}.SubmitProfession(context.Background(), "42101", "S1", ProfessionAnswers{
		SourceOfIncome: "P015", GrossAnnualIncome: "J08", FundProvider: "FATHER", UndertakingAccepted: &yes,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range fs.submits {
		got = append(got, s.Request)
	}
	if strings.Join(got, ",") != "Next_profession,Save_as_Draft_profession,Next_profession" {
		t.Fatalf("submits = %v", got)
	}
	if _, sent := fs.submits[1].Items["P54_ACCEPTANCE"]; sent || !fs.submits[1].SkipValidate || fs.submits[2].Items["P54_ACCEPTANCE"] != "Y" {
		t.Fatalf("draft must leave out the tick and skip validation; the second Next carries it: %+v / %+v", fs.submits[1], fs.submits[2].Items)
	}
	// Any other refusal is not retried.
	other := &fakeProfSession{}
	if _, err := (ProfessionFlow{S: other}).SubmitProfession(context.Background(), "42101", "S1", ProfessionAnswers{SourceOfIncome: "P014", GrossAnnualIncome: "J09", EmployerOrBusinessName: "A", JobTitle: "B", Department: "C"}); err != nil || len(other.submits) != 1 {
		t.Fatal("non-student submit changed", err, len(other.submits))
	}
}

// 2026-10-29 live: 55.1's forward button is Proceed_mobile_FATCA (Next_FATCA is
// no longer on the page). The map lists it as the same action's other name, and
// the submit carries it so the browser presses the one the page shows.
func TestFatcaCarriesTheMapsOtherButtonName(t *testing.T) {
	fs := &fakeProfSession{}
	if _, err := (FatcaFlow{S: fs}).SubmitFatca(context.Background(), "42101", "S1", FatcaAnswers{}); err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_FATCA" || strings.Join(fs.submits[0].RequestAlternatives, ",") != "Proceed_mobile_FATCA" {
		t.Fatalf("submit = %+v", fs.submits)
	}
}
