package api

import (
	"html"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// cdcTermsPage shows the CDC text that the combined sign-up tick refers to
// (owner, 2026-10-27). It is public: the text is CDC's own sign-up agreement and
// store.NoteConsentText only keeps text two applications read identically.
func (s *Server) cdcTermsPage(w http.ResponseWriter, r *http.Request) {
	page := chi.URLParam(r, "page")
	title := map[string]string{"66": "CDC registration agreement", "62": "CDC broker terms", "86": "CDC declaration"}[page]
	if title == "" {
		http.NotFound(w, r)
		return
	}
	body := "<p>CDC shows this agreement during sign-up. If pyPSX has not stored a copy yet, you will be asked to read and accept it on that page.</p>"
	if page == store.DeclarationReferencePage {
		// The text the review page's tick accepts (declarationShown: the stored
		// reference, else the placeholder until the agreements service is connected).
		body = "<pre>" + html.EscapeString(s.declarationShown(r.Context())["text"]) + "</pre>"
	} else if repo, ok := s.st.(store.ManagedRepository); ok {
		if ref, ok := store.GetConsentReference(r.Context(), repo, page); ok {
			body = "<p>As shown by CDC, read " + ref.ReadAt.Format("2 January 2006") + ". If CDC changes it, you will be asked to accept the new text before it is used.</p><pre>" + html.EscapeString(ref.Text) + "</pre>"
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + title + `</title><style>body{font:15px/1.5 system-ui,sans-serif;max-width:760px;margin:24px auto;padding:0 16px;color:#1d2433}pre{white-space:pre-wrap;font:inherit}</style></head><body><h1>` + title + `</h1>` + body + `</body></html>`))
}
