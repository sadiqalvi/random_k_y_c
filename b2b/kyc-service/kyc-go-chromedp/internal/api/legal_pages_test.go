package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/legal"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-11-07: the hosted page and a partner's own frontend see the same,
// newest legal documents and blank forms, through the API.
func TestLegalDocumentsThroughTheAPI(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()

	// Before the first sync the terms link still goes somewhere.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/legal/terms-of-service", nil))
	if rec.Code != 302 || rec.Header().Get("Location") != legalFallback {
		t.Fatalf("before a sync: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	ctx := context.Background()
	at := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	st.SaveLegalDocument(ctx, legal.Parse("01_Terms_of_Service.md", "users/01_Terms_of_Service.md", "v1", "# pyPSX Terms of Service\n\n**DRAFT v0.1**\n\nOld <script>x</script> text.", at))
	st.SaveLegalDocument(ctx, legal.Parse("01_Terms_of_Service.md", "users/01_Terms_of_Service.md", "v2", "# pyPSX Terms of Service\n\n**DRAFT v0.2**\n\nNew text.", at.Add(time.Hour)))

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kyc/legal/terms-of-service", nil))
	page := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(page, "New text.") || strings.Contains(page, "Old") || !strings.Contains(page, "is a draft") {
		t.Fatalf("page %d: %s", rec.Code, page)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("the page allows scripts")
	}

	rec = do(t, h, "GET", "/v1/kyc/legal-documents", "", "good", "s3cret")
	var list struct {
		Documents []map[string]any `json:"documents"`
		Forms     []map[string]any `json:"forms"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Documents) != 1 || list.Documents[0]["version"] != "v2" || list.Documents[0]["url"] != "/kyc/legal/terms-of-service" {
		t.Fatalf("partner list %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "GET", "/v1/kyc/legal-documents?id=terms-of-service", "", "good", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "New text.") {
		t.Fatalf("partner document %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/v1/kyc/legal-documents", "", "bad", "x"); rec.Code == 200 {
		t.Fatal("the partner list needs a key")
	}

	// The acceptance names the version accepted.
	s := New(st, stubAuth{})
	refs := s.bundledReferences(ctx)
	if refs["legal:terms-of-service"] != "v2" {
		t.Fatalf("acceptance references %v", refs)
	}
}

// Blank forms come from the repo (owner, 2026-11-07). Until one is there, nothing
// is offered; once it is, it is served and linked beside its document.
func TestBlankFormsFromTheRepo(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if rec := get("/kyc/forms/zakat_declaration.pdf"); rec.Code != 404 {
		t.Fatalf("no form yet: %d", rec.Code)
	}
	ctx := context.Background()
	s := New(st, stubAuth{})
	if len(s.formTemplates(ctx)) != 0 {
		t.Fatal("a link with no form")
	}
	st.SaveLegalForm(ctx, legal.Form{Name: "02_Solemn-Affirmation.pdf", Version: "a", Source: "f/x", Content: []byte("%PDF-1.7 blank"), FetchedAt: time.Now()})
	st.SaveLegalForm(ctx, legal.Form{Name: "zakat_cz50.pdf", Version: "b", Source: "f/y", Content: []byte("%PDF-1.7 cz"), FetchedAt: time.Now()})
	st.SaveLegalForm(ctx, legal.Form{Name: "brochure.pdf", Version: "c", Source: "f/z", Content: []byte("%PDF-1.7 other"), FetchedAt: time.Now()})
	got := s.formTemplates(ctx)
	if got["zakat_declaration"] != "/kyc/forms/02_Solemn-Affirmation.pdf" || got["zakat_cz50"] != "/kyc/forms/zakat_cz50.pdf" || len(got) != 2 {
		t.Fatalf("templates %v", got)
	}
	rec := get("/kyc/forms/zakat_cz50.pdf")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || rec.Body.String() != "%PDF-1.7 cz" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(s.formList(ctx)) != 3 {
		t.Fatal("the partner list has every form")
	}
}
