package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

type formSpec struct {
	Section, Group, Page string
	Answers              any
}

var hostedForms = []formSpec{
	{"personal", "details", "52.1", cgp.PersonalDetailsAnswers{}},
	{"personal", "address", "52.2", cgp.AddressAnswers{}},
	{"profession", "answers", "54.1", cgp.ProfessionAnswers{}},
	{"nominee", "answers", "54.3", cgp.NomineeAnswers{}},
	{"zakat", "answers", "54.4", cgp.ZakatAnswers{}},
	{"fatca", "answers", "55.1", cgp.FatcaAnswers{}},
	{"sdd", "answers", "55.2", cgp.SddAnswers{}},
	{"broker", "answers", "62.1", brokerQuestions{}}, // page 62's risk questions, asked before the documents
}

// formPages groups the sections into the pages the person sees (owner,
// 2026-10-28): address, nominee, zakat and the declarations on one page, the
// broker's questions on their own, before the documents.
var formPages = []map[string]any{
	{"title": "Personal information", "forms": []string{"personal.details"}},
	{"title": "Occupation and income", "forms": []string{"profession.answers"}},
	{"title": "Address and declarations", "forms": []string{"personal.address", "nominee.answers", "zakat.answers", "fatca.answers", "sdd.answers"}},
	// The broker's questions are no longer a page (owner, 2026-10-29): answered
	// automatically when page 62 opens (hostedBrokerAnswers).
}

// These are reviewed bindings to existing typed handlers, never model-generated.
var formItems = map[string]string{
	"CNICLifetime": "P52_UIN_LIFETIME", "Lifetime": "P54_NOM_LIFETIME", "PlaceOfIssue": "P54_NOM_PLACE_ISSUE", "FullName": "P52_FULL_NAME", "Salutation": "P52_SALUTATION", "FatherHusbandName": "P52_FATHER_HUSBAND_NAME", "FatherHusbandRelationship": "P52_FATHER_HUSBAND_RELATIONSHIP", "CNICDocType": "P52_UIN_DOC_TYPE", "CNICIssueDate": "P52_UIN_DATE_OF_ISSUANCE", "CNICExpiryDate": "P52_UIN_DATE_OF_EXPIRY", "CountryOfBirth": "P52_COUNTRY_OF_BIRTH", "DateOfBirth": "P52_DATE_OF_BIRTH", "Gender": "P52_GENDER", "MaritalStatus": "P52_MARITAL_STATUS", "PlaceOfBirth": "P52_PLACE_OF_BIRTH",
	"PermanentAddress": "P52_PERMANENT_ADDRESS", "PermanentCity": "P52_PERMANENT_CITY", "PermanentProvince": "P52_PERMANENT_PROVINCE_CODE", "MailingAddress": "P52_CURRENT_MAILING_ADDRESS", "MailingCity": "P52_CURRENT_MAILING_CITY", "MailingProvince": "P52_CURRENT_MAILING_PROVINCE_CODE",
	"SourceOfIncome": "P54_SOURCE_EARNING_INCOME", "OtherSource": "P54_OTHER_SOURCE_EARNING_INCOME", "GrossAnnualIncome": "P54_GROSS_ANNUAL_INCOME", "ProfessionIndustry": "P54_PROFESSION_OCCUPATION_INDUSTRY", "IndustryOther": "P54_INDUSTRY_OTHER", "FundProvider": "P54_FUND_PROVIDER", "EmployerOrBusinessName": "P54_NAME_OF_EMPLOYER_BUSINESS", "JobTitle": "P54_JOB_TITLE", "Department": "P54_DEPARTMENT", "EmployerAddress": "P54_EMPLOYER_ADDRESS", "EmployerCity": "P54_EMPLOYER_CITY", "EmployerCountry": "P54_EMPLOYER_COUNTRY", "UndertakingAccepted": "P54_ACCEPTANCE",
	"Relation": "P54_NOMINEE", "Name": "P54_NOMINEE_NAME", "CNICOrPassport": "P54_NOMINEE_NIC", "DocType": "P54_NOM_DOC_TYPE", "IssueDate": "P54_NOM_ISSUE_DATE", "ExpiryDate": "P54_NOM_EXPIRY_DATE", "ContactNo": "P54_NOM_CONTACT_NO", "Status": "P54_ZAKAT_STATUS", "DeclarationDate": "P54_ZAKAT_DECLARATION_DATE",
	"IsUSAPerson": "P55_USA_PERSON", "BornInUSA": "P55_USA_BIRTH", "USAMailAddress": "P55_USA_MAIL_ADDRESS", "USAPOAOrAuthorisedSignatory": "P55_USA_ADDRESS", "USATelephone": "P55_USA_TELEPHONE_NUMBER", "USATIN": "P55_USA_TIN", "USAPassportNumber": "P55_USA_PASSPORT_NUMBER", "TaxResidenceCountry": "P55_TAX_RESIDENCE_COUNTRY", "TIN": "P55_TIN", "IsPEP": "P55_PEP", "PEPReason": "P55_PEP_YES_REASON", "AccountOpenRefused": "P55_ACCOUNT_OPEN_REFUSED", "AccountOpenRefusedReason": "P55_ACCOUNT_OPEN_REFUSED_REASON", "OffshoreTaxLinks": "P55_LINK_OFFSHORE_TAX_COUNTRIES", "OffshoreTaxReason": "P55_LINK_OFFSHORE_TAX_REASON", "DealsPreciousItems": "P55_DEAL_PRECIOUS_ITEMS", "PreciousItemsReason": "P55_DEAL_PRECIOUS_ITEMS_REASON", "IsDualNational": "P55_DUAL_NATIONAL", "SecondNationality": "P55_COUNTRY_NATIONALITY2",
}

