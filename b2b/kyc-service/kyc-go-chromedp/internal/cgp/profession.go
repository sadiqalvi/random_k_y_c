package cgp

import (
	"context"
	"net/url"
	"strings"
)

// Profession & Source of Income — CGP page 54, sub-step 1 (Go port of
// flow/profession.py). Which fields CGP wants is decided client-side by APEX
// Dynamic Actions off the occupation code; this replicates that grouping so what
// we submit always matches what the user saw.
//
// The account-type item (P54_ACCOUNT_TYPE) is a hidden, SERVER-SET, SSP-protected
// item — never sent (writing it is a session-state-protection violation). It is
// still carried on the answers because it decides which fields to send.

const ProfessionPage = "/cdc/cgp/r/centralized-gateway-portal/other-details"

// Occupation groups (reference/occupations.py). Codes are P0xx occupation codes.
var (
	// occFundProvider: occupations with no employer of their own — student,
	// housewife, household, retired. Suppresses the industry block; drives the
	// Other-Source-of-Income either/or requirement.
	occFundProvider = map[string]bool{"P015": true, "P006": true, "P005": true, "P013": true}
	// occShowsFundProvider: fund-provider group MINUS retired (P013), which is
	// asked for Other Source of Income but never shown a fund-provider field.
	occShowsFundProvider = map[string]bool{"P015": true, "P006": true, "P005": true}
)

// INDUSTRYValues are P54_PROFESSION_OCCUPATION_INDUSTRY's exact radio values — the
// mixed-case sentences themselves, not codes and not the upper-case labels.
var INDUSTRYValues = []string{
	"Arms and Ammunition",
	"Dealer in precious metals/ stones",
	"Exchange Company",
	"General Trader/Proprietor",
	"Jeweller",
	"Others (Please specify)",
	"Property Builder & Developer",
	"Real Estate Agent",
}

const industryOther = "Others (Please specify)"

// industryByNormalised tolerates case/spacing drift from the UI without inventing
// a value (key = lowercased, whitespace-stripped).
var industryByNormalised = func() map[string]string {
	m := make(map[string]string, len(INDUSTRYValues))
	for _, v := range INDUSTRYValues {
		m[normSpace(v)] = v
	}
	return m
}()

func normSpace(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), ""))
}

// NormaliseIndustry maps whatever the UI sent to CGP's exact radio value. Empty
// means "none of these apply" (the group is not required). Anything unrecognised
// errors rather than being passed through — CGP accepts free text here and would
// happily store a wrong high-risk classification on a regulator's form.
func NormaliseIndustry(value string) (string, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return "", nil
	}
	if exact, ok := industryByNormalised[normSpace(text)]; ok {
		return exact, nil
	}
	return "", &StepError{Page: "54", Request: "Next_profession",
		Message: "unknown occupation industry " + value + "; CGP offers only: " + strings.Join(INDUSTRYValues, "; ")}
}

// beneficiaryItems: the beneficial-ownership block page 54 hides AND clears for an
// Asaan/Sahulat profile. Not collected today; dropped for ASN so a future addition
// can't leak into a cleared section.
var beneficiaryItems = []string{
	"P54_BENEFICIAL_OWNERSHIP_OF_FUNDS", "P54_BENEFICIARY_NAME",
	"P54_BENEFICIARY_UIN_DOC_TYPE", "P54_BENEFICIARY_UIN", "P54_BENEFICIARY_RELATION",
	"P54_BENEFICIARY_SOURCE_OF_FUNDS", "P54_BENEFICIARY_RESIDENT_STATUS",
	"P54_BENEFICIARY_ADDRESS", "P54_BENEFICIARY_ADDR_CITY",
	"P54_OTHER_BENEFICIARY_ADDR_CITY", "P54_BENEFICIARY_ADDR_COUNTRY",
	"P54_BENEFICIARY_NATIONALITY",
}

// ProfessionAnswers is page 54 sub-step 1's answer set. AccountType mirrors the
// profile's server-set type; "" = "not ours to state" (locks nothing). Open-list
// fields (employer country) are NOT defaulted — a non-empty default would
// overwrite real data via answered-only.
type ProfessionAnswers struct {
	AccountType            string // ASN | NOR | "" (mirrors P54_ACCOUNT_TYPE; never sent)
	SourceOfIncome         string // P001..P019 occupation code
	OtherSource            string
	GrossAnnualIncome      string // J07..J10
	ProfessionIndustry     string // high-risk flag, or "" for none
	IndustryOther          string
	FundProvider           string
	EmployerOrBusinessName string
	JobTitle               string
	Department             string
	NatureOfBusiness       string // no confirmed CGP item id — never submitted
	EmployerAddress        string
	EmployerCity           string
	EmployerCountry        string
	UndertakingAccepted    *bool // nil = unknown (not the same as No)
}

