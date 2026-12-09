package reference

import (
	"sort"
	"strings"
)

// ItemToField maps CGP item ids to wizard field names (flow/saved_draft.ITEM_TO_FIELD).
var ItemToField = map[string]string{
	"P50_IBAN": "iban", "P50_BANK_NAME": "bank_name",
	"P50_EMAIL_ADDRESS": "email", "P50_MOBILE_NUMBER": "mobile",
	"P50_BELONG_TO":                  "mobile_belongs_to",
	"P50_RELATIVE_NAME_COMPANY_NAME": "relative_name", "P50_RELATIVE_CNIC": "relative_cnic",
	"P52_SALUTATION": "salutation", "P52_FULL_NAME": "full_name",
	"P52_FATHER_HUSBAND_RELATIONSHIP": "father_husband_relationship",
	"P52_FATHER_HUSBAND_NAME":         "father_husband_name",
	"P52_UIN_DOC_TYPE":                "cnic_doc_type", "P52_UIN_DATE_OF_ISSUANCE": "cnic_issue_date",
	"P52_UIN_DATE_OF_EXPIRY": "cnic_expiry_date", "P52_COUNTRY_OF_BIRTH": "country_of_birth",
	"P52_DATE_OF_BIRTH": "date_of_birth", "P52_GENDER": "gender",
	"P52_MARITAL_STATUS": "marital_status", "P52_PLACE_OF_BIRTH": "birthplace",
	"P52_ACCOUNT_TYPE":      "account_type",
	"P52_PERMANENT_ADDRESS": "permanent_address", "P52_PERMANENT_CITY": "permanent_city",
	"P52_PERMANENT_PROVINCE_CODE": "permanent_province",
	"P52_CURRENT_MAILING_ADDRESS": "mailing_address", "P52_CURRENT_MAILING_CITY": "mailing_city",
	"P52_CURRENT_MAILING_PROVINCE_CODE":  "mailing_province",
	"P54_SOURCE_EARNING_INCOME":          "source_of_income",
	"P54_OTHER_SOURCE_EARNING_INCOME":    "other_source",
	"P54_GROSS_ANNUAL_INCOME":            "gross_annual_income",
	"P54_PROFESSION_OCCUPATION_INDUSTRY": "profession_industry",
	"P54_INDUSTRY_OTHER":                 "industry_other", "P54_FUND_PROVIDER": "fund_provider",
	"P54_NAME_OF_EMPLOYER_BUSINESS": "employer_name", "P54_JOB_TITLE": "job_title",
	"P54_DEPARTMENT": "department", "P54_EMPLOYER_ADDRESS": "employer_address",
	"P54_EMPLOYER_CITY": "employer_city", "P54_EMPLOYER_COUNTRY": "employer_country",
	"P54_NOMINEE": "nominee_relation", "P54_NOMINEE_NAME": "nominee_name",
	"P54_NOMINEE_NIC": "nominee_cnic", "P54_NOM_DOC_TYPE": "nominee_doc_type",
	"P54_NOM_ISSUE_DATE": "nominee_issue_date", "P54_NOM_EXPIRY_DATE": "nominee_expiry_date",
	"P54_NOM_CONTACT_NO": "nominee_contact",
	"P54_ZAKAT_STATUS":   "zakat_status", "P54_ZAKAT_DECLARATION_DATE": "zakat_declaration_date",
	"P54_ZAKAT_RELIGION":        "zakat_religion",
	"P55_TAX_RESIDENCE_COUNTRY": "tax_residence_country", "P55_TIN": "tax_tin",
	"P55_USA_TIN": "fatca_tin", "P55_USA_PASSPORT_NUMBER": "fatca_usa_passport",
	"P55_PEP_YES_REASON":              "screen_pep_reason",
	"P55_ACCOUNT_OPEN_REFUSED_REASON": "screen_refused_reason",
	"P55_LINK_OFFSHORE_TAX_REASON":    "screen_offshore_reason",
	"P55_DEAL_PRECIOUS_ITEMS_REASON":  "screen_precious_reason",
	"P55_COUNTRY_NATIONALITY2":        "second_nationality",
}

