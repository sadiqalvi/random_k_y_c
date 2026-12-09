package cgp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Personal Information & Address — CGP page 52 (Go port of flow/personal.py).
//
// Page 52 has TWO sub-steps, each owning one submit:
//   - current_step=1 — identity: name, parentage, CNIC dates, birth, gender,
//     marital status. Saved with Next_Personal.
//   - current_step=2 — contact & address: permanent + mailing blocks, resident
//     status. Advanced with Proceed_mobile.
//
// Everything on sub-step 1 arrives NADRA-prefilled — the user should see it
// filled, not retype what CDC already knows (Stage 1 caching, §14.2). Only items
// the caller actually answers are sent; a blank never overwrites CGP's prefill
// (the answered-only rule). Two subtleties from the live captures:
//   - Province travels in *_PROVINCE_CODE (the visible select is display-only;
//     CGP's own city->province Dynamic Action fills the code — see ResolveProvinces).
//   - Readonly NADRA fields (P52_UIN, P52_MOTHER_NAME) are never sent back, and
//     the fields an Asaan/Sahulat profile locks (ASAANLockedItems) are dropped.

const PersonalPage = "/cdc/cgp/r/centralized-gateway-portal/personal-info"

// Account-type codes (flow/account_type.py).
const (
	AccountAsaan  = "ASN"
	AccountNormal = "NOR"
)

// aksaFields prefers the unambiguous read-only AKSA items; aksaFallbackFields
// reads the editable twins CGP pre-fills with the same NADRA values, so a read
// works whichever sub-step we land on.
var aksaFields = [][2]string{
	{"full_name", "P52_AKSA_FULLNAME"},
	{"father_husband_name", "P52_AKSA_FATHER_HUSBAND_NAME"},
	{"current_address", "P52_AKSA_CURRENT_ADDR"},
	{"permanent_address", "P52_AKSA_PERM_ADDR"},
	{"birthplace", "P52_AKSA_BIRTHPLACE"},
}

var aksaFallbackFields = [][2]string{
	{"current_address", "P52_CURRENT_MAILING_ADDRESS"},
	{"permanent_address", "P52_PERMANENT_ADDRESS"},
	{"full_name", "P52_FULL_NAME"},
	{"father_husband_name", "P52_FATHER_HUSBAND_NAME"},
	{"birthplace", "P52_PLACE_OF_BIRTH"},
}

// personalItems are the identity sub-step's items, in CGP's render order.
var personalItems = []string{
	"P52_SALUTATION", "P52_FULL_NAME", "P52_FATHER_HUSBAND_RELATIONSHIP",
	"P52_FATHER_HUSBAND_NAME", "P52_UIN_DOC_TYPE", "P52_UIN",
	"P52_UIN_DATE_OF_ISSUANCE", "P52_UIN_DATE_OF_EXPIRY", "P52_UIN_LIFETIME",
	"P52_COUNTRY_OF_BIRTH", "P52_DATE_OF_BIRTH", "P52_GENDER",
	"P52_MARITAL_STATUS", "P52_MOTHER_NAME", "P52_PLACE_OF_BIRTH",
}

// CDCFills are the questions nobody can change on CGP: CDC fills them from NADRA
// (owner, 2026-11-30, Q4 for Phase B1: "a field the person can never edit on CGP is
// hidden, never shown to fill"). Static, beside the schema's own read-only items
// (reference/data/schema_*.json: P52_UIN, P52_MOTHER_NAME, P52_PLACE_OF_BIRTH,
// P52_UIN_DATE_OF_EXPIRY, Sahulat's P52_MARITAL_STATUS), which are hidden by the
// schema. The form never shows them, the draft never keeps them, and the
// submission never sends them (PersonalItems, AddressItems' callers).
var CDCFills = map[string]bool{
	"P52_SALUTATION":                  true,
	"P52_FATHER_HUSBAND_RELATIONSHIP": true,
	"P52_PERMANENT_ADDRESS":           true,
	"P52_PERMANENT_CITY":              true,
	"P52_PERMANENT_PROVINCE_CODE":     true,
}

