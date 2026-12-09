package reference

import "testing"

func TestCatalogOptions_OrderedWithLabels(t *testing.T) {
	opts, err := CatalogOptions("source_earning_income")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != 11 || opts[0] != (Option{"P001", "AGRICULTURIST"}) || opts[3] != (Option{"P019", "GOVT./ PUBLIC SECTOR"}) {
		t.Fatalf("want CGP's order with labels, got %v", opts)
	}
	for _, name := range CatalogList() {
		if o, err := CatalogOptions(name); err != nil || len(o) == 0 {
			t.Fatalf("catalog %s: %v (%d options)", name, err, len(o))
		}
	}
	if o, _ := CatalogOptions("resident_status"); len(o) != 1 || o[0].Value != "7" {
		t.Fatalf("resident_status: %v", o)
	}
	if _, err := CatalogOptions("nope"); err == nil {
		t.Fatal("unknown catalog must error")
	}
}
