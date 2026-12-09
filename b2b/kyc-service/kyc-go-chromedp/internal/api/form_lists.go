package api

import (
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// The lists as the person sees them (owner, 2026-10-29: "check the search bars on
// testing, how we write them, their capitalization"). The codes sent to CDC never
// change; only what is shown. Ported from testing.pypsx.com's onboarding page
// (b2c CdcOnboardingPage.tsx titleCaseLabel, PROFESSION_INDUSTRY_EXTRA).

var labelAcronyms = map[string]bool{"CNIC": true, "SNIC": true, "NICOP": true, "POC": true, "NTN": true, "IBAN": true, "ID": true,
	"US": true, "USA": true, "UK": true, "UAE": true, "CZ": true, "PLC": true, "LLC": true, "LLP": true, "NGO": true, "ATM": true,
	"PVT": true, "HUF": true, "AOP": true, "CDC": true, "CGP": true, "AJK": true, "FATA": true, "FANA": true}

// titleCase turns CDC's all-caps labels (MALE, PAKISTAN, HOUSE WIFE) into
// "Male", "Pakistan", "House Wife"; a label already in mixed case is left alone.
func titleCase(s string) string {
	if s == "" || s != strings.ToUpper(s) {
		return s
	}
	out, word := strings.Builder{}, strings.Builder{}
	flush := func() {
		w := word.String()
		word.Reset()
		if w == "" {
			return
		}
		if labelAcronyms[strings.Trim(w, ".")] {
			out.WriteString(w)
			return
		}
		out.WriteString(strings.ToUpper(w[:1]) + strings.ToLower(w[1:]))
	}
	for _, r := range s {
		if r == ' ' || r == '/' || r == '(' || r == ')' || r == '-' || r == ',' {
			flush()
			out.WriteRune(r)
			continue
		}
		word.WriteRune(r)
	}
	flush()
	return out.String()
}

// cleanOptions drops CDC's empty "Select" entry (2026-10-29: a blank line and a
// "Select" under the occupation list) and writes the labels in normal case.
func cleanOptions(opts []reference.Option) []reference.Option {
	out := make([]reference.Option, 0, len(opts))
	for _, o := range opts {
		v, l := strings.TrimSpace(o.Value), strings.TrimSpace(o.Label)
		if v == "" || strings.Contains(strings.ToLower(l), "select") && strings.HasPrefix(l, "-") {
			continue
		}
		out = append(out, reference.Option{Value: o.Value, Label: titleCase(l)})
	}
	return out
}

const industryOther = "Others (Please specify)"

// cdcIndustries are CDC's own Occupation Industry radios (exact values it accepts).
var cdcIndustries = []string{"Arms and Ammunition", "Dealer in precious metals/ stones", "Exchange Company", "General Trader/Proprietor", "Jeweller", "Property Builder & Developer", "Real Estate Agent"}

// extraIndustries are everyday industries offered on top of CDC's (testing.pypsx.com
// PROFESSION_INDUSTRY_EXTRA). CDC accepts only its own values, so one of these is
// sent as "Others (Please specify)" with its name typed in (industryForCDC).
var extraIndustries = []string{
	"Agriculture, Forestry & Fishing", "Manufacturing & Industrial Production",
	"Construction & Engineering", "Energy, Utilities & Mining",
	"Wholesale & Retail Trade", "Import/Export",
	"Transportation, Logistics & Warehousing",
	"Information Technology & Telecommunications", "Banking & Financial Services",
	"Insurance", "Legal Services", "Accounting & Audit",
	"Consulting & Business Services", "Healthcare & Medical Services",
	"Pharmaceuticals", "Education & Training", "Hospitality, Food & Tourism",
	"Travel & Aviation", "Media, Entertainment & Advertising", "Textiles & Apparel",
	"Automobiles & Auto Parts", "Government & Public Administration",
	"Non-Profit & Religious Organizations", "Personal & Household Services",
}

// industryChoices: CDC's and the everyday ones, A to Z, "Others" last.
func industryChoices() []reference.Option {
	all := append(append([]string{}, cdcIndustries...), extraIndustries...)
	sort.Strings(all)
	out := make([]reference.Option, 0, len(all)+1)
	for _, v := range all {
		out = append(out, reference.Option{Value: v, Label: v})
	}
	return append(out, reference.Option{Value: industryOther, Label: industryOther})
}

func isExtraIndustry(v string) bool { return contains(extraIndustries, v) }

// searchPlaceholder is the hint inside a long list's search box.
func searchPlaceholder(item string) string {
	switch item {
	case "P52_PERMANENT_CITY", "P52_CURRENT_MAILING_CITY", "P54_EMPLOYER_CITY":
		return "Type to search your city"
	case "P54_PROFESSION_OCCUPATION_INDUSTRY":
		return "Type to search your industry"
	case "P52_COUNTRY_OF_BIRTH", "P54_EMPLOYER_COUNTRY", "P55_TAX_RESIDENCE_COUNTRY", "P55_COUNTRY_NATIONALITY2":
		return "Type to search a country"
	}
	return "Type to search"
}
