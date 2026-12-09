package reference

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// PR 2 audit (owner, 2026-12-08): what a partner reads from field-rules and the catalogs.
func TestFieldRulesForPartners(t *testing.T) {
	cdcID := regexp.MustCompile(`P\d{2,3}_[A-Z_]+|CGP`)
	for _, at := range []string{"ASN", "NOR"} {
		r, err := FieldRules(at)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(r)
		// B4: no CDC item id or CGP anywhere in the answer.
		if m := cdcID.FindAllString(string(raw), -1); len(m) > 0 {
			t.Errorf("%s: internal names in field-rules: %v", at, m)
		}
		// B1: status 7 asks the religion and no date, on both types (CDC_PROTECTED Z1).
		z7 := r["zakat"].(map[string]any)["7"].(map[string]any)
		for _, k := range []string{"visible", "required"} {
			if got := strings.Join(z7[k].([]string), ","); got != "zakat_religion,zakat_status" {
				t.Errorf("%s zakat 7 %s: %s", at, k, got)
			}
		}
		if got := strings.Join(r["zakat"].(map[string]any)["6"].(map[string]any)["required"].([]string), ","); got != "zakat_declaration_date,zakat_status" {
			t.Errorf("%s zakat 6 must keep its date: %s", at, got)
		}
		// B3: every key the rules name has its words.
		q := r["questions"].(map[string]Question)
		var missing []string
		for _, n := range ruleNames(r) {
			if q[n].Label == "" {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s: keys without a question: %v", at, missing)
		}
		if q["zakat_religion"].Type != "text" || q["gender"].Type != "select" || q["gender"].Catalog != "gender" || q["fatca_applies"].Type != "yes_no" {
			t.Errorf("%s question types: %+v %+v %+v", at, q["zakat_religion"], q["gender"], q["fatca_applies"])
		}
		for n, x := range q {
			if x.Catalog != "" {
				if _, err := CatalogOptions(x.Catalog); err != nil {
					t.Errorf("%s: %s names a list that does not answer: %s", at, n, x.Catalog)
				}
			}
		}
		// B4: answered by pyPSX, by our names.
		if got := strings.Join(r["filled_by_pypsx"].([]string), ","); got != "mailing_country,permanent_country,resident_status" {
			t.Errorf("%s filled_by_pypsx: %s", at, got)
		}
		// B5: only codes partners can find in the list (CO1 stays in CDC's rule, form_rules.go).
		if got := strings.Join(r["tin_disabled_for_tax_residence"].([]string), ","); got != "PAK" {
			t.Errorf("%s tin rule: %s", at, got)
		}
	}
}

func ruleNames(r map[string]any) []string {
	seen := map[string]bool{}
	add := func(l []string) {
		for _, n := range l {
			seen[n] = true
		}
	}
	add(r["always"].([]string))
	add(r["mailing_only_when_differs"].([]string))
	for _, v := range r["occupation"].(map[string]any) {
		add(v.(map[string]any)["visible"].([]string))
		add(v.(map[string]any)["required"].([]string))
	}
	for _, v := range r["zakat"].(map[string]any) {
		add(v.(map[string]any)["visible"].([]string))
		add(v.(map[string]any)["required"].([]string))
	}
	for k, v := range r["fatca"].(map[string]any) {
		seen[k] = true
		add(v.([]string))
	}
	for _, v := range r["lifetime"].(map[string][]string) {
		add(v)
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// B4, B6: each list once, by our name; the old names still answer, with the same choices.
func TestCatalogNamesForPartners(t *testing.T) {
	listed := map[string]bool{}
	for _, n := range CatalogList() {
		listed[n] = true
		if strings.HasPrefix(n, "P") && regexp.MustCompile(`^P\d`).MatchString(n) {
			t.Errorf("a CDC page id is listed: %s", n)
		}
	}
	for old, now := range map[string]string{"nominee": "nominee_relation", "gross_annual_income_asaan": "gross_annual_income",
		"P62_AGE_BRACKET": "age_bracket", "P62_RISK_APPETITE": "risk_appetite", "P62_INVESTMENT_AMOUNT": "investment_amount"} {
		if listed[old] || !listed[now] {
			t.Errorf("listing: %s listed %v, %s listed %v", old, listed[old], now, listed[now])
		}
		a, errA := CatalogOptions(old)
		b, errB := CatalogOptions(now)
		if errA != nil || errB != nil || len(a) == 0 || len(a) != len(b) || a[0] != b[0] {
			t.Errorf("%s and %s differ: %v %v", old, now, errA, errB)
		}
	}
	// country_nationality2 is CDC's second-nationality list: every country but Pakistan.
	birth, _ := CatalogOptions("country_of_birth")
	second, _ := CatalogOptions("country_nationality2")
	in := map[string]bool{}
	for _, o := range second {
		in[o.Value] = true
	}
	var only []string
	for _, o := range birth {
		if !in[o.Value] {
			only = append(only, o.Value)
		}
	}
	if strings.Join(only, ",") != "PAK" || len(birth) != len(second)+1 {
		t.Errorf("the two country lists differ by %v (%d, %d)", only, len(birth), len(second))
	}
}
