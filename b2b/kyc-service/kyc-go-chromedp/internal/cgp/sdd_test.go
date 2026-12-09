package cgp

import (
	"context"
	"strings"
	"testing"
)

func TestSddItems_AllNoNoReasons(t *testing.T) {
	no := false
	items := SddItems(SddAnswers{
		IsPEP: &no, AccountOpenRefused: &no, OffshoreTaxLinks: &no,
		DealsPreciousItems: &no, IsDualNational: &no,
		// reasons set but must be dropped for a No answer
		PEPReason: "x", PreciousItemsReason: "y",
	})
	for _, k := range []string{"P55_PEP", "P55_ACCOUNT_OPEN_REFUSED", "P55_LINK_OFFSHORE_TAX_COUNTRIES", "P55_DEAL_PRECIOUS_ITEMS", "P55_DUAL_NATIONAL"} {
		if items[k] != "N" {
			t.Errorf("%s = %q, want N", k, items[k])
		}
	}
	for _, k := range []string{"P55_PEP_YES_REASON", "P55_DEAL_PRECIOUS_ITEMS_REASON", "P55_COUNTRY_NATIONALITY2"} {
		if _, ok := items[k]; ok {
			t.Errorf("%s must be dropped for a No/absent answer", k)
		}
	}
}

func TestSddItems_YesWithReason(t *testing.T) {
	yes := true
	items := SddItems(SddAnswers{
		IsPEP: &yes, PEPReason: "  minister  ",
		OffshoreTaxLinks: &yes, // Yes but no reason -> just the Yes (legit mid-draft)
		IsDualNational:   &yes, SecondNationality: "GBR",
	})
	if items["P55_PEP"] != "Y" || items["P55_PEP_YES_REASON"] != "minister" {
		t.Errorf("pep+reason wrong: %v", items)
	}
	if items["P55_LINK_OFFSHORE_TAX_COUNTRIES"] != "Y" {
		t.Errorf("offshore should be Y: %v", items)
	}
	if _, ok := items["P55_LINK_OFFSHORE_TAX_REASON"]; ok {
		t.Error("a Yes with no reason must not send an empty reason")
	}
	if items["P55_DUAL_NATIONAL"] != "Y" || items["P55_COUNTRY_NATIONALITY2"] != "GBR" {
		t.Errorf("dual national + country wrong: %v", items)
	}
}

func TestSddItems_ReasonCapped(t *testing.T) {
	yes := true
	long := strings.Repeat("a", 400)
	items := SddItems(SddAnswers{AccountOpenRefused: &yes, AccountOpenRefusedReason: long})
	if got := items["P55_ACCOUNT_OPEN_REFUSED_REASON"]; len(got) != SddReasonMaxLen {
		t.Errorf("reason len = %d, want %d (capped)", len(got), SddReasonMaxLen)
	}
}

func TestSddItems_UnknownDropped(t *testing.T) {
	// All nil: nothing on the wire (keep CGP's), and no reasons/country.
	items := SddItems(SddAnswers{})
	if len(items) != 0 {
		t.Errorf("all-unknown must send nothing, got %v", items)
	}
}

func TestSddItems_ReasonNotSentForUnknownEvenIfProvided(t *testing.T) {
	// answer unknown but a reason string present -> neither goes on the wire.
	items := SddItems(SddAnswers{PEPReason: "should not be sent"})
	if _, ok := items["P55_PEP_YES_REASON"]; ok {
		t.Error("reason must not be sent when the answer is unknown")
	}
	if _, ok := items["P55_PEP"]; ok {
		t.Error("unknown answer must not send P55_PEP")
	}
}

func TestSddItems_YesWithoutReasonIsNotRefused(t *testing.T) {
	// sdd.py::SddFlow.submit — no pre-flight refusal; Yes with no reason is a
	// legitimate mid-draft state (CGP marks reason required=False).
	yes := true
	items := SddItems(SddAnswers{IsPEP: &yes, IsDualNational: &yes})
	if items["P55_PEP"] != "Y" {
		t.Errorf("Yes without reason must still send the Yes: %v", items)
	}
	if _, ok := items["P55_PEP_YES_REASON"]; ok {
		t.Error("empty reason must not be sent")
	}
	if items["P55_DUAL_NATIONAL"] != "Y" {
		t.Errorf("dual Yes without country must still send the Yes: %v", items)
	}
	if _, ok := items["P55_COUNTRY_NATIONALITY2"]; ok {
		t.Error("empty second nationality must not be sent")
	}
}

func TestSddFlow_Submit(t *testing.T) {
	fs := &fakeFatcaSession{} // reuse: implements Session, records submits
	flow := SddFlow{S: fs}
	no := false
	_, err := flow.Submit(context.Background(), "42101", "S1", "", SddAnswers{
		IsPEP: &no, AccountOpenRefused: &no, OffshoreTaxLinks: &no,
		DealsPreciousItems: &no, IsDualNational: &no,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("want 1 submit, got %d", len(fs.submits))
	}
	sp := fs.submits[0]
	if sp.Request != "Proceed_mobile" || sp.PageID != "55" {
		t.Errorf("bad submit: %+v", sp)
	}
	if sp.Items["P55_CURRENT_STEP"] != "2" {
		t.Errorf("P55_CURRENT_STEP must be 2, got %q", sp.Items["P55_CURRENT_STEP"])
	}
	if !strings.Contains(sp.URL, "p55_current_step=2") {
		t.Errorf("target url should name sub-step 2: %q", sp.URL)
	}
}

func TestSddFlow_HonoursCallerURLOnlyForStep2(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := SddFlow{S: fs}
	// FATCA's redirect names step 1 (or none) -> must be rebuilt to step 2, not followed.
	_, _ = flow.Submit(context.Background(), "42101", "S1", "/x?p55_current_step=1", SddAnswers{})
	if strings.Contains(fs.submits[0].URL, "current_step=1") {
		t.Errorf("must not follow a step-1 URL for the step-2 submit: %q", fs.submits[0].URL)
	}
}
