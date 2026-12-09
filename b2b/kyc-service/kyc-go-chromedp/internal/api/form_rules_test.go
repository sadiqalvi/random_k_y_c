package api

import (
	"context"
	"errors"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func formByName(t *testing.T, s *Server, tenant, id, section, group string) hostedForm {
	t.Helper()
	model, e := s.hostedFormModel(context.Background(), tenant, id)
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range model["forms"].([]hostedForm) {
		if f.Section == section && f.Group == group {
			return f
		}
	}
	t.Fatalf("no form %s.%s", section, group)
	return hostedForm{}
}

func fieldByKey(f hostedForm, key string) (hostedField, bool) {
	for _, x := range f.Fields {
		if x.Key == key {
			return x, true
		}
	}
	return hostedField{}, false
}

// 2026-10-28: Identification Document Type and Occupation showed no choices,
// and every occupation question showed at once.
func TestFormRulesListsAndOccupationQuestions(t *testing.T) {
	s, _, a, _ := hostedFixture(t)
	details := formByName(t, s, a.Tenant, a.ID, "personal", "details")
	if f, _ := fieldByKey(details, "cnic_doc_type"); len(f.Options) != 2 {
		t.Fatalf("document type choices = %+v", f.Options)
	}
	if f, _ := fieldByKey(details, "country_of_birth"); !f.Search {
		t.Fatal("country list is not searchable")
	}
	prof := formByName(t, s, a.Tenant, a.ID, "profession", "answers")
	occ, _ := fieldByKey(prof, "SourceOfIncome")
	if len(occ.Options) < 10 {
		t.Fatalf("occupation choices = %d", len(occ.Options))
	}
	none := map[string]any{"SourceOfIncome": ""}
	student := map[string]any{"SourceOfIncome": "P015", "OtherSource": "", "FundProvider": ""}
	service := map[string]any{"SourceOfIncome": "P014", "EmployerCountry": "PAK", "ProfessionIndustry": ""}
	for _, c := range []struct {
		key                    string
		none, student, service bool
	}{
		{"GrossAnnualIncome", false, true, true},
		{"JobTitle", false, false, true},
		{"EmployerCity", false, false, true},
		{"IndustryOther", false, false, false},
		{"FundProvider", false, true, false},
		{"OtherSource", false, false, false},
	} {
		f, ok := fieldByKey(prof, c.key)
		if !ok {
			t.Fatalf("%s missing", c.key)
		}
		if shown(f, none) != c.none || shown(f, student) != c.student || shown(f, service) != c.service {
			t.Errorf("%s: shown none=%v student=%v service=%v", c.key, shown(f, none), shown(f, student), shown(f, service))
		}
	}
	// A student is asked who provides the funds (required: CDC's undertaking names
	// them); only a retired person is asked for another source (2026-10-29).
	if f, _ := fieldByKey(prof, "FundProvider"); !f.Required {
		t.Fatal("fund provider not required for a student")
	}
	if f, _ := fieldByKey(prof, "OtherSource"); !shown(f, map[string]any{"SourceOfIncome": "P013"}) {
		t.Fatal("retired: other source of income not asked")
	}
	if f, _ := fieldByKey(prof, "UndertakingAccepted"); !f.Hidden {
		t.Fatal("income undertaking is asked again (covered by the sign-up tick)")
	}
	if f, _ := fieldByKey(prof, "GrossAnnualIncome"); len(f.Options) != 4 {
		t.Fatalf("Sahulat income bands = %d", len(f.Options))
	}
}

// Ticked by default; the questions behind a tick are answered No (owner, 2026-10-28).
func TestFormRulesSkipTicks(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	// Phase B1, Q4 (owner, 2026-11-30): the permanent address is CDC's (cgp.CDCFills),
	// so "mailing same as permanent" is offered once CDC shows one; before CDC's read
	// the mailing address is asked as given.
	completedResult(t, st, a, map[string]any{"page": "52", "step": "2", "items": []cgp.PageSchemaItem{
		{ID: "P52_PERMANENT_ADDRESS", Kind: "display", Visible: true, Readonly: true, Value: "HOUSE 1", Display: "HOUSE 1"},
		{ID: "P52_PERMANENT_CITY", Kind: "display", Visible: true, Readonly: true, Value: "0133", Display: "ABBOTTABAD"},
		{ID: "P52_CURRENT_MAILING_ADDRESS", Visible: true}, {ID: "P52_CURRENT_MAILING_CITY", Visible: true}}})
	for _, c := range []struct{ section, group, tick string }{{"personal", "address", "_mailing_same"}, {"nominee", "answers", "_no_nominee"}, {"fatca", "answers", "_fatca_none"}, {"sdd", "answers", "_sdd_none"}} {
		f, ok := fieldByKey(formByName(t, s, a.Tenant, a.ID, c.section, c.group), c.tick)
		if !ok || f.Kind != "checkbox" || f.Value != true {
			t.Fatalf("%s: tick missing or not ticked: %+v", c.tick, f)
		}
	}
	if w := call("save_form", `{"section":"fatca","group":"answers","fields":{"_fatca_none":true}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var fatca struct{ Answers cgp.FatcaAnswers }
	json.Unmarshal(d.Sections["fatca"], &fatca)
	if fatca.Answers.IsUSAPerson == nil || *fatca.Answers.IsUSAPerson || fatca.Answers.TaxResidenceCountry != "PAK" {
		t.Fatalf("FATCA tick did not answer No / Pakistan: %+v", fatca.Answers)
	}
	// Clearing it asks the questions; a Yes then needs its details.
	if w := call("save_form", `{"section":"sdd","group":"answers","fields":{"_sdd_none":false,"IsPEP":true,"AccountOpenRefused":false,"OffshoreTaxLinks":false,"DealsPreciousItems":false,"IsDualNational":false}}`); w.Code != 422 || !strings.Contains(w.Body.String(), "Please answer") {
		t.Fatal("a Yes without its details saved", w.Code, w.Body.String())
	}
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"_mailing_same":true,"permanent_address":"HOUSE 1","permanent_city":"0133"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ = st.GetDraft(ctx, a.Tenant, a.ID)
	var personal struct{ Address cgp.AddressAnswers }
	json.Unmarshal(d.Sections["personal"], &personal)
	// Phase B1, Q4: the permanent address is CDC's (cgp.CDCFills), so "same as permanent"
	// sends CDC's permanent values as the mailing block (copyLockedPermanent, the path a
	// display-only permanent address took since 2026-10-28), never the permanent items.
	if a := personal.Address; a.MailingDiffers == nil || !*a.MailingDiffers || a.MailingAddress != "HOUSE 1" || a.MailingCity != "0133" || a.PermanentAddress != "" || a.ResidentStatus != "7" {
		t.Fatalf("mailing tick: %+v", personal.Address)
	}
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"_mailing_same":false,"permanent_address":"HOUSE 1","permanent_city":"0133"}}`); w.Code != 422 {
		t.Fatal("unticked mailing address saved without its fields", w.Code)
	}
}

// An answer a condition hides is dropped: an employer kept after switching to student.
func TestFormRulesDropHiddenAnswers(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	_ = s
	if w := call("save_form", `{"section":"profession","group":"answers","fields":{"SourceOfIncome":"P015","GrossAnnualIncome":"J07","OtherSource":"","FundProvider":"FATHER","JobTitle":"CLERK"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(context.Background(), a.Tenant, a.ID)
	if strings.Contains(string(d.Sections["profession"]), "CLERK") {
		t.Fatal("a hidden employer answer was kept")
	}
	if w := call("save_form", `{"section":"profession","group":"answers","fields":{"SourceOfIncome":"P015","GrossAnnualIncome":"J07"}}`); w.Code != 422 {
		t.Fatal("student saved with neither other income nor fund provider", w.Code)
	}
}

// A stored inbox shared by two people: the CNIC, email and mobile matching is
// enough, as for anyone else (owner, 2026-11-20, partner report H35; it was
// password-only from 2026-10-23, and every step but sign-in was refused).
// Mismatched details still get nothing.
func TestSharedInboxSessionIsNotPasswordOnly(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	h := srv.Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	if e := st.(store.ManagedRepository).ManagedUpdate(ctx, "custody", func(raw *json.RawMessage) error {
		var s custody.State
		json.Unmarshal(*raw, &s)
		if s.People == nil {
			s.People = map[string]custody.Person{}
		}
		s.People[app.CNIC] = custody.Person{Email: "owner@example.test", Mobile: "03000000000", ProvenAt: time.Now()}
		s.People["4210100000099"] = custody.Person{Email: "owner@example.test", Mobile: "03119999999", ProvenAt: time.Now()}
		*raw, _ = json.Marshal(s)
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	token, _ := m.Handoff(ctx, app)
	var cookie *http.Cookie
	call := func(action, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Origin", "https://kyc.example.test")
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	rec := call("exchange", `{"token":"`+token+`"}`)
	cookie = rec.Result().Cookies()[0]
	// Details that do not match pyPSX's record: refused, nothing sent (owner, 2026-10-29).
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"existing","email":"someone@example.test","mobile":"03000000000"}`); rec.Code != 422 || !strings.Contains(rec.Body.String(), "do not match") || mail.code != "" {
		t.Fatal("mismatched details were not refused", rec.Code, rec.Body.String())
	}
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"existing","email":"owner@example.test","mobile":"03000000000"}`); rec.Code != 200 || mail.to != "owner@example.test" {
		t.Fatal("no code for the shared inbox", rec.Code, mail.to)
	}
	if rec = call("verify", `{"code":"`+mail.code+`","consent":true}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec = call("state", `{}`); rec.Code != 200 || strings.Contains(rec.Body.String(), "needs_password") || !strings.Contains(rec.Body.String(), `"path":"returning"`) {
		t.Fatal("state", rec.Code, rec.Body.String())
	}
	if rec = call("forms", `{}`); rec.Code == 409 {
		t.Fatal("forms refused for a shared inbox", rec.Body.String())
	}
	// Forgot password: the recovery job shows on the page, so its code boxes open
	// (2026-10-29: the list was always empty and the page waited for CDC forever).
	rec = call("recover", `{}`)
	var job struct {
		JobID string `json:"job_id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &job)
	if job.JobID == "" {
		t.Fatalf("recovery not queued: %d %s", rec.Code, rec.Body.String())
	}
	if rec = call("state", `{}`); !strings.Contains(rec.Body.String(), job.JobID) {
		t.Fatalf("the recovery job is not on the page: %s", rec.Body.String())
	}
}

// 2026-10-28 live: 54.1 had no job/employer items before an occupation was saved,
// and 52.2 held the Sahulat permanent address as display-only.
func TestFormPagesLockedPermanentAndUnrenderedOccupation(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	pages := map[string][]cgp.PageSchemaItem{
		"52.1": {{ID: "P52_FULL_NAME", Visible: true, Required: true, Value: "TEST NAME"}},
		"52.2": {{ID: "P52_PERMANENT_ADDRESS", Kind: "display", Visible: true, Readonly: true, Value: "HOUSE 1 STREET 2", Display: "HOUSE 1 STREET 2", Label: "Permanent Address"},
			{ID: "P52_PERMANENT_CITY", Kind: "display", Visible: true, Readonly: true, Value: "0133", Display: "ABBOTTABAD"},
			{ID: "P52_CURRENT_MAILING_ADDRESS", Kind: "text", Visible: true, Required: true, Value: "OLD"},
			{ID: "P52_CURRENT_MAILING_CITY", Kind: "select", Visible: true, Required: true}},
		"54.1": {{ID: "P54_SOURCE_EARNING_INCOME", Kind: "select", Visible: true, Required: true}, {ID: "P54_GROSS_ANNUAL_INCOME", Kind: "select", Visible: true, Required: true}},
	}
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": 1, "pages": pages})
	model, _ := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if model["form_ready"] == true {
		t.Fatal("an older reading (no display-only items) must be read again once")
	}
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": formReader, "pages": pages})
	prof := formByName(t, s, a.Tenant, a.ID, "profession", "answers")
	if _, ok := fieldByKey(prof, "JobTitle"); !ok {
		t.Fatal("a question CDC renders only after an occupation is saved was dropped")
	}
	addr := formByName(t, s, a.Tenant, a.ID, "personal", "address")
	// Phase B1, Q4 (owner, 2026-11-30): CDC fills the permanent address and nobody can
	// change it on CGP, so it is hidden (it was shown as CDC's text since 2026-10-28);
	// CDC's value is still held, so "mailing same as permanent" copies it below.
	perm, ok := fieldByKey(addr, "permanent_address")
	if !ok || !perm.Hidden || !perm.Readonly || !perm.CDCFills || perm.Display == "" {
		t.Fatalf("permanent address must be hidden with CDC's value held: %+v", perm)
	}
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"_mailing_same":true}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var personal struct{ Address cgp.AddressAnswers }
	json.Unmarshal(d.Sections["personal"], &personal)
	got := personal.Address
	if got.PermanentAddress != "" || got.MailingAddress != "HOUSE 1 STREET 2" || got.MailingCity != "0133" || got.MailingDiffers == nil || !*got.MailingDiffers {
		t.Fatalf("CDC-owned permanent address must be copied to mailing and never sent itself: %+v", got)
	}
	items := cgp.AddressItems(got)
	if _, sent := items["P52_PERMANENT_ADDRESS"]; sent {
		t.Fatal("display-only permanent address would be sent to CDC")
	}
}

// Form-page questions are not "other questions"; documents follow the answers.
func TestJourneyAndDocumentsFollowTheForm(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	completedResult(t, st, a, map[string]any{"requirements": map[string]any{"source": "schema:52:2", "version": "v", "items": []map[string]any{{"id": "P52_CURRENT_MAILING_CITY", "label": "Mailing Address City", "kind": "select", "required": true, "needs_input": true}}}})
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	j, e := s.journeyFor(ctx, a.Tenant, app)
	if e != nil {
		t.Fatal(e)
	}
	for _, snap := range j["requirements"].([]journey.Snapshot) {
		if snap.Source == "schema:52:2" {
			t.Fatal("mailing address listed as another question")
		}
	}
	model, _ := s.hostedFormModel(ctx, a.Tenant, a.ID)
	kinds := []string{}
	for _, d := range model["required_documents"].([]map[string]any) {
		kinds = append(kinds, d["kind"].(string))
	}
	if strings.Join(kinds, ",") != "cnic_back,cnic_front,signature" {
		t.Fatalf("Sahulat documents = %v", kinds)
	}
	// A date that is not a real date, or a declaration in the future, is refused (owner,
	// 2026-12-06: "51/02/2031 got accepted").
	for _, bad := range []string{"51/02/2031", "31/02/2020", "01/01/2999"} {
		if w := call("save_form", `{"section":"zakat","group":"answers","fields":{"Status":"6","DeclarationDate":"`+bad+`"}}`); w.Code != 422 || !strings.Contains(w.Body.String(), `"key":"DeclarationDate","state":"invalid"`) {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body.String())
		}
	}
	if w := call("save_form", `{"section":"zakat","group":"answers","fields":{"Status":"6","DeclarationDate":"01/01/2026"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	model, _ = s.hostedFormModel(ctx, a.Tenant, a.ID)
	found := false
	for _, d := range model["required_documents"].([]map[string]any) {
		found = found || d["kind"] == "zakat_cz50"
	}
	if !found {
		t.Fatal("zakat status 6 must ask for the CZ-50 form")
	}
}

// Page 62's questions are not asked (owner, 2026-10-29): the age bracket follows
// the date of birth, the rest are CDC's second choice when page 62 opens.
func TestBrokerQuestionsAnsweredForThePerson(t *testing.T) {
	now := time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)
	for dob, want := range map[string]string{"01/01/2000": "5", "29/10/1995": "5", "28/10/1995": "4", "1980-06-01": "3", "01/01/1950": "1", "01/01/2015": ""} {
		if got := ageBracket(dob, now); got != want {
			t.Errorf("age bracket for %s = %q, want %q", dob, got, want)
		}
	}
	live := []reference.Option{{Value: "", Label: "Select"}, {Value: "1", Label: "VERY LOW"}, {Value: "2", Label: "LOW"}, {Value: "3", Label: "MEDIUM"}}
	if got := secondChoice(live); got != "2" {
		t.Fatalf("second choice = %q, want CDC's second real option", got)
	}
	if m := matchBrokerAnswer("P62_YOUR_INVESTMENT_BASED_ON", "Regular saving", []reference.Option{{Value: "7", Label: "Regular  Saving"}}); m != "7" {
		t.Fatalf("label match = %q", m)
	}
	s, _, a, _ := hostedFixture(t)
	model, _ := s.hostedFormModel(context.Background(), a.Tenant, a.ID)
	if pages, _ := model["pages"].([]map[string]any); len(pages) != 3 {
		t.Fatalf("pages = %v (no investment profile page)", model["pages"])
	}
	for _, f := range formByName(t, s, a.Tenant, a.ID, "broker", "answers").Fields {
		if !f.Hidden {
			t.Errorf("%s is asked", f.Key)
		}
	}
	for _, it := range model["incomplete"].([]map[string]any) {
		if it["form"] == "broker.answers" {
			t.Fatal("the broker questions are listed as unfinished")
		}
	}
}

// An empty page or line is named, and nothing goes to CDC until it is done
// (owner, 2026-10-28).
func TestIncompletePagesAreNamedAndBlockSending(t *testing.T) {
	s, _, a, call := hostedFixture(t)
	model, _ := s.hostedFormModel(context.Background(), a.Tenant, a.ID)
	pages := map[string]bool{}
	for _, it := range model["incomplete"].([]map[string]any) {
		pages[it["page"].(string)] = true
	}
	for _, want := range []string{"Personal information", "Occupation and income", "Address and declarations"} {
		if !pages[want] {
			t.Errorf("%s not listed as unfinished: %v", want, model["incomplete"])
		}
	}
	w := call("prepare", `{"confirmed":true}`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "Finish these first") || !strings.Contains(w.Body.String(), "Documents: CNIC, front") {
		t.Fatalf("prepare with empty pages: %d %s", w.Code, w.Body.String())
	}
	if w := call("save_form", `{"section":"zakat","group":"answers","fields":{"Status":"5"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	model, _ = s.hostedFormModel(context.Background(), a.Tenant, a.ID)
	for _, it := range model["incomplete"].([]map[string]any) {
		if it["form"] == "zakat.answers" {
			t.Fatal("a saved, answered section is still listed")
		}
	}
}

type failingMail struct{}

func (failingMail) Send(context.Context, string, string) error { return errors.New("dial tcp: lookup api.resend.com: no such host") }

// 2026-10-29: a DNS failure showed as "Verification unavailable. Check your details".
func TestHostedEmailSaysWhenItCouldNotSend(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: failingMail{}}
	h := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test").Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	token, _ := m.Handoff(ctx, app)
	var cookie *http.Cookie
	call := func(action, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Origin", "https://kyc.example.test")
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cookie = call("exchange", `{"token":"`+token+`"}`).Result().Cookies()[0]
	w := call("email", `{"cnic":"`+app.CNIC+`","path":"existing","email":"someone@example.test","mobile":"03000000000"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "could not send the verification email") {
		t.Fatalf("delivery failure: %d %s", w.Code, w.Body.String())
	}
	w = call("email", `{"cnic":"`+app.CNIC+`","path":"existing","email":"someone@example.test","mobile":"03000000000"}`)
	if w.Code != 429 || !strings.Contains(w.Body.String(), "Wait a minute") {
		t.Fatalf("a second send within the minute: %d %s", w.Code, w.Body.String())
	}
}

// Has a CDC account, new to pyPSX: after the email code, the CDC password is asked
// and taken (owner, 2026-10-29).
func TestExistingCDCAccountNewToPyPSXSignsIn(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	h := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test").Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	token, _ := m.Handoff(ctx, app)
	var cookie *http.Cookie
	call := func(action, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Origin", "https://kyc.example.test")
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cookie = call("exchange", `{"token":"`+token+`"}`).Result().Cookies()[0]
	if w := call("email", `{"cnic":"`+app.CNIC+`","path":"existing","email":"cdc.user@example.test","mobile":"03000000000"}`); w.Code != 200 || mail.to != "cdc.user@example.test" {
		t.Fatal("no code", w.Code)
	}
	if w := call("verify", `{"code":"`+mail.code+`","consent":true}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	w := call("state", `{}`)
	if !strings.Contains(w.Body.String(), `"path":"existing"`) || !strings.Contains(w.Body.String(), `"credential_available":false`) {
		t.Fatalf("state: %s", w.Body.String())
	}
	if w := call("sign_in", `{"password":"CdcPass@1234"}`); w.Code >= 300 || !strings.Contains(w.Body.String(), "job_id") {
		t.Fatalf("CDC password not taken: %d %s", w.Code, w.Body.String())
	}
}

// Lists read like testing.pypsx.com's: no blank "Select", normal capitals, codes
// untouched; an everyday industry goes to CDC as "Others" with its name.
func TestListsCleanAndIndustryForCDC(t *testing.T) {
	got := cleanOptions([]reference.Option{{Value: "", Label: ""}, {Value: "", Label: "- Select -"}, {Value: "P006", Label: "HOUSE WIFE"}, {Value: "PAK", Label: "PAKISTAN"}, {Value: "CNIC", Label: "CNIC/SNIC"}, {Value: "x", Label: "Real Estate Agent"}})
	want := []string{"P006:House Wife", "PAK:Pakistan", "CNIC:CNIC/SNIC", "x:Real Estate Agent"}
	if len(got) != len(want) {
		t.Fatalf("options = %+v", got)
	}
	for i, o := range got {
		if o.Value+":"+o.Label != want[i] {
			t.Errorf("option %d = %s:%s, want %s", i, o.Value, o.Label, want[i])
		}
	}
	s, st, a, call := hostedFixture(t)
	prof := formByName(t, s, a.Tenant, a.ID, "profession", "answers")
	ind, _ := fieldByKey(prof, "ProfessionIndustry")
	if len(ind.Options) != 32 || ind.Options[len(ind.Options)-1].Value != industryOther || !ind.Search || ind.Placeholder != "Type to search your industry" {
		t.Fatalf("industry list: %d options, search=%v, %q", len(ind.Options), ind.Search, ind.Placeholder)
	}
	if occ, _ := fieldByKey(prof, "SourceOfIncome"); occ.Options[0].Value == "" {
		t.Fatal("occupation list starts with a blank")
	}
	if w := call("save_form", `{"section":"profession","group":"answers","fields":{"SourceOfIncome":"P014","GrossAnnualIncome":"J08","JobTitle":"ENGINEER","Department":"IT","ProfessionIndustry":"Information Technology & Telecommunications","EmployerOrBusinessName":"ACME","EmployerAddress":"HOUSE 1","EmployerCountry":"PAK","EmployerCity":"0133"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(context.Background(), a.Tenant, a.ID)
	var saved struct{ Answers cgp.ProfessionAnswers }
	json.Unmarshal(d.Sections["profession"], &saved)
	if saved.Answers.ProfessionIndustry != industryOther || saved.Answers.IndustryOther != "Information Technology & Telecommunications" {
		t.Fatalf("sent to CDC as %q / %q", saved.Answers.ProfessionIndustry, saved.Answers.IndustryOther)
	}
	if ind, _ := fieldByKey(formByName(t, s, a.Tenant, a.ID, "profession", "answers"), "ProfessionIndustry"); ind.Value != "Information Technology & Telecommunications" {
		t.Fatalf("shown again as %v", ind.Value)
	}
}

// What CDC already has after sign-in routes the pages (2026-10-29).
func TestCDCProfileRoutesThePages(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	app, _ := st.GetApplication(ctx, a.Tenant, a.ID)
	if s.cdcProfile(ctx, app) != nil {
		t.Fatal("no reading yet, nothing to route")
	}
	for _, c := range []struct {
		facts map[string]any
		want  string
	}{
		{map[string]any{"account_type": "NOR", "submitted": true}, "submitted"}, // Normal is no longer a stop (2026-11-12)
		{map[string]any{"account_type": "NOR", "submitted": true, "corrections": true}, "corrections"},
		{map[string]any{"account_type": "ASN", "submitted": true, "corrections": true}, "corrections"},
		{map[string]any{"account_type": "ASN", "submitted": true, "corrections": false}, "submitted"},
	} {
		st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"cdc_profile": c.facts})
		if p := s.cdcProfile(ctx, app); p == nil || p["state"] != c.want {
			t.Errorf("%v: %v, want %s", c.facts, p, c.want)
		}
	}
}

// Once two applications read CDC's declaration identically, it is shown and can be
// accepted before the answers are sent, so the person submits in one press.
func TestDeclarationKnownBeforeSending(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	v := custody.Session{Tenant: a.Tenant, AppID: a.ID}
	model, _ := s.hostedFormModel(ctx, a.Tenant, a.ID)
	// Nothing read from CDC yet: the placeholder is shown and can be accepted at
	// once (owner, 2026-10-29: never wait for a worker or CDC to see it).
	if c := model["consents"].(map[string]map[string]string)["86"]; c["source"] != "placeholder" || c["version"] != store.PlaceholderDeclarationVersion || c["text"] == "" {
		t.Fatalf("placeholder not shown: %v", c)
	}
	if e := s.acceptHostedConsent(ctx, v, "86", store.PlaceholderDeclarationVersion, true); e != nil {
		t.Fatal("placeholder not accepted:", e)
	}
	repo := st.(store.ManagedRepository)
	text := "I hereby declare that the information provided in this application is true and correct to the best of my knowledge."
	store.NoteConsentText(ctx, repo, "86", "app-one", text, "v86")
	if s.checkConsentVersion(ctx, v, "86", "v86") == nil {
		t.Fatal("one application's reading must not be enough")
	}
	store.NoteConsentText(ctx, repo, "86", "app-two", text, "v86")
	model, _ = s.hostedFormModel(ctx, a.Tenant, a.ID)
	c := model["consents"].(map[string]map[string]string)["86"]
	if c == nil || c["version"] != "v86" || c["source"] != "reference" {
		t.Fatalf("declaration not shown before sending: %v", c)
	}
	if e := s.acceptHostedConsent(ctx, v, "86", "v86", true); e != nil {
		t.Fatal(e)
	}
	if s.checkConsentVersion(ctx, v, "86", store.PlaceholderDeclarationVersion) == nil {
		t.Fatal("the placeholder is still accepted after CDC's text is known")
	}
	if s.checkConsentVersion(ctx, v, "86", "other") == nil {
		t.Fatal("an unknown version was accepted")
	}
}

func TestFormDateProblem(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ key, v, want string }{
		{"DeclarationDate", "01/01/2026", ""},
		{"DeclarationDate", "2026-01-01", ""},
		{"DeclarationDate", "51/02/2031", "enter a real date as DD/MM/YYYY"},
		{"DeclarationDate", "29/02/2025", "enter a real date as DD/MM/YYYY"},
		{"DeclarationDate", "07/12/2026", "this date cannot be in the future"},
		{"DateOfBirth", "01/01/1850", "enter a real date as DD/MM/YYYY"},
		{"IssueDate", "01/01/2030", "this date cannot be in the future"},
		{"ExpiryDate", "01/01/2030", ""},
	} {
		if got := formDateProblem(c.key, c.v, now); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.key, c.v, got, c.want)
		}
	}
}
