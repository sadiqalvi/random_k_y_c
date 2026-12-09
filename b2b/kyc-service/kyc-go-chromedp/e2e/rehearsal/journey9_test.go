//go:build rehearsal

package rehearsal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// ---- 9. The hosted page, end to end, on the canonical journey (Gate 6b) ------------
//
// Journeys 1 to 8 call the partner API on kyc-api-direct (no hosted onboarding).
// Journey 9 goes through the live nginx file to kyc-api with KYC_MANAGED_ONBOARDING on,
// as the hosted page does: the partner creates the application and hands it off, the
// person's browser exchanges the link, types the CNIC again, proves the pyPSX email
// code (sent to fake-cdc's mail sink, RESEND_API_URL), registers on CDC through the
// page, enters CDC's two codes in the drawer, signs in with the kept password, does
// the date and the IBAN, has NADRA's form read, uploads the documents and submits.
// Each answer the page routes by comes from the canonical journey (safeJourney,
// KYC_CANONICAL_JOURNEY=on), and every parity line on the way has unexplained=0.
//
// F21: the same descriptor for a plain partner API application never asks the pyPSX
// email code; a hosted one does. (A sealed one did too, until Step 2b removed the
// secure fields on 2026-12-08.)

type hostedPage struct {
	s      *stack
	origin string
	http   *http.Client
}

func (s *stack) hostedBrowser(t *testing.T) *hostedPage {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &hostedPage{s: s, origin: "https://kyc.pypsx.com", http: &http.Client{Transport: s.http.Transport, Jar: jar, Timeout: 120 * time.Second}}
}

