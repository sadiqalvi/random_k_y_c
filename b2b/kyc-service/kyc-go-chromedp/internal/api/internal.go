package api

// Internal routes for the Broker API (service to service, PYPSX-KYC-INTERNAL-TOKEN):
// the partner dashboard's KYC key panel and KYC status tab, and the admin portal.
//
//	POST   /v1/internal/kyc/keys                          mint (api.go mintKey)
//	GET    /v1/internal/kyc/keys?partner_id=              list a partner's keys
//	DELETE /v1/internal/kyc/keys/{key_id}?partner_id=     revoke
//	GET    /v1/internal/kyc/applications?partner_id=      one partner's applications; no partner_id = all (admin)
//	GET    /v1/internal/kyc/applications/{id}?partner_id= one application + its recent jobs
//	GET    /v1/internal/kyc/limits                        the limits the key panel lists

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func (s *Server) registerInternal(r chi.Router) {
	r.Post("/v1/internal/kyc/email-test", s.emailStudioTest)
	r.Get("/v1/internal/kyc/brokers", s.managedBrokers)
	r.Post("/v1/internal/kyc/brokers", s.managedBrokers)
	r.Get("/v1/internal/kyc/agents/progress", s.agentProgress)
	r.Get("/v1/internal/kyc/agents/schedule", s.agentSchedule)
	r.Post("/v1/internal/kyc/agents/schedule", s.controlAgentSchedule)
	r.Post("/v1/internal/kyc/agent-runs", s.recordAgentRun)
	r.Get("/v1/internal/kyc/cdc-repairs", s.cdcRepairs)         // autorepair: owner summaries, test-identity ledger
	r.Get("/v1/internal/kyc/test-accounts", s.listTestAccounts) // admin: the owner's CDC test accounts (test_accounts.go)
	r.Get("/v1/internal/kyc/run-log", s.runLog)                 // admin: every try of every job, masked (run_log.go)
	r.Post("/v1/internal/kyc/test-accounts", s.saveTestAccount)
	r.Post("/v1/internal/kyc/test-accounts/{fingerprint}/active", s.setTestAccountActive)
	r.Post("/v1/internal/kyc/test-accounts/{fingerprint}/code-runs", s.startTestCodeRun) // admin: email/SMS code run (test_code_runs.go)
	r.Post("/v1/internal/kyc/test-code-runs/{id}/code", s.giveTestCodeRunCode)
	r.Get("/v1/internal/kyc/cdc-responses", s.cdcResponses) // admin and agents: CDC's answers to the response checks
	r.Get("/v1/internal/kyc/keys", s.internalListKeys)
	r.Delete("/v1/internal/kyc/keys/{key_id}", s.internalRevokeKey)
	r.Get("/v1/internal/kyc/applications", s.internalListApplications)
	r.Get("/v1/internal/kyc/submitted", s.internalSubmitted) // trading_key.go: the brokers' account-opening queue
	r.Get("/v1/internal/kyc/applications/{id}", s.internalGetApplication)
	r.Get("/v1/internal/kyc/limits", s.internalLimits)
	s.registerOpsHold(r) // ops_hold.go: submissions held for pyPSX's team (owner, 2026-12-14)
}