var yesNoToField = map[string]string{
	"P55_USA_PERSON": "fatca_applies", "P55_USA_BIRTH": "fatca_birth_usa",
	"P55_USA_MAIL_ADDRESS": "fatca_usa_address", "P55_USA_ADDRESS": "fatca_usa_poa",
	"P55_USA_TELEPHONE_NUMBER": "fatca_usa_phone",
	"P55_PEP":                  "screen_pep", "P55_ACCOUNT_OPEN_REFUSED": "screen_refused",
	"P55_LINK_OFFSHORE_TAX_COUNTRIES": "screen_offshore",
	"P55_DEAL_PRECIOUS_ITEMS":         "screen_precious", "P55_DUAL_NATIONAL": "screen_dual_national",
}

var schemaItemAliases = map[string]string{
	"P52_PERMANENT_PROVINCE":       "P52_PERMANENT_PROVINCE_CODE",
	"P52_CURRENT_MAILING_PROVINCE": "P52_CURRENT_MAILING_PROVINCE_CODE",
}

var baselinePages = []string{"52.1", "52.2", "55.1"}

// eitherOr: CDC refuses the pair when both are blank. The codes are source_earning_income
// values (household, housewife, retired, student), so the list is named beside them; the old
// key when_occupation_in stays for callers that read it (PR 2).
var eitherOr = map[string]any{
	"other_source": map[string]any{
		"satisfied_by":             "fund_provider",
		"when_occupation_in":       []string{"P015", "P006", "P005", "P013"},
		"when_source_of_income_in": []string{"P015", "P006", "P005", "P013"},
		"catalog":                  "source_earning_income",
		"reason":                   "Answer at least one of the two; either one alone is enough.",
	},
}

var mailingFields = []string{"mailing_address", "mailing_city", "mailing_province"}

// tinDisabledFor is CDC's rule (CDC_PROTECTED D5, read live): no TIN for PAK or CO1. CO1 is not
// in the tax_residence_country list partners are given, so field-rules names only the codes
// that list has (publicCodes); the rule itself is unchanged.
var tinDisabledFor = []string{"PAK", "CO1"}

// filledByPyPSX names the items CDC requires that pyPSX answers itself when the person did not
// (cgp/personal.go: country PAK, mailing country the same, resident status 7). field-rules gave
// CDC's item ids for them; partners get our names (PR 2).
var filledByPyPSX = map[string]string{
	"P52_PERMANENT_COUNTRY":       "permanent_country",
	"P52_CURRENT_MAILING_COUNTRY": "mailing_country",
	"P52_RESIDENT_STATUS":         "resident_status",
}

// zakatReligion: on status 7 CDC shows the religion, required, and no date, on Sahulat and
// Normal (CDC_PROTECTED Z1, read live 2026-11-07 on 9899 and 2509). CDC's captured schema
// predates the item, so it is added here. It is free text.
const zakatReligion = "zakat_religion"

var requiredOverrides = map[string][]string{"NOR": {"birthplace"}, "ASN": {}}

func ourName(itemID string) string {
	if a, ok := schemaItemAliases[itemID]; ok {
		itemID = a
	}
	if n, ok := yesNoToField[itemID]; ok {
		return n
	}
	return ItemToField[itemID]
}

