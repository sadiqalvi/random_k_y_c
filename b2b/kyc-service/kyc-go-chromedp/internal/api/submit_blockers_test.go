package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// 2026-10-29 live: submit stopped on "permanent address is required; permanent
// city is required" (CDC's Sahulat 52.2 had no permanent address, only its
// prefilled mailing address and an empty required city) and on "who provides the
// funds is required; CDC requires the undertaking" (a student typed "Father" as
// the other source of income).
func TestSubmitBlockersAddressAndStudent(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	// As read live: 52.1 with no salutation or father/husband relationship.
	pages := map[string][]cgp.PageSchemaItem{
		"52.1": {{ID: "P52_FULL_NAME", Kind: "text", Visible: true, Required: true, Value: "TEST NAME"},
			{ID: "P52_FATHER_HUSBAND_NAME", Kind: "text", Visible: true, Required: true, Value: "TEST FATHER"},
			{ID: "P52_GENDER", Kind: "select", Visible: true, Required: true, Value: "F", Options: []cgp.PageSchemaOption{{Code: "M", Label: "Male"}, {Code: "F", Label: "Female"}}},
			{ID: "P52_DATE_OF_BIRTH", Kind: "text", Visible: true, Required: true, Value: "01/01/2000"}},
		"52.2": {{ID: "P52_CURRENT_MAILING_ADDRESS", Kind: "text", Visible: true, Required: true, Value: "HOUSE 1 STREET 2"},
			{ID: "P52_CURRENT_MAILING_COUNTRY", Kind: "select", Visible: true, Value: "PAK"},
			{ID: "P52_CURRENT_MAILING_CITY", Kind: "select", Visible: true, Required: true, Options: []cgp.PageSchemaOption{{Code: "0133", Label: "ABBOTTABAD"}}},
			{ID: "P52_RESIDENT_STATUS", Kind: "select", Visible: true, Value: "7"}},
		// As read live: no P54_ACCEPTANCE before a fund-provider occupation is saved.
		"54.1": {{ID: "P54_SOURCE_EARNING_INCOME", Kind: "select", Visible: true, Required: true},
			{ID: "P54_OTHER_SOURCE_EARNING_INCOME", Kind: "text", Visible: true},
			{ID: "P54_FUND_PROVIDER", Kind: "select", Visible: true},
			{ID: "P54_GROSS_ANNUAL_INCOME", Kind: "select", Visible: true, Required: true},
			{ID: "P54_STUDENT_LABEL", Kind: "display"}},
	}
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": formReader, "pages": pages})

	addr := formByName(t, s, a.Tenant, a.ID, "personal", "address")
	// Phase B1 (journey 10): the tick stays in the form, hidden and off, so the secure
	// fields' public form keeps its key; it is not offered.
	if f, ok := fieldByKey(addr, "_mailing_same"); ok && (!f.Hidden || f.Value != false) {
		t.Fatal("'same as permanent' offered with no permanent address on CDC's page")
	}
	city, ok := fieldByKey(addr, "mailing_city")
	if !ok || city.Hidden || !city.Required || len(city.ShowIf) != 0 {
		t.Fatalf("mailing city not asked: %+v", city)
	}
	if street, _ := fieldByKey(addr, "mailing_address"); street.Value != "HOUSE 1 STREET 2" || street.Hidden {
		t.Fatalf("CDC's prefilled mailing address not shown: %+v", street)
	}
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"mailing_address":"HOUSE 1 STREET 2","mailing_city":"0133"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}

	// A student is asked who provides the funds; the sign-up tick then covers
	// the income undertaking.
	now := time.Now().UTC()
	if _, e := s.uiMetadata(ctx, a.Tenant, a.ID, func(m *uiMeta) error {
		m.TermsAcceptedAt, m.TermsVersion = &now, bundledTermsVersion
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if w := call("save_form", `{"section":"personal","group":"details","fields":{"full_name":"TEST NAME","father_husband_name":"TEST FATHER","gender":"F","date_of_birth":"01/01/2000"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("save_form", `{"section":"profession","group":"answers","fields":{"SourceOfIncome":"P015","GrossAnnualIncome":"J08"}}`); w.Code != 422 {
		t.Fatal("a student saved without who provides the funds", w.Code, w.Body.String())
	}
	if w := call("save_form", `{"section":"profession","group":"answers","fields":{"SourceOfIncome":"P015","GrossAnnualIncome":"J08","FundProvider":"FATHER","OtherSource":"Father"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var prof struct{ Answers cgp.ProfessionAnswers }
	json.Unmarshal(d.Sections["profession"], &prof)
	if prof.Answers.UndertakingAccepted == nil || !*prof.Answers.UndertakingAccepted || prof.Answers.OtherSource != "" {
		t.Fatalf("student: %+v", prof.Answers)
	}

	problems, e := steps.CheckSubmission(ctx, st, a.Tenant, a.ID, []byte(`{"declaration_accepted":true}`))
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range problems {
		if p.Section == "personal" || p.Section == "profession" {
			t.Errorf("still blocks: %s: %s", p.Section, p.Message)
		}
	}
	items := cgp.AddressItems(func() cgp.AddressAnswers {
		var personal struct{ Address cgp.AddressAnswers }
		json.Unmarshal(d.Sections["personal"], &personal)
		return personal.Address
	}())
	if items["P52_CURRENT_MAILING_CITY"] != "0133" || strings.TrimSpace(items["P52_CURRENT_MAILING_ADDRESS"]) == "" {
		t.Fatalf("mailing block not sent: %v", items)
	}
}

// 2026-10-29 live: an account CDC shows as "Account Opened" with this broker
// went on to the CNIC page and the form. CDC's home now decides: while it is
// read, "checking"; an account opened here, "opened" (nothing more to do).
func TestCDCProfileCheckingAndOpened(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	j, e := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "resume", Payload: []byte(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if p := s.cdcProfile(ctx, app); p["state"] != "checking" {
		t.Fatalf("while CDC's home is read: %v", p)
	}
	if e = st.CompleteJob(ctx, j.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = st.MergeAndStorePortalFacts(ctx, app.Tenant, app.ID, map[string]any{"cdc_profile": map[string]any{"account_type": "ASN", "opened_here": true, "approved": true}}); e != nil {
		t.Fatal(e)
	}
	if p := s.cdcProfile(ctx, app); p["state"] != "opened" || !strings.Contains(p["detail"].(string), "already have an account") {
		t.Fatalf("opened with this broker: %v", p)
	}
	if _, e = st.MergeAndStorePortalFacts(ctx, app.Tenant, app.ID, map[string]any{"cdc_profile": map[string]any{"account_type": "ASN", "opened_here": false, "approved": true}}); e != nil {
		t.Fatal(e)
	}
	if p := s.cdcProfile(ctx, app); p["state"] != "submitted" {
		t.Fatalf("approved with another broker: %v", p)
	}
}
