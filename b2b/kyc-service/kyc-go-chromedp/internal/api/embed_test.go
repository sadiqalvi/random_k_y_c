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

const embedParent = "https://app.partner.test"

func embedEnv(t *testing.T) {
	t.Setenv("KYC_PARTNER_EMBED_ORIGINS", `{"t1":["`+embedParent+`","not an origin","https://x.test/path"],"t2":["https://other.partner.test"]}`)
}

func embedServer(t *testing.T) (*Server, http.Handler, *custody.Manager, *verificationMail, store.Store) {
	t.Helper()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	return srv, srv.Router(), m, mail, st
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

// The no-redirect mode (owner, 2026-12-04, Stage 2): the hosted page may be framed only
// by an origin its tenant registered, named on that load; by default by nobody.
func TestHostedFramingFollowsRegisteredOrigins(t *testing.T) {
	embedEnv(t)
	_, h, _, _, _ := embedServer(t)
	cases := []struct {
		path, ancestors string
	}{
		{"/kyc/hosted/", "'none'"},
		{"/kyc/hosted/?embed=t1&parent=" + embedParent, embedParent},
		{"/kyc/hosted/?embed=t1&parent=https://evil.test", "'none'"},
		{"/kyc/hosted/?embed=t2&parent=" + embedParent, "'none'"}, // another tenant's origin
		{"/kyc/hosted/?embed=t1&parent=https://x.test/path", "'none'"},
		{"/kyc/hosted/?embed=t9&parent=" + embedParent, "'none'"},
	}
	for _, c := range cases {
		w := get(h, c.path)
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors "+c.ancestors+";") {
			t.Errorf("%s: %s", c.path, csp)
		}
		if xfo := w.Header().Get("X-Frame-Options"); (c.ancestors == "'none'") != (xfo == "DENY") {
			t.Errorf("%s: X-Frame-Options %q", c.path, xfo)
		}
		if strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "style-src 'self'") {
			t.Errorf("%s: inline script or style allowed: %s", c.path, csp)
		}
	}
	// The JSON actions are never framed.
	r := httptest.NewRequest("POST", "/kyc/hosted/state?embed=t1&parent="+embedParent, strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("an action may be framed: %s", w.Header().Get("Content-Security-Policy"))
	}
	if got := embedOrigins("t1"); len(got) != 1 || got[0] != embedParent {
		t.Fatalf("only bare https origins are kept: %v", got)
	}
}

// Step 1b: the page's script and style are files of their own, named by their hash and
// cached for good; the partner's loader has a fixed name and a short cache.
func TestHostedAssetsAreHashedFiles(t *testing.T) {
	_, h, _, _, _ := embedServer(t)
	page := get(h, "/kyc/hosted/").Body.String()
	if !strings.Contains(page, `<script src="`+hostedJSPath+`"></script>`) || !strings.Contains(page, `<link rel="stylesheet" href="`+hostedCSSPath+`">`) {
		t.Fatal("the page does not load its hashed files")
	}
	if strings.Contains(page, "<style") || strings.Contains(page, "{{") || strings.Contains(page, " style=") {
		t.Fatal("inline style left in the page")
	}
	for _, tag := range strings.Split(page, "<script")[1:] {
		if !strings.HasPrefix(strings.TrimSpace(tag), "src=") || !strings.Contains(tag, "></script>") {
			t.Fatalf("an inline script: <script%.80s", tag)
		}
	}
	for path, ctype := range map[string]string{hostedJSPath: "text/javascript", hostedCSSPath: "text/css"} {
		w := get(h, path)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), ctype) || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Fatalf("%s: %d %v", path, w.Code, w.Header())
		}
	}
	w := get(h, hostedAssetPrefix+embedLoaderName)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=300" || w.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" || !strings.Contains(w.Body.String(), "PyPSXKyc") {
		t.Fatalf("loader: %d %v", w.Code, w.Header())
	}
	if w := get(h, hostedAssetPrefix+"hosted.000000000000.js"); w.Code != 404 {
		t.Fatalf("an old hash: %d", w.Code)
	}
	if !strings.HasPrefix(hostedJSPath, "/kyc/hosted/assets/hosted.") || len(strings.TrimSuffix(strings.TrimPrefix(hostedJSPath, "/kyc/hosted/assets/hosted."), ".js")) != 12 {
		t.Fatalf("hash name: %s", hostedJSPath)
	}
}

