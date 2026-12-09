package api

// The partners' error log (owner, 2026-11-21; docs/ERROR_LOG.md): every error a
// partner's applicant meets, on every mode, so the partner can see where people get
// stuck. Three places feed it:
//
//   - refused answers and requests: the hosted page (trailHosted), secure fields and
//     sealed apps (command, partner_flow.go) and the plain API (recordAPIErrors);
//   - a step that failed, was retried or is held on CDC's portal (worker.recordError);
//   - CDC's review: corrections asked, application rejected (steps.recordReviewErrors).
//
// A partner reads them at GET /v1/kyc/applications/{id}/errors and GET /v1/kyc/errors.
// Owner's rule, same day ("Field + kind, no CDC text"): an entry carries the page, the
// section, pyPSX's question label, the kind and the category. Never what the person
// typed, pyPSX's specific message, or CDC's own words: the person sees the exact
// message on pyPSX's field. Because of that, only kinds and the form's own keys are
// stored, and the response body's "detail" is never read into an entry.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Channels: which way the applicant came in.
const (
	channelHosted = "hosted"
	channelSealed = "secure_fields"
	channelAPI    = "api"
)

// fieldKind maps a refused question's state (formRefusal, H43) to its kind.
var fieldKind = map[string]string{"missing": errlog.Missing, "invalid": errlog.WrongFormat, "not_a_choice": errlog.NotAccepted, "locked": errlog.NotAccepted, "not_on_form": errlog.NotAccepted}

// refusalEntries turns one refused request into error-log entries. action names the
// request (a hosted action, a step, a draft section); section/group, when known, the
// form it saved. Only the body's code, its "fields" (key and state, H43) and its
// "problems" (section and field names) are read; never "detail".
func refusalEntries(tenant, app, channel, action, section, group string, status int, body []byte) []store.ErrorEntry {
	if status < 400 || tenant == "" {
		return nil
	}
	var reply struct {
		Code     string         `json:"code"`
		Fields   []fieldRefusal `json:"fields"`
		Problems []struct {
			Section string `json:"section"`
			Field   string `json:"field"`
		} `json:"problems"`
	}
	_ = json.Unmarshal(body, &reply)
	at := time.Now().UTC()
	base := store.ErrorEntry{At: at, Tenant: tenant, ApplicationID: app, Channel: channel, Source: errlog.SourceRequest, Code: reply.Code, Step: action}
	var out []store.ErrorEntry
	for _, f := range reply.Fields { // a refused section save names its questions
		e := base
		e.Kind, e.Field = fieldKind[f.State], f.Key
		if e.Kind == "" {
			e.Kind = errlog.NotAccepted
		}
		if section != "" {
			e.Category = errlog.FormCategory(section, group)
			e.Page, e.Section = formPlace(section, group)
		}
		out = append(out, e)
	}
	if len(out) > 0 {
		return out
	}
	for _, p := range reply.Problems { // PYPSX-2418: what submit still misses
		e := base
		e.Kind, e.Category, e.Field = errlog.Missing, errlog.SectionCategory(p.Section), p.Field
		out = append(out, e)
	}
	if len(out) > 0 {
		return out
	}
	kind := errlog.ForCode(reply.Code)
	if kind == "" && status >= 500 {
		kind = errlog.PyPSXFault
	}
	if kind == "" {
		return nil
	}
	base.Kind = kind
	if section != "" {
		base.Category = errlog.FormCategory(section, group)
		base.Page, base.Section = formPlace(section, group)
	} else {
		base.Category = errlog.StepCategory(action, "")
	}
	return []store.ErrorEntry{base}
}

// formPlace is pyPSX's page and section title of a form group.
func formPlace(section, group string) (page, title string) {
	name := section + "." + group
	for _, p := range formPages {
		for _, n := range p["forms"].([]string) {
			if n == name {
				page = p["title"].(string)
			}
		}
	}
	return page, sectionTitle(name)
}

func (s *Server) recordRefusal(ctx context.Context, entries []store.ErrorEntry) {
	el, ok := s.st.(store.ErrorLog)
	if !ok || len(entries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = el.RecordErrors(ctx, entries)
}

// bodyWriter keeps the status and the start of a refused answer's body.
type bodyWriter struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (w *bodyWriter) WriteHeader(s int) {
	if w.status == 0 {
		w.status = s
	}
	w.ResponseWriter.WriteHeader(s)
}
func (w *bodyWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.status >= 400 && len(w.body) < 64<<10 {
		w.body = append(w.body, b[:min(len(b), 64<<10-len(w.body))]...)
	}
	return w.ResponseWriter.Write(b)
}

// recordAPIErrors records the plain partner API's refusals (the sealed mode's are
// recorded in command, which sees them before they are sealed).
func (s *Server) recordAPIErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bw := &bodyWriter{ResponseWriter: w}
		next.ServeHTTP(bw, r)
		if bw.status < 400 || strings.HasSuffix(r.URL.Path, "/errors") {
			return
		}
		p, _ := principalFrom(r)
		app, action, section := "", "", ""
		if rc := chi.RouteContext(r.Context()); rc != nil {
			app = rc.URLParam("id")
			action = rc.URLParam("step")
			if action == "" {
				section = rc.URLParam("section")
			}
			if action == "" {
				parts := strings.Split(strings.Trim(rc.RoutePattern(), "/"), "/")
				action = parts[len(parts)-1]
			}
		}
		if action == "{section}" {
			action = "draft"
		}
		s.recordRefusal(r.Context(), refusalEntries(p.Tenant, app, channelAPI, action, section, "", bw.status, bw.body))
	})
}

