package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func formField(t *testing.T, model map[string]any, section, group, key string) hostedField {
	t.Helper()
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section != section || f.Group != group {
			continue
		}
		for _, x := range f.Fields {
			if x.Key == key {
				return x
			}
		}
	}
	t.Fatalf("no %s.%s %s", section, group, key)
	return hostedField{}
}

func incompleteSays(model map[string]any, word string) bool {
	for _, it := range model["incomplete"].([]map[string]any) {
		for _, m := range it["missing"].([]string) {
			if strings.Contains(m, word) {
				return true
			}
		}
	}
	return false
}

// Stage 2 (owner, 2026-12-04; ERRATA L9, L13): 52.1's CNIC date of issue is page 50's,
// hidden, never asked twice, and never blocks the submit. A date corrected in the Verify
// panel replaces the one the form held. It is asked only when neither is known.
func TestIssueDateComesFromPage50AndIsHidden(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"AHMAD KHAN","cnic_issue_date":"01/01/2010"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "identity_details", []byte(`{"issue_date":"15/03/2015"}`)); err != nil {
		t.Fatal(err)
	}
	model, err := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := formField(t, model, "personal", "details", "cnic_issue_date")
	if !f.Hidden || f.Value != "15/03/2015" {
		t.Fatalf("page 50's date, hidden: %+v", f)
	}
	if incompleteSays(model, f.Label) && f.Label != "" {
		t.Fatalf("a hidden date blocks the submit: %v", model["incomplete"])
	}

	// The Verify panel's correction is kept for 52.1 (it was lost before).
	if rec := call("issue_date", `{"issue_date":"20/04/2016"}`); rec.Code >= 500 {
		t.Fatalf("issue_date: %d %s", rec.Code, rec.Body)
	}
	if got := page50IssueDateOf(t, s, a.Tenant, a.ID); got != "20/04/2016" {
		t.Fatalf("the corrected date is not kept: %q", got)
	}

	// Neither page 50's date, CDC's nor one typed: asked, required.
	fields := []hostedField{{Key: "cnic_issue_date", Readonly: true, Hidden: true}}
	issueDateFromPage50(fields, "")
	if fields[0].Hidden || fields[0].Readonly || !fields[0].Required {
		t.Fatalf("the fallback must be asked: %+v", fields[0])
	}
	// CDC's own 52.1 value, no page 50 date given here (an account signed in with): hidden.
	fields = []hostedField{{Key: "cnic_issue_date", Value: "02/02/2012"}}
	issueDateFromPage50(fields, "")
	if !fields[0].Hidden || fields[0].Value != "02/02/2012" {
		t.Fatalf("CDC's date: %+v", fields[0])
	}
}

