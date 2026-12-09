package cgp

import (
	"net/url"
	"sort"
	"strings"
)

// Read back what CGP already holds in the user's saved draft — port of
// flow/saved_draft.py (extract + field maps). Full concurrent page sweep lives
// behind the resume/schema path; this package owns the pure extract contract
// the Python tests pin (rendered vs unknown vs values).

// ItemToField maps CGP item ids to wizard field names (flow/saved_draft.ITEM_TO_FIELD).
// Kept here (not only in reference) so extract stays faithful to the Python module.
var SavedDraftItemToField = map[string]string{
	"P50_IBAN": "iban", "P50_BANK_NAME": "bank_name",
	"P50_EMAIL_ADDRESS": "email", "P50_MOBILE_NUMBER": "mobile",
	"P50_BELONG_TO": "mobile_belongs_to",
	"P50_RELATIVE_NAME_COMPANY_NAME": "relative_name", "P50_RELATIVE_CNIC": "relative_cnic",
	"P52_SALUTATION": "salutation", "P52_FULL_NAME": "full_name",
	"P52_FATHER_HUSBAND_RELATIONSHIP": "father_husband_relationship",
	"P52_FATHER_HUSBAND_NAME": "father_husband_name",
	"P52_UIN_DOC_TYPE": "cnic_doc_type", "P52_UIN_DATE_OF_ISSUANCE": "cnic_issue_date",
	"P52_UIN_DATE_OF_EXPIRY": "cnic_expiry_date", "P52_COUNTRY_OF_BIRTH": "country_of_birth",
	"P52_DATE_OF_BIRTH": "date_of_birth", "P52_GENDER": "gender",
	"P52_MARITAL_STATUS": "marital_status", "P52_PLACE_OF_BIRTH": "birthplace",
	"P52_ACCOUNT_TYPE": "account_type",
	"P52_PERMANENT_ADDRESS": "permanent_address", "P52_PERMANENT_CITY": "permanent_city",
	"P52_PERMANENT_PROVINCE_CODE": "permanent_province",
	"P52_CURRENT_MAILING_ADDRESS": "mailing_address", "P52_CURRENT_MAILING_CITY": "mailing_city",
	"P52_CURRENT_MAILING_PROVINCE_CODE": "mailing_province",
	"P54_SOURCE_EARNING_INCOME": "source_of_income",
	"P54_OTHER_SOURCE_EARNING_INCOME": "other_source",
	"P54_GROSS_ANNUAL_INCOME": "gross_annual_income",
	"P54_PROFESSION_OCCUPATION_INDUSTRY": "profession_industry",
	"P54_INDUSTRY_OTHER": "industry_other", "P54_FUND_PROVIDER": "fund_provider",
	"P54_NAME_OF_EMPLOYER_BUSINESS": "employer_name", "P54_JOB_TITLE": "job_title",
	"P54_DEPARTMENT": "department", "P54_EMPLOYER_ADDRESS": "employer_address",
	"P54_EMPLOYER_CITY": "employer_city", "P54_EMPLOYER_COUNTRY": "employer_country",
	"P54_NOMINEE": "nominee_relation", "P54_NOMINEE_NAME": "nominee_name",
	"P54_NOMINEE_NIC": "nominee_cnic", "P54_NOM_DOC_TYPE": "nominee_doc_type",
	"P54_NOM_ISSUE_DATE": "nominee_issue_date", "P54_NOM_EXPIRY_DATE": "nominee_expiry_date",
	"P54_NOM_CONTACT_NO": "nominee_contact",
	"P54_ZAKAT_STATUS": "zakat_status", "P54_ZAKAT_DECLARATION_DATE": "zakat_declaration_date",
	"P55_TAX_RESIDENCE_COUNTRY": "tax_residence_country", "P55_TIN": "tax_tin",
	"P55_USA_TIN": "fatca_tin", "P55_USA_PASSPORT_NUMBER": "fatca_usa_passport",
	"P55_PEP_YES_REASON": "screen_pep_reason",
	"P55_ACCOUNT_OPEN_REFUSED_REASON": "screen_refused_reason",
	"P55_LINK_OFFSHORE_TAX_REASON": "screen_offshore_reason",
	"P55_DEAL_PRECIOUS_ITEMS_REASON": "screen_precious_reason",
	"P55_COUNTRY_NATIONALITY2": "second_nationality",
}

// yesNoShape: "yesno" → "Yes"/"No", "bool" → true/false as string "true"/"false"
// for JSON-friendly map[string]any via ExtractSavedDraft.
type yesNoSpec struct {
	Field string
	Shape string // yesno | bool
}

