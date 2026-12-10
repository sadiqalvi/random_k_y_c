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
// no CNIC and no code, and that browser is remembered; only for that partner's application
// (another partner, or another application, for the same CNIC is asked). A person who never passed the code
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

	// Only for this partner's application: another partner's application for the same
	// CNIC, and another application at this partner, still ask for the code.
	elsewhere := func(a store.Application, what string) {
		tok, e := m.Handoff(ctx, a)
		if e != nil {
			t.Fatal(e)
		}
		if rec := browser()("exchange", `{"token":"`+tok+`"}`); rec.Code != 200 || verified(rec) {
			t.Fatalf("%s vouched: %d %s", what, rec.Code, rec.Body.String())
		}
	}
	second := createApp(t, h, "other")
	second.Tenant = "t2"
	if second.ID == app.ID || second.CNIC != app.CNIC {
		t.Fatalf("another partner's application: %+v", second)
	}
	elsewhere(second, "another partner's application")
	sibling := app
	sibling.ID = app.ID + "-second"
	elsewhere(sibling, "another application at this partner")

	// The person's details change: a new device is asked again.
	if err := m.Stale(ctx, app.CNIC); err != nil {
		t.Fatal(err)
	}
	other := browser()
	if rec := other("exchange", link()); verified(rec) {
		t.Fatalf("details changed, still vouched: %s", rec.Body.String())
	}
}
