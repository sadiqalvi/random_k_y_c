package api

import (
	"fmt"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
)

// The Sahulat form's display rules (owner, 2026-10-28; docs/SAHULAT_FORM.md).
// They travel in the form model, so the hosted page and the partner's secure
// fields show the same questions: a field is shown only when its show_if holds,
// hidden fields are filled by pyPSX, and the four skip ticks stand for CDC's
// own answers. CDC's own conditionals are the source (reference/schema_ASN.json
// occupation/zakat/fatca conditionals; holy grail spec). A Normal account's
// differences are in normalRules (2026-11-12).

// showCond holds when the field named Key has one of In (or none of NotIn).
// Values compare as text: true/false for yes-no and ticks, "" for no answer.
type showCond struct {
	Key   string   `json:"key"`
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

type fieldRule struct {
	Label    string
	Hidden   bool // filled by pyPSX or CDC, never asked
	Kind     string
	ShowIf   []showCond
	Default  any
	Required *bool
	Hint     string
}

type skipTick struct {
	Key, Label, Before string
	Default            func(saved map[string]any) bool
}

// Occupations with no employer of their own: household, housewife, retired,
// student (cgp.occFundProvider). Retired has no fund provider question.
var (
	notEarning       = []string{"P005", "P006", "P013", "P015"}
	fundProviderJobs = []string{"P005", "P006", "P015"}
	retiredJob       = "P013"
	yes              = true
)

func earning(extra ...showCond) []showCond {
	return append([]showCond{{Key: "SourceOfIncome", NotIn: append([]string{""}, notEarning...)}}, extra...)
}
func when(key string, in ...string) showCond { return showCond{Key: key, In: in} }

var formRules = map[string]fieldRule{
	// Page 62's risk questions (broker_questions.go) are not asked (owner,
	// 2026-10-29: "the easiest experience"): the age bracket follows the date of
	// birth, every other one is CDC's second choice, filled when page 62 opens.
	"broker.answers.AgeBracket":        {Hidden: true},
	"broker.answers.TimeHorizon":       {Hidden: true},
	"broker.answers.RiskAppetite":      {Hidden: true},
	"broker.answers.PrimaryObjective":  {Hidden: true},
	"broker.answers.IncomeProportion":  {Hidden: true},
	"broker.answers.Experience":        {Hidden: true},
	"broker.answers.InvestmentAmount":  {Hidden: true},
	"broker.answers.InvestmentBasedOn": {Hidden: true},

	// Personal details (52.1). Expiry is asked unless the CNIC is lifetime.
	// CDC labels both "Lifetime" with no explanation (partner report H40, 2026-11-20).
	"personal.details.cnic_lifetime":    {Kind: "checkbox", Label: "My CNIC is valid for life", Hint: "Tick only if your CNIC shows \"Lifetime\" instead of an expiry date."},
	"personal.details.cnic_expiry_date": {ShowIf: []showCond{{Key: "cnic_lifetime", NotIn: []string{"true"}}}},
	// Sahulat: marital status is CDC's (locked), place of birth is not on the form.
	"personal.details.marital_status": {Hidden: true},
	"personal.details.place_of_birth": {Hidden: true},

	// Address (52.2). Country, province and resident status have one legal value
	// or follow the city; the mailing block opens only when the tick is cleared.
	"personal.address.mailing_differs": {Hidden: true},
	// The permanent address and city were shown as text since 2026-10-28 (ShowLocked);
	// CDC fills them and nobody can change them on CGP, so they are hidden (owner,
	// 2026-11-30, Q4: cgp.CDCFills).
	"personal.address.permanent_province": {Hidden: true},
	"personal.address.mailing_province":   {Hidden: true},
	"personal.address.permanent_country":  {Hidden: true},
	"personal.address.mailing_country":    {Hidden: true},
	"personal.address.resident_status":    {Hidden: true},
	"personal.address.mailing_address":    {ShowIf: []showCond{when("_mailing_same", "false")}, Required: &yes},
	"personal.address.mailing_city":       {ShowIf: []showCond{when("_mailing_same", "false")}, Required: &yes},

	// Occupation (54.1): nothing else until an occupation is chosen.
	"profession.answers.GrossAnnualIncome":      {ShowIf: []showCond{{Key: "SourceOfIncome", NotIn: []string{""}}}, Required: &yes},
	"profession.answers.JobTitle":               {ShowIf: earning(), Required: &yes},
	"profession.answers.Department":             {ShowIf: earning(), Required: &yes},
	"profession.answers.ProfessionIndustry":     {ShowIf: earning(), Required: &yes},
	"profession.answers.IndustryOther":          {ShowIf: earning(when("ProfessionIndustry", "Others (Please specify)")), Required: &yes},
	"profession.answers.EmployerOrBusinessName": {ShowIf: earning(), Required: &yes},
	"profession.answers.EmployerAddress":        {ShowIf: earning(), Required: &yes, Hint: "Letters, numbers, spaces and # / * only."},
	"profession.answers.EmployerCountry":        {ShowIf: earning(), Required: &yes, Default: "PAK"},
	"profession.answers.EmployerCity":           {ShowIf: earning(when("EmployerCountry", "PAK")), Required: &yes},
	// Household, housewife and student: who provides the funds, required. CDC
	// accepts either that or "other source of income", but its undertaking for
	// these occupations (P54_ACCEPTANCE, required) names the fund provider, so
	// that is the one asked (2026-10-29: a student typed "Father" as the other
	// source; the undertaking could not be completed and submit stopped).
	// Retired: the other source of income, optional.
	"profession.answers.OtherSource":  {ShowIf: []showCond{when("SourceOfIncome", retiredJob)}},
	"profession.answers.FundProvider": {ShowIf: []showCond{when("SourceOfIncome", fundProviderJobs...)}, Required: &yes, Label: "Who provides your funds?"},
	// The income undertaking is covered by the sign-up tick (owner, 2026-10-27).
	// Its show_if keeps it on the form although CDC renders P54_ACCEPTANCE only
	// once a fund-provider occupation is saved there (2026-10-29: dropped with the
	// page read, so save_form's tick was refused as "unmapped form field").
	"profession.answers.UndertakingAccepted": {Hidden: true, ShowIf: []showCond{when("SourceOfIncome", fundProviderJobs...)}},

	// Nominee (54.3): optional on CDC; skipped unless the tick is cleared.
	"nominee.answers.Relation":       {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes},
	"nominee.answers.Name":           {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes},
	"nominee.answers.DocType":        {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes, Default: "CNIC"},
	"nominee.answers.CNICOrPassport": {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes},
	"nominee.answers.IssueDate":      {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes},
	"nominee.answers.Lifetime":       {ShowIf: []showCond{when("_no_nominee", "false")}, Kind: "checkbox", Label: "The nominee's CNIC is valid for life", Hint: "Tick only if the nominee's CNIC shows \"Lifetime\" instead of an expiry date."},
	"nominee.answers.ExpiryDate":     {ShowIf: []showCond{when("_no_nominee", "false"), {Key: "Lifetime", NotIn: []string{"true"}}}, Required: &yes},
	"nominee.answers.PlaceOfIssue":   {Hidden: true},
	"nominee.answers.ContactNo":      {ShowIf: []showCond{when("_no_nominee", "false")}, Required: &yes},

	// Zakat (54.4): the declaration date is CDC's for status 6. Status 7 asks for the
	// religion instead (read live 2026-11-07); CDC's electronic affidavit is sent with
	// it by the worker, with no question of its own (owner, 2026-11-07).
	"zakat.answers.Status":          {Required: &yes},
	"zakat.answers.DeclarationDate": {ShowIf: []showCond{when("Status", "6")}, Required: &yes, Hint: "CDC asks for the CZ-50 form in Documents."},
	"zakat.answers.Religion":        {Label: "Religion", ShowIf: []showCond{when("Status", "7")}, Required: &yes, Hint: "CDC asks for the affidavit in Documents."},

	// FATCA (55.1): all No and tax residence Pakistan unless the tick is cleared.
	"fatca.answers.IsUSAPerson":                 {ShowIf: []showCond{when("_fatca_none", "false")}, Default: false, Required: &yes},
	"fatca.answers.BornInUSA":                   {ShowIf: []showCond{when("_fatca_none", "false")}, Default: false, Required: &yes},
	"fatca.answers.USAPOAOrAuthorisedSignatory": {ShowIf: []showCond{when("_fatca_none", "false")}, Default: false, Required: &yes},
	"fatca.answers.USAMailAddress":              {ShowIf: []showCond{when("_fatca_none", "false")}, Default: false, Required: &yes},
	"fatca.answers.USATelephone":                {ShowIf: []showCond{when("_fatca_none", "false")}, Default: false, Required: &yes},
	"fatca.answers.USATIN":                      {ShowIf: []showCond{when("_fatca_none", "false"), when("IsUSAPerson", "true")}, Required: &yes, Hint: "CDC asks for FATCA Form W-9 in Documents."},
	"fatca.answers.USAPassportNumber":           {ShowIf: []showCond{when("_fatca_none", "false"), when("IsUSAPerson", "true")}, Required: &yes},
	"fatca.answers.TaxResidenceCountry":         {ShowIf: []showCond{when("_fatca_none", "false"), {Key: "IsUSAPerson", NotIn: []string{"true"}}}, Default: "PAK", Required: &yes},
	"fatca.answers.TIN":                         {ShowIf: []showCond{when("_fatca_none", "false"), {Key: "IsUSAPerson", NotIn: []string{"true"}}, {Key: "TaxResidenceCountry", NotIn: []string{"", "PAK", "CO1"}}}, Required: &yes},

	// Due diligence (55.2): all No unless the tick is cleared; a Yes asks why.
	"sdd.answers.IsPEP":                    {ShowIf: []showCond{when("_sdd_none", "false")}, Default: false, Required: &yes},
	"sdd.answers.PEPReason":                {ShowIf: []showCond{when("_sdd_none", "false"), when("IsPEP", "true")}, Required: &yes},
	"sdd.answers.AccountOpenRefused":       {ShowIf: []showCond{when("_sdd_none", "false")}, Default: false, Required: &yes},
	"sdd.answers.AccountOpenRefusedReason": {ShowIf: []showCond{when("_sdd_none", "false"), when("AccountOpenRefused", "true")}, Required: &yes},
	"sdd.answers.OffshoreTaxLinks":         {ShowIf: []showCond{when("_sdd_none", "false")}, Default: false, Required: &yes},
	"sdd.answers.OffshoreTaxReason":        {ShowIf: []showCond{when("_sdd_none", "false"), when("OffshoreTaxLinks", "true")}, Required: &yes},
	"sdd.answers.DealsPreciousItems":       {ShowIf: []showCond{when("_sdd_none", "false")}, Default: false, Required: &yes},
	"sdd.answers.PreciousItemsReason":      {ShowIf: []showCond{when("_sdd_none", "false"), when("DealsPreciousItems", "true")}, Required: &yes},
	"sdd.answers.IsDualNational":           {ShowIf: []showCond{when("_sdd_none", "false")}, Default: false, Required: &yes},
	"sdd.answers.SecondNationality":        {ShowIf: []showCond{when("_sdd_none", "false"), when("IsDualNational", "true")}, Required: &yes},
}

var anyTrue = func(keys ...string) func(map[string]any) bool {
	return func(saved map[string]any) bool {
		for _, k := range keys {
			if saved[k] == true {
				return false
			}
		}
		return true
	}
}

// skipTicks are ticked by default, as 99% of people answer them so (owner,
// 2026-10-28). A saved answer that says otherwise clears the tick, so a Yes is
// never hidden behind "none of these apply to me".
var skipTicks = map[string]skipTick{
	"personal.address": {Key: "_mailing_same", Before: "mailing_differs", Label: "My mailing address is the same as my permanent address",
		Default: func(saved map[string]any) bool { return saved["mailing_differs"] != true }},
	"nominee.answers": {Key: "_no_nominee", Label: "I do not want to add a nominee",
		Default: func(saved map[string]any) bool { r, _ := saved["Relation"].(string); return strings.TrimSpace(r) == "" }},
	"fatca.answers": {Key: "_fatca_none", Label: "I am not a US citizen, US resident or green card holder; I was not born in the USA; I have no power of attorney, authorised signatory or mandate holder with a USA address; I have no USA residence, mailing or hold-mail address and no USA telephone number; and my country of tax residence is Pakistan.",
		Default: func(saved map[string]any) bool {
			c, _ := saved["TaxResidenceCountry"].(string)
			return anyTrue("IsUSAPerson", "BornInUSA", "USAPOAOrAuthorisedSignatory", "USAMailAddress", "USATelephone")(saved) && (c == "" || c == "PAK")
		}},
	"sdd.answers": {Key: "_sdd_none", Label: "None of these apply to me: I am not a politically exposed person (PEP) or a family member or close associate of one; no financial institution has refused to open an account for me; I have no financial links to offshore tax havens; I do not deal in high-value items such as gold, silver or real estate; and I am not a dual national.",
		Default: anyTrue("IsPEP", "AccountOpenRefused", "OffshoreTaxLinks", "DealsPreciousItems", "IsDualNational")},
}

// normalRules: where a Normal account's form differs (owner, 2026-11-12: Normal
// is offered; differences read live on test account 9899, docs/NORMAL_ACCOUNT.md).
// CDC's page 52.1 shows place of birth and leaves marital status to the person
// on a Normal account (cgp.AsaanLocked); its own lock still hides a value NADRA
// fixed. The industry question (54.1) is asked for both types already, and the
// Normal income bands come from CDC's list (reference.ItemOptionsFor).
var normalRules = map[string]fieldRule{
	"personal.details.marital_status": {Required: &yes},
	"personal.details.place_of_birth": {Required: &yes, Label: "Place of birth (city)"},
}

func ruleFor(spec formSpec, key string) (fieldRule, bool) {
	return ruleForAccount(spec, key, policy.Sahulat)
}

// ruleForAccount: a Normal account's rule where it differs, else the common one.
func ruleForAccount(spec formSpec, key, at string) (fieldRule, bool) {
	name := spec.Section + "." + spec.Group + "." + key
	if policy.Of(at) == policy.Normal {
		if r, ok := normalRules[name]; ok {
			return r, true
		}
	}
	r, ok := formRules[name]
	return r, ok
}

// condText is how show_if compares an answer.
func condText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "true"
		}
		return "false"
	case *bool:
		if x == nil {
			return ""
		}
		return condText(*x)
	case string:
		return strings.TrimSpace(x)
	}
	return fmt.Sprint(v)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// shown reports whether a field's conditions hold for the given answers.