// SavedDraftYesNoToField (flow/saved_draft.YESNO_TO_FIELD; P54_NOMINEE deliberately absent).
var SavedDraftYesNoToField = map[string]yesNoSpec{
	"P55_USA_PERSON":                 {"fatca_applies", "yesno"},
	"P55_USA_BIRTH":                  {"fatca_birth_usa", "yesno"},
	"P55_USA_MAIL_ADDRESS":           {"fatca_usa_address", "yesno"},
	"P55_USA_ADDRESS":                {"fatca_usa_poa", "yesno"},
	"P55_USA_TELEPHONE_NUMBER":       {"fatca_usa_phone", "yesno"},
	"P55_PEP":                        {"screen_pep", "bool"},
	"P55_ACCOUNT_OPEN_REFUSED":       {"screen_refused", "bool"},
	"P55_LINK_OFFSHORE_TAX_COUNTRIES": {"screen_offshore", "bool"},
	"P55_DEAL_PRECIOUS_ITEMS":        {"screen_precious", "bool"},
	"P55_DUAL_NATIONAL":              {"screen_dual_national", "bool"},
}

// SavedDraftPages is (page, sub-step, prefix, path) — flow/saved_draft.PAGES.
var SavedDraftPages = []struct {
	Page, Step, Prefix, Path string
}{
	{"50", "2", "p50", IdentityPage},
	{"50", "3", "p50", IdentityPage},
	{"50", "4", "p50", IdentityPage},
	{"52", "1", "p52", PersonalPage},
	{"52", "2", "p52", PersonalPage},
	{"54", "1", "p54", ProfessionPage},
	{"54", "3", "p54", NomineePage},
	{"54", "4", "p54", ZakatPage},
	{"55", "1", "p55", FatcaPage},
	{"55", "2", "p55", SddPage},
}

// SavedDraftPageURL builds a page GET for a specific sub-step (flow/saved_draft.page_url).
func SavedDraftPageURL(pagePath, prefix, cnic, instance, step string) string {
	v := url.Values{}
	v.Set(prefix+"_uin", cnic)
	v.Set(prefix+"_current_step", step)
	v.Set("session", instance)
	return pagePath + "?" + v.Encode()
}

// SavedDraft is what CGP holds, in our field names — and what it did not tell us
// (flow/saved_draft.SavedDraft).
type SavedDraft struct {
	Values           map[string]any
	PagesWithAnswers []string
	Unreadable       []string
	Rendered         []string
	Unknown          []string
}

func asYesNo(raw, shape string) any {
	truthy := false
	u := strings.ToUpper(strings.TrimSpace(raw))
	switch u {
	case "Y", "YES", "TRUE", "1":
		truthy = true
	}
	if shape == "bool" {
		return truthy
	}
	if truthy {
		return "Yes"
	}
	return "No"
}

func fieldNameFor(itemID string) string {
	if yn, ok := SavedDraftYesNoToField[itemID]; ok {
		return yn.Field
	}
	return SavedDraftItemToField[itemID]
}

// ExtractSavedDraft maps one rendered page's items onto our field names
// (flow/saved_draft.extract). Returns (values, rendered).
func ExtractSavedDraft(html, prefix string) (map[string]any, []string) {
	items := DiscoverItems(html, strings.ToUpper(prefix)+"_")
	out := map[string]any{}
	var rendered []string
	for itemID, spec := range items {
		name := fieldNameFor(itemID)
		if name == "" {
			continue
		}
		rendered = append(rendered, name)
		value := strings.TrimSpace(spec.Value)
		if value == "" {
			continue
		}
		if yn, ok := SavedDraftYesNoToField[itemID]; ok {
			out[name] = asYesNo(value, yn.Shape)
		} else {
			out[name] = value
		}
	}
	sort.Strings(rendered)
	return out, rendered
}

// MappedFieldsByPrefix pairs query-prefix with field name (flow/saved_draft._MAPPED_FIELDS_BY_PREFIX).
func MappedFieldsByPrefix() [][2]string {
	seen := map[string]bool{}
	var out [][2]string
	add := func(itemID, name string) {
		prefix := strings.ToLower(strings.SplitN(itemID, "_", 2)[0])
		key := prefix + "|" + name
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, [2]string{prefix, name})
	}
	for id, name := range SavedDraftItemToField {
		add(id, name)
	}
	for id, yn := range SavedDraftYesNoToField {
		add(id, yn.Field)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}
