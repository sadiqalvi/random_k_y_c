package reference

import (
	"fmt"
	"sort"
	"strings"
)

// Declarations — port of reference/declarations.py (offline render).

const (
	DeclSourceOfIncome = "source_of_income"
	DeclMobileNumber   = "mobile_number"
	Blank              = "[…]"
)

var declarationKeys = []string{DeclSourceOfIncome, DeclMobileNumber}

var sourceOfIncomeHeading = "DECLARATION OF SOURCE OF INCOME FOR HOUSE WIFE / HOUSE HOLD / STUDENT"
var mobileNumberHeading = "AUTHORIZATION/DECLARATION FOR THE PURPOSE OF PROVISION OF MOBILE NUMBER OF CLOSE FAMILY MEMBER"

var sourceOfIncomeParas = []string{
	"I, {applicant_name} {relationship_prefix} {father_or_husband_name} holding " +
		"CNIC number {cnic} confirm that I am a {occupation} and would use funds " +
		"received from {fund_provider_relation} being the fund provider / beneficial " +
		"owner. Therefore, you are requested to create my profile on Centralized " +
		"Gateway Portal on the basis of above mentioned information.",
	"The copies of valid CNIC and Proof of Profession of my " +
		"{fund_provider_relation} are hereby attached with my request for your " +
		"necessary verification related activities.",
}

var mobileNumberParas = []string{
	"I, {applicant_title} {applicant_name}, resident of Pakistan bearing CNIC# " +
		"{cnic} submit this authorization/declaration that the provided mobile " +
		"number {mobile_number} belongs to my {relative_relation} bearing CNIC# " +
		"{relative_cnic}. It is hereby submitted that please allow the above " +
		"mentioned mobile number in my profile on CGP, enabling you to transmit the " +
		"same to any related and/or selected entity(ies), including but not limited " +
		"to NCCPL, and my selected intermediary(ies) from time to time for the " +
		"purpose of onboarding.",
	"CGP reserves the right to block my Profile incase my {relative_relation} " +
		"number is not verified by Pakistan Mobile Database (PMD), and transmit the " +
		"same to CDC, NCCPL and my selected intermediary(ies) for their respective " +
		"actions under the relevant laws/rules/regulations on account(s) " +
		"opened/policy issued with this information.",
	"I solemnly declare that all the aforementioned information is complete and " +
		"accurate and I am liable for any misinformation arising thereafter.",
	"This authorization/declaration is issued under and in terms of the CDC " +
		"Regulations, the CKO Regulation, and any other rules/regulations/circulars/" +
		"directions/notices and their amendments therein from time to time.",
}

var checkboxLabel = map[string]string{
	DeclSourceOfIncome: "I confirm the declaration of source of income above",
	DeclMobileNumber:   "I confirm the mobile number authorization/declaration above",
}

var purpose = map[string]string{
	DeclSourceOfIncome: "Required when the applicant's occupation is student / house wife / household.",
	DeclMobileNumber:   "Required when the mobile number belongs to a close family member.",
}

var declItem = map[string][3]string{
	DeclSourceOfIncome: {"54", "1", "P54_ACCEPTANCE"},
	DeclMobileNumber:   {"50", "3", "P50_DECLARATION"},
}

// RelationshipPrefix returns S/O, D/O, W/O, or "" when undecidable.
func RelationshipPrefix(relationship, gender string) string {
	rel := strings.ToUpper(strings.TrimSpace(relationship))
	sex := strings.ToUpper(strings.TrimSpace(gender))
	if len(sex) > 0 {
		sex = sex[:1]
	}
	if rel == "HUSBAND" {
		return "W/O"
	}
	switch {
	case rel == "FATHER" && sex == "M":
		return "S/O"
	case rel == "FATHER" && sex == "F":
		return "D/O"
	}
	return ""
}

// DeclarationApplies reports whether CDC asks this applicant for key.
func DeclarationApplies(key string, answers map[string]any) bool {
	switch key {
	case DeclSourceOfIncome:
		occ := fmt.Sprint(answers["source_of_income"])
		return inSet(OccShowsFundProvider, strings.TrimSpace(occ))
	case DeclMobileNumber:
		return IsFamily(fmt.Sprint(answers["mobile_belongs_to"]))
	}
	return false
}

