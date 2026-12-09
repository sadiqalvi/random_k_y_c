package api

// Trading keys and KYC (owner, 2026-10-25; migration 0014).
//
// A partner has several trading keys (each for one broker, with its own
// commission). A KYC key is made for one of them: the key its applicants join
// through. An application made with it opens at that key's broker, and when the
// applicant has submitted to CDC the broker is asked to open the account at that
// key's commission (Broker API brokerportal/backend kyc_sync.go), so the first
// live link through the key is confirmed at once and the user can trade as soon
// as they activate. Moving a user to another trading key later is the trading
// side's commission switch; the KYC application is never moved.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// SubmittedApplicant is one applicant whose profile CDC has received, for the
// broker's account-opening queue (the Broker API reads these; the broker sees
// only its own, and never the partner).
type SubmittedApplicant struct {
	ApplicationID   string    `json:"application_id"`
	PartnerID       string    `json:"partner_id"`
	BrokerCode      string    `json:"broker_code"`
	BrokerName      string    `json:"broker_name"`
	CNIC            string    `json:"cnic"`
	FullName        string    `json:"full_name"`
	Email           string    `json:"email"`
	Mobile          string    `json:"mobile"`
	TradingKeyID    string    `json:"trading_key_id"`
	TradingKeyLabel string    `json:"trading_key_label"`
	Stage           string    `json:"stage_key"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// internalSubmitted is GET /v1/internal/kyc/submitted: applications that are
// submitted to CDC or later (stage submitted, under_review, approved), newest
// first, with name and verified contact. Internal token only.
func (s *Server) internalSubmitted(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	apps, _, err := s.st.ListApplications(r.Context(), "", store.ApplicationFilter{Limit: 500})
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not list applications")
		return
	}
	out := []SubmittedApplicant{}
	for _, a := range apps {
		key, _ := stageOf(a)
		if key != "submitted" && key != "under_review" && key != "approved" {
			continue
		}
		v := SubmittedApplicant{ApplicationID: a.ID, PartnerID: a.Tenant, BrokerCode: a.BrokerCode, BrokerName: a.BrokerName,
			CNIC: a.CNIC, TradingKeyID: a.TradingKeyID, TradingKeyLabel: a.TradingKeyLabel, Stage: key, UpdatedAt: a.UpdatedAt}
		v.FullName = s.applicantName(r.Context(), a)
		if s.managed != nil {
			v.Email, v.Mobile = s.managed.Contact(r.Context(), a.Tenant, a.ID, a.CNIC)
		}
		out = append(out, v)
		if len(out) >= limit {
			break
		}
	}
	writeJSON(w, 200, map[string]any{"applicants": out})
}

// applicantName is the name the applicant saved in the personal section (NADRA's
// name as CDC prefilled it, or as typed).
func (s *Server) applicantName(ctx context.Context, a store.Application) string {
	d, err := s.st.GetDraft(ctx, a.Tenant, a.ID)
	if err != nil {
		return ""
	}
	var p struct {
		Details struct {
			FullName string `json:"full_name"`
		} `json:"details"`
		Personal struct {
			FullName string `json:"full_name"`
		} `json:"personal"`
		FullName string `json:"full_name"`
	}
	_ = json.Unmarshal(d.Sections["personal"], &p)
	return firstNonEmptyStr(p.Details.FullName, p.Personal.FullName, p.FullName)
}
