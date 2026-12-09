package api

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// TestFormList builds the CDC form list from CDC's recorded reads
// (cdcmap/form_reads.json) and the code, and fails when the checked-in list or
// docs/CDC_FORM_LIST.md differ. UPDATE_FORM_LIST=1 writes both (owner,
// 2026-10-30: the repair agent works from this list).
func TestFormList(t *testing.T) {
	l, err := buildFormList()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.MarshalIndent(l, "", " ")
	raw = append(raw, '\n')
	doc := cdcmap.RenderFormList(l)
	const listPath, docPath = "../cdcmap/form_list.json", "../../docs/CDC_FORM_LIST.md"
	if os.Getenv("UPDATE_FORM_LIST") == "1" {
		if err := os.WriteFile(listPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(docPath, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, _ := os.ReadFile(listPath); string(got) != string(raw) {
		t.Fatal("internal/cdcmap/form_list.json is out of date: UPDATE_FORM_LIST=1 go test ./internal/api -run TestFormList")
	}
	if got, _ := os.ReadFile(docPath); strings.ReplaceAll(string(got), "\r\n", "\n") != doc {
		t.Fatal("docs/CDC_FORM_LIST.md is out of date: UPDATE_FORM_LIST=1 go test ./internal/api -run TestFormList")
	}
	// Every CDC item the form saves an answer for, and every item pyPSX sends,
	// is in the list.
	listed := map[string]bool{}
	for _, it := range l.Items {
		listed[it.ID] = true
	}
	for _, id := range append(formItemIDs(), sentItems()...) {
		if !listed[id] {
			t.Errorf("%s is sent or answered but not in the form list", id)
		}
	}
	for kind := range cgp.DocumentPages {
		found := false
		for _, d := range l.Documents {
			found = found || d.Kind == kind
		}
		if !found {
			t.Errorf("document %s is not in the form list", kind)
		}
	}
}

// formAnswer is the saved answer bound to a CDC item.
type formAnswer struct {
	spec formSpec
	key  string
	rule fieldRule
}

func formAnswers() map[string]formAnswer {
	out := map[string]formAnswer{}
	for _, spec := range hostedForms {
		t := reflect.TypeOf(spec.Answers)
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			item := formItems[sf.Name]
			if item == "" {
				continue
			}
			key := strings.Split(sf.Tag.Get("json"), ",")[0]
			if key == "" {
				key = sf.Name
			}
			rule, _ := ruleFor(spec, key)
			if _, dup := out[item]; !dup {
				out[item] = formAnswer{spec: spec, key: key, rule: rule}
			}
		}
	}
	return out
}

func formItemIDs() []string {
	var out []string
	for id := range formAnswers() {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// sentItems are the CDC items pyPSX's page builders send, for answers that
// reach every branch (earning and student occupations, a nominee, zakat 6, a
// US person, every due-diligence Yes, both page 62 category names).
func sentItems() []string {
	yes, no := true, false
	set := map[string]bool{}
	add := func(m map[string]string) {
		for k := range m {
			set[k] = true
		}
	}
	add(cgp.PersonalItems(cgp.PersonalDetailsAnswers{Salutation: "MR.", FullName: "A", FatherHusbandRelationship: "FATHER", FatherHusbandName: "B", CNICDocType: "idcard", CNICIssueDate: "01/01/2020", CNICExpiryDate: "01/01/2030", CNICLifetime: &no, CountryOfBirth: "PAK", DateOfBirth: "01/01/2000", Gender: "M", MaritalStatus: "S", PlaceOfBirth: "X"}))
	add(cgp.AddressItems(cgp.AddressAnswers{PermanentAddress: "A", PermanentCity: "0133", PermanentProvince: "1", MailingDiffers: &yes, MailingAddress: "B", MailingCity: "0133", MailingProvince: "1"}))
	for _, a := range []cgp.ProfessionAnswers{
		{SourceOfIncome: "P001", GrossAnnualIncome: "J07", ProfessionIndustry: "Others (Please specify)", IndustryOther: "X", EmployerOrBusinessName: "A", JobTitle: "B", Department: "C", EmployerAddress: "D", EmployerCity: "0133", EmployerCountry: "PAK"},
		{SourceOfIncome: "P015", GrossAnnualIncome: "J07", FundProvider: "FATHER", UndertakingAccepted: &yes},
		{SourceOfIncome: "P013", GrossAnnualIncome: "J07", OtherSource: "X"},
	} {
		if m, err := cgp.ProfessionItems(a); err == nil {
			add(m)
		}
	}
	add(cgp.NomineeItems(&cgp.NomineeAnswers{Relation: "SON", Name: "A", CNICOrPassport: "1", DocType: "CNIC", IssueDate: "01/01/2020", Lifetime: &no, PlaceOfIssue: "X", ContactNo: "1", ExpiryDate: "01/01/2030"}))
	add(cgp.ZakatItems(cgp.ZakatAnswers{Status: "6", DeclarationDate: "01/01/2026"}))
	add(cgp.FatcaItems(cgp.FatcaAnswers{IsUSAPerson: &yes, BornInUSA: &yes, USAMailAddress: &yes, USAPOAOrAuthorisedSignatory: &yes, USATelephone: &yes, USATIN: "1", USAPassportNumber: "1", TaxResidenceCountry: "USA", TIN: "1"}))
	add(cgp.SddItems(cgp.SddAnswers{IsPEP: &yes, PEPReason: "A", AccountOpenRefused: &yes, AccountOpenRefusedReason: "A", OffshoreTaxLinks: &yes, OffshoreTaxReason: "A", DealsPreciousItems: &yes, PreciousItemsReason: "A", IsDualNational: &yes, SecondNationality: "USA"}))
	risk := map[string]string{}
	for _, id := range cgp.RiskItems {
		risk[id] = "1"
	}
	for _, category := range []string{"", cgp.CategoryItemHub} {
		if m, err := cgp.BrokerTagItems(cgp.BrokerTagAnswers{AssetClass: "SM", IntermediaryCategory: "CS", CategoryItem: category, IntermediaryCode: "1", ConsentShareProfile: true, TermsAccepted: true, IntermediaryDocsAccepted: true, RiskAnswers: risk}); err == nil {
			add(m)
		}
	}
	var out []string
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// tickWords names the form's skip ticks in the When column.
var tickWords = map[string]string{
	"_mailing_same": "the \"mailing address same as permanent\" tick",
	"_no_nominee":   "the \"no nominee\" tick",
	"_fatca_none":   "the FATCA \"none apply\" tick",
	"_sdd_none":     "the due-diligence \"none apply\" tick",
}

func whenWords(conds []showCond) string {
	var parts []string
	for _, c := range conds {
		if tick, ok := tickWords[c.Key]; ok {
			if len(c.In) == 1 && c.In[0] == "false" {
				parts = append(parts, tick+" is cleared")
				continue
			}
		}
		vals := func(v []string) string {
			out := make([]string, len(v))
			for i, x := range v {
				if x == "" {
					x = "(none)"
				}
				out[i] = x
			}
			return strings.Join(out, "/")
		}
		switch {
		case len(c.In) > 0:
			parts = append(parts, c.Key+" is "+vals(c.In))
		case len(c.NotIn) > 0:
			parts = append(parts, c.Key+" is not "+vals(c.NotIn))
		}
	}
	return strings.Join(parts, " and ")
}

// formListNotes override the computed columns where the code alone does not
// say what happens (each from SAHULAT_FORM.md and the runner).
var formListNotes = map[string]struct{ pypsx, when string }{
	"P52_UIN":                         {"cdc", "the CNIC from sign-up; CDC locks it"},
	"P52_MOTHER_NAME":                 {"cdc", "NADRA's, locked"},
	"P52_MARITAL_STATUS":              {"cdc", "locked on Sahulat; shown only for some profiles"},
	"P52_PLACE_OF_BIRTH":              {"not_sent", "not on the Sahulat form (hidden on CDC's page)"},
	"P52_SALUTATION":                  {"asked_when", "CDC's page shows it (some profiles only)"},
	"P52_FATHER_HUSBAND_RELATIONSHIP": {"asked_when", "CDC's page shows it (some profiles only)"},
	"P52_PERMANENT_ADDRESS":           {"cdc", "CDC's, shown as text where the page has it; copied to the mailing address while the \"same as permanent\" tick is on"},
	"P52_PERMANENT_CITY":              {"cdc", "as the permanent address"},
	"P52_PERMANENT_COUNTRY":           {"filled", "PAK, where the page has a permanent address"},
	"P52_PERMANENT_PROVINCE":          {"cdc", "follows the permanent city"},
	"P52_CURRENT_MAILING_ADDRESS":     {"asked_when", "the \"same as permanent\" tick is cleared, or CDC's page has no permanent address (then CDC's prefilled text is shown, editable)"},
	"P52_CURRENT_MAILING_CITY":        {"asked_when", "as the mailing address"},
	"P52_CURRENT_MAILING_COUNTRY":     {"filled", "PAK, the only choice"},
	"P52_CURRENT_MAILING_PROVINCE":    {"filled", "follows the mailing city"},
	"P52_RESIDENT_STATUS":             {"filled", "7, RESIDENT PAKISTANI, the only choice"},
	"P54_ACCEPTANCE":                  {"filled", "occupation P005/P006/P015 (CDC renders it once that occupation is saved); covered by the sign-up tick"},
	"P62_ASSET_CLASS":                 {"filled", "SM, stock market"},
	"P62_INTERMEDIARY_CATEGORY_STP":   {"filled", "CS, both conventional and Shariah (the code CDC's list gives that label); this page opened from the hub"},
	"P62_INTERMEDIARY_CATEGORY":       {"filled", "CS; the page opened after approval (accounts approved earlier)"},
	"P62_INTERMEDIARY_NAME":           {"filled", "the application's broker code (P62_STOCK_BROKER_LIST is left empty)"},
	"P62_ASSET_ELEMENTID":             {"filled", "the broker's intermediary id"},
	"P62_PROFILE":                     {"filled", "MASTER PROFILE"},
	"P62_ACCOUNT_TYPE":                {"filled", "ASN (Sahulat)"},
	"P62_CONSENT":                     {"filled", "Y: the sign-up tick (pyPSX and CDC terms)"},
	"P62_ACCEPTANCE":                  {"filled", "Y: the sign-up tick"},
	"P62_ACCEPTANCE_IPS":              {"filled", "N, CDC's default"},
	"P62_INTDOC":                      {"filled", "Y: the broker's documents accepted with the sign-up tick"},
	"P86_DECLARATION":                 {"filled", "Y: the review page's \"I accept CDC's declaration\" tick"},
	"P86_NAME":                        {"filled", "the applicant's full name from 52.1"},
	"P86_DOCS_CHECK":                  {"filled", "TRUE"},
	"P86_DECLARATION_HIDDENVALUE":     {"cdc", "CDC's own"},
}

var documentWhen = map[string]string{
	"cnic_front":              "always",
	"cnic_back":               "always",
	"signature":               "always",
	"zakat_cz50":              "zakat status 6 (Muslim, zakat non-deductible)",
	"zakat_declaration":       "zakat status 7 (not applicable): the affidavit / solemn affirmation",
	"fatca_w9":                "a FATCA answer is Yes (US person)",
	"business_pmd_letter":     "the mobile number belongs to a business (P50_BELONG_TO)",
	"profession_income_proof": "Normal accounts only, with another source of income; not on Sahulat",
	"retirement_proof":        "Normal accounts only, retired (P013); not on Sahulat",
	"mailing_address_proof":   "CDC shows the slot on every profile and requires it on none; not sent",
	"permanent_address_proof": "as the mailing address proof; not sent",
	"other1":                  "CDC's spare slot, relabelled: the fund provider's CNIC front (occupation P005/P006/P015)",
	"other2":                  "the fund provider's CNIC back (occupation P005/P006/P015)",
	"other3":                  "the fund provider's proof of profession (occupation P005/P006/P015)",
	"other4":                  "the student card (student, P015)",
	"other5":                  "CDC's spare slot; \"Upload another document\"",
}

var otherSlotLabels = map[string]string{"other1": "Fund provider's CNIC, front", "other2": "Fund provider's CNIC, back", "other3": "Fund provider's proof of profession", "other4": "Student card", "other5": "Another document"}

func buildFormList() (cdcmap.FormList, error) {
	reads, err := cdcmap.LoadFormReads()
	if err != nil {
		return cdcmap.FormList{}, err
	}
	answers := formAnswers()
	sent := map[string]bool{}
	for _, id := range sentItems() {
		sent[id] = true
	}
	l := cdcmap.FormList{About: "Generated by TestFormList from internal/cdcmap/form_reads.json and the code; see docs/CDC_FORM_LIST.md.", Reads: reads.Reads, Buttons: reads.Buttons}
	listed := map[string]bool{}
	item := func(step cdcmap.FormReadStep, pos int, r cdcmap.FormReadItem) cdcmap.FormItem {
		it := cdcmap.FormItem{Step: step.Step, Section: step.Section, Position: pos, ID: r.ID, Type: r.Type, Label: r.Label}
		switch {
		case step.NamesOnly || r.Type == "":
			it.CDC = "not read"
		case r.Type == "display":
			it.CDC = "display"
		case r.Readonly:
			it.CDC = "locked"
		case !r.Visible:
			it.CDC = "hidden"
		case r.Required:
			it.CDC = "required"
		default:
			it.CDC = "optional"
		}
		if it.Type == "" {
			it.Type = "not read"
			if _, ok := reference.ItemOptions(r.ID); ok {
				it.Type = "select"
			}
		}
		a, answered := answers[r.ID]
		switch {
		case answered:
			it.Answer = a.spec.Section + "." + a.spec.Group + "." + a.key
			// A field shown by another answer reads locked or hidden on CDC's page
			// until that answer is saved there, so its read state does not decide.
			switch {
			case a.rule.Hidden && a.spec.Section == "broker" && a.key == "AgeBracket":
				it.PyPSX, it.When = "filled", "not asked: from the date of birth (18-30 is 5 ... above 60 is 1)"
			case a.rule.Hidden && a.spec.Section == "broker":
				it.PyPSX, it.When = "filled", "not asked: CDC's second choice in its own order (a saved answer wins)"
			case len(a.rule.ShowIf) > 0:
				it.PyPSX, it.When = "asked_when", whenWords(a.rule.ShowIf)
			case r.Readonly:
				it.PyPSX = "cdc"
			case a.rule.Hidden:
				it.PyPSX = "filled"
			default:
				it.PyPSX = "asked"
			}
		case sent[r.ID]:
			it.PyPSX = "filled"
		case r.Type == "display":
			it.PyPSX = "note"
		case r.Readonly:
			it.PyPSX = "cdc"
		default:
			it.PyPSX = "not_sent"
		}
		if n, ok := formListNotes[r.ID]; ok {
			it.PyPSX, it.When = n.pypsx, n.when
		}
		listed[r.ID] = true
		return it
	}
	byStep := map[string][]cdcmap.FormItem{}
	steps := map[string]cdcmap.FormReadStep{}
	lastOfPage := map[string]string{}
	for _, step := range reads.Steps {
		steps[step.Step] = step
		lastOfPage[strings.SplitN(step.Step, ".", 2)[0]] = step.Step
		for i, r := range step.Items {
			byStep[step.Step] = append(byStep[step.Step], item(step, i+1, r))
		}
		for _, r := range step.NotOnRead {
			byStep[step.Step] = append(byStep[step.Step], item(step, 0, r))
		}
	}
	// Items pyPSX answers or sends that no read showed (hidden inputs such as
	// the province codes): at the end of their answer's step, else their page's
	// last step.
	var extra []string
	for id := range sent {
		if !listed[id] {
			extra = append(extra, id)
		}
	}
	for id := range answers {
		if !listed[id] && !sent[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		target := lastOfPage[strings.SplitN(strings.TrimPrefix(id, "P"), "_", 2)[0]]
		if a, ok := answers[id]; ok {
			if _, known := steps[a.spec.Page]; known {
				target = a.spec.Page
			}
		}
		step, ok := steps[target]
		if !ok {
			return cdcmap.FormList{}, fmt.Errorf("%s: no read step for its page", id)
		}
		it := item(step, 0, cdcmap.FormReadItem{ID: id, Type: "hidden"})
		if it.When == "" {
			it.When = "a hidden input: not in the page read"
		}
		byStep[target] = append(byStep[target], it)
	}
	for _, step := range reads.Steps {
		l.Items = append(l.Items, byStep[step.Step]...)
	}
	slugs := map[string]string{}
	for slug, page := range cgp.SlugToPageID {
		slugs[page] = slug
	}
	kinds := make([]string, 0, len(cgp.DocumentPages))
	for kind := range cgp.DocumentPages {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool {
		a, b := cgp.DocumentPages[kinds[i]], cgp.DocumentPages[kinds[j]]
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	for _, kind := range kinds {
		page := cgp.DocumentPages[kind]
		// The labels moved to page 56 in the map (Phase A3, 2026-11-30); the list keeps
		// naming the "other" slots by what pyPSX puts in them.
		label := otherSlotLabels[kind]
		if label == "" {
			label = reference.DocumentLabel(kind)
		}
		l.Documents = append(l.Documents, cdcmap.FormDocument{Kind: kind, Label: label, Page: page, Dialog: slugs[page], Item: "P" + page + "_FILE_NAME", When: documentWhen[kind]})
	}
	return l, nil
}
