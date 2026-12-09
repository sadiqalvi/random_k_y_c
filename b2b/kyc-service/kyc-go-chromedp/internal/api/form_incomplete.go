package api

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// formIncomplete lists, per form page, what is still unanswered: a section never
// saved, and each shown required question left empty (owner, 2026-10-28: "it
// should say this page or that line is still empty" and take the person back).
// The same rules as saving (form_rules.go), on the saved answers.
func formIncomplete(forms []hostedForm, draft store.Draft) []map[string]any {
	pageOf := map[string]int{}
	titleOf := map[string]string{}
	for i, p := range formPages {
		for _, name := range p["forms"].([]string) {
			pageOf[name], titleOf[name] = i, p["title"].(string)
		}
	}
	out := []map[string]any{}
	for _, f := range forms {
		name := f.Section + "." + f.Group
		asked := false
		for _, field := range f.Fields {
			asked = asked || !field.Hidden
		}
		if !asked { // nothing on it is asked (the broker questions): nothing to finish
			continue
		}
		var section map[string]json.RawMessage
		json.Unmarshal(draft.Sections[f.Section], &section)
		_, saved := section[f.Group]
		values := map[string]any{}
		for _, field := range f.Fields {
			values[field.Key] = field.Value
		}
		missing := []string{}
		for _, field := range f.Fields {
			if field.Hidden || field.Readonly || !field.Required || field.Kind == "checkbox" || strings.HasPrefix(field.Key, "_") {
				continue
			}
			if shown(field, values) && condText(field.Value) == "" {
				missing = append(missing, field.Label)
			} else if shown(field, values) && staleIncome(field) {
				missing = append(missing, field.Label+": choose again")
			}
		}
		// (A student's "who provides your funds" is an ordinary required field now.)
		// A never-saved optional section (the nominee) is opted out, as Evaluate
		// counts it (kycstate.SectionRequired, F27): the submission sends it as
		// no nominee, so the page must not refuse what can_submit allows.
		if !saved && len(missing) == 0 && kycstate.SectionRequired(f.Section) {
			missing = append(missing, "not saved yet: open it and press Save and continue")
		}
		if len(missing) == 0 {
			continue
		}
		title, ok := titleOf[name]
		if !ok {
			title = name
		}
		out = append(out, map[string]any{"form": name, "page": title, "page_index": pageOf[name], "section": sectionTitle(name), "missing": missing})
	}
	return out
}

// staleIncome: the saved income is not on the list of the account's type (Phase B3,
// #312). Normal's incomes (J01-J06) and Sahulat's (J07-J10) differ, so after a switch
// on page 113 the draft's income would be refused by CDC: it is asked again instead of
// being sent. The place of birth and the industry are kept in the draft and sent again
// by the submission (CDC drops them when a Normal account becomes Sahulat, L22).
func staleIncome(f hostedField) bool {
	if f.Item != "P54_GROSS_ANNUAL_INCOME" || len(f.Options) == 0 {
		return false
	}
	v := condText(f.Value)
	for _, o := range f.Options {
		if o.Value == v {
			return false
		}
	}
	return true
}

func sectionTitle(name string) string {
	return map[string]string{"personal.details": "Personal information", "personal.address": "Address", "profession.answers": "Occupation and income", "nominee.answers": "Nominee", "zakat.answers": "Zakat", "fatca.answers": "Tax residence (FATCA)", "sdd.answers": "Due diligence", "broker.answers": "Your investment profile"}[name]
}

// incompleteError is what prepare and submit answer while something is missing.
func incompleteError(model map[string]any) error {
	parts := []string{}
	for _, it := range model["incomplete"].([]map[string]any) {
		parts = append(parts, fmt.Sprintf("%s (%s): %s", it["page"], it["section"], strings.Join(it["missing"].([]string), ", ")))
	}
	for _, d := range model["required_documents"].([]map[string]any) {
		if d["uploaded"] != true {
			parts = append(parts, "Documents: "+d["label"].(string))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return fmt.Errorf("Finish these first. %s.", strings.Join(parts, "; "))
}