// readonlyPersonal come from the biometric/NADRA match and must never be sent
// back as if the user edited them.
var readonlyPersonal = []string{"P52_UIN", "P52_MOTHER_NAME"}

// ASAANLockedItems are disabled+cleared by page 52's Dynamic Action for an
// Asaan/Sahulat profile — sending one back contradicts the portal.
var ASAANLockedItems = []string{
	"P52_MARITAL_STATUS", "P52_LANDLINE_OFFICE", "P52_LANDLINE_RESIDENTIAL",
	"P52_PLACE_OF_BIRTH",
}

// AksaProfile is NADRA/biometric-matched reference data CGP shows on page 52. All
// fields optional — an absent field reads as unknown, never as "NADRA has nothing".
type AksaProfile struct {
	FullName          string
	FatherHusbandName string
	CurrentAddress    string
	PermanentAddress  string
	Birthplace        string
}

// PersonalPrefill is page 52 sub-step 1 exactly as CGP rendered it: only the
// items CGP actually rendered (Values), their real option sets (Options), and
// what CGP itself locks/demands (Readonly/Required). AccountType is the hidden,
// server-set P52_ACCOUNT_TYPE — the authority on which fields this page accepts.
type PersonalPrefill struct {
	Values      map[string]string
	Options     map[string][][2]string
	Readonly    []string
	Required    []string
	Aksa        AksaProfile
	AccountType string
}

// ParseAksa reads NADRA's own reference values, preferring the AKSA items.
func ParseAksa(pageHTML string) AksaProfile {
	values := map[string]string{}
	for _, source := range [][][2]string{aksaFields, aksaFallbackFields} {
		ids := make([]string, 0, len(source))
		for _, kv := range source {
			ids = append(ids, kv[1])
		}
		found := ReadItems(pageHTML, ids)
		for _, kv := range source {
			key, itemID := kv[0], kv[1]
			if values[key] != "" {
				continue
			}
			if got := strings.TrimSpace(found[itemID]); got != "" {
				values[key] = got
			}
		}
	}
	return AksaProfile{
		FullName:          values["full_name"],
		FatherHusbandName: values["father_husband_name"],
		CurrentAddress:    values["current_address"],
		PermanentAddress:  values["permanent_address"],
		Birthplace:        values["birthplace"],
	}
}

// ParsePersonalPrefill reads the identity sub-step, including which items CGP
// locks. Readonly is what the page actually marks, unioned with readonlyPersonal
// as a floor. It does NOT discover ASAANLockedItems (those are locked by a
// page-init Dynamic Action invisible in the raw HTML) — that lock is applied as a
// rule by PersonalItems/AsaanLocked.
func ParsePersonalPrefill(pageHTML string) PersonalPrefill {
	items := DiscoverItems(pageHTML, "P52_")
	values := map[string]string{}
	options := map[string][][2]string{}
	readonlySet := map[string]bool{}
	var required []string
	for _, k := range personalItems {
		spec, ok := items[k]
		if !ok {
			continue
		}
		values[k] = spec.Value
		if len(spec.Options) > 0 {
			options[k] = spec.Options
		}
		if spec.Readonly {
			readonlySet[k] = true
		}
		if spec.Required {
			required = append(required, k)
		}
	}
	for _, k := range readonlyPersonal {
		readonlySet[k] = true
	}
	readonly := make([]string, 0, len(readonlySet))
	for k := range readonlySet {
		readonly = append(readonly, k)
	}
	sort.Strings(readonly)
	sort.Strings(required)
	accountType := ""
	if spec, ok := items["P52_ACCOUNT_TYPE"]; ok {
		accountType = strings.TrimSpace(spec.Value)
	}
	return PersonalPrefill{
		Values: values, Options: options, Readonly: readonly, Required: required,
		Aksa: ParseAksa(pageHTML), AccountType: accountType,
	}
}

