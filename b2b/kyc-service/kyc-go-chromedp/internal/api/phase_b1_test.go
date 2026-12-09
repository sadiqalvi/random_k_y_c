package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Phase B1 (owner, 2026-11-30, ERRATA §4i). Q4: a question nobody can change on CGP
// (cgp.CDCFills, and a field CDC or NADRA locks) is hidden on the form; once the person
// typed even one editable personal question, NADRA's personal prefill is not used.

func fieldByItem(t *testing.T, model map[string]any, section, group, item string) hostedField {
	t.Helper()
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section != section || f.Group != group {
			continue
		}
		for _, x := range f.Fields {
			if x.Item == item {
				return x
			}
		}
	}
	return hostedField{}
}

func modelField(model map[string]any, section, group, key string) (hostedField, bool) {
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section == section && f.Group == group {
			for _, x := range f.Fields {
				if x.Key == key {
					return x, true
				}
			}
		}
	}
	return hostedField{}, false
}

// 1. The static cdc_fills are hidden before CDC's form is read and after, and the
// permanent address is no longer shown as text (ShowLocked, 2026-10-28, removed).
func TestCDCFillsAreHiddenOnTheForm(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	check := func(when string) {
		model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
		if e != nil {
			t.Fatal(e)
		}
		for _, c := range []struct{ section, group, item string }{
			{"personal", "details", "P52_SALUTATION"}, {"personal", "details", "P52_FATHER_HUSBAND_RELATIONSHIP"},
			{"personal", "address", "P52_PERMANENT_ADDRESS"}, {"personal", "address", "P52_PERMANENT_CITY"},
		} {
			f := fieldByItem(t, model, c.section, c.group, c.item)
			if f.Item == "" {
				continue // not on this type's form at all: never shown either
			}
			if !f.Hidden || !f.CDCFills || !f.Readonly {
				t.Fatalf("%s: %s shown or not marked: %+v", when, c.item, f)
			}
		}
		// A hidden question is never missing (the owner's guard): nothing CDC fills is listed.
		for _, it := range model["incomplete"].([]map[string]any) {
			for _, m := range it["missing"].([]string) {
				if strings.Contains(strings.ToLower(m), "salutation") || strings.Contains(strings.ToLower(m), "permanent") {
					t.Fatalf("%s: a hidden question listed as missing: %v", when, it)
				}
			}
		}
	}
	check("before CDC's form is read")
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": 2, "pages": map[string][]cgp.PageSchemaItem{
		"52.2": {{ID: "P52_PERMANENT_ADDRESS", Visible: true, Kind: "display", Value: "HOUSE 1 STREET 2", Display: "HOUSE 1 STREET 2"}, {ID: "P52_PERMANENT_CITY", Visible: true, Kind: "display", Value: "KHI", Display: "KARACHI"}},
		"52.1": {{ID: "P52_SALUTATION", Visible: true, Value: "MR", Label: "Salutation"}, {ID: "P52_FULL_NAME", Visible: true, Required: true, Label: "Name"}}}})
	check("after CDC's form is read")
	// The submission never sends what CDC fills (cgp.PersonalItems).
	yes := true
	items := cgp.PersonalItems(cgp.PersonalDetailsAnswers{Salutation: "MR", FatherHusbandRelationship: "FATHER", FullName: "AHMAD KHAN", CNICLifetime: &yes})
	if _, ok := items["P52_SALUTATION"]; ok || items["P52_FATHER_HUSBAND_RELATIONSHIP"] != "" || items["P52_FULL_NAME"] != "AHMAD KHAN" {
		t.Fatalf("PersonalItems: %v", items)
	}
	if _, ok := items["P52_GENDER"]; ok {
		t.Fatalf("a blank answer must never be sent over CDC's value: %v", items)
	}
}