// ProfessionItems builds page 54 sub-step 1's payload, applying CGP's client-side
// grouping rules. Returns an error only if the industry value is unrecognised.
func ProfessionItems(a ProfessionAnswers) (map[string]string, error) {
	industry, err := NormaliseIndustry(a.ProfessionIndustry)
	if err != nil {
		return nil, err
	}
	code := a.SourceOfIncome
	items := map[string]string{
		"P54_SOURCE_EARNING_INCOME": code,
		"P54_GROSS_ANNUAL_INCOME":   a.GrossAnnualIncome,
	}
	if a.OtherSource != "" {
		items["P54_OTHER_SOURCE_EARNING_INCOME"] = a.OtherSource
	}

	// The Occupation Industry question does not exist for the fund-provider group
	// — CGP hides it, and sending a value there gets the WHOLE submission rejected.
	if !occFundProvider[code] {
		items["P54_PROFESSION_OCCUPATION_INDUSTRY"] = industry
		if industry == industryOther && a.IndustryOther != "" {
			items["P54_INDUSTRY_OTHER"] = a.IndustryOther
		}
	}

	// The Undertaking & Declaration tick is REQUIRED where CDC shows it — exactly
	// OCC_SHOWS_FUND_PROVIDER (student/housewife/household, retired excluded).
	// Sending it elsewhere writes into a section CDC has already cleared.
	if a.UndertakingAccepted != nil && *a.UndertakingAccepted && occShowsFundProvider[code] {
		items["P54_ACCEPTANCE"] = "Y"
	}

	switch {
	case occShowsFundProvider[code]:
		// Only when we HAVE one — never blank what CGP already holds (the fund
		// provider blanking bug, incident of 2026-08-31).
		if strings.TrimSpace(a.FundProvider) != "" {
			items["P54_FUND_PROVIDER"] = a.FundProvider
		}
	case !occFundProvider[code]:
		// Any non-fund-provider occupation (employer OR business): CGP shows and
		// REQUIRES the employer block, job title and department included. Send what
		// we have; never blank what CGP already holds.
		employerBlock := map[string]string{
			"P54_NAME_OF_EMPLOYER_BUSINESS": a.EmployerOrBusinessName,
			"P54_JOB_TITLE":                 a.JobTitle,
			"P54_DEPARTMENT":                a.Department,
			"P54_EMPLOYER_ADDRESS":          a.EmployerAddress,
			"P54_EMPLOYER_CITY":             a.EmployerCity,
			"P54_EMPLOYER_COUNTRY":          a.EmployerCountry,
		}
		// The employer CITY is a Pakistani-cities field CGP hides for any other
		// country — never write a value into a field the portal has hidden.
		if c := strings.TrimSpace(a.EmployerCountry); c != "" && c != "PAK" {
			delete(employerBlock, "P54_EMPLOYER_CITY")
		}
		for k, v := range employerBlock {
			if strings.TrimSpace(v) != "" {
				items[k] = v
			}
		}
	}

	// A Sahulat profile has no beneficial-ownership section — CGP hides+clears it.
	if a.AccountType == AccountAsaan {
		for _, item := range beneficiaryItems {
			delete(items, item)
		}
	}
	return answeredOnly(items), nil
}

// ProfessionFlow drives CGP page 54 sub-step 1 over a Session.
type ProfessionFlow struct{ S Session }

func professionURL(cnic, instance, step string) string {
	q := url.Values{}
	q.Set("p54_uin", cnic)
	q.Set("p54_current_step", step)
	q.Set("session", instance)
	return ProfessionPage + "?" + q.Encode()
}

// SubmitProfession submits page 54 sub-step 1 with Next_profession, firing the
// occupation's own Dynamic Action first (so CGP configures the dependent fields
// the way a human's selection would, letting the values we fill afterwards
// serialize). It refuses BEFORE spending a render + single-use token when a
// fund-provider occupation has neither Other Source of Income nor Fund Provider
// (CGP accepts either one filled).
func (f ProfessionFlow) SubmitProfession(ctx context.Context, cnic, instance string, a ProfessionAnswers) (SubmitResult, error) {
	if occFundProvider[a.SourceOfIncome] &&
		strings.TrimSpace(a.OtherSource) == "" &&
		strings.TrimSpace(a.FundProvider) == "" {
		return SubmitResult{}, &StepError{Page: "54", Request: "Next_profession",
			Message: "Either Other Source of Income or Relation of Fund Provider must be filled for this occupation"}
	}
	items, err := ProfessionItems(a)
	if err != nil {
		return SubmitResult{}, err
	}
	// fire_change_for={"P54_SOURCE_EARNING_INCOME"} — profession.py::ProfessionFlow.submit_profession
	spec := SubmitSpec{
		URL: professionURL(cnic, instance, "1"), PageID: "54", Request: "Next_profession",
		Items: items, ExpectRedirect: true,
		FireChangeFor: []string{"P54_SOURCE_EARNING_INCOME"},
		// Wait for the occupation's own action to finish before the other items
		// are filled (added 2026-10-29 for the undertaking tick below). Bounded at 15 s.
		AwaitChangeRequests: true,
	}
	res, err := mappedSubmit(ctx, f.S, spec)
	if err == nil || items["P54_ACCEPTANCE"] != "Y" || !strings.Contains(err.Error(), "Undertaking and Declaration") {
		return res, err
	}
	// 2026-10-29 live, Sahulat student, twice: CDC refused Next with "Undertaking
	// and Declaration/ Disclaimer/ Terms & Conditions must be checked", and the
	// worker saw no P54_ACCEPTANCE box on the page at all, even after the
	// occupation's action had settled: CDC renders the box only once a
	// household / housewife / student occupation is saved. So the answers are
	// saved as a draft first (Save_as_Draft_profession: no validation, nothing
	// advanced), and Next goes again on a fresh render, which has the box. Once.
	draft := map[string]string{}
	for k, v := range items {
		if k != "P54_ACCEPTANCE" {
			draft[k] = v
		}
	}
	save := spec // same render and occupation action as Next; the draft process
	save.Request, save.Items, save.SkipValidate = DraftRequests[draftKey{Page: "54", Step: "1"}], AnsweredOnly(draft), true
	if _, derr := mappedSubmit(ctx, f.S, save); derr != nil {
		return res, err
	}
	return mappedSubmit(ctx, f.S, spec)
}
