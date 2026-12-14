package cgp

import "testing"

// CDC's home table carries HTML codes in its cells (APEX escapes report text). A person
// reads "Validated/ Approved", not "Validated&#x2F; Approved" (b4931fa1, 2026-12-14).
func TestParseHome_DecodesCDCHTMLCodes(t *testing.T) {
	page := `centralized-gateway-portal
<table><tr>
<td headers="TRAN_ID">2026-158010</td>
<td headers="STATUS"><span>Validated&#x2F; Approved</span></td>
<td headers="STATUS_DATE">14-DEC-2026&nbsp;01:26PM</td>
<td headers="REMARKS">Father&#x27;s&#x2F;Husband&#x27;s name &amp; &lt;b&gt;spelling&lt;&#x2F;b&gt;</td>
<td headers="ELEMENT_ID_DISPLAY">PSX</td>
</tr></table>`
	st, err := ParseHome(page, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Applications) != 1 {
		t.Fatalf("apps=%+v", st.Applications)
	}
	a := st.Applications[0]
	if a.Status != "Validated/ Approved" || !a.IsApproved() {
		t.Errorf("status %q (approved %v)", a.Status, a.IsApproved())
	}
	if a.StatusDate != "14-DEC-2026 01:26PM" {
		t.Errorf("status date %q", a.StatusDate)
	}
	// A coded tag stays text: only real tags are dropped.
	if a.Remarks != "Father's/Husband's name & <b>spelling</b>" {
		t.Errorf("remarks %q", a.Remarks)
	}
	if a.TranID != "2026-158010" {
		t.Errorf("reference %q", a.TranID)
	}
}

func TestCellTextLeavesPlainWordsAlone(t *testing.T) {
	for in, want := range map[string]string{
		"Approval Pending at Intermediary":       "Approval Pending at Intermediary",
		"  Account <b>Opened</b>\n ":             "Account Opened",
		"R&D desk":                               "R&D desk",
		"Rejected&nbsp;&nbsp;by&#x20;the broker": "Rejected by the broker",
	} {
		if got := cellText(in); got != want {
			t.Errorf("cellText(%q) = %q, want %q", in, got, want)
		}
	}
}
