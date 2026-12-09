package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The hosted page is closed to anyone the partner did not send (owner, 2026-11-07:
// "i dont want random people coming onto this website and entering their
// information"): no link, a used link or a wrong CNIC gets nothing done.
func TestHostedPageOnlyThroughThePartnersLink(t *testing.T) {
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	h := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test").Router()
	app := createApp(t, h, "good")

	post := func(action, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://kyc.example.test")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	closed := func(rec *httptest.ResponseRecorder, what string) {
		t.Helper()
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "PYPSX-2427") {
			t.Fatalf("%s: %d %s", what, rec.Code, rec.Body.String())
		}
	}
	link := func() string {
		t.Helper()
		rec := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/handoff", `{}`, "good", "s3cret")
		var out struct{ URL string }
		json.Unmarshal(rec.Body.Bytes(), &out)
		return strings.Split(out.URL, "#")[1]
	}
	entry := func(cnic string, cookie *http.Cookie) *httptest.ResponseRecorder {
		return post("email", `{"cnic":"`+cnic+`","path":"new","email":"owner@example.test","mobile":"03000000000"}`, cookie)
	}

	// A visitor without a link: every action is refused with the "open it from your
	// app" answer, before anything is read or sent.
	for _, a := range []string{"state", "email", "verify", "forms", "save_form"} {
		rec := post(a, `{"cnic":"`+app.CNIC+`","path":"new","email":"owner@example.test","mobile":"03000000000","code":"000000"}`, nil)
		closed(rec, "no link: "+a)
		if !strings.Contains(rec.Body.String(), "opens only from the app") {
			t.Fatalf("no link: %s", rec.Body.String())
		}
	}
	// A made-up token.
	closed(post("exchange", `{"token":"invented"}`, nil), "invented token")

	// The partner's link works once.
	token := link()
	rec := post("exchange", `{"token":"`+token+`"}`, nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	cookie := rec.Result().Cookies()[0]
	closed(post("exchange", `{"token":"`+token+`"}`, nil), "used link")

	// A CNIC other than the partner's: no code is sent. The right one, typed with
	// dashes: the code goes out.
	if rec = entry("4210199999999", cookie); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2429") || mail.code != "" {
		t.Fatalf("wrong CNIC: %d %s, code sent %v", rec.Code, rec.Body.String(), mail.code != "")
	}
	dashed := app.CNIC[:5] + "-" + app.CNIC[5:12] + "-" + app.CNIC[12:]
	if rec = entry(dashed, cookie); rec.Code != 200 || mail.code == "" {
		t.Fatalf("right CNIC: %d %s", rec.Code, rec.Body.String())
	}

	// Three wrong CNICs on a new link end its session.
	rec = post("exchange", `{"token":"`+link()+`"}`, nil)
	cookie = rec.Result().Cookies()[0]
	for i := 1; i < custody.MaxCNICMisses; i++ {
		if rec = entry("", cookie); rec.Code != 422 {
			t.Fatalf("miss %d: %d", i, rec.Code)
		}
	}
	closed(entry("4210199999999", cookie), "third miss")
	closed(entry(app.CNIC, cookie), "after the session ended")
}

// The page says why it is closed and shows no form (hosted.html).
func TestHostedPageShowsOnlyTheReasonWhenClosed(t *testing.T) {
	page := string(hostedHTML) + string(hostedJS) // the script is hosted/hosted.js since Step 1b
	for _, want := range []string{`data.code === 'PYPSX-2427'`, `<input id="cnic"`, `cnic: $('cnic').value`} {
		if !strings.Contains(page, want) {
			t.Errorf("the hosted page lacks %q", want)
		}
	}
}