// RenderDeclaration renders one declaration, or nil when it does not apply.
func RenderDeclaration(key string, answers map[string]any, accountType string) (map[string]any, error) {
	if key != DeclSourceOfIncome && key != DeclMobileNumber {
		return nil, fmt.Errorf("unknown declaration %q", key)
	}
	if !DeclarationApplies(key, answers) {
		return nil, nil
	}
	values := declValues(key, answers)
	// The applicant's title is the salutation, which CDC fills from NADRA and nobody
	// can change on CGP (cgp.CDCFills, owner 2026-11-30, Q4): before CDC's form read it
	// is not known. The mobile declaration then names the applicant without a title
	// ("I, NAME, ..."), never one guessed, so a family SIM can still be verified
	// before the form read (Phase B1, journey 10b).
	untitled := key == DeclMobileNumber && values["applicant_title"] == ""
	if untitled {
		delete(values, "applicant_title")
	}
	var missing []string
	filled := map[string]string{}
	for k, v := range values {
		if v == "" {
			missing = append(missing, k)
			filled[k] = Blank
		} else {
			filled[k] = v
		}
	}
	sort.Strings(missing)
	paras := sourceOfIncomeParas
	heading := sourceOfIncomeHeading
	if key == DeclMobileNumber {
		paras = mobileNumberParas
		heading = mobileNumberHeading
	} else {
		acct := strings.ToUpper(strings.TrimSpace(accountType))
		if acct == "" {
			acct = strings.ToUpper(strings.TrimSpace(fmt.Sprint(answers["account_type"])))
		}
		if acct != "NOR" {
			paras = paras[:1] // drop Normal-only attachments paragraph
		}
	}
	rendered := make([]string, len(paras))
	for i, p := range paras {
		if untitled {
			p = strings.ReplaceAll(p, "{applicant_title} ", "")
		}
		rendered[i] = formatDecl(p, filled)
	}
	item := declItem[key]
	return map[string]any{
		"key": key, "heading": heading, "paragraphs": rendered,
		"text": heading + "\n\n" + strings.Join(rendered, "\n\n"),
		"checkbox_label": checkboxLabel[key], "purpose": purpose[key],
		"page": item[0], "step": item[1], "item": item[2],
		"complete": len(missing) == 0, "missing": missing,
	}, nil
}

// RenderAllDeclarations returns every applicable declaration in wizard order.
func RenderAllDeclarations(answers map[string]any, accountType string) ([]map[string]any, error) {
	var out []map[string]any
	for _, key := range declarationKeys {
		doc, err := RenderDeclaration(key, answers, accountType)
		if err != nil {
			return nil, err
		}
		if doc != nil {
			out = append(out, doc)
		}
	}
	return out, nil
}

// DeclarationsCatalog is the static GET payload (templates + applies rules).
func DeclarationsCatalog() map[string]any {
	return map[string]any{
		"keys":                   declarationKeys,
		"declaration_occupations": OccShowsFundProvider,
		"family_belongs_to":      FamilyBelongsTo,
		"headings": map[string]string{
			DeclSourceOfIncome: sourceOfIncomeHeading,
			DeclMobileNumber:   mobileNumberHeading,
		},
		"checkbox_labels": checkboxLabel,
		"purposes":        purpose,
	}
}

func declValues(key string, answers map[string]any) map[string]string {
	g := func(k string) string {
		v, ok := answers[k]
		if !ok || v == nil {
			return ""
		}
		s := strings.TrimSpace(fmt.Sprint(v))
		if s == "<nil>" {
			return ""
		}
		return s
	}
	if key == DeclSourceOfIncome {
		prefix := RelationshipPrefix(g("father_husband_relationship"), g("gender"))
		// CDC's Sahulat page 52.1 does not always show the father/husband
		// relationship (2026-10-29: not on the owner's profile), so it is not
		// saved. A man's father/husband name is his father's; for a woman it
		// may be either. Never blank, so the declaration can be completed.
		if prefix == "" && g("father_husband_relationship") == "" {
			switch strings.ToUpper(g("gender")) {
			case "M":
				prefix = "S/O"
			case "F":
				prefix = "D/O or W/O"
			}
		}
		return map[string]string{
			"applicant_name":         g("full_name"),
			"relationship_prefix":    prefix,
			"father_or_husband_name": g("father_husband_name"),
			"cnic":                   g("cnic"),
			"occupation":             g("source_of_income"),
			"fund_provider_relation": g("fund_provider"),
		}
	}
	return map[string]string{
		"applicant_title":   g("salutation"),
		"applicant_name":    g("full_name"),
		"cnic":              g("cnic"),
		"mobile_number":     g("mobile"),
		"relative_relation": g("mobile_belongs_to"),
		"relative_cnic":     g("relative_cnic"),
	}
}

func formatDecl(tmpl string, vals map[string]string) string {
	out := tmpl
	for k, v := range vals {
		out = strings.ReplaceAll(out, "{"+k+"}", v)
	}
	return out
}
