package api

import (
	"context"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"net/http"
	"strings"
	"time"
)

// staleResetAfter: see the reset check in journeyFor (H28).
const staleResetAfter = 30 * time.Minute

func (s *Server) getJourney(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	app, err := s.st.GetApplication(r.Context(), principal.Tenant, id)
	if err != nil {
		// Waiting for its CNIC (option (a), unbound.go).
		if u, ok := s.unboundFor(r.Context(), principal.Tenant, id); ok {
			writeJSON(w, 200, unboundJourney(u))
			return
		}
		writeErr(w, 404, "PYPSX-2201", "application not found")
		return
	}
	out, err := s.journeyFor(r.Context(), principal.Tenant, app)
	if err != nil {
		writeErr(w, 503, "PYPSX-2901", "journey unavailable")
		return
	}
	// The descriptor first: it queues CDC's page 50 read when one is due, and the parity
	// must compare with what is answered. The other way round, a read of the journey in
	// the moment after the sign-in's home read was compared with the step before the
	// queue ("resume" against "issue_date"), which nobody is shown (rehearsal, 2026-12-03).
	s.withCanonical(r.Context(), app, out, false) // additive (canonical.go)
	s.journeyParity(r.Context(), app, out)        // read only (journey_parity.go)
	partnerView(out)                              // no CDC item ids or contract names (PR 2)
	s.withStatusCheck(r.Context(), app, out)      // a submitted application's CDC status, read on view
	if asked := aliasFrom(r.Context()); asked != "" {
		out["resolved_application_id"] = app.ID
	}
	writeJSON(w, 200, out)
}