// 2. One editable personal answer typed: NADRA's personal prefill is not used, so no
// Urdu-to-English spelling replaces the person's; a field NADRA locks keeps NADRA's
// value and is hidden. Nothing typed: NADRA fills the empty boxes as before.
func TestUserWinsOverNADRAPrefill(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"nadra": map[string]any{
		"personal": map[string]any{"P52_FULL_NAME": "AHMED KHAAN", "P52_FATHER_HUSBAND_NAME": "MUHAMMAD ALEE", "P52_DATE_OF_BIRTH": "01/02/2000"},
		"readonly": map[string]any{"P52_DATE_OF_BIRTH": true}}})
	model, _ := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if f, _ := modelField(model, "personal", "details", "father_husband_name"); f.Value != "MUHAMMAD ALEE" {
		t.Fatalf("nothing typed: NADRA fills the empty box: %+v", f)
	}
	typed := `{"details":{"full_name":"AHMAD KHAN"}}`
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(typed)); err != nil {
		t.Fatal(err)
	}
	model, _ = s.hostedFormModel(ctx, a.Tenant, a.ID)
	if f, _ := modelField(model, "personal", "details", "full_name"); f.Value != "AHMAD KHAN" || f.Hidden {
		t.Fatalf("typed name: %+v", f)
	}
	if f, _ := modelField(model, "personal", "details", "father_husband_name"); f.Value != nil || f.Hidden {
		t.Fatalf("one answer typed: NADRA's spelling must not fill another box: %+v", f)
	}
	if f, _ := modelField(model, "personal", "details", "date_of_birth"); !f.Hidden || f.Value != "2000-02-01" {
		t.Fatalf("NADRA's locked date: hidden with NADRA's value: %+v", f)
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	if string(d.Sections["personal"]) != typed {
		t.Fatalf("kyc_drafts written by the merge: %s", d.Sections["personal"])
	}
}