func shown(f hostedField, answers map[string]any) bool {
	for _, c := range f.ShowIf {
		v := condText(answers[c.Key])
		if len(c.In) > 0 && !contains(c.In, v) {
			return false
		}
		if len(c.NotIn) > 0 && contains(c.NotIn, v) {
			return false
		}
	}
	return true
}

// formReader is the version of steps.readFormPages whose reading the form needs.
const formReader = kycstate.FormReader

// hasPermanent reports whether CDC's page has a permanent address that "mailing
// same as permanent" can copy: one the person fills, or CDC's own display-only
// one with a value. A page read without one (the field is dropped) has none.
func hasPermanent(fields []hostedField) bool {
	for _, f := range fields {
		if f.Key == "permanent_address" && (!f.Readonly || (f.cdcOwned && condText(f.Value) != "")) {
			return true
		}
	}
	return false
}

// copyLockedPermanent: on a Sahulat profile CDC holds the permanent address as
// display-only (read 2026-10-28). Those items are never sent back; "mailing same
// as permanent" is sent as the mailing address carrying the permanent values.
func copyLockedPermanent(fields []hostedField, ticks map[string]bool, clean map[string]any) {
	owned := map[string]hostedField{}
	for _, f := range fields {
		if f.cdcOwned {
			owned[f.Key] = f
		}
	}
	perm, ok := owned["permanent_address"]
	if !ok || condText(perm.Value) == "" {
		return // no permanent address from CDC (yet): the mailing block is sent as given
	}
	if same, given := ticks["_mailing_same"]; same || !given {
		clean["mailing_address"] = perm.Value
		if c, ok := owned["permanent_city"]; ok {
			clean["mailing_city"] = c.Value
		}
		if p, ok := owned["permanent_province"]; ok {
			clean["mailing_province"] = p.Value
		}
		clean["mailing_differs"] = true // AddressItems then sends the mailing block as given
	}
	for k := range owned {
		delete(clean, k)
	}
}

// applySkipTicks applies a section's tick to the answers it stands for.
func applySkipTicks(section, group string, ticks map[string]bool, clean map[string]any) {
	switch section + "." + group {
	case "personal.address":
		if same, ok := ticks["_mailing_same"]; ok {
			clean["mailing_differs"] = !same
		}
	case "nominee.answers":
		if ticks["_no_nominee"] {
			for k := range clean {
				delete(clean, k)
			}
		}
	case "fatca.answers":
		if ticks["_fatca_none"] {
			for _, k := range []string{"IsUSAPerson", "BornInUSA", "USAPOAOrAuthorisedSignatory", "USAMailAddress", "USATelephone"} {
				clean[k] = false
			}
			clean["TaxResidenceCountry"] = "PAK"
			delete(clean, "TIN")
			delete(clean, "USATIN")
			delete(clean, "USAPassportNumber")
		}
	case "sdd.answers":
		if ticks["_sdd_none"] {
			for _, k := range []string{"IsPEP", "AccountOpenRefused", "OffshoreTaxLinks", "DealsPreciousItems", "IsDualNational"} {
				clean[k] = false
			}
		}
	}
}
