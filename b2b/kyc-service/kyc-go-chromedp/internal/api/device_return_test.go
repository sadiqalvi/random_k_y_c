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

// Coming back (owner, 2026-11-12): after the email code the browser is
// remembered for its application, so the page opens straight away with no CNIC
// and no code, from a new partner link or with no link at all; a browser without
// it is still closed, and "Sign out on this device" ends it.
func TestHostedReturnOnRememberedDevice(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	h := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test").Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	jar := map[string]*http.Cookie{}
	call := func(action, body string) *httptest.ResponseRecorder {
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
	handoff := func() string {
		tok, e := m.Handoff(ctx, app)
		if e != nil {
			t.Fatal(e)
		}
		return tok
	}

	if rec := call("exchange", `{"token":"`+handoff()+`"}`); rec.Code != 200 || strings.Contains(rec.Body.String(), `"verified":true`) {
		t.Fatalf("first visit: %d %s", rec.Code, rec.Body.String())
	}
	call("email", `{"cnic":"`+app.CNIC+`","path":"new","account_type":"NOR","email":"fixture@example.test","mobile":"03000000000"}`)
	if rec := call("verify", `{"code":"`+mail.code+`","consent":true}`); rec.Code != 200 || jar[deviceCookie] == nil {
		t.Fatalf("verify: %d, device cookie %v", rec.Code, jar[deviceCookie])
	}
	if a, _ := st.GetApplication(ctx, app.Tenant, app.ID); a.AccountType != "NOR" {
		t.Fatalf("account type chosen on the page: %q", a.AccountType)
	}

	// The session ends (the person went to find documents); the device is kept.
	delete(jar, "kyc_user")
	if rec := call("state", `{}`); rec.Code != 200 {
		t.Fatalf("same browser, session ended: %d %s", rec.Code, rec.Body.String())
	}
	// A new link from the partner's app: verified at once.
	delete(jar, "kyc_user")
	if rec := call("exchange", `{"token":"`+handoff()+`"}`); !strings.Contains(rec.Body.String(), `"verified":true`) {
		t.Fatalf("new link, same browser: %s", rec.Body.String())
	}

	// Another browser with no device: closed without the partner's link.
	device := jar[deviceCookie]
	jar = map[string]*http.Cookie{}
	if rec := call("state", `{}`); rec.Code != 403 {
		t.Fatalf("no link, no device: %d", rec.Code)
	}

	// Signed out on this device: the device no longer opens anything.
	jar[deviceCookie] = device
	if rec := call("forget_device", `{}`); rec.Code != 200 || jar[deviceCookie] != nil {
		t.Fatalf("sign out: %d %v", rec.Code, jar[deviceCookie])
	}
	jar = map[string]*http.Cookie{deviceCookie: device}
	if rec := call("state", `{}`); rec.Code != 403 {
		t.Fatalf("forgotten device: %d", rec.Code)
	}
}