// partnerErrors is GET /v1/kyc/applications/{id}/errors: the application's error log
// since ?since= (RFC 3339; default all), at most ?limit= (default 500), with CDC's
// current review outcome first in "open".
func (s *Server) partnerErrors(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	app, err := s.st.GetApplication(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	since, limit, ok := errorLogWindow(w, r, time.Time{}, 500)
	if !ok {
		return
	}
	entries, ok := s.errorEntries(w, r, p.Tenant, id, since, limit)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application_id": id, "status": partnerReviewStatus(app), "open": openReview(app), "errors": entries})
}

// partnerErrorList is GET /v1/kyc/errors: every application's errors for this
// partner since ?since= (default the last 7 days), optionally one ?kind=,
// ?category= or ?source=, at most ?limit= (default 1000).
func (s *Server) partnerErrorList(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	since, limit, ok := errorLogWindow(w, r, time.Now().Add(-7*24*time.Hour), 1000)
	if !ok {
		return
	}
	entries, ok := s.errorEntries(w, r, p.Tenant, "", since, 5000)
	if !ok {
		return
	}
	q := r.URL.Query()
	out := []map[string]any{}
	for _, e := range entries {
		if (q.Get("kind") == "" || e["kind"] == q.Get("kind")) && (q.Get("category") == "" || e["category"] == q.Get("category")) && (q.Get("source") == "" || e["source"] == q.Get("source")) {
			out = append(out, e)
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"since": since, "errors": out})
}

func errorLogWindow(w http.ResponseWriter, r *http.Request, since time.Time, limit int) (time.Time, int, bool) {
	if v := r.URL.Query().Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "since must be RFC 3339")
			return since, limit, false
		}
		since = t
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 5000 {
		limit = v
	}
	return since, limit, true
}

// errorEntries reads the log and adds each entry's fixed sentence.
func (s *Server) errorEntries(w http.ResponseWriter, r *http.Request, tenant, app string, since time.Time, limit int) ([]map[string]any, bool) {
	el, ok := s.st.(store.ErrorLog)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "error log unavailable")
		return nil, false
	}
	list, err := el.ErrorsFor(r.Context(), tenant, app, since, limit)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "error log unavailable")
		return nil, false
	}
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		var m map[string]any
		b, _ := json.Marshal(e)
		_ = json.Unmarshal(b, &m)
		m["message"] = errlog.Describe(e.Kind)
		out = append(out, m)
	}
	return out, true
}

// partnerReviewStatus is CDC's review state in fixed words.
func partnerReviewStatus(a store.Application) string {
	low := strings.ToLower(a.CDCStatus)
	switch {
	case a.Status == "REJECTED" || strings.Contains(low, "rejected") || strings.Contains(low, "declined"):
		return "rejected"
	case len(openReview(a)) > 0:
		return "needs_correction"
	case a.Status == "COMPLETED":
		return "approved"
	case a.Status == "SUBMITTED":
		return "under_review"
	}
	return "in_progress"
}

// openReview is what CDC's last reading asks for now: one item per part of the
// application (errlog.ReviewCategory), never CDC's words.
func openReview(a store.Application) []map[string]any {
	out := []map[string]any{}
	low := strings.ToLower(a.CDCStatus)
	rejected := a.Status == "REJECTED" || strings.Contains(low, "rejected") || strings.Contains(low, "declined")
	var list []struct {
		Section   string `json:"section"`
		FieldName string `json:"field_name"`
	}
	_ = json.Unmarshal(a.Discrepancies, &list)
	seen := map[string]bool{}
	kind := errlog.CDCCorrection
	if rejected {
		kind = errlog.CDCRejected
	}
	for _, d := range list {
		cat := errlog.ReviewCategory(d.Section + " " + d.FieldName)
		if !seen[cat] {
			seen[cat] = true
			out = append(out, map[string]any{"kind": kind, "category": cat, "message": errlog.DescribeFor(kind, a.OnboardingMode), "read_at": a.CDCCheckedAt})
		}
	}
	if len(out) == 0 && (rejected || strings.Contains(low, "tbr")) {
		out = append(out, map[string]any{"kind": kind, "category": "application", "message": errlog.DescribeFor(kind, a.OnboardingMode), "read_at": a.CDCCheckedAt})
	}
	return out
}

// refusalMark says command() already logged this request's refusal, so the sealed
// transport does not log it twice (P1-9).
type refusalMark struct{ done bool }
type refusalMarkKey struct{}
