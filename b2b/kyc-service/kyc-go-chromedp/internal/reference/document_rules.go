package reference

import (
	"encoding/json"
)

// Document rules — port of reference/document_rules.py predict + doc-rules payload.

// KindHints are fallback hints when the live hub has none.
var KindHints = map[string]string{
	"business_pmd_letter": "Asked because the mobile number on your application is registered to a " +
		"business rather than to you. A letter from that business confirming you " +
		"use the number is what CDC needs here.",
}

type namedDoc struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	Slot  string `json:"slot,omitempty"`
}

var (
	fundProviderDocs = []namedDoc{
		{ID: "fp_cnic_front", Label: "Fund provider's CNIC — front", Hint: "The person whose funds you will use (as chosen above)."},
		{ID: "fp_cnic_back", Label: "Fund provider's CNIC — back"},
		{ID: "fp_profession", Label: "Fund provider's proof of profession", Hint: "For example their job letter, salary slip, or business proof."},
	}
	studentCardDoc = namedDoc{ID: "student_card", Label: "Student card", Hint: "Your current student ID."}
	namedDocSlot   = map[string]string{
		"fp_cnic_front": "other1", "fp_cnic_back": "other2",
		"fp_profession": "other3", "student_card": "other4",
	}
	otherSlots = []string{"other1", "other2", "other3", "other4", "other5"}
)

// PredictAnswers are the inputs to Predict (document_rules.predict).
type PredictAnswers struct {
	AccountType  string
	Occupation   string
	OtherSource  string
	Zakat        string
	Fatca        bool
	MobileOwner  string
	FundProvider string
}

// Predict returns the document kinds this applicant must give, or nil when the
// account type is blank. Since Phase A3 (2026-11-30) it reads the one rule source,
// DocumentRules (page 56 in the CDC map); TestPredictParity keeps it equal to the
// hand-written rules it replaced.
func Predict(a PredictAnswers) []string {
	at := trimSpace(a.AccountType)
	if at == "" {
		return nil
	}
	answers := map[string]string{
		"profession.answers.SourceOfIncome": trimSpace(a.Occupation),
		"profession.answers.OtherSource":    trimSpace(a.OtherSource),
		"profession.answers.FundProvider":   trimSpace(a.FundProvider),
		"zakat.answers.Status":              trimSpace(a.Zakat),
		"mobile_owner.belongs_to":           trimSpace(a.MobileOwner),
		"fatca.answers.IsUSAPerson":         "false",
	}
	if a.Fatca {
		answers["fatca.answers.IsUSAPerson"] = "true"
	}
	return RequiredDocumentKinds(at, answers)
}

func namedDocsFor(accountType, occupation, fundProvider string) []namedDoc {
	var docs []namedDoc
	if accountType == "NOR" {
		if inSet(OccShowsFundProvider, occupation) && trimSpace(fundProvider) != "" {
			docs = append(docs, fundProviderDocs...)
		}
		if occupation == OccStudent {
			docs = append(docs, studentCardDoc)
		}
	}
	return assignSlots(docs)
}

func assignSlots(docs []namedDoc) []namedDoc {
	taken := map[string]bool{}
	out := make([]namedDoc, 0, len(docs))
	for _, doc := range docs {
		preferred := namedDocSlot[doc.ID]
		if taken[preferred] {
			doc.Slot = ""
			out = append(out, doc)
			continue
		}
		taken[preferred] = true
		doc.Slot = preferred
		out = append(out, doc)
	}
	for i := range out {
		if out[i].Slot != "" {
			continue
		}
		for _, s := range otherSlots {
			if !taken[s] {
				taken[s] = true
				out[i].Slot = s
				break
			}
		}
	}
	return out
}

// NamedDocuments returns named docs keyed by occupation (doc-rules payload).
func NamedDocuments(accountType, fundProvider string) map[string][]namedDoc {
	all := append([]string{""}, OccFundProvider...)
	all = append(all, OccEmployer...)
	all = append(all, OccBusiness...)
	seen := map[string]bool{}
	out := map[string][]namedDoc{}
	for _, occ := range all {
		if seen[occ] {
			continue
		}
		seen[occ] = true
		docs := namedDocsFor(accountType, occ, fundProvider)
		if len(docs) > 0 {
			out[occ] = docs
		}
	}
	return out
}

// DocRulesPayload is GET /v1/kyc/doc-rules.
func DocRulesPayload(accountType, fundProvider string) map[string]any {
	return map[string]any{
		"account_type":      accountType,
		"occupation_groups": OccupationGroups(),
		"named_documents":   NamedDocuments(accountType, fundProvider),
		"kind_hints":        KindHints,
	}
}

// LoadDocumentRulesTable returns the committed sweep fixture JSON.
func LoadDocumentRulesTable() (json.RawMessage, error) {
	return dataFS.ReadFile("data/document_rules.json")
}
