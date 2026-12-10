package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The person, not only the browser (owner, 2026-12-10; custody/partner_trust.go): after
// the email code, a fresh partner link opens verified on any other browser or phone, with
// no CNIC and no code, and that browser is remembered. A person who never passed the code
// is still asked, and once their details change (Stale) a new device is asked again.
func TestPartnerLinkVouchesOnAnyDevice(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	h := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test").Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	browser := func() func(action, body string) *httptest.ResponseRecorder {
		jar := map[string]*http.Cookie{}
		return func(action, body string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
			r.Header.Set("Origin", "https://kyc.example.test")
			r.Header.Set("Content-Type", "application/json")
			for _, c := range jar {
				r.AddCookie(c)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			for _, c := range w.Result().Cookies() {
				if c.MaxAge < 0 {
					delete(jar, c.Name)
				} else {
					jar[c.Name] = c
				}
			}
			return w
		}
	}
	link := func() string {
		tok, e := m.Handoff(ctx, app)
		if e != nil {
			t.Fatal(e)
		}
		return `{"token":"` + tok + `"}`
	}
	verified := func(rec *httptest.ResponseRecorder) bool {
		return strings.Contains(rec.Body.String(), `"verified":true`)
	}

	// Before any code: a new browser is asked, as before.
	laptop := browser()
	if rec := laptop("exchange", link()); rec.Code != 200 || verified(rec) {
		t.Fatalf("first visit: %d %s", rec.Code, rec.Body.String())
	}
	laptop("email", `{"cnic":"`+app.CNIC+`","path":"new","account_type":"ASN","email":"fixture@example.test","mobile":"03000000000"}`)
	if rec := laptop("verify", `{"code":"`+mail.code+`","consent":true}`); rec.Code != 200 {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body.String())
	}

	// A phone that never saw the page: the partner's link opens it verified, and the
	// phone is remembered (it opens again without a link).
	phone := browser()
	if rec := phone("exchange", link()); !verified(rec) {
		t.Fatalf("new device, partner's link: %s", rec.Body.String())
	}
	if rec := phone("state", `{}`); rec.Code != 200 {
		t.Fatalf("the phone's page: %d %s", rec.Code, rec.Body.String())
	}

	// The person's details change: a new device is asked again.
	if err := m.Stale(ctx, app.CNIC); err != nil {
		t.Fatal(err)
	}
	other := browser()
	if rec := other("exchange", link()); verified(rec) {
		t.Fatalf("details changed, still vouched: %s", rec.Body.String())
	}
}