func (s *Server) internalListKeys(w http.ResponseWriter, r *http.Request) {
	partner := r.URL.Query().Get("partner_id")
	if partner == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "partner_id required")
		return
	}
	keys, err := s.st.ListAPIKeys(r.Context(), partner)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not list keys")
		return
	}
	if keys == nil {
		keys = []store.APIKey{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) internalRevokeKey(w http.ResponseWriter, r *http.Request) {
	partner := r.URL.Query().Get("partner_id")
	ok, err := s.st.RevokeAPIKey(r.Context(), partner, chi.URLParam(r, "key_id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not revoke key")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "key not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ApplicationView is an application as the dashboard and admin portal show it.
type ApplicationView struct {
	store.Application
	PartnerID     string `json:"partner_id"`
	CNICMasked    string `json:"cnic_masked"`
	Stage         string `json:"stage"`         // human label for current_page
	StageKey      string `json:"stage_key"`     // registration|biometric|identity|form|submitting|action_required|submitted|under_review|approved|rejected
	AccountLabel  string `json:"account_label"` // Normal | Asaan (Sahulat)
	HasDiscrep    bool   `json:"has_discrepancy"`
	LastUpdated   string `json:"last_updated"`    // RFC3339: the later of applicant activity and the CDC check
	LastUpdatedBy string `json:"last_updated_by"` // applicant | cdc_check | system
	// Remarks: CDC's correction notes and the broker request's remarks (owner,
	// 2026-10-30: the submission's status and all remarks are shown).
	Remarks []Remark `json:"remarks,omitempty"`
}

func viewOf(a store.Application) ApplicationView {
	v := ApplicationView{Application: a, PartnerID: a.Tenant, CNICMasked: maskCNIC(a.CNIC), Remarks: remarksOf(a, false)}
	v.StageKey, v.Stage = stageOf(a)
	v.AccountLabel = accountLabel(a.AccountType)
	v.HasDiscrep = len(a.Discrepancies) > 0 && string(a.Discrepancies) != "null" && string(a.Discrepancies) != "[]"
	latest, by := a.UpdatedAt, "system"
	if a.LastActivityAt != nil && !a.LastActivityAt.Before(latest.Add(-time.Second)) {
		latest, by = *a.LastActivityAt, "applicant"
	}
	if a.CDCCheckedAt != nil && a.CDCCheckedAt.After(latest) {
		latest, by = *a.CDCCheckedAt, "cdc_check"
	}
	v.LastUpdated, v.LastUpdatedBy = latest.UTC().Format(time.RFC3339), by
	return v
}

func maskCNIC(c string) string {
	if len(c) < 6 {
		return c
	}
	return c[:5] + strings.Repeat("*", len(c)-6) + c[len(c)-1:]
}

// stageOf turns the handlers' progress markers into one label.
func stageOf(a store.Application) (key, label string) {
	switch a.Status {
	case "COMPLETED":
		return "approved", "Approved by CDC"
	case "REJECTED":
		return "rejected", "Rejected by CDC"
	}
	// CDC asks for corrections (store.Application.CorrectionsOpen): the dashboards'
	// "Need attention", and not on any broker's desk yet: GET /v1/internal/kyc/submitted
	// lists only submitted, under_review and approved (owner, 2026-12-09: wait until
	// corrected; b4931fa1 reached Alpha Capital's desk at 18:06 PKT and its applicant got
	// "We've received your account opening request" 21 minutes after CDC asked for the
	// father's name to be corrected).
	if a.CorrectionsOpen() {
		return "action_required", "Corrections requested by CDC"
	}
	p := a.CurrentPage
	switch {
	case strings.HasPrefix(p, "submission:action_required:"):
		return "action_required", "Action required: " + strings.TrimPrefix(p, "submission:action_required:")
	case a.Status == "SUBMITTED" || p == "submitted" || strings.HasPrefix(p, "status:") || p == "62" || p == "declaration:complete":
		if a.CDCStatus != "" {
			return "under_review", "Under review at CDC (" + a.CDCStatus + ")"
		}
		return "submitted", "Submitted to CDC"
	case strings.HasPrefix(p, "submission:"):
		return "submitting", "Submitting to CDC: " + strings.TrimPrefix(p, "submission:")
	case strings.HasPrefix(p, "signup:"):
		return "registration", "Registering the CDC account"
	case p == "awaiting_issue_date":
		// Same stage key as the liveness wait (step 1 of identity) so the
		// dashboard's grouping is unchanged.
		return "biometric", "Step 1: waiting for the CNIC's date of issuance"
	case p == "awaiting_biometric" || a.Status == "BIOMETRIC_PENDING":
		return "biometric", "Waiting for the liveness check in the CDC Access app"
	case strings.HasPrefix(p, "identity:") && p != "identity:complete", p == "biometric:cleared":
		return "identity", "Identity: email, mobile and IBAN"
	case p == "":
		return "registration", "Started"
	default:
		return "form", "Filling in the application form"
	}
}

func (s *Server) internalListApplications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	apps, total, err := s.st.ListApplications(r.Context(), q.Get("partner_id"),
		store.ApplicationFilter{Status: q.Get("status"), Limit: limit, Offset: offset})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not list applications")
		return
	}
	views := make([]any, 0, len(apps))
	partnerView := q.Get("view") == "partner"
	for _, a := range apps {
		if partnerView && s.isSealed(r.Context(), a.Tenant, a.ID) {
			views = append(views, s.safeApp(r.Context(), a))
			continue
		}
		v := viewOf(a)
		if partnerView {
			v.LastError, v.CurrentPage, v.PortalFacts = "", "", nil
		}
		views = append(views, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"applications": views, "total": total})
}

func (s *Server) internalGetApplication(w http.ResponseWriter, r *http.Request) {
	partner, id := r.URL.Query().Get("partner_id"), chi.URLParam(r, "id")
	a, err := s.st.GetApplication(r.Context(), partner, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	jobs, _ := s.st.ListJobs(r.Context(), partner, id)
	recent := make([]map[string]any, 0, 100)
	for i := len(jobs) - 1; i >= 0 && len(recent) < 100; i-- {
		j := jobs[i]
		recent = append(recent, map[string]any{"step": j.Step, "status": j.Status, "error": j.LastError,
			"attempts": j.Attempts, "created_at": j.CreatedAt, "updated_at": j.UpdatedAt})
	}
	// view=partner (the partner dashboard): major milestones only, no job
	// steps or raw errors (owner, 2026-10-25). Default (admin): everything,
	// with where the applicant is in the hosted flow (progress.go).
	if r.URL.Query().Get("view") == "partner" {
		if s.isSealed(r.Context(), a.Tenant, a.ID) {
			writeJSON(w, 200, map[string]any{"application": s.safeApp(r.Context(), a), "progress": s.safeJourney(r.Context(), a)})
			return
		}
		v := viewOf(a)
		v.LastError, v.CurrentPage, v.PortalFacts = "", "", nil
		writeJSON(w, http.StatusOK, map[string]any{"application": v, "progress": s.partnerProgress(r.Context(), a, jobs)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": viewOf(a), "recent_jobs": recent, "progress": s.adminProgress(r.Context(), a, jobs)})
}

// internalLimits is what the dashboard's KYC key panel shows: the limits we apply
// and the ones CDC imposes. Values mirror the running configuration.
func (s *Server) internalLimits(w http.ResponseWriter, _ *http.Request) {
	brokers := reference.Brokers()
	writeJSON(w, http.StatusOK, map[string]any{
		// What a partner needs to plan around, not how it is done (owner, 2026-10-26): no worker counts,
		// page loads, portal sessions or what protects CDC's site. The real values stay in the
		// configuration (CGP_MAX_PER_MINUTE, ledger.MaxScansPerDay).
		"rate_limits": []map[string]string{
			{"name": "Applications at busy times", "value": "Queued and handled in order.", "why": "Requests are never dropped. A full application can take a few minutes when many applicants are active at once."},
			{"name": "Steps per applicant", "value": "One at a time.", "why": "A second request for the same applicant waits until the first one has finished."},
			{"name": "Verification codes (OTP)", "value": "A few per email or mobile number, then a 30-minute wait.", "why": "Set by CDC. Ask the applicant to use the latest code they received."},
			{"name": "Liveness checks (Normal accounts)", "value": "Up to " + strconv.Itoa(ledger.MaxScansPerDay) + " per applicant per day.", "why": "Ask the applicant to finish the liveness check in the CDC Access app before you check again."},
			{"name": "Status updates", "value": "Every 30 minutes on working days.", "why": "CDC reviews applications on working days only."},
		},
		"limitations": []string{
			// Sahulat or Normal (owner, 2026-11-12); returning users (2026-11-12).
			"Applicants choose a Sahulat account (the default) or a Normal account. A Normal account asks a few more questions and for proof of profession or retirement.",
			"A Normal account needs a liveness check in CDC's CDC Access mobile app; a Sahulat account does not. It cannot be done through the API.",
			"An applicant who comes back on the same device within 30 days is not asked for the email code again; on another device they are.",
			"CDC sends OTP codes straight to the applicant's email and mobile. Your app collects them and passes them on.",
			"Each applicant (CNIC) can have one application with you. The same person can open accounts with other brokers later.",
			"Every application goes to CDC for real, in every environment. There is no CDC sandbox.",
			"CDC reviews applications on working days. Approval usually comes within half a working day.",
			"Applicants can choose only the brokers listed below.",
		},
		"brokers": brokers,
	})
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
