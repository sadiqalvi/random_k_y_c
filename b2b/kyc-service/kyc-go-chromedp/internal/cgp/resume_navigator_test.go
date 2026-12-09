package cgp

import "testing"

func TestDecideResume_FurthestAndPrefer(t *testing.T) {
	st := ResumeState{
		Links: map[string]string{
			"50": "/profile-validation?session=1",
			"52": "/personal-info?session=1",
			"54": "/other-details?session=1",
		},
	}
	got, err := DecideResume(st, "")
	if err != nil || got != "54" {
		t.Fatalf("furthest = %q err=%v, want 54", got, err)
	}
	got, err = DecideResume(st, "52")
	if err != nil || got != "52" {
		t.Fatalf("prefer = %q err=%v, want 52", got, err)
	}
	got, err = DecideResume(st, "90") // not offered → furthest
	if err != nil || got != "54" {
		t.Fatalf("prefer unreachable = %q err=%v, want 54", got, err)
	}
}

func TestDecideResume_Empty(t *testing.T) {
	_, err := DecideResume(ResumeState{Links: map[string]string{}}, "")
	if err == nil {
		t.Fatal("empty links should error")
	}
}

func TestApplicationRowClassifiers(t *testing.T) {
	cases := []struct {
		status              string
		submitted, approved, tbr bool
	}{
		{"Approval Pending", true, false, false},
		{"Account Opened", false, true, false},
		{"TBR - Action Required", true, false, true},
		{"Submitted for Review", true, false, false},
	}
	for _, c := range cases {
		a := ApplicationRow{Status: c.status}
		if a.IsSubmitted() != c.submitted || a.IsApproved() != c.approved || a.IsTBR() != c.tbr {
			t.Errorf("%q: submitted=%v approved=%v tbr=%v", c.status, a.IsSubmitted(), a.IsApproved(), a.IsTBR())
		}
	}
}

func TestParseHome_LinksAndDraft(t *testing.T) {
	html := `
<html><body>centralized-gateway-portal
<a href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_uin=42101&amp;p50_current_step=1&amp;session=99">Identity</a>
<a href="/cdc/cgp/r/centralized-gateway-portal/personal-info?p52_uin=42101&amp;session=99">Personal</a>
<span>Profile ID: 2026-43016</span><span>Status: Saved As Draft</span>
<input type="hidden" id="P1_DISCREPANCY_CHECK" value="0">
</body></html>`
	st, err := ParseHome(html, "")
	if err != nil {
		t.Fatal(err)
	}
	if st.Instance != "99" || st.UIN != "42101" {
		t.Fatalf("instance/uin = %q/%q", st.Instance, st.UIN)
	}
	if !st.CanOpen("50") || !st.CanOpen("52") || st.FurthestOpenPage() != "52" {
		t.Fatalf("links=%v furthest=%q", st.Links, st.FurthestOpenPage())
	}
	if !st.HasDraftProfile() || len(st.ProfileDrafts) != 1 {
		t.Fatalf("drafts=%+v", st.ProfileDrafts)
	}
}

func TestParseHome_ApplicationRow(t *testing.T) {
	html := `centralized-gateway-portal
<table><tr>
<td headers="TRAN_ID">T1</td>
<td headers="STATUS">Approval Pending</td>
<td headers="ELEMENT_ID_DISPLAY">PSX</td>
<td headers="BUTTON"><a href="/action?x=1">Go</a></td>
</tr></table>`
	st, err := ParseHome(html, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Applications) != 1 {
		t.Fatalf("apps=%+v", st.Applications)
	}
	a := st.Applications[0]
	if a.TranID != "T1" || !a.IsSubmitted() || a.ElementName != "PSX" {
		t.Fatalf("row=%+v", a)
	}
}
