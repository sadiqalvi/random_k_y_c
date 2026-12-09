package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// brokerQuestions are CDC page 62's eight risk questions. Page 62 opens only
// after CDC approves the account, so they are asked with the form, before the
// documents (owner, 2026-10-28), saved, and sent when page 62 opens: each saved
// answer is matched to CDC's live choice by code, else by label
// (matchBrokerAnswer). The age bracket comes from the date of birth.
type brokerQuestions struct {
	AgeBracket        string
	TimeHorizon       string
	RiskAppetite      string
	PrimaryObjective  string
	IncomeProportion  string
	Experience        string
	InvestmentAmount  string
	InvestmentBasedOn string
}

var brokerItems = reference.RiskItemByKey

func init() {
	for k, v := range brokerItems {
		formItems[k] = v
	}
}

// brokerRequired: a page 62 question is asked only if CDC requires it (owner,
// 2026-10-28: "if they are not compulsory remove them"). The captured page notes
// the risk questionnaire as mandatory to open the broker account (KYC_ONBOARDING.md
// §8C.2) and CDC keeps a risk rating from it (P62_RISK_RATING), so until page 62 has
// been read live every question is required. Once it has, a question CDC does not
// mark required is not asked.
func brokerRequired(f *hostedField, observed map[string]cgp.PageSchemaItem) {
	f.Required = true
	if observed == nil {
		return
	}
	if live, ok := observed[f.Item]; ok && !live.Required {
		f.Required, f.Hidden = false, true
	}
}

// ageBracket: reference.AgeBracket (shared with the worker's page 62 fill).
func ageBracket(dob string, now time.Time) string { return reference.AgeBracket(dob, now) }

// dateOfBirth: the saved answer, else NADRA's value from the form read.
func dateOfBirth(draft store.Draft, nadraPersonal map[string]any) string {
	var personal map[string]map[string]any
	json.Unmarshal(draft.Sections["personal"], &personal)
	if v, _ := personal["details"]["date_of_birth"].(string); v != "" {
		return v
	}
	v, _ := nadraPersonal["P52_DATE_OF_BIRTH"].(string)
	return v
}

// matchBrokerAnswer and secondChoice: reference.MatchRiskAnswer / SecondChoice.
func matchBrokerAnswer(item, saved string, live []reference.Option) string {
	return reference.MatchRiskAnswer(item, saved, live)
}
func secondChoice(live []reference.Option) string { return reference.SecondChoice(live) }

// ageBracketFor is CDC's age bracket code for this application's date of birth.
func (s *Server) ageBracketFor(ctx context.Context, tenant, id string) string {
	draft, err := s.st.GetDraft(ctx, tenant, id)
	if err != nil {
		return ""
	}
	raw, _ := s.st.GetPortalFacts(ctx, tenant, id)
	nadra, _ := store.FactsFromJSON(raw)["nadra"].(map[string]any)
	personal, _ := nadra["personal"].(map[string]any)
	return ageBracket(dateOfBirth(draft, personal), time.Now())
}

// savedBrokerAnswers are the person's page 62 answers by CDC item.
func (s *Server) savedBrokerAnswers(ctx context.Context, tenant, id string) map[string]string {
	out := map[string]string{}
	draft, err := s.st.GetDraft(ctx, tenant, id)
	if err != nil {
		return out
	}
	var section struct{ Answers brokerQuestions }
	json.Unmarshal(draft.Sections["broker"], &section)
	raw, _ := json.Marshal(section.Answers)
	var byKey map[string]string
	json.Unmarshal(raw, &byKey)
	for k, v := range byKey {
		if item := brokerItems[k]; item != "" && v != "" {
			out[item] = v
		}
	}
	return out
}