func page50IssueDateOf(t *testing.T, s *Server, tenant, id string) string {
	t.Helper()
	d, err := s.st.GetDraft(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	return page50IssueDate(d)
}

// Stage 2 (owner, 2026-12-04): the declarations are signed with the name CDC locks on
// 52.1, not one typed before NADRA's read; a family SIM before any name says so plainly.
func TestDeclarationsSignWithCDCsLockedName(t *testing.T) {
	locked := hostedField{Key: "full_name", Value: "MY TYPD NAME"}
	mergeCDCValue(&locked, "AHMED KHAAN", true)
	forms := []hostedForm{{Section: "personal", Group: "details", Fields: []hostedField{locked}}}
	if got := lockedFullName(forms); got != "AHMED KHAAN" {
		t.Fatalf("locked name: %q", got)
	}
	open := []hostedForm{{Section: "personal", Group: "details", Fields: []hostedField{{Key: "full_name", Value: "TYPED"}}}}
	if got := lockedFullName(open); got != "" {
		t.Fatalf("an unlocked name is the person's: %q", got)
	}

	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	rec := call("mobile_declaration", `{"mobile":"03001234567","belongs_to":"Father","relative_name":"A FATHER","relative_cnic":"4210111111111"}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "Enter your full name in Personal information first") {
		t.Fatalf("family SIM before the name: %d %s", rec.Code, rec.Body)
	}
	rec = call("verify_identity", `{"operation":"sms_send","mobile":"03001234567","belongs_to":"Father","relative_name":"A FATHER","relative_cnic":"4210111111111"}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "Enter your full name in Personal information first") {
		t.Fatalf("sms_send before the name: %d %s", rec.Code, rec.Body)
	}
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"AHMAD TYPED"}}`)); err != nil {
		t.Fatal(err)
	}
	if s.familyNameMissing(ctx, a, "Father") || s.familyNameMissing(ctx, a, "Self") {
		t.Fatal("with a name, nothing is missing")
	}
	if got := s.declarationName(ctx, a); got != "AHMAD TYPED" {
		t.Fatalf("no lock: the typed name signs: %q", got)
	}
}

// A Business SIM: CDC asks the company's name and no declaration (#498, ERRATA L27, L29);
// its letter (page 75) is required on both types.
func TestBusinessSIMNeedsTheCompanyNameAndItsLetter(t *testing.T) {
	_, _, _, call := hostedFixture(t)
	rec := call("verify_identity", `{"operation":"sms_send","mobile":"03001234567","belongs_to":"Business"}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "company's name") {
		t.Fatalf("Business without a company name: %d %s", rec.Code, rec.Body)
	}
	for _, at := range []string{"ASN", "NOR"} {
		slots := reference.DocumentRules(at)
		found := false
		for _, sl := range slots {
			if sl.Kind == "business_pmd_letter" {
				found = true
				if !sl.RequiredFor(map[string]string{"mobile_owner.belongs_to": "Business"}) || sl.RequiredFor(map[string]string{"mobile_owner.belongs_to": "Self"}) {
					t.Fatalf("%s: page 75 is required for a business SIM only", at)
				}
			}
		}
		if !found {
			t.Fatalf("%s: no page 75 slot", at)
		}
	}
	items, err := cgp.MobileItems("03001234567", "Business", "", "ACME LTD", false)
	if err != nil || items["P50_DECLARATION"] != "" || items["P50_RELATIVE_CNIC"] != "" || items["P50_RELATIVE_NAME_COMPANY_NAME"] != "ACME LTD" {
		t.Fatalf("Business items: %v %v", items, err)
	}
}

// Phase B3: after a switch the income lists differ (Normal J01-J06, Sahulat J07-J10), so a
// saved income not on the account type's list is asked again, never sent.
func TestStaleIncomeIsAskedAgain(t *testing.T) {
	opts := []reference.Option{{Value: "J07"}, {Value: "J08"}}
	if !staleIncome(hostedField{Item: "P54_GROSS_ANNUAL_INCOME", Value: "J02", Options: opts}) {
		t.Fatal("a Normal income on a Sahulat account is stale")
	}
	if staleIncome(hostedField{Item: "P54_GROSS_ANNUAL_INCOME", Value: "J08", Options: opts}) {
		t.Fatal("an income on the list is kept")
	}
	if staleIncome(hostedField{Item: "P54_JOB_TITLE", Value: "X", Options: opts}) {
		t.Fatal("only the income")
	}
	forms := []hostedForm{{Section: "profession", Group: "answers", Fields: []hostedField{{Key: "GrossAnnualIncome", Label: "Gross annual income", Item: "P54_GROSS_ANNUAL_INCOME", Required: true, Value: "J02", Options: opts}}}}
	got := formIncomplete(forms, store.Draft{Sections: map[string]json.RawMessage{"profession": json.RawMessage(`{"answers":{"GrossAnnualIncome":"J02"}}`)}})
	if len(got) != 1 || !strings.Contains(strings.Join(got[0]["missing"].([]string), ","), "Gross annual income: choose again") {
		t.Fatalf("incomplete: %v", got)
	}
}