// PersonalDetailsAnswers is page 52 sub-step 1's answer set. Note CountryOfBirth
// is NOT defaulted to "PAK" — a non-empty default would silently overwrite a real
// non-PAK answer whenever a caller does not restate it.
type PersonalDetailsAnswers struct {
	Salutation                string `json:"salutation,omitempty"`
	FullName                  string `json:"full_name,omitempty"`
	FatherHusbandRelationship string `json:"father_husband_relationship,omitempty"` // FATHER | HUSBAND
	FatherHusbandName         string `json:"father_husband_name,omitempty"`
	CNICDocType               string `json:"cnic_doc_type,omitempty"` // smartid (SNIC) | idcard (CNIC)
	CNICIssueDate             string `json:"cnic_issue_date,omitempty"` // DD/MM/YYYY or YYYY-MM-DD
	CNICExpiryDate            string `json:"cnic_expiry_date,omitempty"` // omitted when lifetime
	CNICLifetime              *bool  `json:"cnic_lifetime,omitempty"` // nil = unknown
	CountryOfBirth            string `json:"country_of_birth,omitempty"`
	DateOfBirth               string `json:"date_of_birth,omitempty"`
	Gender                    string `json:"gender,omitempty"` // M | F
	MaritalStatus             string `json:"marital_status,omitempty"` // Normal only
	PlaceOfBirth              string `json:"place_of_birth,omitempty"` // Normal only
	AccountType               string `json:"account_type,omitempty"` // selects ASAANLockedItems; nil-equiv "" locks nothing
}