// 3. A field CDC locks after the person typed it: hidden, CDC's value goes, and the
// person's text stays in kyc_drafts beside the answers (locked_typed), never sent.
func TestLockedFieldKeepsTypedTextInTheDraft(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"MY TYPD NAME"}}`)); err != nil {
		t.Fatal(err)
	}
	st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"nadra": map[string]any{
		"personal": map[string]any{"P52_FULL_NAME": "MY TYPED NAME"}, "readonly": map[string]any{"P52_FULL_NAME": true}}})
	model, _ := s.hostedFormModel(ctx, a.Tenant, a.ID)
	values := map[string]json.RawMessage{}
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section != "personal" || f.Group != "details" {
			continue
		}
		for _, x := range f.Fields {
			switch {
			case x.Hidden || x.Readonly:
				values[x.Key] = rawValue(x.Value)
			case x.Kind == "checkbox":
				values[x.Key] = rawValue(true)
			case x.Kind == "boolean":
				values[x.Key] = rawValue(false)
			case len(x.Options) > 0:
				values[x.Key] = rawValue(x.Options[0].Value)
			case x.Kind == "date":
				values[x.Key] = rawValue("01/01/2000")
			case x.Required:
				values[x.Key] = rawValue("SOME ANSWER")
			}
		}
	}
	if e := s.saveHostedForm(ctx, a.Tenant, a.ID, "personal", "details", values, ""); e != nil {
		t.Fatal(e)
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var sec struct {
		Details struct {
			FullName    string            `json:"full_name"`
			LockedTyped map[string]string `json:"locked_typed"`
		} `json:"details"`
	}
	_ = json.Unmarshal(d.Sections["personal"], &sec)
	if sec.Details.FullName != "MY TYPED NAME" || sec.Details.LockedTyped["full_name"] != "MY TYPD NAME" {
		t.Fatalf("draft: %s", d.Sections["personal"])
	}
	// The submission reads the answer keys only: CDC's value goes, the typed text never.
	var answers cgp.PersonalDetailsAnswers
	var group struct {
		Details json.RawMessage `json:"details"`
	}
	_ = json.Unmarshal(d.Sections["personal"], &group)
	if err := json.Unmarshal(group.Details, &answers); err != nil {
		t.Fatal(err)
	}
	if items := cgp.PersonalItems(answers); items["P52_FULL_NAME"] != "MY TYPED NAME" || strings.Contains(strings.Join(mapValues(items), "|"), "MY TYPD NAME") {
		t.Fatalf("sent: %v", items)
	}
	// Saved again later: the typed text is still kept.
	if e := s.saveHostedForm(ctx, a.Tenant, a.ID, "personal", "details", values, ""); e != nil {
		t.Fatal(e)
	}
	d, _ = st.GetDraft(ctx, a.Tenant, a.ID)
	if !strings.Contains(string(d.Sections["personal"]), `"locked_typed":{"full_name":"MY TYPD NAME"}`) {
		t.Fatalf("second save lost the typed text: %s", d.Sections["personal"])
	}
}

func mapValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// 4. The owner's guard: a field hidden because CDC locked it never makes a section
// incomplete, even when CDC calls it required.
func TestHiddenLockedFieldNeverBlocks(t *testing.T) {
	forms := []hostedForm{{Section: "personal", Group: "details", Page: "52.1", Fields: []hostedField{
		{Key: "full_name", Label: "Full name", Required: true, Readonly: true},
		{Key: "gender", Label: "Gender", Required: true, Value: "M"},
	}}}
	finishFields(hostedForms[0], kycstate.Sahulat, forms[0].Fields)
	if !forms[0].Fields[0].Hidden {
		t.Fatal("a locked field must be hidden")
	}
	draft := store.Draft{Sections: map[string]json.RawMessage{"personal": json.RawMessage(`{"details":{"gender":"M"}}`)}}
	if got := formIncomplete(forms, draft); len(got) != 0 {
		t.Fatalf("hidden locked field blocks: %v", got)
	}
}

// 5. The intake, then the chain: kyc-api queues CDC's page 50 steps from it as soon as
// each is due, at most once each, and never while a step runs; the form can be saved
// while they run (form-first). A bad intake value is refused with its field.
func TestVerificationChainFromTheIntake(t *testing.T) {
	_, st, a, call := hostedFixture(t)
	ctx := context.Background()
	if r := call("intake", `{"issue_date":"01/01/2015","iban":"PK00BAD","email":"person@example.test","mobile":"03001234567"}`); r.Code != 422 || !strings.Contains(r.Body.String(), `"field":"iban"`) {
		t.Fatalf("bad IBAN: %d %s", r.Code, r.Body)
	}
	if r := call("intake", `{"issue_date":"01/01/2015","iban":"PK36SCBL0000001123456702","email":"person@example.test","mobile":"03001234567"}`); r.Code != 200 {
		t.Fatalf("intake: %d %s", r.Code, r.Body)
	}
	call("state", `{}`) // the page's next read starts the chain
	jobsOf := func(step, sub string) []store.Job {
		t.Helper()
		all, _ := st.ListJobs(ctx, a.Tenant, a.ID)
		var out []store.Job
		for _, j := range all {
			var p map[string]any
			_ = json.Unmarshal(j.Payload, &p)
			if j.Step == step && (sub == "" || p["sub_step"] == sub) {
				out = append(out, j)
			}
		}
		return out
	}
	// Registration started from the intake's contact (page 63), on its own.
	start := jobsOf("signup", "start")
	if len(start) != 1 || !strings.Contains(string(start[0].Payload), "person@example.test") {
		t.Fatalf("registration not started from the intake: %+v", start)
	}
	// The Verify panel's account item: "Create your CDC account", its code boxes open while
	// CDC's codes are on their way (owner, 2026-12-06).
	if r := call("state", `{}`); !strings.Contains(r.Body.String(), `"label":"`+kycstate.CreateAccountLabel+`"`) || !strings.Contains(r.Body.String(), `"codes_coming":true`) {
		t.Fatalf("account item while registering: %s", r.Body)
	}
	// The form saves while it runs (a draft-only action and a verification job).
	if r := call("save_form", `{"section":"zakat","group":"answers","fields":{"Status":"5"}}`); r.Code == 409 {
		t.Fatalf("form refused while the chain runs: %d %s", r.Code, r.Body)
	}
	done(start[0], st, t, `{"ok":true}`)
	// Registered and signed in; page 50 asks for the date: the chain sends the intake's.
	_ = st.UpdateProgress(ctx, a.Tenant, a.ID, "signup:complete")
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateNotStarted}, ReadAt: map[string]time.Time{kycstate.SourcePage50: time.Now()}})
	call("state", `{}`)
	date := jobsOf("identity", "issue_date")
	if len(date) != 1 || !strings.Contains(string(date[0].Payload), "01/01/2015") {
		t.Fatalf("issue date not queued from the intake: %+v", date)
	}
	call("state", `{}`) // a running step: nothing more is queued
	if len(jobsOf("identity", "")) != 1 {
		t.Fatalf("queued while a step ran: %d", len(jobsOf("identity", "")))
	}
	done(date[0], st, t, `{"ok":true,"sub_step":"issue_date"}`)
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateNotStarted, Mobile: kycstate.GateNotStarted}, ReadAt: map[string]time.Time{kycstate.SourcePage50: time.Now()}})
	call("state", `{}`)
	send := jobsOf("identity", "email_send")
	if len(send) != 1 || !strings.Contains(string(send[0].Payload), "person@example.test") {
		t.Fatalf("email code not sent eagerly: %+v", send)
	}
	done(send[0], st, t, `{"ok":true,"sub_step":"email_send"}`)
	call("state", `{}`)
	call("state", `{}`)
	if n := len(jobsOf("identity", "email_send")); n != 1 {
		t.Fatalf("the chain sends a code once (Resend is the person's): %d", n)
	}
	// The panel says the code is on its way. The badge counts only what the person does: the
	// email and SMS codes, not the intake's IBAN, which pyPSX sends (owner, 2026-12-06).
	var st2 map[string]any
	_ = json.Unmarshal(call("state", `{}`).Body.Bytes(), &st2)
	raw, _ := json.Marshal(st2)
	if !strings.Contains(string(raw), kycstate.CodesSentNotice) || !strings.Contains(string(raw), `"verify_badge":2`) {
		t.Fatalf("state: %.600s", raw)
	}
	// CDC verified the email and the mobile; it draws the IBAN flag N before the press
	// (E10, pending): the chain still presses the intake's IBAN, once.
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GatePending, IBANFlag: "N"}, ReadAt: map[string]time.Time{kycstate.SourcePage50: time.Now()}})
	call("state", `{}`)
	iban := jobsOf("identity", "iban_verify")
	if len(iban) != 1 || !strings.Contains(string(iban[0].Payload), "PK36SCBL0000001123456702") {
		t.Fatalf("the IBAN not pressed from the intake: %+v", iban)
	}
	done(iban[0], st, t, `{"ok":true,"sub_step":"iban_verify"}`)
	call("state", `{}`)
	if n := len(jobsOf("identity", "iban_verify")); n != 1 {
		t.Fatalf("the IBAN pressed again: %d", n)
	}
	// Resend with no email (the panel's): the email given before.
	if r := call("verify_identity", `{"operation":"email_send"}`); r.Code >= 400 {
		t.Fatalf("resend: %d %s", r.Code, r.Body)
	}
	if n := len(jobsOf("identity", "email_send")); n != 2 {
		t.Fatalf("resend: %d sends", n)
	}
}

// 5b. One refused intake value never throws the others away (owner, 2026-12-06: a bad
// value made the Verify panel ask the date, the email, the mobile and the IBAN again). The
// good ones are saved and given back to the hosted page (verify_inputs) to fill its boxes;
// the chain runs the steps it has a value for and never queues one with an empty value.
func TestIntakeKeepsTheGoodValues(t *testing.T) {
	_, st, a, call := hostedFixture(t)
	ctx := context.Background()
	r := call("intake", `{"issue_date":"31/02/2015","iban":"PK36SCBL0000001123456702","email":"person@example.test","mobile":"03001234567"}`)
	if r.Code != 422 || !strings.Contains(r.Body.String(), `"field":"issue_date"`) {
		t.Fatalf("bad date: %d %s", r.Code, r.Body)
	}
	var state struct {
		VerifyInputs map[string]string `json:"verify_inputs"`
	}
	_ = json.Unmarshal(call("state", `{}`).Body.Bytes(), &state)
	want := map[string]string{"iban": "PK36SCBL0000001123456702", "email": "person@example.test", "mobile": "03001234567"}
	for k, v := range want {
		if state.VerifyInputs[k] != v {
			t.Fatalf("%s not kept for the Verify panel: %+v", k, state.VerifyInputs)
		}
	}
	if _, ok := state.VerifyInputs["issue_date"]; ok {
		t.Fatalf("the refused date was kept: %+v", state.VerifyInputs)
	}
	jobsOf := func(step, sub string) []store.Job {
		all, _ := st.ListJobs(ctx, a.Tenant, a.ID)
		var out []store.Job
		for _, j := range all {
			var p map[string]any
			_ = json.Unmarshal(j.Payload, &p)
			if j.Step == step && (sub == "" || p["sub_step"] == sub) {
				out = append(out, j)
			}
		}
		return out
	}
	// Registration still starts from the kept email and mobile.
	start := jobsOf("signup", "start")
	if len(start) != 1 || !strings.Contains(string(start[0].Payload), "person@example.test") {
		t.Fatalf("registration not started from the kept contact: %+v", start)
	}
	done(start[0], st, t, `{"ok":true}`)
	// Page 50 asks for the date, which pyPSX does not have: nothing is queued; the panel asks.
	_ = st.UpdateProgress(ctx, a.Tenant, a.ID, "signup:complete")
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateNotStarted}, ReadAt: map[string]time.Time{kycstate.SourcePage50: time.Now()}})
	call("state", `{}`)
	if d := jobsOf("identity", "issue_date"); len(d) != 0 {
		t.Fatalf("the date step was queued with no date: %+v", d)
	}
}

// 6. #510 on the legacy cdc_profile the hosted page reads: another broker's pending
// application is not "already submitted" here, and an opened one is not a block.
func TestCDCProfileWordsForAnotherBroker(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	for _, c := range []struct {
		elsewhere, want, words string
	}{
		{kycstate.ElsewherePending, "pending_elsewhere", kycstate.PendingElsewhereNotice},
		{kycstate.ElsewhereOpened, "opened_elsewhere", kycstate.OpenedElsewhereNotice},
	} {
		if _, err := st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"cdc_profile": map[string]any{
			"submitted": true, "approved": c.elsewhere == kycstate.ElsewhereOpened, "elsewhere": c.elsewhere, "read_at": time.Now().UTC().Format(time.RFC3339)}}); err != nil {
			t.Fatal(err)
		}
		p := s.cdcProfile(ctx, a)
		if p["state"] != c.want || p["detail"] != c.words {
			t.Fatalf("%s: %v", c.elsewhere, p)
		}
	}
}

// 5c. The intake's date, refused by CDC (owner, 2026-12-06: "nothing is happening"): the
// Verify list says it was not accepted, with the drawer's reason, without the person ever
// pressing a date button.
func TestRefusedIntakeDateShowsInVerify(t *testing.T) {
	_, st, a, call := hostedFixture(t)
	ctx := context.Background()
	if r := call("intake", `{"issue_date":"01/01/2015","iban":"PK36SCBL0000001123456702","email":"person@example.test","mobile":"03001234567"}`); r.Code != 200 {
		t.Fatalf("intake: %d %s", r.Code, r.Body)
	}
	call("state", `{}`)
	jobs, _ := st.ListJobs(ctx, a.Tenant, a.ID)
	for _, j := range jobs {
		done(j, st, t, `{"ok":true}`)
	}
	_ = st.UpdateProgress(ctx, a.Tenant, a.ID, "signup:complete")
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateNotStarted}, ReadAt: map[string]time.Time{kycstate.SourcePage50: time.Now()}})
	item := func() kycstate.VerifyItem {
		var s struct {
			Canonical struct {
				Verification kycstate.VerifyPanel `json:"verification"`
			} `json:"canonical"`
		}
		_ = json.Unmarshal(call("state", `{}`).Body.Bytes(), &s)
		for _, it := range s.Canonical.Verification.Items {
			if it.Key == "issue_date" {
				return it
			}
		}
		return kycstate.VerifyItem{}
	}
	if it := item(); it.Status != kycstate.VerifyAuto {
		t.Fatalf("the intake's date is pyPSX's to send: %+v", it)
	}
	jobs, _ = st.ListJobs(ctx, a.Tenant, a.ID)
	failed := false
	for _, j := range jobs {
		if strings.Contains(string(j.Payload), `"issue_date"`) && j.Step == "identity" {
			if err := st.FailJob(ctx, j.ID, "CDC did not accept the date of issuance", true, 0); err != nil {
				t.Fatal(err)
			}
			failed = true
		}
	}
	if !failed {
		t.Fatal("the chain never sent the intake's date")
	}
	if it := item(); it.Status != kycstate.VerifyFailed || it.Error == "" {
		t.Fatalf("a refused date: %+v", it)
	}
}
