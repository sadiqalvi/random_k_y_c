package reference

import (
	"strings"
	"time"
)

// Page 62's risk questions are not asked (owner, 2026-10-29): the age bracket
// follows the date of birth and every other question takes CDC's second choice,
// unless an answer was saved. Shared by the API (hosted broker action) and the
// worker (the submit, which since 2026-10-30 fills page 62 itself).

// RiskItemByKey maps the form's broker answer keys to CDC's page 62 items.
var RiskItemByKey = map[string]string{
	"AgeBracket": "P62_AGE_BRACKET", "TimeHorizon": "P62_TIME_HORIZON_INVESTMENT", "RiskAppetite": "P62_RISK_APPETITE",
	"PrimaryObjective": "P62_PRIMARY_OBJECTIVE_INVESTMENT", "IncomeProportion": "P62_MONTHLY_INCOME_PROPORTION",
	"Experience": "P62_EXPERIENCE_MATTERS_INVESTMENT", "InvestmentAmount": "P62_INVESTMENT_AMOUNT", "InvestmentBasedOn": "P62_YOUR_INVESTMENT_BASED_ON",
}

// AgeBracket is CDC's page 62 code for an age (18-30 "5" ... above 60 "1"),
// from a date of birth as DD/MM/YYYY or YYYY-MM-DD; "" when unknown or under 18.
func AgeBracket(dob string, now time.Time) string {
	t, err := time.Parse("02/01/2006", strings.TrimSpace(dob))
	if err != nil {
		if t, err = time.Parse("2006-01-02", strings.TrimSpace(dob)); err != nil {
			return ""
		}
	}
	age := now.Year() - t.Year()
	if now.YearDay() < t.YearDay() {
		age--
	}
	switch {
	case age < 18:
		return ""
	case age <= 30:
		return "5"
	case age <= 40:
		return "4"
	case age <= 50:
		return "3"
	case age <= 60:
		return "2"
	}
	return "1"
}

// MatchRiskAnswer finds CDC's live choice for a saved answer: same code, else
// the same label (two of the eight lists were captured by label only).
func MatchRiskAnswer(item, saved string, live []Option) string {
	if saved == "" {
		return ""
	}
	for _, o := range live {
		if o.Value == saved {
			return o.Value
		}
	}
	label := saved
	if opts, ok := ItemOptions(item); ok {
		for _, o := range opts {
			if o.Value == saved {
				label = o.Label
			}
		}
	}
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	for _, o := range live {
		if norm(o.Label) == norm(label) || norm(o.Label) == norm(saved) {
			return o.Value
		}
	}
	return ""
}

// SecondChoice is CDC's second choice for a question (its own order, the empty
// "Select" left out); the only one if there is just one.
func SecondChoice(live []Option) string {
	real := []string{}
	for _, o := range live {
		if strings.TrimSpace(o.Value) != "" {
			real = append(real, o.Value)
		}
	}
	switch {
	case len(real) >= 2:
		return real[1]
	case len(real) == 1:
		return real[0]
	}
	return ""
}