// journeyFor is the journey of one application (screen, next route, CDC's
// current requirements). Also read by the admin's application view (progress.go).
func (s *Server) journeyFor(ctx context.Context, tenant string, app store.Application) (map[string]any, error) {
	id := app.ID
	jobs, err := s.st.ListJobs(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	store.NewestJobs(jobs)
	requirements := []journey.Snapshot{}
	seen := map[string]bool{}
	next := ""
	latest := ""
	var latestAt time.Time
	ibanVerified := false
	for _, j := range jobs {
		if j.Status != store.JobCompleted && j.Status != store.JobFailed {
			continue
		}
		var result struct {
			Next         string            `json:"next"`
			Requirements *journey.Snapshot `json:"requirements"`
			SubStep      string            `json:"sub_step"`
			OK           bool              `json:"ok"`
		}
		if json.Unmarshal([]byte(j.Result), &result) != nil {
			continue
		}
		// The IBAN is page 50's last check: its completed job ends identity
		// (steps.Identity iban_verify writes "identity:complete").
		if j.Step == "identity" && j.Status == store.JobCompleted && result.SubStep == "iban_verify" && result.OK {
			ibanVerified = true
		}
		// Flow-changing actions supersede an older reset/OTP prompt; unrelated schema
		// reads do not move the route. Snapshot replacement removes obsolete fields.
		if latest == "" && (j.Step == "identity" || j.Step == "signup" || j.Step == "password_reset" || j.Step == "submission") {
			latest, latestAt = j.ID, j.UpdatedAt
			next = result.Next
		}
		if result.Requirements != nil && !seen[result.Requirements.Source] {
			if (result.Requirements.Source == "login" && (j.ID != latest || next != "login_requirements")) || (result.Requirements.Source == "password_reset" && (j.ID != latest || next != "reset")) {
				continue
			}
			seen[result.Requirements.Source] = true
			requirements = append(requirements, *result.Requirements)
		}
	}
	// A form page's questions are asked on the form itself (formItems); only a
	// question the form does not know is an "other question" (2026-10-28: the
	// mailing address fields were listed there again after the form).
	onForm := map[string]bool{}
	for _, item := range formItems {
		onForm[item] = true
	}
	kept := requirements[:0]
	for _, snap := range requirements {
		if strings.HasPrefix(snap.Source, "schema:5") {
			items := []journey.Requirement{}
			for _, it := range snap.Items {
				if !onForm[it.ID] && !strings.HasPrefix(it.ID, "P52_PERMANENT") && !strings.HasPrefix(it.ID, "P52_CURRENT_MAILING") && it.ID != "P52_RESIDENT_STATUS" {
					items = append(items, it)
				}
			}
			if len(items) == 0 {
				continue
			}
			snap.Items = items
		}
		kept = append(kept, snap)
	}
	requirements = kept
	// Personal questions on pages the agent mapped (journey.AgentQuestions).
	requirements = append(requirements, journey.AgentQuestions(s.activeCDCMap(ctx))...)
	// A password reset that was started and never finished stops being the next
	// step once its codes are old (partner report H28, 2026-11-18: a reset begun on
	// 13 Nov was still `next` on 17 Nov, so a partner opened "Reset your password"
	// for someone who never asked). Sign-in comes back; "Forgot your password?"
	// starts a new reset. The cut is the signed-in session's own idle limit (30
	// min); CDC's own code lifetime is not known, and the reset window is kept 15.
	if next == "reset" && !latestAt.IsZero() && time.Since(latestAt) > staleResetAfter {
		next = ""
		filtered := requirements[:0]
		for _, snap := range requirements {
			if snap.Source != "password_reset" {
				filtered = append(filtered, snap)
			}
		}
		requirements = filtered
	}
	if next == "reset" && !seen["password_reset"] {
		requirements = append(requirements, journey.Codes("password_reset"))
	}
	screen := "new_account"
	if app.CDCAccountExists() {
		screen = "existing_account"
	}
	if next == "" {
		switch {
		case app.CurrentPage == "awaiting_biometric":
			next = "biometric"
		case app.CurrentPage == "awaiting_issue_date":
			next = "issue_date"
		case strings.HasPrefix(app.CurrentPage, "broker:"):
			next = strings.TrimPrefix(app.CurrentPage, "broker:")
		// The NADRA read once moved a finished identity's progress back to
		// "personal:prefilled" (H42, 2026-11-21; steps.updatePrefillProgress).
		case app.IdentityDone() || (ibanVerified && strings.HasPrefix(app.CurrentPage, "personal:prefilled")):
			next = "form"
		case app.CDCAccountExists():
			next = "sign_in"
		default:
			next = "register"
		}
	}
	if app.Status == "SUBMITTED" || app.Status == "COMPLETED" || app.Status == "REJECTED" {
		next = "submitted"
	}
	if app.CurrentPage == "signup:awaiting_otp" {
		next = "registration_codes"
		requirements = append(requirements, journey.Codes("registration"))
	}
	// Stored answers are user input, not proof that CDC accepted a new mapping.
	draft, _ := s.st.GetDraft(ctx, tenant, id)
	for i := range requirements {
		if raw := draft.Sections["observed:"+requirements[i].Source]; len(raw) > 0 {
			var saved observedAnswers
			if json.Unmarshal(raw, &saved) == nil && saved.Version == requirements[i].Version {
				for j := range requirements[i].Items {
					_, requirements[i].Items[j].AnswerSaved = saved.Answers[requirements[i].Items[j].ID]
				}
			}
		}
	}
	if docs, e := s.st.ListDraftDocuments(ctx, tenant, id, false); e == nil {
		for i := range requirements {
			for j := range requirements[i].Items {
				item := &requirements[i].Items[j]
				if item.Kind == "document" {
					for _, doc := range docs {
						if item.ID == "document:"+doc.Kind {
							item.AnswerSaved = true
						}
					}
				}
			}
		}
	}
	action := "continue"
	for _, snap := range requirements {
		for _, item := range snap.Items {
			if item.Review || (item.AnswerSaved && item.NeedsInput && item.Kind != "document") {
				action = "review_required"
				break
			}
			if item.NeedsInput && action != "review_required" {
				action = "user_input_required"
			}
		}
	}
	out := map[string]any{"application_id": id, "screen": screen, "next": next, "account_type": "ASN", "broker_code": app.BrokerCode, "broker_name": app.BrokerName, "credential_reuse_allowed": app.CredentialLinkedAt != nil, "action": action, "requirements": requirements, "latest_flow_job_id": latest}
	if latest != "" {
		out["latest_flow_job_at"] = latestAt
	}
	for _, job := range jobs {
		if job.Status == store.JobWaitingCDC {
			out["next"] = "waiting_for_cdc_update"
			out["action"] = "wait"
			out["detail"] = cdcmap.WaitingDetail
			break
		}
	}
	return out, nil
}

type observedAnswers struct {
	Source  string            `json:"source"`
	Version string            `json:"version"`
	Answers map[string]string `json:"answers"`
}

func (s *Server) saveJourneyAnswers(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	if _, e := s.st.GetApplication(r.Context(), principal.Tenant, id); e != nil {
		writeErr(w, 404, "PYPSX-2201", "application not found")
		return
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var body observedAnswers
	if json.Unmarshal(raw, &body) != nil || body.Source == "" || len(body.Answers) == 0 || len(body.Answers) > 100 {
		writeErr(w, 422, "PYPSX-2401", "source, version and answers required")
		return
	}
	snapshot, e := s.latestRequirements(r.Context(), principal.Tenant, id, body.Source)
	if e != nil || snapshot.Version != body.Version {
		writeErr(w, 409, "PYPSX-2423", "requirements changed; refresh before answering")
		return
	}
	fields := map[string]journey.Requirement{}
	for _, f := range snapshot.Items {
		fields[f.ID] = f
	}
	for key, value := range body.Answers {
		f, found := fields[key]
		upper := strings.ToUpper(key)
		if !found || f.Readonly || f.Review || f.Kind == "document" || f.Kind == "password" || f.Kind == "otp" || strings.Contains(upper, "PWD") || strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "OTP") || strings.Contains(upper, "TOKEN") || len(value) > 10000 {
			writeErr(w, 422, "PYPSX-2401", "answers must match editable non-secret observed fields")
			return
		}
		if f.Required && strings.TrimSpace(value) == "" {
			writeErr(w, 422, "PYPSX-2413", "required answer missing")
			return
		}
		if len(f.Options) > 0 {
			valid := false
			for _, o := range f.Options {
				if o.Code == value {
					valid = true
				}
			}
			if !valid {
				writeErr(w, 422, "PYPSX-2401", "answer is not an observed choice")
				return
			}
		}
	}
	clean, _ := json.Marshal(body)
	if e = s.st.SaveDraftSection(r.Context(), principal.Tenant, id, "observed:"+body.Source, clean); e != nil {
		writeErr(w, 503, "PYPSX-2901", "could not save answers")
		return
	}
	writeJSON(w, 200, map[string]any{"saved": true, "submitted_to_cdc": false, "status": "awaiting_portal_mapping", "version": body.Version})
}
func (s *Server) latestRequirements(ctx context.Context, tenant, id, source string) (journey.Snapshot, error) {
	if strings.HasPrefix(source, "agent:") {
		for _, snap := range journey.AgentQuestions(s.activeCDCMap(ctx)) {
			if snap.Source == source {
				return snap, nil
			}
		}
		return journey.Snapshot{}, store.ErrNotFound
	}
	jobs, e := s.st.ListJobs(ctx, tenant, id)
	if e != nil {
		return journey.Snapshot{}, e
	}
	store.NewestJobs(jobs)
	for _, j := range jobs {
		if j.Status != store.JobCompleted && j.Status != store.JobFailed {
			continue
		}
		var result struct {
			Requirements *journey.Snapshot `json:"requirements"`
		}
		if json.Unmarshal([]byte(j.Result), &result) == nil && result.Requirements != nil && result.Requirements.Source == source {
			return *result.Requirements, nil
		}
	}
	return journey.Snapshot{}, store.ErrNotFound
}

// activeCDCMap is the map the workers use (kyc_cdc_release), else the one
// shipped with this build.
func (s *Server) activeCDCMap(ctx context.Context) *cdcmap.Snapshot {
	if maps, ok := s.st.(store.CDCMaps); ok {
		if m, err := maps.LoadCDCMap(ctx, ""); err == nil && m != nil {
			return m
		}
	}
	return cdcmap.Baseline()
}

// agentIncomplete lists the personal questions on pages the agent mapped that
// have no answer yet, for the hosted page's to-do list and its submit check
// (incompleteError). They are answered on the "Other questions" step.
func (s *Server) agentIncomplete(ctx context.Context, draft store.Draft) []map[string]any {
	var missing []string
	for _, snap := range journey.AgentQuestions(s.activeCDCMap(ctx)) {
		var saved observedAnswers
		_ = json.Unmarshal(draft.Sections["observed:"+snap.Source], &saved)
		for _, it := range snap.Items {
			if it.Required && (saved.Version != snap.Version || strings.TrimSpace(saved.Answers[it.ID]) == "") {
				missing = append(missing, it.Label)
			}
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return []map[string]any{{"form": "extra", "step": "extra", "page": "Other questions", "page_index": 0, "section": "Other questions", "missing": missing}}
}