// post is one press on the hosted page: same origin, JSON, the page's cookies.
func (h *hostedPage) post(t *testing.T, action string, body any) resp {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", h.origin+"/kyc/hosted/"+action, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.origin)
	res, err := h.http.Do(req)
	if err != nil {
		t.Fatalf("hosted %s: %v", action, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, b}
}

func (h *hostedPage) get(t *testing.T, action string) map[string]any {
	t.Helper()
	res, err := h.http.Get(h.origin + "/kyc/hosted/" + action)
	if err != nil {
		t.Fatalf("hosted %s: %v", action, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("hosted %s: %d %.300s", action, res.StatusCode, b)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// press posts a hosted command that queues a CDC job and waits for it.
func (h *hostedPage) press(t *testing.T, app, action string, body any, wait time.Duration) map[string]any {
	t.Helper()
	r := h.post(t, action, body)
	// "Another CDC step is still running. Try again in a moment.": the page tries
	// again; so does the journey, for up to two minutes.
	for deadline := time.Now().Add(2 * time.Minute); r.Code == 409 && strings.Contains(string(r.Body), `"busy"`) && time.Now().Before(deadline); {
		time.Sleep(time.Second)
		r = h.post(t, action, body)
	}
	if r.Code != 200 && r.Code != 202 {
		t.Fatalf("hosted %s: %d %.400s", action, r.Code, r.Body)
	}
	var j struct {
		ID    string `json:"job_id"`
		JobID string `json:"jobId"`
	}
	_ = json.Unmarshal(r.Body, &j)
	if j.ID == "" {
		t.Logf("hosted %s: %d %s (no job)", action, r.Code, truncate(string(r.Body), 200))
		return r.json(t)
	}
	return mustOK(t, "hosted "+action, h.s.wait(t, app, j.ID, wait))
}

// canonicalState is the hosted page's own read: the canonical journey it routes by.
func (h *hostedPage) canonicalState(t *testing.T) kycstate.Journey {
	t.Helper()
	m := h.get(t, "state")
	if m["canonical_journey"] != true {
		t.Fatalf("the hosted state does not route by the canonical journey: %v", m["canonical_journey"])
	}
	raw, _ := json.Marshal(m["canonical"])
	var j kycstate.Journey
	if err := json.Unmarshal(raw, &j); err != nil || j.Version == "" {
		t.Fatalf("no canonical block on the hosted state: %.300s", raw)
	}
	return j
}

func (s *stack) onboardingMode(t *testing.T, app string) string {
	t.Helper()
	var mode *string
	if err := s.db.QueryRow(`SELECT onboarding_mode FROM kyc_applications WHERE id=$1`, app).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode == nil {
		return ""
	}
	return *mode
}

func (s *stack) mailCode(t *testing.T, to string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		res, err := http.Get(s.fake + "/_admin/mail?to=" + to)
		if err == nil {
			var m struct{ Code string }
			_ = json.NewDecoder(res.Body).Decode(&m)
			res.Body.Close()
			if m.Code != "" {
				return m.Code
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("no pyPSX email code reached the mail sink for %s", to)
	return ""
}

func TestJourney9HostedAndSealedCanonical(t *testing.T) {
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443")) // kyc-api, hosted onboarding on
	s := newStack(t)
	start := time.Now()
	a := newApplicant(109, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	parityZero := func(app, at string) {
		t.Helper()
		if u, w := s.parity(t, app, at); u != 0 {
			t.Errorf("parity at %s: %d unexplained (%s)", at, u, w)
		}
	}

	// F21 on the plain partner API: no pyPSX email code in the descriptor.
	plain := s.createApp(t, newApplicant(119, "ASN").CNIC, "ASN")
	if m := s.onboardingMode(t, plain); m != "plain" {
		t.Fatalf("a partner API application is recorded %q, want plain", m)
	}
	if j := s.canonicalAPI(t, plain); j.Next == "email_code" || j.Stage != kycstate.StageRegistration {
		t.Fatalf("plain: stage %s next %s; a plain application never asks pyPSX's email code (F21)", j.Stage, j.Next)
	}
	// Sealed: gone since Step 2b (2026-12-08) with the secure fields, whose routes now
	// answer 404 through the live nginx file too (it still sends /v1/kyc-elements/ to
	// kyc-api until its block is removed).
	for _, u := range []string{"https://kyc.pypsx.com/v1/kyc-elements/seal-key", "https://kyc.pypsx.com/v1/kyc-elements/1.0.0/kyc-elements.js"} {
		if r := s.rawGet(t, u); r.Code != 404 {
			t.Fatalf("%s: %d, want 404 (the secure fields are removed)", u, r.Code)
		}
	}

	// The hosted application: created by the partner, handed off to the page.
	app := s.createApp(t, a.CNIC, "ASN")
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if r.Code != 201 {
		t.Fatalf("handoff: %d %s", r.Code, r.Body)
	}
	link := str(r.json(t), "url")
	token := link[strings.Index(link, "#")+1:]
	if m := s.onboardingMode(t, app); m != "hosted" {
		t.Fatalf("after the handoff the mode is %q, want hosted", m)
	}
	if j := s.canonicalAPI(t, app); j.Next != "email_code" {
		t.Fatalf("hosted before the code: next %s, want email_code (F21)", j.Next)
	}

	h := s.hostedBrowser(t)
	if r := h.post(t, "exchange", map[string]string{"token": token}); r.Code != 200 {
		t.Fatalf("exchange: %d %s", r.Code, r.Body)
	}
	// The CNIC again, the path and the type, then pyPSX's email code.
	if r := h.post(t, "email", map[string]string{"cnic": a.CNIC, "path": "new", "account_type": "ASN", "email": a.Email, "mobile": a.Mobile}); r.Code != 200 {
		t.Fatalf("email step: %d %s", r.Code, r.Body)
	}
	code := s.mailCode(t, a.Email)
	if r := h.post(t, "verify", map[string]any{"code": code, "consent": true, "terms_version": "pypsx-cdc-terms-2026-10-29"}); r.Code != 200 {
		t.Fatalf("verify: %d %s", r.Code, r.Body)
	}
	// Form-first: typed on the page before anything reaches CDC (save_form, as the page does).
	h.fillForms(t, "personal.details", map[string]any{"full_name": "MY HOSTED NAME", "father_husband_name": "MY HOSTED FATHER", "cnic_issue_date": a.IssueDate})
	j := h.canonicalState(t)
	// Phase B1: the verification is the drawer's step, next the form (verifyStep).
	if j.Stage != kycstate.StageRegistration || verifyStep(j) != "register" || j.Next != "profession" || !j.FormOpen || !j.Drawer.Visible {
		t.Fatalf("after the email code: stage %s step %s next %s form_open %v drawer %+v", j.Stage, verifyStep(j), j.Next, j.FormOpen, j.Drawer)
	}

	// Registration from the page (63 and 65), then the floating drawer asks CDC's codes.
	h.press(t, app, "register", map[string]string{"email": a.Email, "mobile": a.Mobile}, 4*time.Minute)
	j = h.canonicalState(t)
	if verifyStep(j) != "register_codes" || !j.Drawer.Visible || j.Drawer.Step != "register_codes" || !j.FormOpen {
		t.Fatalf("CDC sent its codes: next %s drawer %+v form_open %v", j.Next, j.Drawer, j.FormOpen)
	}
	st := s.fakeState(t, a.CNIC)
	if st.EmailCode == "" || st.SMSCode == "" {
		t.Fatal("fake-cdc sent no registration codes")
	}
	h.press(t, app, "otp", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode}, 4*time.Minute)
	parityZero(app, "registered (hosted)")

	// The kept password: nothing typed (H42), then the date and the IBAN from the page.
	j = h.canonicalState(t)
	if verifyStep(j) != "reuse" && verifyStep(j) != "sign_in" {
		t.Fatalf("after Register: step %s, want reuse", verifyStep(j))
	}
	h.press(t, app, "reuse", map[string]any{}, 4*time.Minute)
	j = h.canonicalState(t)
	if j.Stage != kycstate.StageIdentity || verifyStep(j) != "issue_date" {
		t.Fatalf("after the sign-in: stage %s step %s, want identity issue_date", j.Stage, verifyStep(j))
	}
	h.press(t, app, "issue_date", map[string]string{"issue_date": a.IssueDate}, 4*time.Minute)
	h.press(t, app, "verify_identity", map[string]string{"operation": "iban_verify", "iban": a.IBAN}, 5*time.Minute)
	j = h.canonicalState(t)
	if j.Stage != kycstate.StageForm || gate(j, "iban").Status != kycstate.GateVerified {
		t.Fatalf("identity done: stage %s iban %+v", j.Stage, gate(j, "iban"))
	}
	parityZero(app, "identity done (hosted)")

	// NADRA's form read never writes over what was typed (the non-overwriting merge).
	h.press(t, app, "prefill", map[string]any{}, 5*time.Minute)
	forms := h.get(t, "forms")
	raw, _ := json.Marshal(forms["forms"])
	if !strings.Contains(string(raw), "MY HOSTED FATHER") {
		t.Fatalf("the typed answer did not survive registration, sign-in, page 50 and NADRA's read: %.600s", raw)
	}

	// The rest of the form from the page's own model, then the documents it asks for.
	h.fillForms(t, "", nil)
	forms = h.get(t, "forms")
	if raw, _ = json.Marshal(forms["forms"]); !strings.Contains(string(raw), "MY HOSTED FATHER") {
		t.Fatalf("the typed answer was written over: %.600s", raw)
	}
	kinds := requiredKinds(forms)
	if len(kinds) == 0 {
		t.Fatalf("the page asks for no document: %v", forms["required_documents"])
	}
	for _, kind := range kinds {
		name, ctype, data := kind+".png", "image/png", png(300<<10)
		if strings.Contains(kind, "cz50") || strings.Contains(kind, "zakat") {
			name, ctype, data = kind+".pdf", "application/pdf", pdf(200<<10)
		}
		r := h.post(t, "document", map[string]string{"kind": kind, "filename": name, "content_type": ctype, "file_base64": base64.StdEncoding.EncodeToString(data)})
		if r.Code != 200 {
			t.Fatalf("hosted document %s: %d %.300s", kind, r.Code, r.Body)
		}
	}
	t.Logf("documents uploaded through the page: %v", kinds)
	j = h.canonicalState(t)
	if !j.CanSubmit {
		forms = h.get(t, "forms")
		t.Fatalf("form and documents done, can_submit false: blockers %v incomplete %v", j.SubmitBlockers, forms["incomplete"])
	}
	// F27 (Gate 6c): one rule. The nominee was never saved, can_submit is true,
	// and the hosted page lists nothing incomplete (it refused "Nominee: not
	// saved yet" before kycstate.SectionRequired).
	forms = h.get(t, "forms")
	if inc, _ := forms["incomplete"].([]any); len(inc) != 0 {
		t.Fatalf("can_submit true but the hosted page lists incomplete: %v", forms["incomplete"])
	}
	parityZero(app, "form done (hosted)")

	// Submit from the page, with CDC's declaration as the page shows it.
	forms = h.get(t, "forms")
	version := ""
	// CDC's declaration is page 86's consent. The map also holds page 66's (the
	// registration terms); picking any entry sent 66's version about half the time
	// (Go's map order), refused with PYPSX-2426 (rehearsal of 2026-11-29).
	if cs, ok := forms["consents"].(map[string]any); ok {
		if m, ok := cs["86"].(map[string]any); ok {
			version = str(m, "version")
		}
	}
	res := h.press(t, app, "submit", map[string]any{"declaration_accepted": true, "declaration_version": version}, 12*time.Minute)
	t.Logf("hosted submit: %v", res["detail"])
	st = s.fakeState(t, a.CNIC)
	if st.Account.App == nil || st.Account.App.Status != "Approval Pending at Intermediary" {
		t.Fatalf("CDC holds no submitted application: %+v", st.Account.App)
	}
	if st.pressed("62", "Submit_Update")+st.pressed("56", "Submit_Update") != 0 {
		t.Fatal("Submit_Update was pressed (E5)")
	}
	j = h.canonicalState(t)
	if j.Stage != kycstate.StageSubmitted && j.Stage != kycstate.StageUnderReview {
		t.Errorf("after the hosted submit: stage %s", j.Stage)
	}
	parityZero(app, "submitted (hosted)")
	t.Logf("JOURNEY 9 PASS (%s)", fmtDur(time.Since(start)))
}

// fillForms saves every form of the page (not the broker's questions, answered
// when page 62 opens) as a person would: what the page already holds is kept, a
// required empty answer gets the first choice, a date, false or a word, and a
// known good answer where the page's rules need one.
func (h *hostedPage) fillForms(t *testing.T, only string, typed map[string]any) {
	t.Helper()
	known := map[string]any{"_mailing_same": true, "permanent_address": "F-79 BLOCK B", "permanent_city": "0332",
		"SourceOfIncome": "P014", "GrossAnnualIncome": "J08", "JobTitle": "ENGINEER", "Department": "IT",
		"ProfessionIndustry": "Information Technology & Telecommunications", "EmployerOrBusinessName": "ACME",
		"EmployerAddress": "HOUSE 1", "EmployerCountry": "PAK", "EmployerCity": "0332",
		"Status": "5", "_fatca_none": true, "_sdd_none": true,
		"IsPEP": false, "AccountOpenRefused": false, "OffshoreTaxLinks": false, "DealsPreciousItems": false, "IsDualNational": false}
	for k, v := range typed {
		known[k] = v
	}
	type field struct {
		Key      string `json:"key"`
		Kind     string `json:"kind"`
		Readonly bool   `json:"readonly"`
		Required bool   `json:"required"`
		Hidden   bool   `json:"hidden"`
		Value    any    `json:"value"`
		ShowIf   []any  `json:"show_if"`
		Options  []struct {
			Value string `json:"value"`
		} `json:"options"`
	}
	type form struct {
		Section, Group string
		Fields         []field
	}
	var forms []form
	raw, _ := json.Marshal(h.get(t, "forms")["forms"])
	_ = json.Unmarshal(raw, &forms)
	for _, f := range forms {
		if f.Section == "broker" || only != "" && only != f.Section+"."+f.Group {
			continue // the broker's questions are answered when page 62 opens
		}
		if only == "" && f.Section == "nominee" {
			continue // F27 (Gate 6c): a person with no nominee never saves it; submit must still go
		}
		out := map[string]any{}
		for _, fd := range f.Fields {
			if fd.Readonly || fd.Hidden {
				continue
			}
			if v, ok := known[fd.Key]; ok {
				out[fd.Key] = v
				continue
			}
			if fd.Value != nil && fd.Value != "" {
				out[fd.Key] = fd.Value
				continue
			}
			if !fd.Required || len(fd.ShowIf) > 0 {
				continue
			}
			switch {
			case len(fd.Options) > 0:
				out[fd.Key] = fd.Options[0].Value
			case fd.Kind == "date":
				out[fd.Key] = "01/01/1990"
			case fd.Kind == "boolean" || fd.Kind == "checkbox":
				out[fd.Key] = false
			default:
				out[fd.Key] = "TEST"
			}
		}
		if r := h.post(t, "save_form", map[string]any{"section": f.Section, "group": f.Group, "fields": out}); r.Code != 200 {
			t.Fatalf("save_form %s.%s: %d %.500s (sent %v)", f.Section, f.Group, r.Code, r.Body, out)
		}
	}
}

// requiredKinds are the document kinds the page's model says are required.
func requiredKinds(forms map[string]any) []string {
	var out []string
	switch rd := forms["required_documents"].(type) {
	case []any:
		for _, d := range rd {
			switch v := d.(type) {
			case string:
				out = append(out, v)
			case map[string]any:
				if k := str(v, "kind"); k != "" && v["required"] != false {
					out = append(out, k)
				}
			}
		}
	case map[string]any:
		for k, v := range rd {
			if v == true || v == "required" {
				out = append(out, k)
			}
		}
	}
	return out
}
