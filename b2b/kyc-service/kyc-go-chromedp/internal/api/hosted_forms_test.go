package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func hostedFixture(t *testing.T) (*Server, store.Store, store.Application, func(string, string) *httptest.ResponseRecorder) {
	t.Helper()
	return hostedFixtureOn(t, "new")
}

// hostedFixtureOn: the same, on the first screen's path ("new" or "existing").
func hostedFixtureOn(t *testing.T, path string) (*Server, store.Store, store.Application, func(string, string) *httptest.ResponseRecorder) {
	t.Helper()
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	h := srv.Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	token, e := m.Handoff(ctx, app)
	if e != nil {
		t.Fatal(e)
	}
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
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	cookie = rec.Result().Cookies()[0]
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"`+path+`","email":"fixture@example.test","mobile":"03000000000"}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec = call("verify", `{"code":"`+mail.code+`","consent":true}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	finishFixtureWarm(t, st, app)
	return srv, st, app, call
}
func completedResult(t *testing.T, st store.Store, app store.Application, result any) store.Job {
	t.Helper()
	ctx := context.Background()
	j, e := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "schema", Payload: []byte(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(result)
	if e = st.SetJobResult(ctx, j.ID, string(b)); e != nil {
		t.Fatal(e)
	}
	if e = st.CompleteJob(ctx, j.ID); e != nil {
		t.Fatal(e)
	}
	return j
}
func TestHostedFormsTrackChangedRequiredLockedAndRemovedFields(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	completedResult(t, st, a, map[string]any{"page": "52", "step": "1", "items": []cgp.PageSchemaItem{{ID: "P52_FULL_NAME", Visible: true, Readonly: true, Value: "CDC OWNED", Label: "Name"}, {ID: "P52_FATHER_HUSBAND_NAME", Visible: true, Required: true, Value: "", Label: "Updated parent name"}}})
	model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	f := model["forms"].([]hostedForm)[0]
	if len(f.Fields) != 2 {
		t.Fatalf("removed fields retained: %d", len(f.Fields))
	}
	if !f.Fields[1].Required || f.Fields[1].Label != "Updated parent name" {
		t.Fatal("live requirement lost")
	}
	if w := call("save_form", `{"section":"personal","group":"details","fields":{"full_name":"FAKE"}}`); w.Code != 422 {
		t.Fatal("readonly tamper", w.Code)
	}
	if w := call("save_form", `{"section":"personal","group":"details","fields":{"new_model_field":"value"}}`); w.Code != 422 {
		t.Fatal("unmapped field accepted", w.Code)
	}
	if w := call("save_form", `{"section":"personal","group":"details","fields":{"father_husband_name":"TEST PARENT"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Phase B1, Q4 (owner, 2026-11-30): the permanent address is CDC's (cgp.CDCFills), never
	// typed; the group is saved with the mailing address instead.
	completedResult(t, st, a, map[string]any{"page": "52", "step": "2", "items": []cgp.PageSchemaItem{{ID: "P52_PERMANENT_ADDRESS", Visible: true}, {ID: "P52_CURRENT_MAILING_ADDRESS", Visible: true}}})
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"permanent_address":"TEST ADDRESS"}}`); w.Code != 422 {
		t.Fatal("a typed permanent address must be refused (CDC fills it)", w.Code, w.Body.String())
	}
	if w := call("save_form", `{"section":"personal","group":"address","fields":{"mailing_address":"TEST ADDRESS"}}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var personal map[string]any
	json.Unmarshal(d.Sections["personal"], &personal)
	if personal["details"] == nil || personal["address"] == nil {
		t.Fatal("saving group erased another")
	}
	if !strings.Contains(string(d.Sections["personal"]), "CDC OWNED") {
		t.Fatal("observed readonly value lost")
	}
	completedResult(t, st, a, map[string]any{"page": "52", "step": "1", "items": []cgp.PageSchemaItem{}})
	model, _ = s.hostedFormModel(ctx, a.Tenant, a.ID)
	if len(model["forms"].([]hostedForm)[0].Fields) != 0 {
		t.Fatal("obsolete snapshot survived latest empty render")
	}
}
func TestHostedConsentRequiresCurrentExplicitAcceptance(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	v := custody.Session{Tenant: a.Tenant, AppID: a.ID}
	if s.acceptHostedConsent(ctx, v, "86", "v1", true) == nil {
		t.Fatal("unread accepted")
	}
	completedResult(t, st, a, map[string]any{"consent": map[string]string{"page": "86", "text": "Actual CDC agreement", "version": "v1"}})
	if s.acceptHostedConsent(ctx, v, "86", "v1", false) == nil {
		t.Fatal("implicit acceptance")
	}
	if s.acceptHostedConsent(ctx, v, "86", "wrong", true) == nil {
		t.Fatal("wrong version")
	}
	if e := s.acceptHostedConsent(ctx, v, "86", "v1", true); e != nil {
		t.Fatal(e)
	}
	completedResult(t, st, a, map[string]any{"consent": map[string]string{"page": "86", "text": "Changed CDC agreement", "version": "v2"}})
	if s.acceptHostedConsent(ctx, v, "86", "v1", true) == nil {
		t.Fatal("old agreement accepted")
	}
}
func TestHostedUploadsAndActionBoundaries(t *testing.T) {
	_, st, a, call := hostedFixture(t)
	for _, action := range []string{"forms", "state", "journey"} {
		if w := call(action, `{}`); w.Code != 200 {
			t.Fatal(action, w.Code)
		}
	}
	for _, tc := range []struct{ action, body string }{{"document", `{"kind":"cnic_front","file_base64":"YWJj"}`}, {"document", `{"kind":"invented","file_base64":"YWJj"}`}, {"schema", `{"page":"999","step":"1","url":"https://bad.example"}`}, {"verify_identity", `{"operation":"invented"}`}, {"forget", `{}`}, {"prepare", `{}`}, {"broker", `{"terms_accepted":true}`}, {"submit", `{"declaration_accepted":true}`}} {
		if w := call(tc.action, tc.body); w.Code != 422 {
			t.Fatalf("%s: %d", tc.action, w.Code)
		}
	}
	data := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\nSynthetic test document\n%%EOF"))
	// CDC takes the CNIC only as PNG or JPEG (page 69 read 2026-10-30).
	if b, _ := json.Marshal(map[string]string{"kind": "cnic_front", "filename": "fixture.pdf", "file_base64": data}); call("document", string(b)).Code != 422 {
		t.Fatal("a CNIC PDF was saved")
	}
	b, _ := json.Marshal(map[string]string{"kind": "zakat_cz50", "filename": "fixture.pdf", "file_base64": data, "content_type": "text/html"})
	if w := call("document", string(b)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	docs, _ := st.ListDraftDocuments(context.Background(), a.Tenant, a.ID, false)
	if len(docs) != 1 || docs[0].ContentType != "application/pdf" {
		t.Fatal("client MIME trusted")
	}
	if w := call("delete_document", `{"kind":"zakat_cz50"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestHostedRiskAnswersUseObservedChoicesAndNoDefaults(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	items := []cgp.PageSchemaItem{}
	for _, id := range cgp.RiskItems {
		items = append(items, cgp.PageSchemaItem{ID: id, Kind: "select", Visible: true, Required: true, Label: "Actual question", Options: []cgp.PageSchemaOption{{Code: "observed", Label: "Actual choice"}}})
	}
	completedResult(t, st, a, map[string]any{"page": "62", "step": "1", "items": items})
	body := map[string]json.RawMessage{"terms_accepted": []byte(`true`), "consent_share_profile": []byte(`true`), "intermediary_docs_accepted": []byte(`true`)}
	risk := map[string]string{}
	for _, id := range cgp.RiskItems {
		risk[id] = "observed"
	}
	raw, _ := json.Marshal(risk)
	body["risk_answers"] = raw
	got, e := s.hostedBrokerAnswers(ctx, custody.Session{Tenant: a.Tenant, AppID: a.ID}, a, body)
	if e != nil {
		t.Fatal(e)
	}
	if got.AccountType != "ASN" || got.BrokerCode != a.BrokerCode || len(got.RiskAnswers) != 8 {
		t.Fatal("lost broker binding or actual answers")
	}
	risk[cgp.RiskItems[0]] = "guessed"
	body["risk_answers"], _ = json.Marshal(risk)
	if _, e = s.hostedBrokerAnswers(ctx, custody.Session{Tenant: a.Tenant, AppID: a.ID}, a, body); e == nil {
		t.Fatal("invented choice accepted")
	}
}
func TestHostedPrefillAndSavedAnswersSurviveRefresh(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"nadra": map[string]any{"personal": map[string]any{"P52_FULL_NAME": "CDC NAME", "P52_DATE_OF_BIRTH": "01/02/2000"}, "readonly": map[string]any{"P52_FULL_NAME": true}, "required": map[string]any{"P52_FULL_NAME": true}}})
	model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	seen := false
	for _, f := range model["forms"].([]hostedForm)[0].Fields {
		if f.Key == "full_name" {
			seen = f.Readonly && f.Value == "CDC NAME"
		}
		if f.Key == "date_of_birth" && f.Value != "2000-02-01" {
			t.Fatal("date not normalized")
		}
	}
	if !seen {
		t.Fatal("NADRA not projected")
	}
	fields := formFields(hostedForms[0], map[string]any{"father_husband_name": "SAVED NEW ANSWER"}, map[string]cgp.PageSchemaItem{"P52_FATHER_HUSBAND_NAME": {Visible: true, Value: "OLD CDC ANSWER"}})
	if len(fields) != 1 || fields[0].Value != "SAVED NEW ANSWER" {
		t.Fatal("saved editable answer overwritten")
	}
}

func TestHostedDeclarationPreviewsBindCurrentDetails(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"TEST PERSON","salutation":"MR.","father_husband_name":"TEST PARENT","father_husband_relationship":"FATHER","gender":"M"}}`))
	w := call("mobile_declaration", `{"mobile":"03000000000","belongs_to":"Father","relative_cnic":"0000000000000"}`)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var mobile map[string]any
	json.Unmarshal(w.Body.Bytes(), &mobile)
	if mobile["complete"] != true || mobile["version"] == "" {
		t.Fatal("unusable mobile declaration")
	}
	w = call("verify_identity", `{"operation":"sms_send","mobile":"03000000000","belongs_to":"Father","relative_cnic":"0000000000000","declaration_accepted":true,"mobile_declaration_version":"old"}`)
	if w.Code != 422 {
		t.Fatal("stale mobile declaration accepted")
	}
	prof := cgp.ProfessionAnswers{SourceOfIncome: "P015", FundProvider: "Father"}
	d, e := s.hostedIncomeDeclaration(ctx, a.Tenant, a.ID, prof)
	if e != nil || d == nil || d["complete"] != true {
		t.Fatal("income preview unavailable", e)
	}
	yes := true
	prof.UndertakingAccepted = &yes
	b, _ := json.Marshal(map[string]any{"answers": prof, "income_declaration_version": d["version"]})
	st.SaveDraftSection(ctx, a.Tenant, a.ID, "profession", b)
	if e = s.checkHostedIncomeConsent(ctx, a.Tenant, a.ID); e != nil {
		t.Fatal(e)
	}
	st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"CHANGED PERSON","father_husband_name":"TEST PARENT","father_husband_relationship":"FATHER","gender":"M"}}`))
	if e = s.checkHostedIncomeConsent(ctx, a.Tenant, a.ID); e == nil {
		t.Fatal("changed declaration details retained old acceptance")
	}
}
