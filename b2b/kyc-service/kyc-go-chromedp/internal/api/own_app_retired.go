package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Keys for the partner's own app ("your own app": pyPSX's secure fields and sealed
// bodies) and the applications they started, after HOSTED_ROADMAP Step 2b removed that
// mode (owner H1 to H3, 2026-12-02: KYC is pyPSX's hosted page only; removed 2026-12-08).
// No key of that kind is made any more (mintKey: PYPSX-2430 own_app_keys_closed, since
// Step 0). What the keys made before, and their applications, can still do:
//
//   - read, masked as partnerTransport answered them: the application (safeApp), its
//     journey (safeJourney), its jobs as fixed words, the error log, and for these keys
//     the public reference lists;
//   - continue on pyPSX's hosted page: POST .../handoff (the hosted page may continue an
//     application started in the secure fields at any stage, owner 2026-10-27);
//   - nothing else: 403 PYPSX-2430 with state own_app_retired.
//
// Why reads stay masked: partnerTransport answered every request to a sealed application,
// whatever the key, with these masked views. Without this the plain handlers would answer
// them. An application started in the sealed mode stays sealed (isSealed) until the
// owner moves those test applications to hosted mode (roadmap 2a.4, H8).
func (s *Server) ownAppRetired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := principalFrom(r)
		path := strings.TrimPrefix(r.URL.Path, "/v1/kyc/")
		parts := strings.Split(path, "/")
		app := ""
		if len(parts) > 1 && parts[0] == "applications" {
			app = parts[1]
		}
		if !p.PartnerUI && (app == "" || !s.isSealed(r.Context(), p.Tenant, app)) {
			next.ServeHTTP(w, r)
			return
		}
		// The error log carries only fixed words (error_log.go), on every mode.
		if r.Method == "GET" && (path == "errors" || (len(parts) == 3 && app != "" && parts[2] == "errors")) {
			next.ServeHTTP(w, r)
			return
		}
		if p.PartnerUI && r.Method == "GET" && publicReference(path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !p.Has("kyc:read") || (r.Method != "GET" && !p.Has("kyc:write")) {
			writeErr(w, 403, "PYPSX-2101", "scope required")
			return
		}
		if app != "" {
			route := strings.Join(parts[2:], "/")
			if (r.Method == "GET" && (route == "" || route == "journey" || route == "jobs" || strings.HasPrefix(route, "jobs/"))) ||
				(r.Method == "POST" && route == "handoff") {
				s.retiredRead(w, r, p, app, route)
				return
			}
		}
		body := map[string]any{"code": "PYPSX-2430", "state": "own_app_retired",
			"detail": "KYC keys for your own app and pyPSX's secure fields were removed: KYC is pyPSX's hosted page only. " +
				"Continue an application there with POST /v1/kyc/applications/{id}/handoff, and use a hosted KYC key for new ones."}
		raw, _ := json.Marshal(body)
		writeJSON(w, 403, body)
		action := parts[0]
		if len(parts) > 2 {
			action = "unknown_route" // the log names no path a partner made up
		}
		s.recordRefusal(r.Context(), refusalEntries(p.Tenant, app, channelSealed, action, "", "", 403, raw))
	})
}

// publicReference: the lists every key may read (and the partner's backend reads with
// an own-app key: P1-2, 2026-11-29).
func publicReference(path string) bool {
	switch path {
	case "brokers", "field-rules", "doc-rules", "catalogs", "declarations", "legal-documents", "openapi.json":
		return true
	}
	return strings.HasPrefix(path, "catalogs/")
}

// retiredRead answers the masked reads and the handoff of ownAppRetired, as partnerFlow
// answered them.
func (s *Server) retiredRead(w http.ResponseWriter, r *http.Request, p Principal, id, route string) {
	a, e := s.st.GetApplication(r.Context(), p.Tenant, id)
	if e != nil {
		writeErr(w, 404, "PYPSX-2201", "application not found")
		return
	}
	if p.PartnerUI && a.OnboardingMode == store.ModeHosted {
		// An application the hosted page holds was never read with an own-app key
		// (owner D7, 2026-11-29); its own hosted key reads it.
		refuseUI(w, 409, "hosted_application", "This application continues on the hosted verification page: read it with the hosted KYC key.", "")
		return
	}
	// Asked by the id the partner made before the CNIC (unboundAlias rewrote the route):
	// name the earlier application, as getApplication and getJourney do. Without it,
	// 2026-12-09 (test3, a7941a06 -> b4931fa1, started sealed): the partner got the
	// earlier application's body under the id it asked for and never learnt the new id.
	asked := aliasFrom(r.Context())
	if asked == "" {
		asked = a.ID // its own id: withResolved adds nothing
	}
	switch {
	case route == "":
		m := s.safeApp(r.Context(), a)
		s.withStatusCheck(r.Context(), a, m) // a submitted application's CDC status, read on view
		writeJSON(w, 200, withResolved(m, asked, a.ID))
	case route == "journey":
		m := s.safeJourney(r.Context(), a)
		s.withStatusCheck(r.Context(), a, m)
		writeJSON(w, 200, withResolved(m, asked, a.ID))
	case route == "handoff":
		if s.managed == nil {
			writeErr(w, 503, "PYPSX-2901", "hosted onboarding is not enabled")
			return
		}
		// stage is what an own-app key sent ("review"); the hosted page now takes the
		// application at any stage, so it is read and not used.
		var b struct {
			ReturnURL string `json:"return_url"`
			Stage     string `json:"stage"`
		}
		if !decodeUI(w, r, &b, 4096) {
			return
		}
		s.hostedHandoff(w, r, p, a, b.ReturnURL)
	default: // jobs, jobs/{job_id}: each as a fixed word, never its result
		jobs, e := s.st.ListJobs(r.Context(), p.Tenant, id)
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "jobs unavailable")
			return
		}
		out := []map[string]any{}
		for _, j := range jobs {
			if route != "jobs" && strings.TrimPrefix(route, "jobs/") != j.ID {
				continue
			}
			state := "ok"
			if j.Status == store.JobFailed {
				state = failedJobState(j.Result)
			} else if j.Status == store.JobCompleted && ibanUnconfirmed(j.Result) {
				state = "iban_not_verified" // done, with CDC's warning (#453)
			}
			out = append(out, map[string]any{"job_id": j.ID, "status": publicJobStatus(j.Status), "state": state, "created_at": j.CreatedAt, "updated_at": j.UpdatedAt})
		}
		writeJSON(w, 200, map[string]any{"jobs": out})
	}
}
