package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type oneKey struct{ calls int }

func (o *oneKey) Authenticate(id, secret string) (Principal, error) {
	o.calls++
	if secret != "right" {
		return Principal{}, ErrUnauthorized
	}
	return Principal{Tenant: "ACME", Scopes: []string{"kyc:read"}}, nil
}

func TestWrongKeysAreLimitedPerVisitor(t *testing.T) {
	auth := &oneKey{}
	h := New(store.NewMemory(), auth).Router()
	call := func(secret, xff string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/kyc/catalogs", nil)
		r.RemoteAddr = "172.18.0.5:4000" // nginx
		r.Header.Set("X-Forwarded-For", xff)
		r.Header.Set("True-Client-IP", "198.51.100.77") // anybody can send these two
		r.Header.Set("X-Real-IP", "198.51.100.78")
		r.Header.Set("PYPSX-ORG-API-KEY-ID", "K")
		r.Header.Set("PYPSX-ORG-API-SECRET-KEY", secret)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for i := 0; i < wrongKeyMax; i++ {
		// The caller changes what it writes in the header each time; the address nginx and Cloudflare saw stays.
		if w := call("wrong", "10.9.8."+string(rune('0'+i%10))+", 203.0.113.5, 172.64.0.9"); w.Code != 401 {
			t.Fatalf("try %d: %d", i, w.Code)
		}
	}
	before := auth.calls
	w := call("right", "203.0.113.5, 172.64.0.9")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || auth.calls != before {
		t.Fatalf("after %d wrong keys: %d, %d more checks", wrongKeyMax, w.Code, auth.calls-before)
	}
	if w := call("right", "203.0.113.6, 172.64.0.9"); w.Code != 200 {
		t.Fatalf("another visitor: %d", w.Code)
	}
}

func TestBaselineHeadersAndSize(t *testing.T) {
	h := New(store.NewMemory(), &oneKey{}).Router()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/kyc/nothing", nil))
	for _, k := range []string{"X-Content-Type-Options", "Referrer-Policy", "Strict-Transport-Security", "Permissions-Policy"} {
		if w.Header().Get(k) == "" {
			t.Errorf("no %s", k)
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	r := httptest.NewRequest("POST", "/v1/kyc/applications", strings.NewReader(`{"cnic":"`+strings.Repeat("1", smallBody)+`"}`))
	r.Header.Set("PYPSX-ORG-API-KEY-ID", "K")
	r.Header.Set("PYPSX-ORG-API-SECRET-KEY", "right")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatalf("a %d-byte application was taken: %d", smallBody, w.Code)
	}
}
