package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// uiFixture is one application on pyPSX's hosted page, for the tests of rules a partner
// reads the outcome of: the person's steps are the hosted page's own actions, and the
// reads are the masked views a partner and the admin get (safeJourney, safeApp).
//
// Until Step 2b (2026-12-08) the same tests ran through the secure fields' sealed
// routes, which handed each step to the same hosted command (partnerFlow -> command ->
// verifiedCommand); the rules they check are the hosted command's, so they moved here
// with their assertions. The sealed transport's own tests went with it.
type uiFixture struct {
	t      *testing.T
	s      *Server
	h      http.Handler
	mail   *verificationMail
	app    store.Application
	cookie *http.Cookie
}

func newUIFixture(t *testing.T) *uiFixture {
	t.Helper()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("s", 32)), Mail: mail}
	s := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	f := &uiFixture{t: t, s: s, h: s.Router(), mail: mail}
	f.app = createApp(t, f.h, "good")
	f.app.Tenant = "t1"
	// The partner's handoff, as in production (it also marks the application hosted).
	rec := do(t, f.h, "POST", "/v1/kyc/applications/"+f.app.ID+"/handoff", "", "good", "s3cret")
	var link struct {
		URL string `json:"url"`
	}
	json.Unmarshal(rec.Body.Bytes(), &link)
	_, token, ok := strings.Cut(link.URL, "#")
	if rec.Code != 201 || !ok {
		t.Fatal("handoff", rec.Code, rec.Body.String())
	}
	rec = f.hosted("exchange", map[string]any{"token": token})
	if rec.Code != 200 || len(rec.Result().Cookies()) == 0 {
		t.Fatal("exchange", rec.Code, rec.Body.String())
	}
	f.cookie = rec.Result().Cookies()[0]
	return f
}

// hosted posts one of the hosted page's actions, as the page does.
func (f *uiFixture) hosted(action string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(string(raw)))
	r.Header.Set("Origin", "https://kyc.example.test")
	r.Header.Set("Content-Type", "application/json")
	if f.cookie != nil {
		r.AddCookie(f.cookie)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

// verify: pyPSX's email code on the first screen's path ("new" or "existing").
func (f *uiFixture) verify(path string) {
	f.t.Helper()
	if rec := f.hosted("email", map[string]any{"cnic": f.app.CNIC, "path": path, "email": "synthetic@example.test", "mobile": "03000000000"}); rec.Code != 200 {
		f.t.Fatal("email", rec.Code, rec.Body.String())
	}
	if rec := f.hosted("verify", map[string]any{"code": f.mail.code, "consent": true}); rec.Code != 200 {
		f.t.Fatal("verify", rec.Code, rec.Body.String())
	}
	finishFixtureWarm(f.t, f.s.st, f.application0())
}

func (f *uiFixture) application0() store.Application {
	f.t.Helper()
	a, e := f.s.st.GetApplication(context.Background(), f.app.Tenant, f.app.ID)
	if e != nil {
		f.t.Fatal(e)
	}
	return a
}

// journey is the masked journey (safeJourney) of the application as it is now.
func (f *uiFixture) journey() map[string]any {
	f.t.Helper()
	return roundTrip(f.t, f.s.safeJourney(context.Background(), f.application0()))
}

// application is the masked application (safeApp) as it is now.
func (f *uiFixture) application() map[string]any {
	f.t.Helper()
	return roundTrip(f.t, f.s.safeApp(context.Background(), f.application0()))
}

// state is a refused hosted action's fixed word (its "state").
func refusedState(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code < 400 {
		t.Fatalf("accepted: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		State string `json:"state"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out.State
}

// roundTrip: v as a partner's JSON decoder sees it.
func roundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	out := map[string]any{}
	if e = json.Unmarshal(raw, &out); e != nil {
		t.Fatal(e)
	}
	return out
}
