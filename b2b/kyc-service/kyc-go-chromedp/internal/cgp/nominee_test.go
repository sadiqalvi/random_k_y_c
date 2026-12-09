package cgp

import (
	"context"
	"strings"
	"testing"
)

func TestNomineeItems_OptedOut(t *testing.T) {
	if items := NomineeItems(nil); len(items) != 0 {
		t.Errorf("nil answers (opted out) must send nothing, got %v", items)
	}
}

func TestNomineeItems_LifetimeDropsExpiry(t *testing.T) {
	life := true
	items := NomineeItems(&NomineeAnswers{
		Relation: "SON", Name: "Ali", CNICOrPassport: "4210111111111",
		DocType: "CNIC", IssueDate: "2020-01-15", Lifetime: &life,
		PlaceOfIssue: "KHI", ContactNo: "03001112222", ExpiryDate: "2030-01-15",
	})
	if items["P54_NOM_LIFETIME"] != "Y" {
		t.Errorf("lifetime should be Y: %v", items)
	}
	if _, ok := items["P54_NOM_EXPIRY_DATE"]; ok {
		t.Error("a lifetime CNIC must not send an expiry date")
	}
	if items["P54_NOM_ISSUE_DATE"] != "15/01/2020" {
		t.Errorf("issue date not in CGP format: %q", items["P54_NOM_ISSUE_DATE"])
	}
}

func TestNomineeItems_NotLifetimeSendsExpiry(t *testing.T) {
	life := false
	items := NomineeItems(&NomineeAnswers{
		Relation: "SON", Name: "Ali", Lifetime: &life, ExpiryDate: "2030-01-15",
	})
	if items["P54_NOM_LIFETIME"] != "N" {
		t.Errorf("lifetime should be N: %v", items)
	}
	if items["P54_NOM_EXPIRY_DATE"] != "15/01/2030" {
		t.Errorf("expiry date wrong: %v", items)
	}
}

func TestNomineeItems_UnknownLifetimeDropsBoth(t *testing.T) {
	// nil lifetime: neither the flag nor the expiry go on the wire (two halves
	// of one answer — CGP keeps both).
	items := NomineeItems(&NomineeAnswers{Relation: "SON", Name: "Ali", ExpiryDate: "2030-01-15"})
	if _, ok := items["P54_NOM_LIFETIME"]; ok {
		t.Error("unknown lifetime must not send P54_NOM_LIFETIME")
	}
	if _, ok := items["P54_NOM_EXPIRY_DATE"]; ok {
		t.Error("unknown lifetime must not send an expiry date")
	}
}

func TestNomineeItems_EmptyEmitsNoBlanks(t *testing.T) {
	// test_kyc_pages.test_no_builder_anywhere_emits_a_blank_value
	items := NomineeItems(&NomineeAnswers{})
	for k, v := range items {
		if strings.TrimSpace(v) == "" {
			t.Errorf("nominee builder must not emit blank %s=%q", k, v)
		}
	}
}

func TestNomineeFlow_SubmitStopsAtNextNominee(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := NomineeFlow{S: fs}
	if _, err := flow.SubmitNominee(context.Background(), "42101", "S1", nil); err != nil {
		t.Fatal(err)
	}
	sp := fs.submits[0]
	if sp.Request != "Next_nominee" || sp.PageID != "54" {
		t.Errorf("bad submit: %+v", sp)
	}
	if !strings.Contains(sp.URL, "p54_current_step=3") {
		t.Errorf("target url should name sub-step 3: %q", sp.URL)
	}
}
