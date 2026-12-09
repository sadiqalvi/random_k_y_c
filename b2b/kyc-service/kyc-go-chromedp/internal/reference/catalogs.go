package reference

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// Option is one dropdown choice: Value is what CGP stores and what a step payload
// must carry (e.g. "P014", "0332", "MARRIED"); Label is what CGP shows the person.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// fixedCatalogs are choices CGP renders with a single legal value, so there is no
// captured JSON file for them.
var fixedCatalogs = map[string][]Option{
	// Page 52.2: Sahulat/CGP onboarding is for residents only.
	"resident_status": {{Value: "7", Label: "RESIDENT PAKISTANI"}},
}

// catalogAliases lets one captured list serve every item CGP fills from it.
var catalogAliases = map[string]string{
	"mailing_city":     "permanent_city",
	"employer_city":    "permanent_city",
	"mailing_province": "permanent_province",
	"mailing_country":  "permanent_country",
}

// hiddenCatalogs are names that still answer GET /v1/kyc/catalogs/{name} but are no longer
// listed (PR 2, owner 2026-12-08): CDC's page ids (P62_*, P113_*) and two duplicates. A
// partner that fetches one keeps working; the listing shows each list once, by our name.
var hiddenCatalogs = map[string]string{
	"nominee":                           "nominee_relation",
	"gross_annual_income_asaan":         "gross_annual_income",
	"P62_AGE_BRACKET":                   "age_bracket",
	"P62_TIME_HORIZON_INVESTMENT":       "investment_time_horizon",
	"P62_RISK_APPETITE":                 "risk_appetite",
	"P62_PRIMARY_OBJECTIVE_INVESTMENT":  "investment_objective",
	"P62_MONTHLY_INCOME_PROPORTION":     "income_proportion_invested",
	"P62_EXPERIENCE_MATTERS_INVESTMENT": "investment_experience",
	"P62_INVESTMENT_AMOUNT":             "investment_amount",
	"P62_YOUR_INVESTMENT_BASED_ON":      "investment_basis",
}

// CatalogList names every catalog CatalogOptions can return.
func CatalogList() []string {
	seen := map[string]bool{}
	for k := range CatalogNames {
		seen[k] = true
	}
	for k := range fixedCatalogs {
		seen[k] = true
	}
	for k := range catalogAliases {
		seen[k] = true
	}
	seen["brokers"] = true
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CatalogOptions returns a catalog as ordered value/label pairs, in the order CGP
// renders them (the captured JSON's key order).
func CatalogOptions(name string) ([]Option, error) {
	if h, ok := hiddenCatalogs[name]; ok {
		name = h
	}
	if a, ok := catalogAliases[name]; ok {
		name = a
	}
	if f, ok := fixedCatalogs[name]; ok {
		return append([]Option(nil), f...), nil
	}
	if name == "brokers" {
		// The brokers an applicant can choose from (reference.Brokers), not CDC's
		// full list: only brokers we have an agreement with can be offered.
		var out []Option
		for _, b := range Brokers() {
			out = append(out, Option{Value: b.Code, Label: b.Name})
		}
		return out, nil
	}
	if _, ok := CatalogNames[name]; !ok {
		return nil, fmt.Errorf("unknown catalog %q", name)
	}
	raw, err := LoadCatalog(name)
	if err != nil {
		return nil, err
	}
	return orderedOptions(raw)
}

// orderedOptions decodes a flat {"value": "label"} object keeping key order.
func orderedOptions(raw []byte) ([]Option, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("catalog is not a JSON object")
	}
	var out []Option
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var label string
		if err := dec.Decode(&label); err != nil {
			return nil, err
		}
		out = append(out, Option{Value: kt.(string), Label: label})
	}
	return out, nil
}

// itemCatalogs names the captured list each CDC item is filled from. The forms
// looked lists up by our own field names, and six of them did not match a catalog
// (2026-10-28: Occupation, Identification Document Type, Occupation Industry,
// Nominee document type, Country of Dual Nationality and the mailing province
// showed no choices). Looking up by CDC's item id cannot drift that way.
var itemCatalogs = map[string]string{
	"P52_SALUTATION": "salutation", "P52_FATHER_HUSBAND_RELATIONSHIP": "father_husband_relationship",
	"P52_UIN_DOC_TYPE": "uin_doc_type", "P52_COUNTRY_OF_BIRTH": "country_of_birth", "P52_GENDER": "gender",
	"P52_MARITAL_STATUS": "marital_status",
	"P52_PERMANENT_CITY": "permanent_city", "P52_CURRENT_MAILING_CITY": "permanent_city",
	"P52_PERMANENT_PROVINCE_CODE": "permanent_province", "P52_CURRENT_MAILING_PROVINCE_CODE": "permanent_province",
	"P52_PERMANENT_COUNTRY": "permanent_country", "P52_CURRENT_MAILING_COUNTRY": "permanent_country",
	"P52_RESIDENT_STATUS":       "resident_status",
	"P54_SOURCE_EARNING_INCOME": "source_earning_income", "P54_GROSS_ANNUAL_INCOME": "gross_annual_income",
	"P54_PROFESSION_OCCUPATION_INDUSTRY": "profession_occupation_industry", "P54_FUND_PROVIDER": "fund_provider",
	"P54_EMPLOYER_COUNTRY": "employer_country", "P54_EMPLOYER_CITY": "permanent_city",
	"P54_NOMINEE": "nominee_relation", "P54_NOM_DOC_TYPE": "nom_doc_type", "P54_ZAKAT_STATUS": "zakat_status",
	"P55_TAX_RESIDENCE_COUNTRY": "tax_residence_country", "P55_COUNTRY_NATIONALITY2": "country_nationality2",
	// Page 62's risk questions, asked with the form (owner, 2026-10-28).
	"P62_AGE_BRACKET": "age_bracket", "P62_TIME_HORIZON_INVESTMENT": "investment_time_horizon",
	"P62_RISK_APPETITE": "risk_appetite", "P62_PRIMARY_OBJECTIVE_INVESTMENT": "investment_objective",
	"P62_MONTHLY_INCOME_PROPORTION": "income_proportion_invested", "P62_EXPERIENCE_MATTERS_INVESTMENT": "investment_experience",
	"P62_INVESTMENT_AMOUNT": "investment_amount", "P62_YOUR_INVESTMENT_BASED_ON": "investment_basis",
}

// ItemOptions returns the choices CDC offers for one item (Sahulat lists; the
// gross income list is the four Sahulat bands). ok is false for a free-text item.
func ItemOptions(item string) ([]Option, bool) {
	name, ok := itemCatalogs[item]
	if !ok {
		return nil, false
	}
	opts, err := CatalogOptions(name)
	return opts, err == nil && len(opts) > 0
}

// ItemOptionsFor is ItemOptions for an account type: a Normal account's gross
// income is CDC's six bands (J01-J06), Sahulat's the four (J07-J10). Read live
// on 9899 (Normal) and 2509 (Sahulat), 2026-11-06.
func ItemOptionsFor(item, accountType string) ([]Option, bool) {
	if item == "P54_GROSS_ANNUAL_INCOME" && accountType == "NOR" {
		opts, err := CatalogOptions("gross_annual_income_normal")
		return opts, err == nil && len(opts) > 0
	}
	return ItemOptions(item)
}
