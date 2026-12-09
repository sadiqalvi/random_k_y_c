package cgp

import "testing"

// A trimmed APEX Interactive Grid model in the live column layout, plus the
// discrepancy flag, as home ships them.
const homeWithDiscrepancy = `
<input type="hidden" id="P1_DISCREPANCY_CHECK" value="1">
<script>
var gIg_abc_data = {"values":[
 ["", "P52_FULL_NAME", "Full Name of Applicant", "ASN", "52", "1", "A", "Personal Information", "P52_FULL_NAME", "Pls upload valid cnic front and back side", {"salt":"x","fields":{"EDIT":{"url":"https:\/\/www.asaanconnect.com\/cdc\/cgp\/r\/centralized-gateway-portal\/personal-info?p52_uin=42101&session=99"}}}]
],"totalRows":1};
</script>`

func TestParseHomeStatus_Discrepancy(t *testing.T) {
	st := ParseHomeStatus(homeWithDiscrepancy)
	if !st.DiscrepancyFlag {
		t.Error("P1_DISCREPANCY_CHECK=1 should set the flag")
	}
	if !st.HasDiscrepancy() || len(st.Discrepancies) != 1 {
		t.Fatalf("want 1 discrepancy, got %+v", st.Discrepancies)
	}
	d := st.Discrepancies[0]
	if d.FieldName != "Full Name of Applicant" || d.Section != "Personal Information" {
		t.Errorf("field/section wrong: %+v", d)
	}
	if d.Note != "Pls upload valid cnic front and back side" {
		t.Errorf("note wrong: %q", d.Note)
	}
	if d.ResolveURL == "" {
		t.Error("resolve url should be extracted from EDIT.url")
	}
}

func TestParseHomeStatus_Clean(t *testing.T) {
	st := ParseHomeStatus(`<input id="P1_DISCREPANCY_CHECK" value="0"><div>no grid here</div>`)
	if st.HasDiscrepancy() {
		t.Errorf("clean home should have no discrepancy, got %+v", st)
	}
}

func TestParseDiscrepancies_DOMFallback(t *testing.T) {
	html := `<tr class="a-GV-row"><td class="a-GV-cell">CNIC</td><td class="a-GV-cell">Documents</td><td class="a-GV-cell">Blurred scan</td></tr>`
	ds := ParseDiscrepancies(html)
	if len(ds) != 1 || ds[0].Note != "Blurred scan" || ds[0].FieldName != "CNIC" {
		t.Fatalf("DOM fallback failed: %+v", ds)
	}
}

// CDC writes an apostrophe as ' in the grid model (read live 2026-12-09, b4931fa1); it
// was kept as text and the masked views hid its digits ("Father\u####s").
func TestParseDiscrepancies_UnicodeEscapes(t *testing.T) {
	html := `<script>var gIg_x_data = {"values":[
 ["", "P52_FATHER_HUSBAND_NAME", "Father's\/Husband's Name", "ASN", "52", "1", "A", "Personal Information", "P52_FATHER_HUSBAND_NAME", "Pls write correct name as per cnic", {"salt":"x","fields":{"EDIT":{"url":"https:\/\/www.asaanconnect.com\/cdc\/cgp\/r\/centralized-gateway-portal\/personal-info?p52_current_step=1&session=99"}}}]
],"totalRows":1};</script>`
	ds := ParseDiscrepancies(html)
	if len(ds) != 1 || ds[0].FieldName != "Father's/Husband's Name" || ds[0].Note != "Pls write correct name as per cnic" {
		t.Fatalf("got %+v", ds)
	}
	if want := "p52_current_step=1&session=99"; len(ds[0].ResolveURL) < len(want) || ds[0].ResolveURL[len(ds[0].ResolveURL)-len(want):] != want {
		t.Fatalf("resolve url %q", ds[0].ResolveURL)
	}
}
