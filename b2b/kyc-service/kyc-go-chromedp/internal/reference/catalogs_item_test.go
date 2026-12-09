package reference

import "testing"

// Every list the Sahulat form shows has its choices (2026-10-28: six were empty).
func TestItemOptionsEveryListHasChoices(t *testing.T) {
	for item := range itemCatalogs {
		opts, ok := ItemOptions(item)
		if !ok || len(opts) == 0 {
			t.Errorf("%s: no choices", item)
		}
	}
	doc, _ := ItemOptions("P52_UIN_DOC_TYPE")
	if len(doc) != 2 || doc[0].Label != "CNIC" || doc[1].Label != "SNIC" {
		t.Fatalf("document type = %+v, want CNIC and SNIC", doc)
	}
	income, _ := ItemOptions("P54_GROSS_ANNUAL_INCOME")
	if len(income) != 4 || income[0].Value != "J07" {
		t.Fatalf("Sahulat income bands = %+v, want J07-J10", income)
	}
	if _, ok := ItemOptions("P52_FULL_NAME"); ok {
		t.Fatal("free text has no list")
	}
}
