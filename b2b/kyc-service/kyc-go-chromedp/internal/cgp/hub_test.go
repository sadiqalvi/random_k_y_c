package cgp

import (
	"strings"
	"testing"
)

func TestParseHub_DialogOps(t *testing.T) {
	html := `
onclick="javascript:apex.navigation.dialog('https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?p67_operation=U&amp;session=1&amp;dialogCs=abc', {title:'CNIC Front'})"
onclick="javascript:apex.navigation.dialog('https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?p67_operation=V&amp;session=1&amp;dialogCs=def', {title:'View'})"
onclick="javascript:apex.navigation.dialog('https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?p67_operation=D&amp;session=1&amp;dialogCs=ghi', {title:'Delete'})"
onclick="javascript:apex.navigation.dialog('https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/info?session=1&amp;dialogCs=decl', {title:'Submit'})"
`
	h := ParseHub(html)
	if got := h.Get("67"); !strings.Contains(got, "operation=U") {
		t.Fatalf("upload url = %q", got)
	}
	if got := h.GetOp("67", "V"); !strings.Contains(got, "operation=V") {
		t.Fatalf("view url = %q", got)
	}
	if got := h.GetOp("67", "D"); !strings.Contains(got, "operation=D") {
		t.Fatalf("delete url = %q", got)
	}
	if got := h.Get("86"); got == "" {
		t.Fatal("declaration (info/86) missing")
	}
}

func TestParseDocumentRows(t *testing.T) {
	html := `
<table>
<tr>
  <td headers="DOCUMENT">CNIC/SNIC Front side *</td>
  <td headers="MANDATORY">Required</td>
  <td headers="STATUS">Not Uploaded</td>
  <td headers="FILE_NAME"></td>
  <td headers="UPLOAD_DOC">
    <button onclick="apex.navigation.dialog('https://x/upload-cnic-front?p67_operation=U&amp;session=9',{})">Upload</button>
  </td>
</tr>
<tr>
  <td headers="DOCUMENT">Employer&#39;s Letter for Mobile *</td>
  <td headers="MANDATORY">Required</td>
  <td headers="STATUS">Uploaded</td>
  <td headers="FILE_NAME">letter.pdf</td>
  <td headers="UPLOAD_DOC">
    <button onclick="apex.navigation.dialog('https://x/upload-business-pmd?p75_operation=U&amp;session=9',{})">Upload</button>
  </td>
</tr>
<!-- duplicate grid (CGP renders twice) -->
<tr>
  <td headers="DOCUMENT">CNIC/SNIC Front side *</td>
  <td headers="MANDATORY">Required</td>
  <td headers="STATUS"></td>
  <td headers="FILE_NAME"></td>
  <td headers="UPLOAD_DOC">
    <button onclick="apex.navigation.dialog('https://x/upload-cnic-front?p67_operation=U&amp;session=9',{})">Upload</button>
  </td>
</tr>
</table>`
	rows := ParseDocumentRows(html)
	if len(rows) != 2 {
		t.Fatalf("want 2 deduped rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].PageID != "67" || rows[0].Kind != "cnic_front" || rows[0].Uploaded || !rows[0].Required {
		t.Fatalf("row0=%+v", rows[0])
	}
	if rows[1].PageID != "75" || rows[1].Kind != "business_pmd_letter" || !rows[1].Uploaded {
		t.Fatalf("row1=%+v", rows[1])
	}
}

func TestPageIDForSlug_UnknownRecoveredFromURL(t *testing.T) {
	if got := PageIDForSlug("upload-mystery", "https://x/y?p99_operation=U&session=1"); got != "99" {
		t.Fatalf("got %q, want 99", got)
	}
}

func TestDocumentNotRequiredIsOptional(t *testing.T) {
	rows := ParseDocumentRows(`<table><tr><td headers="DOCUMENT">Optional attachment</td><td headers="MANDATORY">Not Required</td><td headers="STATUS">Not Uploaded</td></tr></table>`)
	if len(rows) != 1 || rows[0].Required {
		t.Fatal("Not Required was treated as required", rows)
	}
}