func named(itemIDs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range itemIDs {
		if n := ourName(id); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func gateable(s *Schema, page string) []string {
	var out []string
	for id, f := range s.Pages[page] {
		if f.Visible && f.Required && !f.ReadOnly {
			out = append(out, id)
		}
	}
	return out
}

// FieldRules returns the offline field-rules table for one account type
// (reference/field_rules.py::rules).
func FieldRules(accountType string) (map[string]any, error) {
	s, err := Load(accountType)
	if err != nil {
		return nil, err
	}
	alwaysSet := map[string]bool{}
	for _, page := range baselinePages {
		for _, n := range named(gateable(s, page)) {
			alwaysSet[n] = true
		}
	}
	for _, m := range mailingFields {
		delete(alwaysSet, m)
	}
	for _, drop := range []string{"zakat_status", "zakat_declaration_date", "source_of_income", "gross_annual_income", "other_source"} {
		delete(alwaysSet, drop)
	}
	delete(alwaysSet, "other_source")
	for _, o := range requiredOverrides[accountType] {
		alwaysSet[o] = true
	}
	always := make([]string, 0, len(alwaysSet))
	for k := range alwaysSet {
		always = append(always, k)
	}
	sort.Strings(always)

	occupation := map[string]any{}
	for code, cond := range s.OccupationConditionals {
		req := named(diff(cond.RequiredVisible, cond.ReadOnlyVisible))
		occupation[code] = map[string]any{
			"visible":  named(cond.VisibleFields),
			"required": req,
		}
	}
	zakat := map[string]any{}
	for status, cond := range s.ZakatConditionals {
		visible, required := named(cond.VisibleFields), named(cond.RequiredVisible)
		if status == "7" {
			visible, required = withName(visible, zakatReligion), withName(required, zakatReligion)
		}
		zakat[status] = map[string]any{
			"visible":  visible,
			"required": required,
		}
	}
	fatca := map[string]any{}
	baseline55 := map[string]bool{}
	for _, n := range named(gateable(s, "55.1")) {
		baseline55[n] = true
	}
	for trigger, cond := range s.FatcaConditionals {
		name := ourName(trigger)
		if name == "" {
			continue
		}
		var reveals []string
		for _, id := range cond.Reveals {
			if n := ourName(id); n != "" && !baseline55[n] {
				reveals = append(reveals, n)
			}
		}
		sort.Strings(reveals)
		fatca[name] = reveals
	}
	lifetime := map[string][]string{}
	for key, rows := range s.LifetimeConditional {
		var names []string
		for id, f := range rows {
			if f.Visible && f.Required && !f.ReadOnly {
				if n := ourName(id); n != "" {
					names = append(names, n)
				}
			}
		}
		sort.Strings(names)
		lifetime[key] = names
	}

	// Required by CDC, answered by pyPSX: never a CDC item id in the answer (PR 2).
	unmapped := []string{}
	for _, page := range baselinePages {
		for _, id := range gateable(s, page) {
			if ourName(id) == "" {
				unmapped = append(unmapped, publicItemName(id))
			}
		}
	}
	sort.Strings(unmapped)

	return map[string]any{
		"account_type":                   accountType,
		"always":                         always,
		"occupation":                     occupation,
		"zakat":                          zakat,
		"fatca":                          fatca,
		"either_or":                      eitherOr,
		"mailing_only_when_differs":      mailingFields,
		"tin_disabled_for_tax_residence": publicCodes(tinDisabledFor, "tax_residence_country"),
		"lifetime":                       lifetime,
		"unmapped_required":              unmapped,
		"filled_by_pypsx":                unmapped,
		"questions":                      questions(s),
		"captured_at":                    s.CapturedAt,
	}, nil
}

// withName adds a name to a sorted list once.
func withName(list []string, name string) []string {
	for _, n := range list {
		if n == name {
			return list
		}
	}
	out := append(append([]string{}, list...), name)
	sort.Strings(out)
	return out
}

// publicItemName is a CDC item's name for partners: ours when pyPSX has one, else the item
// without its page prefix, lower case (P52_FOO_BAR -> foo_bar), never the page id.
func publicItemName(id string) string {
	if n, ok := filledByPyPSX[id]; ok {
		return n
	}
	if n := ourName(id); n != "" {
		return n
	}
	if i := strings.Index(id, "_"); i > 0 && strings.HasPrefix(id, "P") {
		id = id[i+1:]
	}
	return strings.ToLower(id)
}

// publicCodes keeps the codes a partner can find in the named choice list.
func publicCodes(codes []string, catalog string) []string {
	opts, err := CatalogOptions(catalog)
	if err != nil {
		return codes
	}
	in := map[string]bool{}
	for _, o := range opts {
		in[o.Value] = true
	}
	out := []string{}
	for _, c := range codes {
		if in[c] {
			out = append(out, c)
		}
	}
	return out
}

// Question is one field's words for a partner's own screens or help text (PR 2: a hosted
// key could read only the keys). Label is CDC's own wording as captured, plain text.
type Question struct {
	Label   string `json:"label"`
	Type    string `json:"type"`              // text, select, date or yes_no
	Catalog string `json:"catalog,omitempty"` // GET /v1/kyc/catalogs/{catalog} for a select
	Hint    string `json:"hint,omitempty"`
}

// questions labels every field-rules key from the captured schema (first page that has it).
func questions(s *Schema) map[string]Question {
	out := map[string]Question{}
	pages := make([]string, 0, len(s.Pages))
	for p := range s.Pages {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, p := range pages {
		ids := make([]string, 0, len(s.Pages[p]))
		for id := range s.Pages[p] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			name := ourName(id)
			if name == "" {
				continue
			}
			if _, done := out[name]; done {
				continue
			}
			f := s.Pages[p][id]
			label := plainLabel(f.Label)
			if label == "" {
				continue
			}
			q := Question{Label: label, Type: "text"}
			switch {
			case yesNoToField[id] != "":
				q.Type = "yes_no"
			case itemCatalogs[id] != "" || f.IsDropdown():
				q.Type, q.Catalog = "select", itemCatalogs[id]
			case strings.Contains(name, "date"):
				q.Type = "date"
			}
			out[name] = q
		}
	}
	out[zakatReligion] = Question{Label: "Religion", Type: "text",
		Hint: "Asked when the zakat status is 7 (not applicable). CDC then asks for the affidavit in Documents."}
	return out
}

// plainLabel: one line of words, no markup or trailing asterisk or colon.
func plainLabel(l string) string {
	l = strings.Join(strings.Fields(l), " ")
	l = strings.TrimRight(l, " *:")
	if strings.ContainsAny(l, "<>{}") {
		return ""
	}
	return l
}

func diff(a, b []string) []string {
	drop := map[string]bool{}
	for _, x := range b {
		drop[x] = true
	}
	var out []string
	for _, x := range a {
		if !drop[x] {
			out = append(out, x)
		}
	}
	return out
}

// CatalogNames maps short names to embedded JSON filenames (without .json).
var CatalogNames = map[string]string{
	"account_type":                   "P113_ACCOUNT_TYPE",
	"belong_to":                      "P50_BELONG_TO",
	"country_of_birth":               "P52_COUNTRY_OF_BIRTH",
	"father_husband_relationship":    "P52_FATHER_HUSBAND_RELATIONSHIP",
	"gender":                         "P52_GENDER",
	"marital_status":                 "P52_MARITAL_STATUS",
	"permanent_city":                 "P52_PERMANENT_CITY",
	"permanent_country":              "P52_PERMANENT_COUNTRY",
	"permanent_province":             "P52_PERMANENT_PROVINCE",
	"salutation":                     "P52_SALUTATION",
	"uin_doc_type":                   "P52_UIN_DOC_TYPE",
	"employer_country":               "P54_EMPLOYER_COUNTRY",
	"fund_provider":                  "P54_FUND_PROVIDER",
	"gross_annual_income":            "P54_GROSS_ANNUAL_INCOME",
	"gross_annual_income_normal":     "P54_GROSS_ANNUAL_INCOME_NOR",
	"nominee_relation":               "P54_NOMINEE",
	"nom_doc_type":                   "P54_NOM_DOC_TYPE",
	"profession_occupation_industry": "P54_PROFESSION_OCCUPATION_INDUSTRY",
	"source_earning_income":          "P54_SOURCE_EARNING_INCOME",
	"zakat_status":                   "P54_ZAKAT_STATUS",
	"country_nationality2":           "P55_COUNTRY_NATIONALITY2",
	"tax_residence_country":          "P55_TAX_RESIDENCE_COUNTRY",
	"stock_broker_list":              "P62_STOCK_BROKER_LIST",
	// Page 62's risk questions (captured labels and codes; see data/P62_*.json), by our names
	// since PR 2; the P62_* names still answer (hiddenCatalogs in catalogs.go).
	"age_bracket": "P62_AGE_BRACKET", "investment_time_horizon": "P62_TIME_HORIZON_INVESTMENT",
	"risk_appetite": "P62_RISK_APPETITE", "investment_objective": "P62_PRIMARY_OBJECTIVE_INVESTMENT",
	"income_proportion_invested": "P62_MONTHLY_INCOME_PROPORTION", "investment_experience": "P62_EXPERIENCE_MATTERS_INVESTMENT",
	"investment_amount": "P62_INVESTMENT_AMOUNT", "investment_basis": "P62_YOUR_INVESTMENT_BASED_ON",
}

// LoadCatalog returns a dropdown catalog JSON by short name or filename stem.
func LoadCatalog(name string) ([]byte, error) {
	stem := CatalogNames[name]
	if stem == "" {
		stem = strings.TrimSuffix(name, ".json")
	}
	return dataFS.ReadFile("data/" + stem + ".json")
}
