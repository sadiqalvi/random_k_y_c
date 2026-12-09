package api

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/legal"
)

// Legal documents and blank forms for applicants and partners (owner, 2026-11-07:
// "make sure every update is visible via the api so if someone is using the hosted
// or their own frontend version both get the most updated version"). Three ways to
// the same data, all from one place:
//
//   - the form model (hosted page and partner frames): "legal" and each required
//     document's "template_url";
//   - GET /v1/kyc/legal-documents, for a partner's own frontend;
//   - /kyc/legal/{id} and /kyc/forms/{name}, public pages to link to.

// legalFallback is where a link goes until the first sync has run.
const legalFallback = "https://pypsx.com/terms"

// Blank forms come from the owner's repo with the legal documents (owner,
// 2026-11-07: "i will add that form on the github repo, where you get access to the
// legal stuff ... so that we can fetch it from there"). Until a form is there, its
// document shows no download link. A form's file name says which document it is for:
// the document kind (zakat_declaration.pdf, zakat_cz50.pdf, ...) or one of the names
// below.
var formAliases = map[string]string{
	"affidavit": "zakat_declaration", "solemn_affirmation": "zakat_declaration", "zakat_affidavit": "zakat_declaration",
	"cz50": "zakat_cz50", "cz_50": "zakat_cz50", "zakat_form": "zakat_cz50", "zakat_declaration_form": "zakat_cz50",
	"w9": "fatca_w9", "w_9": "fatca_w9",
}

var formPrefix = regexp.MustCompile(`^[0-9]+[_-]`)

// formKind is the document kind a form file is for, "" when its name says none.
func formKind(name string) string {
	k := strings.ToLower(strings.TrimSuffix(name, path.Ext(name)))
	k = formPrefix.ReplaceAllString(k, "")
	k = strings.NewReplacer("-", "_", " ", "_", ".", "_").Replace(k)
	if _, ok := cgp.DocumentPages[k]; ok {
		return k
	}
	return formAliases[k]
}

func (s *Server) formStore() (legal.FormStore, bool) {
	st, ok := s.st.(legal.FormStore)
	return st, ok
}

// formTemplates maps each document kind to its blank form's address.
func (s *Server) formTemplates(ctx context.Context) map[string]string {
	out := map[string]string{}
	fs, ok := s.formStore()
	if !ok {
		return out
	}
	forms, err := fs.LegalForms(ctx)
	if err != nil {
		return out
	}
	for _, f := range forms {
		if k := formKind(f.Name); k != "" {
			out[k] = "/kyc/forms/" + url.PathEscape(f.Name)
		}
	}
	return out
}

// formList is what the partner API lists: every form in the repo.
func (s *Server) formList(ctx context.Context) []map[string]any {
	out := []map[string]any{}
	fs, ok := s.formStore()
	if !ok {
		return out
	}
	forms, err := fs.LegalForms(ctx)
	if err != nil {
		return out
	}
	for _, f := range forms {
		out = append(out, map[string]any{"name": f.Name, "kind": formKind(f.Name), "version": f.Version, "updated_at": f.FetchedAt, "url": "/kyc/forms/" + url.PathEscape(f.Name)})
	}
	return out
}

func (s *Server) blankForm(w http.ResponseWriter, r *http.Request) {
	fs, ok := s.formStore()
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, found, err := fs.LegalForm(r.Context(), chi.URLParam(r, "name"))
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(f.Name, `"`, "")+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(f.Content)
}

func (s *Server) legalStore() (legal.Store, bool) {
	st, ok := s.st.(legal.Store)
	return st, ok
}

// legalList is what the form model and the partner API carry: never the text, so
// the form model stays small; each entry says where to read it.
func (s *Server) legalList(ctx context.Context) []map[string]any {
	out := []map[string]any{}
	st, ok := s.legalStore()
	if !ok {
		return out
	}
	docs, err := st.LegalDocuments(ctx)
	if err != nil {
		return out
	}
	for _, d := range docs {
		out = append(out, map[string]any{"id": d.ID, "title": d.Title, "version": d.Version, "draft": d.Draft, "updated_at": d.FetchedAt, "url": "/kyc/legal/" + d.ID})
	}
	return out
}

// legalVersions are recorded with the sign-up tick, so an acceptance names the exact
// text accepted even though the repo moves on.
func (s *Server) legalVersions(ctx context.Context) map[string]string {
	out := map[string]string{}
	for _, d := range s.legalList(ctx) {
		out[d["id"].(string)] = d["version"].(string)
	}
	return out
}

// partnerLegalDocuments is GET /v1/kyc/legal-documents; ?id= adds the Markdown.
func (s *Server) partnerLegalDocuments(w http.ResponseWriter, r *http.Request) {
	st, ok := s.legalStore()
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"documents": []any{}, "forms": s.formList(r.Context())})
		return
	}
	if id := r.URL.Query().Get("id"); id != "" {
		d, found, err := st.LegalDocument(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "legal documents unavailable")
			return
		}
		if !found {
			writeErr(w, http.StatusNotFound, "PYPSX-2404", "no such document")
			return
		}
		writeJSON(w, http.StatusOK, d)
		return
	}
	body := map[string]any{"documents": s.legalList(r.Context()), "forms": s.formList(r.Context())}
	if at, err := st.LegalSyncedAt(r.Context()); err == nil && !at.IsZero() {
		body["synced_at"] = at
	}
	writeJSON(w, http.StatusOK, body)
}

const legalPageHead = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`
const legalPageStyle = `</title><style>:root{color-scheme:light dark}body{font:16px/1.6 system-ui,sans-serif;max-width:46rem;margin:0 auto;padding:24px 16px;color:#1c1c1c;background:#fff}@media(prefers-color-scheme:dark){body{color:#e8e8e8;background:#161616}a{color:#8ab4f8}th,td{border-color:#444!important}.draft{background:#3a2f12!important}}h1{font-size:1.6rem;line-height:1.25}h2{font-size:1.2rem;margin-top:1.6em}table{border-collapse:collapse;width:100%;display:block;overflow-x:auto}th,td{border:1px solid #ccc;padding:6px 8px;text-align:left;vertical-align:top}blockquote{margin:1em 0;padding-left:1em;border-left:3px solid #999}.draft{background:#fff4d6;padding:8px 12px;border-radius:6px}</style></head><body>`

// legalIndex is /kyc/legal.
func (s *Server) legalIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	body := legalPageHead + "Legal documents" + legalPageStyle + "<h1>Legal documents</h1><ul>"
	for _, d := range s.legalList(r.Context()) {
		body += `<li><a href="` + html.EscapeString(d["url"].(string)) + `">` + html.EscapeString(d["title"].(string)) + "</a></li>"
	}
	w.Write([]byte(body + "</ul></body></html>"))
}

// legalPage is /kyc/legal/{id}. Until a first sync, the terms link goes to the
// website, so the sign-up page never links to nothing.
func (s *Server) legalPage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.legalStore()
	if !ok {
		http.Redirect(w, r, legalFallback, http.StatusFound)
		return
	}
	d, found, err := st.LegalDocument(r.Context(), chi.URLParam(r, "id"))
	if err != nil || !found {
		http.Redirect(w, r, legalFallback, http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	body := legalPageHead + html.EscapeString(d.Title) + legalPageStyle
	if d.Draft {
		body += `<p class="draft">This document is a draft and may change.</p>`
	}
	w.Write([]byte(body + legal.HTML(d.Markdown) + "</body></html>"))
}
