package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The combined sign-up tick covers CDC pages 66 and 62, and only under
// bundledTermsVersion (owner, 2026-10-27: no box on those pages). The receipt
// names the linked copy and the version the write is checked against.
func TestBundledConsentCoversCDCPages(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	app, e := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011"})
	if e != nil {
		t.Fatal(e)
	}
	v := custody.Session{Tenant: "t", AppID: app.ID}
	now := time.Now().UTC()
	set := func(version string, refs map[string]string) {
		if _, e := s.uiMetadata(ctx, "t", app.ID, func(m *uiMeta) error {
			m.TermsAcceptedAt, m.TermsVersion, m.CDCConsents = &now, version, refs
			return nil
		}); e != nil {
			t.Fatal(e)
		}
	}
	set("pypsx-terms-2026-10-27", map[string]string{"66": "v1"})
	if _, ok := s.bundledConsent(ctx, v, "66"); ok || s.bundledDeclarations(ctx, v) {
		t.Fatal("the older pyPSX-only tick must not cover CDC pages")
	}
	set(bundledTermsVersion, map[string]string{"66": "v1"})
	if got, ok := s.bundledConsent(ctx, v, "66"); !ok || got != "v1" {
		t.Fatalf("bundled 66 = %q %v", got, ok)
	}
	if got, ok := s.bundledConsent(ctx, v, "62"); !ok || got != "" {
		t.Fatalf("no copy linked and nothing read: covered with no version, got %q %v", got, ok)
	}
	if e := s.acceptBundledConsent(ctx, v, "66", "v1"); e != nil {
		t.Fatal(e)
	}
	d, _ := st.GetDraft(ctx, "t", app.ID)
	if r := string(d.Sections["consent:66"]); !strings.Contains(r, bundledTermsVersion) || !strings.Contains(r, `"linked_version":"v1"`) {
		t.Fatalf("receipt = %s", r)
	}
}

func TestCDCTermsPageShowsReferenceOnly(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/terms/cdc/66", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "has not stored a copy") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	text := "I agree to the CDC terms of registration <b>and</b> the account opening rules."
	store.NoteConsentText(context.Background(), st, "66", "a1", text, "v1")
	store.NoteConsentText(context.Background(), st, "66", "a2", text, "v1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/terms/cdc/66", nil))
	if !strings.Contains(rec.Body.String(), "&lt;b&gt;and&lt;/b&gt;") {
		t.Fatalf("text not shown escaped: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	// Page 86 is the review tick's link (owner, 2026-10-29): the declaration shown.
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/terms/cdc/86", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "true, correct and complete") {
		t.Fatalf("page 86 = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/terms/cdc/90", nil))
	if rec.Code != 404 {
		t.Fatalf("page 90 = %d", rec.Code)
	}
}
