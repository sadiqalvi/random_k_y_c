package api

import (
	"context"
	"encoding/json"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Only non-secret identity answers are retained here. OTPs/passwords never enter
// a draft. An entered IBAN is labelled as input, never as proof CDC accepted it.
func (s *Server) saveIdentityInputs(ctx context.Context, v custody.Session, fields map[string]json.RawMessage) error {
	draft, e := s.st.GetDraft(ctx, v.Tenant, v.AppID)
	if e != nil {
		return e
	}
	merged := map[string]json.RawMessage{}
	if raw := draft.Sections["identity_details"]; len(raw) > 0 {
		if e = json.Unmarshal(raw, &merged); e != nil {
			return e
		}
	}
	// mobile_declaration_version: the family declaration accepted at the SMS send,
	// for the verify of the same number (2026-11-29, journey 10b).
	// issue_date and intake_at: the intake given up front (Phase B1, verify_chain.go).
	for _, key := range []string{"iban", "email", "mobile", "belongs_to", "relative_name", "relative_cnic", "mobile_declaration_version", "issue_date", intakeKey} {
		if value, ok := fields[key]; ok {
			merged[key] = value
		}
	}
	raw, e := json.Marshal(merged)
	if e != nil {
		return e
	}
	if e := s.st.SaveDraftSection(ctx, v.Tenant, v.AppID, "identity_details", raw); e != nil {
		return e
	}
	s.refreshEvaluation(ctx, v.Tenant, v.AppID) // the mobile owner changes the documents
	return nil
}

// identityInputs are the CDC details the applicant typed for this application:
// the email and mobile sent to CDC (its codes go to them), the phone owner.
// The verify steps use the ones the code was sent to.
func (s *Server) identityInputs(ctx context.Context, tenant, app string) map[string]string {
	saved := map[string]string{}
	if draft, e := s.st.GetDraft(ctx, tenant, app); e == nil {
		_ = json.Unmarshal(draft.Sections["identity_details"], &saved)
	}
	return saved
}
func (s *Server) reviewDetails(ctx context.Context, v custody.Session, a store.Application) (map[string]any, error) {
	draft, e := s.st.GetDraft(ctx, v.Tenant, v.AppID)
	if e != nil {
		return nil, e
	}
	// The contact of record (the KYC application's once CDC confirmed it), then
	// what was typed for CDC on this application.
	identity := map[string]string{"cnic": a.CNIC, "email": v.Email, "mobile": v.Mobile}
	if s.managed != nil {
		if email, mobile := s.managed.Contact(ctx, v.Tenant, v.AppID, a.CNIC); email != "" {
			identity["email"], identity["mobile"] = email, mobile
		}
	}
	var saved map[string]string
	if json.Unmarshal(draft.Sections["identity_details"], &saved) == nil {
		for _, key := range []string{"iban", "email", "mobile", "belongs_to", "relative_name", "relative_cnic"} {
			if value, ok := saved[key]; ok {
				identity[key] = value
			}
		}
	}
	factsRaw, e := s.st.GetPortalFacts(ctx, v.Tenant, v.AppID)
	if e != nil {
		return nil, e
	}
	facts := store.FactsFromJSON(factsRaw)
	if bank, ok := facts["bank_lookup"].(map[string]any); ok {
		if iban, _ := bank["iban"].(string); iban == identity["iban"] {
			identity["bank_name"], _ = bank["name"].(string)
		}
	}
	current, e := s.journeyFor(ctx, v.Tenant, a)
	if e != nil {
		return nil, e
	}
	extras := []map[string]any{}
	if snapshots, ok := current["requirements"].([]journey.Snapshot); ok {
		for _, snap := range snapshots {
			var answers observedAnswers
			json.Unmarshal(draft.Sections["observed:"+snap.Source], &answers)
			for _, item := range snap.Items {
				if item.Kind == "password" || item.Kind == "otp" || item.Kind == "document" {
					continue
				}
				value := ""
				if answers.Version == snap.Version {
					value = answers.Answers[item.ID]
				}
				extras = append(extras, map[string]any{"label": item.Label, "value": value, "review_required": item.Review})
			}
		}
	}
	return map[string]any{"identity": identity, "extra_questions": extras}, nil
}