func (a *PersonalDetailsAnswers) UnmarshalJSON(data []byte) error {
	type Alias PersonalDetailsAnswers
	var aux struct {
		Alias
		PascalFullName                  string `json:"FullName"`
		PascalSalutation                string `json:"Salutation"`
		PascalFatherHusbandRelationship string `json:"FatherHusbandRelationship"`
		PascalFatherHusbandName         string `json:"FatherHusbandName"`
		PascalCNICDocType               string `json:"CNICDocType"`
		PascalCNICIssueDate             string `json:"CNICIssueDate"`
		PascalCNICExpiryDate            string `json:"CNICExpiryDate"`
		PascalCNICLifetime              *bool  `json:"CNICLifetime"`
		PascalCountryOfBirth            string `json:"CountryOfBirth"`
		PascalDateOfBirth               string `json:"DateOfBirth"`
		PascalGender                    string `json:"Gender"`
		PascalMaritalStatus             string `json:"MaritalStatus"`
		PascalPlaceOfBirth              string `json:"PlaceOfBirth"`
		PascalAccountType               string `json:"AccountType"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*a = PersonalDetailsAnswers(aux.Alias)
	if a.FullName == "" {
		a.FullName = aux.PascalFullName
	}
	if a.Salutation == "" {
		a.Salutation = aux.PascalSalutation
	}
	if a.FatherHusbandRelationship == "" {
		a.FatherHusbandRelationship = aux.PascalFatherHusbandRelationship
	}
	if a.FatherHusbandName == "" {
		a.FatherHusbandName = aux.PascalFatherHusbandName
	}
	if a.CNICDocType == "" {
		a.CNICDocType = aux.PascalCNICDocType
	}
	if a.CNICIssueDate == "" {
		a.CNICIssueDate = aux.PascalCNICIssueDate
	}
	if a.CNICExpiryDate == "" {
		a.CNICExpiryDate = aux.PascalCNICExpiryDate
	}
	if a.CNICLifetime == nil {
		a.CNICLifetime = aux.PascalCNICLifetime
	}
	if a.CountryOfBirth == "" {
		a.CountryOfBirth = aux.PascalCountryOfBirth
	}
	if a.DateOfBirth == "" {
		a.DateOfBirth = aux.PascalDateOfBirth
	}
	if a.Gender == "" {
		a.Gender = aux.PascalGender
	}
	if a.MaritalStatus == "" {
		a.MaritalStatus = aux.PascalMaritalStatus
	}
	if a.PlaceOfBirth == "" {
		a.PlaceOfBirth = aux.PascalPlaceOfBirth
	}
	if a.AccountType == "" {
		a.AccountType = aux.PascalAccountType
	}
	return nil
}

// AsaanLocked returns the page-52 items CGP locks for this account type — empty
// for Normal, and empty for unknown ("") because guessing Sahulat would silently
// drop a Normal applicant's marital status and place of birth.
func AsaanLocked(accountType string) map[string]bool {
	if accountType != AccountAsaan {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(ASAANLockedItems))
	for _, k := range ASAANLockedItems {
		out[k] = true
	}
	return out
}

// PersonalItems builds page 52 sub-step 1's payload. Only answered items are sent
// (blank keeps the NADRA prefill); readonly items are never sent; account-type
// locked items are dropped.
func PersonalItems(a PersonalDetailsAnswers) map[string]string {
	locked := AsaanLocked(a.AccountType)
	candidates := map[string]string{
		"P52_SALUTATION":                  a.Salutation,
		"P52_FULL_NAME":                   a.FullName,
		"P52_FATHER_HUSBAND_RELATIONSHIP": a.FatherHusbandRelationship,
		"P52_FATHER_HUSBAND_NAME":         a.FatherHusbandName,
		"P52_UIN_DOC_TYPE":                a.CNICDocType,
		"P52_UIN_DATE_OF_ISSUANCE":        ToCGPDate(a.CNICIssueDate),
		"P52_COUNTRY_OF_BIRTH":            a.CountryOfBirth,
		"P52_DATE_OF_BIRTH":               ToCGPDate(a.DateOfBirth),
		"P52_GENDER":                      a.Gender,
		"P52_MARITAL_STATUS":              a.MaritalStatus,
		"P52_PLACE_OF_BIRTH":              a.PlaceOfBirth,
	}
	items := map[string]string{}
	for k, v := range candidates {
		// Only what the person answered goes: a blank keeps CDC's own value (Q4, B1:
		// never an empty string over CDC's), and a question CDC fills is never sent.
		if strings.TrimSpace(v) != "" && !locked[k] && !CDCFills[k] {
			items[k] = v
		}
	}
	// APEX checkbox: "Y" when checked, omitted when not.
	if a.CNICLifetime != nil && *a.CNICLifetime && !locked["P52_UIN_LIFETIME"] {
		items["P52_UIN_LIFETIME"] = "Y"
	}
	// A lifetime CNIC has no expiry; an UNKNOWN lifetime flag cannot decide either way.
	if !(a.CNICLifetime != nil && *a.CNICLifetime) && strings.TrimSpace(a.CNICExpiryDate) != "" {
		items["P52_UIN_DATE_OF_EXPIRY"] = ToCGPDate(a.CNICExpiryDate)
	}
	return answeredOnly(items)
}

// AddressAnswers is page 52 sub-step 2's answer set. MailingDiffers is a *bool:
// nil = unknown (copy nothing), false = "same as permanent" (copy permanent over
// mailing), true = a distinct mailing address.
type AddressAnswers struct {
	PermanentAddress  string `json:"permanent_address,omitempty"`
	PermanentCity     string `json:"permanent_city,omitempty"`
	MailingDiffers    *bool  `json:"mailing_differs,omitempty"`
	PermanentProvince string `json:"permanent_province,omitempty"`
	MailingAddress    string `json:"mailing_address,omitempty"`
	MailingCity       string `json:"mailing_city,omitempty"`
	MailingProvince   string `json:"mailing_province,omitempty"`
	ResidentStatus    string `json:"resident_status,omitempty"` // default "7" (RESIDENT PAKISTANI — only legal value)
	PermanentCountry  string `json:"permanent_country,omitempty"` // default "PAK"
	MailingCountry    string `json:"mailing_country,omitempty"` // default "PAK"
}

func (a *AddressAnswers) UnmarshalJSON(data []byte) error {
	type Alias AddressAnswers
	var aux struct {
		Alias
		PascalPermanentAddress  string `json:"PermanentAddress"`
		PascalPermanentCity     string `json:"PermanentCity"`
		PascalMailingDiffers    *bool  `json:"MailingDiffers"`
		PascalPermanentProvince string `json:"PermanentProvince"`
		PascalMailingAddress    string `json:"MailingAddress"`
		PascalMailingCity       string `json:"MailingCity"`
		PascalMailingProvince   string `json:"MailingProvince"`
		PascalResidentStatus    string `json:"ResidentStatus"`
		PascalPermanentCountry  string `json:"PermanentCountry"`
		PascalMailingCountry    string `json:"MailingCountry"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*a = AddressAnswers(aux.Alias)
	if a.PermanentAddress == "" {
		a.PermanentAddress = aux.PascalPermanentAddress
	}
	if a.PermanentCity == "" {
		a.PermanentCity = aux.PascalPermanentCity
	}
	if a.MailingDiffers == nil {
		a.MailingDiffers = aux.PascalMailingDiffers
	}
	if a.PermanentProvince == "" {
		a.PermanentProvince = aux.PascalPermanentProvince
	}
	if a.MailingAddress == "" {
		a.MailingAddress = aux.PascalMailingAddress
	}
	if a.MailingCity == "" {
		a.MailingCity = aux.PascalMailingCity
	}
	if a.MailingProvince == "" {
		a.MailingProvince = aux.PascalMailingProvince
	}
	if a.ResidentStatus == "" {
		a.ResidentStatus = aux.PascalResidentStatus
	}
	if a.PermanentCountry == "" {
		a.PermanentCountry = aux.PascalPermanentCountry
	}
	if a.MailingCountry == "" {
		a.MailingCountry = aux.PascalMailingCountry
	}
	return nil
}

// AddressItems builds page 52 sub-step 2's payload (port of address_items). The
// three single-option fields default to their only legal values; the mailing
// block follows MailingDiffers.
func AddressItems(a AddressAnswers) map[string]string {
	var mailingAddress, mailingCity, mailingProvince string
	switch {
	case a.MailingDiffers == nil:
		// unknown: copy nothing
	case *a.MailingDiffers:
		mailingAddress, mailingCity, mailingProvince = a.MailingAddress, a.MailingCity, a.MailingProvince
	default:
		mailingAddress, mailingCity, mailingProvince = a.PermanentAddress, a.PermanentCity, a.PermanentProvince
	}
	permanentCountry := a.PermanentCountry
	if permanentCountry == "" {
		permanentCountry = "PAK"
	}
	mailingCountry := a.MailingCountry
	if mailingCountry == "" {
		mailingCountry = permanentCountry
	}
	residentStatus := a.ResidentStatus
	if residentStatus == "" {
		residentStatus = "7"
	}
	mailingProvinceCode := mailingProvince
	if mailingProvinceCode == "" {
		mailingProvinceCode = a.PermanentProvince
	}
	return answeredOnly(map[string]string{
		"P52_PERMANENT_ADDRESS":             a.PermanentAddress,
		"P52_PERMANENT_CITY":                a.PermanentCity,
		"P52_PERMANENT_PROVINCE_CODE":       a.PermanentProvince,
		"P52_PERMANENT_COUNTRY":             permanentCountry,
		"P52_CURRENT_MAILING_ADDRESS":       mailingAddress,
		"P52_CURRENT_MAILING_CITY":          mailingCity,
		"P52_CURRENT_MAILING_PROVINCE_CODE": mailingProvinceCode,
		"P52_CURRENT_MAILING_COUNTRY":       mailingCountry,
		"P52_RESIDENT_STATUS":               residentStatus,
	})
}

// provinceFromCity maps a city item to the province-code item CGP derives from it.
var provinceFromCity = map[string]string{
	"P52_PERMANENT_CITY":       "P52_PERMANENT_PROVINCE_CODE",
	"P52_CURRENT_MAILING_CITY": "P52_CURRENT_MAILING_PROVINCE_CODE",
}

// AdvanceURL is the URL to render before advancing prefix (e.g. "p52") to step:
// honour a caller-supplied url only if it genuinely names step, else rebuild the
// explicit one (port of flow/sub_steps.advance_url). CGP's own redirect does NOT
// name the sub-step, and following it lands on the previous one.
func AdvanceURL(rawURL, pagePath, prefix, cnic, instance, step string) string {
	param := prefix + "_current_step"
	if rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			for key, vals := range u.Query() {
				if strings.EqualFold(key, param) && len(vals) > 0 && vals[0] == step {
					return rawURL
				}
			}
		}
	}
	q := url.Values{}
	q.Set(prefix+"_uin", cnic)
	q.Set(param, step)
	q.Set("session", instance)
	return fmt.Sprintf("%s?%s", pagePath, q.Encode())
}