// In a partner's frame the session is a token in the page's memory, sent as a header,
// so the page works with third-party cookies blocked; the remembered device is a
// partitioned __Host- cookie; a frame of one tenant never opens another tenant's link.
func TestEmbeddedSessionIsAHeaderAndTheDeviceCookieIsPartitioned(t *testing.T) {
	embedEnv(t)
	srv, h, m, mail, _ := embedServer(t)
	ctx := context.Background()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	call := func(action, body, tenant, session string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Origin", "https://kyc.example.test")
		r.Header.Set("Content-Type", "application/json")
		if tenant != "" {
			r.Header.Set(embedTenantHeader, tenant)
		}
		if session != "" {
			r.Header.Set(sessionHeader, session)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if u := srv.embedURL("t1", "TOKEN"); u != "https://kyc.example.test/kyc/hosted/?embed=t1#TOKEN" {
		t.Fatalf("embed_url: %s", u)
	}
	if u := srv.embedURL("t3", "TOKEN"); u != "" {
		t.Fatalf("no embed_url without registered origins: %s", u)
	}

	// Another tenant's frame cannot open t1's link.
	token, _ := m.Handoff(ctx, app)
	if rec := call("exchange", `{"token":"`+token+`"}`, "t2", ""); rec.Code != 403 || !strings.Contains(rec.Body.String(), "PYPSX-2427") {
		t.Fatalf("cross-tenant exchange: %d %s", rec.Code, rec.Body)
	}
	token, _ = m.Handoff(ctx, app)
	rec := call("exchange", `{"token":"`+token+`"}`, "t1", "")
	var ex map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ex)
	session, _ := ex["session_token"].(string)
	if rec.Code != 200 || session == "" {
		t.Fatalf("embedded exchange: %d %s", rec.Code, rec.Body)
	}
	// Not embedded: no token in the answer.
	token, _ = m.Handoff(ctx, app)
	if rec := call("exchange", `{"token":"`+token+`"}`, "", ""); strings.Contains(rec.Body.String(), "session_token") {
		t.Fatalf("a standalone page got a session token: %s", rec.Body)
	}

	// No cookie at all: the header carries the session.
	if rec := call("email", `{"cnic":"`+app.CNIC+`","path":"new","email":"embed@example.test","mobile":"03000000000"}`, "t1", session); rec.Code != 200 {
		t.Fatalf("email by header: %d %s", rec.Code, rec.Body)
	}
	rec = call("verify", `{"code":"`+mail.code+`","consent":true}`, "t1", session)
	if rec.Code != 200 {
		t.Fatalf("verify by header: %d %s", rec.Code, rec.Body)
	}
	var device *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == embedDeviceCookie {
			device = c
		}
		if c.Name == deviceCookie {
			t.Fatal("the standalone device cookie was set in a frame")
		}
	}
	if device == nil || device.Path != "/" || !device.Secure || !device.HttpOnly || device.SameSite != http.SameSiteNoneMode || !device.Partitioned || device.MaxAge <= 0 {
		t.Fatalf("device cookie: %+v", device)
	}
	if rec := call("state", `{}`, "t1", session); rec.Code != 200 {
		t.Fatalf("state by header: %d %s", rec.Code, rec.Body)
	}
	// The header alone, without the embed tenant, is no session; another tenant's frame
	// with this session is refused.
	if rec := call("state", `{}`, "", session); rec.Code == 200 {
		t.Fatal("a bare session header must not work outside a frame")
	}
	if rec := call("state", `{}`, "t2", session); rec.Code != 403 {
		t.Fatalf("t2's frame with t1's session: %d %s", rec.Code, rec.Body)
	}
}

// The environment's fallback lists have no wildcard (pre-deploy check, owner 2026-12-05,
// ERRATA N18): a "*" key is nobody's, another tenant's key is not yours, and a "*" value, or
// any value the dashboard would refuse, is dropped.
func TestEnvironmentListsHaveNoWildcard(t *testing.T) {
	t.Setenv("KYC_PARTNER_RETURN_URLS", `{"*":["https://any.test/done"],"t1":["https://ok.test/done","*","javascript:alert(1)","partnerapp://kyc/done"]}`)
	t.Setenv("KYC_PARTNER_EMBED_ORIGINS", `{"*":["https://any.test"],"t1":["https://ok.test","*"]}`)
	for _, tenant := range []string{"t2", "*", ""} {
		if got := envReturnURLs(tenant); len(got) != 0 {
			t.Errorf("return addresses for %q: %v", tenant, got)
		}
		if got := embedOrigins(tenant); len(got) != 0 {
			t.Errorf("embed origins for %q: %v", tenant, got)
		}
	}
	if got := envReturnURLs("t1"); len(got) != 2 || got[0] != "https://ok.test/done" || got[1] != "partnerapp://kyc/done" {
		t.Fatalf("t1's return addresses: %v", got)
	}
	if got := embedOrigins("t1"); len(got) != 1 || got[0] != "https://ok.test" {
		t.Fatalf("t1's embed origins: %v", got)
	}
}