type hostedField struct {
	Key      string             `json:"key"`
	Label    string             `json:"label"`
	Item     string             `json:"item,omitempty"`
	Kind     string             `json:"kind"`
	Readonly bool               `json:"readonly"`
	Required bool               `json:"required"`
	Value    any                `json:"value"`
	Options  []reference.Option `json:"options,omitempty"`
	// Hidden: filled by pyPSX or CDC, never shown. ShowIf: shown only while
	// these hold (form_rules.go). Search: a long list, typed to find a choice.
	Hidden bool       `json:"hidden,omitempty"`
	ShowIf []showCond `json:"show_if,omitempty"`
	Search bool       `json:"search,omitempty"`
	Hint   string     `json:"hint,omitempty"`
	// Display: the text CDC shows for a display-only item (a city's name where
	// Value is its code). cdcOwned: CDC holds it as display-only, so it is never
	// sent back to CDC (only copied where the person asks, e.g. mailing = permanent).
	Display     string `json:"display,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	cdcOwned    bool
	// CDCLocked: CDC locks the item, and Value is CDC's (NADRA's) value. DraftValue:
	// what the person typed there before, where it differs ("Updated from NADRA — you
	// previously entered …"; mergeCDCValue, owner 2026-11-27 at Gate 6).
	CDCLocked  bool `json:"cdc_locked,omitempty"`
	DraftValue any  `json:"draft_value,omitempty"`
	// CDCFills: a question nobody can change on CGP, filled by CDC (cgp.CDCFills;
	// owner, 2026-11-30, Q4): hidden on every page, never kept in the draft or sent.
	CDCFills bool `json:"cdc_fills,omitempty"`
}
type hostedForm struct {
	Section string        `json:"section"`
	Group   string        `json:"group"`
	Page    string        `json:"page"`
	Fields  []hostedField `json:"fields"`
}

func formFields(spec formSpec, saved map[string]any, observed map[string]cgp.PageSchemaItem) []hostedField {
	return formFieldsFor(spec, policy.Sahulat, saved, observed)
}

// formFieldsFor builds one form for an account type (Sahulat or Normal, 2026-11-12):
// CDC's schema, rules and option lists for that type.
func formFieldsFor(spec formSpec, at string, saved map[string]any, observed map[string]cgp.PageSchemaItem) []hostedField {
	at = policy.Of(at)
	schema, _ := reference.Load(at)
	out := []hostedField{}
	t := reflect.TypeOf(spec.Answers)
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.Name == "AccountType" || sf.Name == "NatureOfBusiness" {
			continue
		}
		key := strings.Split(sf.Tag.Get("json"), ",")[0]
		if key == "" {
			key = sf.Name
		}
		item := formItems[sf.Name]
		rule, governed := ruleForAccount(spec, key, at)
		// Personal details keep CDC's and NADRA's locks (an expiry date can be locked).
		governed = governed && len(rule.ShowIf) > 0 && spec.Section != "personal"
		// A complete latest render supersedes static fields, including removals.
		// A field our rules show by answer (show_if) is hidden, or not rendered at
		// all, on CDC's page until that answer is saved there (2026-10-28: 54.1 had
		// no job or employer fields before an occupation was saved), so it stays.
		if observed != nil && item != "" && !governed {
			if live, ok := observed[item]; !ok || !live.Visible {
				continue
			}
		}
		f := hostedField{Key: key, Item: item, Label: humanField(sf.Name), Kind: "text", Value: saved[key]}
		if sf.Type.Kind() == reflect.Pointer && sf.Type.Elem().Kind() == reflect.Bool {
			f.Kind = "boolean"
		}
		if strings.Contains(strings.ToLower(sf.Name), "date") {
			f.Kind = "date"
		}
		// cdcLocks: CDC's own schema (reference/data, read from CGP) locks this question, and
		// nobody can change it there.
		cdcLocks := false
		if schema != nil {
			if meta, ok := schema.Pages[spec.Page][item]; ok {
				f.Label = meta.Label
				f.Readonly = meta.ReadOnly
				f.Required = meta.Required && meta.Visible
				cdcLocks = meta.ReadOnly && meta.Visible
			}
		}
		if opts, ok := reference.ItemOptionsFor(item, at); ok {
			f.Options = opts
		}
		if live, ok := observed[item]; ok {
			// A governed field's lock and requirement on CDC's page follow the
			// answer saved there now, not the one being given: the rules decide.
			if !governed {
				f.Readonly = live.Readonly
				f.Required = live.Required && live.Visible
			}
			// A question CDC's schema locks, filled by CDC (NADRA), stays locked even where the
			// page's HTML draws its box open (owner, 2026-12-07, a live ID: the CNIC's Date of
			// Expiry is locked on CGP, the reader saw it editable, so the form first drew it
			// locked from the schema, then required it after CDC's read: "Please answer: Date
			// of Expiry" on every save). Empty on CDC, it stays the person's to answer.
			if cdcLocks && !governed && live.Value != "" {
				live.Readonly = true
				f.Readonly = true
			}
			if live.Label != "" {
				f.Label = live.Label
			}
			if live.Kind == "display" { // CDC's display-only item: shown, never sent
				f.Readonly, f.cdcOwned, f.Display, f.Value = true, true, live.Display, live.Value
			}
			if (live.Readonly && !governed) || live.Value != "" {
				var cdc any = live.Value
				if f.Kind == "boolean" {
					switch live.Value {
					case "Y", "true":
						cdc = true
					case "N", "false":
						cdc = false
					default:
						cdc = nil
					}
				}
				mergeCDCValue(&f, cdc, live.Readonly && !governed)
			}
			if len(live.Options) > 0 {
				f.Options = nil
				for _, o := range live.Options {
					f.Options = append(f.Options, reference.Option{Value: o.Code, Label: o.Label})
				}
			}
		}
		if sf.Name == "PermanentCountry" || sf.Name == "MailingCountry" {
			f.Value = "PAK"
			f.Readonly = true
		}
		if sf.Name == "ResidentStatus" {
			f.Value = "7"
			f.Readonly = true
		}
		if f.Kind == "date" {
			// Shown as CDC and the CNIC print it (owner, 2026-10-28: DD/MM/YYYY).
			if value, ok := f.Value.(string); ok {
				f.Value = cgp.ToCGPDate(value)
			}
		}
		if r, ok := ruleForAccount(spec, key, at); ok {
			f.Hidden, f.ShowIf, f.Hint = r.Hidden, r.ShowIf, r.Hint
			if r.Label != "" {
				f.Label = r.Label
			}
			if r.Kind != "" {
				f.Kind = r.Kind
			}
			if governed {
				f.Readonly = false // editable whenever its condition shows it
			}
			if r.Required != nil {
				f.Required = *r.Required
			}
			if f.Value == nil && r.Default != nil {
				f.Value = r.Default
			}
		}
		if cgp.CDCFills[item] {
			// Q4 (owner, 2026-11-30): CDC fills it and nobody can change it on CGP. Only
			// CDC's own value is held (as display-only), never an old answer.
			f.Readonly, f.cdcOwned, f.CDCFills = true, true, true
			if _, read := observed[item]; !read {
				f.Value, f.DraftValue = nil, nil
			}
		}
		if spec.Section == "broker" && !f.Hidden {
			brokerRequired(&f, observed)
		}
		f.Options = cleanOptions(f.Options)
		if item == "P54_PROFESSION_OCCUPATION_INDUSTRY" {
			f.Options = industryChoices()
			if saved["ProfessionIndustry"] == industryOther && isExtraIndustry(condText(saved["IndustryOther"])) {
				f.Value = saved["IndustryOther"] // saved as "Others" + its name; shown as the name
			}
		}
		f.Search = len(f.Options) > 20
		if f.Search {
			f.Placeholder = searchPlaceholder(item)
		}
		out = append(out, f)
	}
	lockExpiryTick(out)
	noPermanent := spec.Section == "personal" && spec.Group == "address" && !hasPermanent(out)
	if noPermanent {
		// CDC's address page for this profile has no permanent address to copy
		// (2026-10-29, the owner's Sahulat profile: only CDC's mailing address,
		// prefilled, with an empty required city), or CDC's form is not read yet
		// (Phase B1: the permanent address is CDC's, cgp.CDCFills). So the "same as
		// permanent" tick is hidden and off: the mailing address and city are asked,
		// and sent as given. The tick stays in the form (hidden), so the public form
		// the secure fields seal to keeps the key (journey 10, 2026-11-30).
		for i := range out {
			if out[i].Key == "mailing_address" || out[i].Key == "mailing_city" {
				out[i].ShowIf = nil
			}
		}
	}
	if tick, ok := skipTicks[spec.Section+"."+spec.Group]; ok {
		f := hostedField{Key: tick.Key, Label: tick.Label, Kind: "checkbox", Value: tick.Default(saved)}
		if noPermanent {
			f.Hidden, f.Value = true, false
		}
		at := 0
		for i, x := range out {
			if x.Key == tick.Before {
				at = i
			}
		}
		out = append(out[:at], append([]hostedField{f}, out[at:]...)...)
	}
	return out
}

// finishFields hides what the person cannot change: a field CDC or NADRA
// locks is filled in the background, not shown (holy grail: "questions that
// are uneditable must not be shown"). Since Phase B1 (owner, 2026-11-30, Q4) with
// no exception: the permanent address (shown as text since 2026-10-28) and a field
// NADRA locks for one person after they typed it are hidden too. A hidden field is
// never missing (formIncomplete, the save's check), so it never blocks the submit.
func finishFields(_ formSpec, _ string, fields []hostedField) {
	for i := range fields {
		if fields[i].Readonly {
			fields[i].Hidden = true
		}
	}
}

// page50IssueDate is the CNIC's date of issue given to CDC's page 50 (the intake, or a
// correction in the Verify panel; identity_details), "" when none was given here.
func page50IssueDate(d store.Draft) string {
	var saved map[string]any
	_ = json.Unmarshal(d.Sections["identity_details"], &saved)
	v, _ := saved["issue_date"].(string)
	return strings.TrimSpace(v)
}

// issueDateFromPage50: 52.1's CNIC date of issue is the date page 50 checked (owner,
// 2026-12-04, Stage 2; read live on 9899 and 2009, ERRATA L9 and L13: 52.1's date is
// filled, not locked, and equals page 50's). It is not asked again: page 50's date is
// used, else CDC's own 52.1 value, and the question is hidden (so it never blocks the
// submit, formIncomplete). Only when neither is known is it shown, as a required question.
// A date corrected in the Verify panel was not carried to 52.1 before: page 50 took the
// new date while the form still held the old one.
func issueDateFromPage50(fields []hostedField, page50 string) {
	for i := range fields {
		f := &fields[i]
		if f.Key != "cnic_issue_date" {
			continue
		}
		if page50 != "" {
			f.Value, f.DraftValue = cgp.ToCGPDate(page50), nil
		}
		if answered(f.Value) {
			f.Hidden = true
		} else {
			f.Hidden, f.Readonly, f.Required = false, false, true
		}
	}
}

// personalTyped: the person has answered at least one editable personal question
// (Q4, B1): a text answer of their own in the draft, on a question CDC does not lock.
func personalTyped(fields []hostedField, saved map[string]any) bool {
	for _, f := range fields {
		if f.Readonly || f.Hidden || strings.HasPrefix(f.Key, "_") {
			continue
		}
		if v, ok := saved[f.Key].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// userWins is Q4's rule (owner, 2026-11-30): once the person has typed even one
// editable personal question, NADRA's personal prefill is not used at all, so no
// Urdu-to-English spelling replaces theirs. Every editable question keeps what the
// person gave (blank, or the rule's default, where they gave nothing); a field CDC
// locks keeps CDC's value and stays hidden. kyc_drafts is never written here; the
// submission sends the person's answers and never a blank (cgp.PersonalItems).
func userWins(spec formSpec, at string, fields []hostedField, saved map[string]any) {
	if spec.Section != "personal" || spec.Group != "details" || !personalTyped(fields, saved) {
		return
	}
	for i := range fields {
		f := &fields[i]
		if f.Readonly || strings.HasPrefix(f.Key, "_") || answered(saved[f.Key]) {
			continue
		}
		f.Value, f.DraftValue = nil, nil
		if r, ok := ruleForAccount(spec, f.Key, at); ok && r.Default != nil {
			f.Value = r.Default
		}
	}
}
func humanField(s string) string {
	return strings.TrimSpace(regexp.MustCompile(`([a-z])([A-Z])`).ReplaceAllString(s, "$1 $2"))
}
func snakeField(s string) string {
	return strings.ToLower(regexp.MustCompile(`([a-z])([A-Z])`).ReplaceAllString(s, "${1}_${2}"))
}
func (s *Server) hostedFormModel(ctx context.Context, tenant, id string) (map[string]any, error) {
	app, e := s.st.GetApplication(ctx, tenant, id)
	if e != nil {
		return nil, e
	}
	draft, e := s.st.GetDraft(ctx, tenant, id)
	if e != nil {
		return nil, e
	}
	jobs, e := s.st.ListJobs(ctx, tenant, id)
	if e != nil {
		return nil, e
	}
	store.NewestJobs(jobs)
	seen := map[string]bool{}
	observed := map[string]cgp.PageSchemaItem{}
	pageSchemas := map[string]map[string]cgp.PageSchemaItem{}
	for _, j := range jobs {
		if j.Status != store.JobCompleted || j.Step != "schema" {
			continue
		}
		var r struct {
			Page, Step string
			Items      []cgp.PageSchemaItem
			// form_pages: every form page from one visit, keyed "52.1" etc.
			Pages map[string][]cgp.PageSchemaItem
		}
		if json.Unmarshal([]byte(j.Result), &r) != nil {
			continue
		}
		readings := r.Pages
		if readings == nil {
			readings = map[string][]cgp.PageSchemaItem{r.Page + "." + r.Step: r.Items}
		}
		for key, items := range readings {
			// A single page's empty render is CDC removing its fields (kept as
			// before); readFormPages never stores an empty page.
			if seen[key] || (r.Pages != nil && len(items) == 0) {
				continue
			}
			seen[key] = true
			pageSchemas[key] = map[string]cgp.PageSchemaItem{}
			for _, f := range items {
				pageSchemas[key][f.ID] = f
				if f.Visible {
					observed[f.ID] = f
				}
			}
		}
	}
	// NADRA prefill is stored separately from schema jobs. Project its values and
	// locks into the first form until a newer full page render is available.
	factsRaw, factsErr := s.st.GetPortalFacts(ctx, tenant, id)
	if factsErr != nil {
		return nil, factsErr
	}
	facts := store.FactsFromJSON(factsRaw)
	nadra, _ := facts["nadra"].(map[string]any)
	personalValues, _ := nadra["personal"].(map[string]any)
	nadraLocks, nadraRequired := itemFlags(nadra["readonly"]), itemFlags(nadra["required"])
	forms := []hostedForm{}
	for _, spec := range hostedForms {
		var section map[string]map[string]any
		json.Unmarshal(draft.Sections[spec.Section], &section)
		fields := formFieldsFor(spec, app.AccountType, section[spec.Group], pageSchemas[spec.Page])
		if spec.Page == "52.1" && pageSchemas[spec.Page] == nil {
			for i := range fields {
				f := &fields[i]
				if value, ok := personalValues[f.Item]; ok {
					if text, ok := value.(string); ok && f.Kind == "date" {
						value = cgp.FromCGPDate(text)
					}
					mergeCDCValue(f, value, nadraLocks[f.Item] == true)
				}
				if locked, ok := nadraLocks[f.Item].(bool); ok {
					f.Readonly = locked
				}
				if required, ok := nadraRequired[f.Item].(bool); ok {
					f.Required = required
				}
			}
		}
		if spec.Section == "broker" {
			for i := range fields {
				if fields[i].Key == "AgeBracket" {
					fields[i].Value = ageBracket(dateOfBirth(draft, personalValues), time.Now())
				}
			}
		}
		userWins(spec, app.AccountType, fields, section[spec.Group])
		finishFields(spec, app.AccountType, fields)
		if spec.Section == "personal" && spec.Group == "details" {
			issueDateFromPage50(fields, page50IssueDate(draft))
		}
		forms = append(forms, hostedForm{Section: spec.Section, Group: spec.Group, Page: spec.Page, Fields: fields})
	}
	kinds := []string{}
	for kind := range cgp.DocumentPages {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	docs, e := s.st.ListDraftDocuments(ctx, tenant, id, false)
	if e != nil {
		return nil, e
	}
	consents := map[string]map[string]string{}
	for _, j := range jobs {
		if j.Status != store.JobCompleted {
			continue
		}
		var result struct {
			Consent map[string]string `json:"consent"`
		}
		if json.Unmarshal([]byte(j.Result), &result) == nil && result.Consent["page"] != "" {
			if _, ok := consents[result.Consent["page"]]; !ok {
				consents[result.Consent["page"]] = result.Consent
			}
		}
	}
	// The declaration is shown at once (owner, 2026-10-29): CDC's text as the
	// agreements service stored it, else the placeholder. A read for this
	// application counts only while it can still be accepted (an hour).
	if c, ok := consents[store.DeclarationReferencePage]; !ok || s.checkConsentVersion(ctx, custody.Session{Tenant: tenant, AppID: id}, store.DeclarationReferencePage, c["version"]) != nil {
		consents[store.DeclarationReferencePage] = s.declarationShown(ctx)
	}
	risks := []map[string]any{}
	for _, item := range cgp.RiskItems {
		options := []reference.Option{}
		label := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(item, "P62_"), "_", " "))
		if f, ok := observed[item]; ok {
			if f.Label != "" {
				label = f.Label
			}
			for _, o := range f.Options {
				options = append(options, reference.Option{Value: o.Code, Label: o.Label})
			}
		}
		risks = append(risks, map[string]any{"item": item, "label": label, "options": options})
	}
	var personal struct {
		Details  cgp.PersonalDetailsAnswers `json:"details"`
		Personal cgp.PersonalDetailsAnswers `json:"personal"`
	}
	json.Unmarshal(draft.Sections["personal"], &personal)
	if personal.Details.FullName == "" {
		personal.Details = personal.Personal
	}
	var profession struct {
		Answers cgp.ProfessionAnswers `json:"answers"`
	}
	json.Unmarshal(draft.Sections["profession"], &profession)
	signed := personal.Details.FullName
	if locked := lockedFullName(forms); locked != "" {
		signed = locked // CDC's locked name signs (owner, 2026-12-04, Stage 2)
	}
	declarationAnswers := map[string]any{"full_name": signed, "cnic": app.CNIC, "father_or_husband_name": personal.Details.FatherHusbandName, "father_husband_name": personal.Details.FatherHusbandName, "father_husband_relationship": personal.Details.FatherHusbandRelationship, "gender": personal.Details.Gender, "source_of_income": profession.Answers.SourceOfIncome, "fund_provider": profession.Answers.FundProvider}
	rendered, _ := reference.RenderAllDeclarations(declarationAnswers, policy.Of(app.AccountType))
	// form_ready: CDC's pages have been read once, so the form is filled. Until
	// then the page shows a loading screen and asks for the read (owner,
	// 2026-10-28: done silently; the person is not told where data comes from).
	// formReader: the reader version that also records CDC's display-only items
	// (2026-10-28, the permanent address); an older reading is read again once.
	formRead := false
	for _, j := range jobs {
		var r struct {
			SubStep string `json:"sub_step"`
			Reader  int    `json:"reader"`
		}
		if j.Status == store.JobCompleted && j.Step == "schema" && json.Unmarshal([]byte(j.Result), &r) == nil && r.SubStep == "form_pages" && r.Reader >= formReader {
			formRead = true
		}
	}
	incomplete := append(formIncomplete(forms, draft), s.agentIncomplete(ctx, draft)...)
	// Phase B1 (owner, 2026-11-30, G1/G4/G6): CDC's form read is no longer a wait
	// before the form; it is a submit prerequisite (Evaluate's nadra_not_read), listed
	// here so the page and can_submit agree. kyc-worker queues the read after the IBAN.
	if app.OnboardingMode != store.ModePlain && !formRead {
		incomplete = append(incomplete, map[string]any{"step": "review", "page": "Your details from CDC", "section": "Your details from CDC", "form": "", "page_index": 0,
			"missing": []string{"pyPSX reads them from CDC after your verifications; this finishes by itself"}, "state": kycstate.NadraNotRead})
	}
	return map[string]any{"legal": s.legalList(ctx), "map_version": cdcmap.Baseline().Version(), "account_type": policy.Of(app.AccountType), "account_label": policy.Label(app.AccountType), "incomplete": incomplete, "pages": formPages, "form_ready": formRead && !store.NadraBlank(nadra), "required_documents": s.requiredDocuments(ctx, tenant, id, app.AccountType, draft, docs), "document_slots": s.documentSlots(ctx, tenant, id, app.AccountType, draft, docs), "document_answers": documentAnswers(draft), "nadra_ready": !store.NadraBlank(nadra), "rendered_declarations": rendered, "forms": forms, "documents": docs, "document_kinds": kinds, "risk_questions": risks, "declarations": reference.DeclarationsCatalog(), "consents": consents}, nil
}

// lockExpiryTick: when CDC holds the CNIC's expiry date and locks it (NADRA's, 2026-12-07), "My
// CNIC is valid for life" is hidden and off. Ticked, it would hide the locked date (its show_if)
// and send CDC "lifetime" against NADRA's own expiry.
func lockExpiryTick(fields []hostedField) {
	locked := false
	for _, f := range fields {
		if f.Key == "cnic_expiry_date" && f.CDCLocked && answered(f.Value) {
			locked = true
		}
	}
	if !locked {
		return
	}
	for i := range fields {
		if fields[i].Key == "cnic_lifetime" {
			fields[i].Hidden, fields[i].Value = true, false
		}
	}
}

// itemFlags reads the NADRA facts' readonly and required items. steps/schema.go stores them as
// lists of CDC item ids (cgp.PersonalPrefill), and this file read them as maps of item to bool,
// so every lock was dropped (found 2026-12-07 with a live ID). Both shapes are read.
func itemFlags(v any) map[string]any {
	out := map[string]any{}
	switch x := v.(type) {
	case map[string]any:
		return x
	case []any:
		for _, id := range x {
			if s, ok := id.(string); ok && s != "" {
				out[s] = true
			}
		}
	case []string:
		for _, s := range x {
			if s != "" {
				out[s] = true
			}
		}
	}
	return out
}

// formRefusal is a refused section save that names its questions (partner report
// H43, 2026-11-22: the partner got only "complete: false", and a section mounted
// with layout "input" showed the reason nowhere). Keys are the form's own and the
// state a fixed word, never a value: missing, not_a_choice, locked, invalid,
// not_on_form. Error() is the text as before.
type formRefusal struct {
	msg    string
	Fields []fieldRefusal
}

type fieldRefusal struct {
	Key   string `json:"key"`
	State string `json:"state"`
}

func (e *formRefusal) Error() string { return e.msg }

func refusedField(msg, key, state string) error {
	return &formRefusal{msg: msg, Fields: []fieldRefusal{{Key: key, State: state}}}
}

func (s *Server) saveHostedForm(ctx context.Context, tenant, id, section, group string, values map[string]json.RawMessage, incomeVersion string) error {
	var chosen *formSpec
	for i := range hostedForms {
		if hostedForms[i].Section == section && hostedForms[i].Group == group {
			chosen = &hostedForms[i]
			break
		}
	}
	if chosen == nil {
		return fmt.Errorf("unknown form")
	}
	app, e := s.st.GetApplication(ctx, tenant, id)
	if e != nil {
		return e
	}
	acct := policy.Of(app.AccountType) // the answers carry the application's type (2026-11-12)
	model, e := s.hostedFormModel(ctx, tenant, id)
	if e != nil {
		return e
	}
	var fields []hostedField
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section == section && f.Group == group {
			fields = f.Fields
		}
	}
	allowed := map[string]hostedField{}
	for _, f := range fields {
		allowed[f.Key] = f
	}
	// The secure fields send every question of the public form, "" or null for one
	// they do not show (frame.js sections/; the public form is the same for everyone,
	// so the sealed answer's keys never say what CDC shows this person). A question
	// this application's CDC page does not have is then no answer, not a fault
	// (2026-11-21, application 10bcfca1: its Sahulat page 52.1 has no salutation,
	// relationship, place of birth or marital status, and every save of Personal
	// information was refused). Any other key, or a value for one, is still refused.
	public := map[string]bool{}
	for _, k := range formKeys(section + "." + group) {
		public[k] = true
	}
	clean, ticks := map[string]any{}, map[string]bool{}
	for key, raw := range values {
		f, ok := allowed[key]
		if !ok {
			if public[key] && emptyAnswer(raw) {
				continue
			}
			return refusedField("unmapped form field", key, "not_on_form")
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return refusedField("invalid answer", key, "invalid")
		}
		if text, ok := value.(string); ok && text == "" && (f.Kind == "boolean" || f.Kind == "checkbox") {
			value = nil // a partner frame sends "" for a yes/no it did not show
		}
		if f.Readonly && (value == nil || value == "") {
			continue // not sent: CDC's value is kept below
		}
		if strings.HasPrefix(key, "_") { // a skip tick: applied below, never saved
			b, _ := value.(bool)
			ticks[key] = b
			continue
		}
		// Filled by pyPSX, not by the person. The income undertaking is set by
		// save_form from the sign-up tick (hosted_actions.go), so it passes.
		if f.Hidden && !f.Readonly && key != "UndertakingAccepted" {
			continue
		}
		if f.Readonly {
			if fmt.Sprint(value) != fmt.Sprint(f.Value) {
				return refusedField("CDC-owned field cannot be changed", key, "locked")
			}
			continue
		}
		if f.Kind == "boolean" || f.Kind == "checkbox" {
			if _, ok := value.(bool); !ok && value != nil {
				return refusedField("yes/no answer required", key, "invalid")
			}
		} else {
			v, ok := value.(string)
			if !ok || len(v) > 10000 {
				return refusedField("text answer required", key, "invalid")
			}
			if f.Kind == "date" && v != "" {
				if why := formDateProblem(f.Key, v, time.Now()); why != "" {
					return refusedField(f.Label+": "+why, key, "invalid")
				}
			}
			if len(f.Options) > 0 && v != "" {
				found := false
				for _, o := range f.Options {
					if o.Value == v {
						found = true
					}
				}
				if !found {
					return refusedField("answer is not an observed choice", key, "not_a_choice")
				}
			}
		}
		clean[key] = value
	}
	// What the person typed in a question CDC then locked for them (Q4, B1): hidden,
	// CDC's value is what goes, and their own text is kept beside the answers
	// ("locked_typed"), never sent (the submission reads the answer keys only).
	lockedTyped := map[string]any{}
	for _, f := range fields {
		if f.Readonly && !f.cdcOwned && f.Value != nil && f.Value != "" {
			clean[f.Key] = f.Value
			if answered(f.DraftValue) {
				lockedTyped[f.Key] = f.DraftValue
			}
		}
	}
	// A tick the person did not send keeps the form's value for it.
	for _, f := range fields {
		if _, sent := ticks[f.Key]; !sent && strings.HasPrefix(f.Key, "_") {
			b, _ := f.Value.(bool)
			ticks[f.Key] = b
		}
	}
	// Answers to questions their conditions hide are dropped, so CDC never gets a
	// stale answer (an employer kept after switching to student, say), and the
	// shown questions must be answered before the section saves.
	answers := map[string]any{}
	for k, v := range clean {
		answers[k] = v
	}
	for k, v := range ticks {
		answers[k] = v
	}
	missing, missingKeys := []string{}, []fieldRefusal{}
	for _, f := range fields {
		if strings.HasPrefix(f.Key, "_") {
			continue
		}
		if !shown(f, answers) {
			delete(clean, f.Key)
			continue
		}
		if _, given := clean[f.Key]; !given && f.Value != nil && f.Hidden {
			clean[f.Key] = f.Value // pyPSX's fixed value (country, resident status)
		}
		if f.Required && !f.Hidden && !f.Readonly && condText(clean[f.Key]) == "" {
			missing = append(missing, f.Label)
			missingKeys = append(missingKeys, fieldRefusal{Key: f.Key, State: "missing"})
		}
	}
	// An everyday industry goes to CDC as "Others (Please specify)" with its name.
	if section == "profession" && isExtraIndustry(condText(clean["ProfessionIndustry"])) {
		clean["IndustryOther"], clean["ProfessionIndustry"] = clean["ProfessionIndustry"], industryOther
	}
	applySkipTicks(section, group, ticks, clean)
	if section == "personal" && group == "address" {
		copyLockedPermanent(fields, ticks, clean)
		if !hasPermanent(fields) {
			clean["mailing_differs"] = true // no permanent to copy: the mailing block is sent as given
		}
	}
	if len(missing) > 0 {
		return &formRefusal{msg: fmt.Sprintf("Please answer: %s.", strings.Join(missing, ", ")), Fields: missingKeys}
	}
	if section == "personal" && group == "details" {
		clean["account_type"] = acct
	}
	if section == "profession" {
		clean["AccountType"] = acct
	}
	typed := reflect.New(reflect.TypeOf(chosen.Answers)).Interface()
	raw, _ := json.Marshal(clean)
	if e := json.Unmarshal(raw, typed); e != nil {
		return fmt.Errorf("invalid typed answer")
	}
	if prof, ok := typed.(*cgp.ProfessionAnswers); ok && prof.UndertakingAccepted != nil && *prof.UndertakingAccepted {
		d, err := s.hostedIncomeDeclaration(ctx, tenant, id, *prof)
		if err != nil {
			return err
		}
		if d != nil && (d["complete"] != true || d["version"] != incomeVersion) {
			return fmt.Errorf("Review the current income declaration before accepting it.")
		}
	}
	draft, e := s.st.GetDraft(ctx, tenant, id)
	if e != nil {
		return e
	}
	merged := map[string]json.RawMessage{}
	json.Unmarshal(draft.Sections[section], &merged)
	var before struct {
		LockedTyped map[string]any `json:"locked_typed"`
	}
	_ = json.Unmarshal(merged[group], &before)
	merged[group], _ = json.Marshal(typed)
	for k, v := range before.LockedTyped {
		if _, newer := lockedTyped[k]; !newer {
			lockedTyped[k] = v
		}
	}
	if len(lockedTyped) > 0 {
		var g map[string]any
		_ = json.Unmarshal(merged[group], &g)
		g["locked_typed"] = lockedTyped
		merged[group], _ = json.Marshal(g)
	}
	if section == "profession" {
		merged["income_declaration_version"], _ = json.Marshal(incomeVersion)
	}
	raw, _ = json.Marshal(merged)
	if e := s.st.SaveDraftSection(ctx, tenant, id, section, raw); e != nil {
		return e
	}
	s.refreshEvaluation(ctx, tenant, id) // current_stage stays fresh (canonical.go)
	return nil
}

// emptyAnswer: "" or null (or only spaces), the frames' value for a question not shown.
func emptyAnswer(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	text, isText := v.(string)
	return v == nil || (isText && strings.TrimSpace(text) == "")
}

// formDateProblem says what is wrong with a date answer, "" when nothing (owner, 2026-12-06:
// the zakat declaration date 51/02/2031 was saved): not a real calendar date as DD/MM/YYYY
// (or YYYY-MM-DD) between 1900 and 2100, or in the future where the date has to be past or
// today (a birth date, a document's date of issue, a declaration's date). An expiry date may
// be in the future.
func formDateProblem(key, v string, now time.Time) string {
	t, err := time.Parse("02/01/2006", cgp.ToCGPDate(strings.TrimSpace(v)))
	if err != nil || t.Year() < 1900 || t.Year() > 2100 {
		return "enter a real date as DD/MM/YYYY"
	}
	k := strings.ToLower(key)
	if (strings.Contains(k, "birth") || strings.Contains(k, "issue") || strings.Contains(k, "declaration")) && t.After(now) {
		return "this date cannot be in the future"
	}
	return ""
}
func formKeys(target string) []string {
	keys := []string{}
	for _, spec := range hostedForms {
		if spec.Section+"."+spec.Group == target {
			for _, f := range formFields(spec, nil, nil) {
				keys = append(keys, f.Key)
			}
		}
	}
	return keys
}
