package repair

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"os"
	"testing"
	"time"
)

func mutationCases() ([]ChangeCase, map[string]string) {
	present := ChangeState{Present: true}
	required := ChangeState{Present: true, Required: true}
	locked := required
	locked.Readonly = true
	return []ChangeCase{
		{ID: "optional_empty", Kind: "field", Before: present, After: present, MappingKnown: true},
		{ID: "required_empty", Kind: "field", Before: present, After: required, MappingKnown: true},
		{ID: "locked_empty", Kind: "field", Before: present, After: locked, MappingKnown: true},
		{ID: "question_added", Kind: "question", After: required, MappingKnown: true},
		{ID: "question_removed", Kind: "question", Before: required, MappingKnown: true},
		{ID: "document_added", Kind: "document", After: required, MappingKnown: false},
		{ID: "document_removed", Kind: "document", Before: required, MappingKnown: true},
		{ID: "second_otp", Kind: "otp", After: required, MappingKnown: true},
		{ID: "login_control_renamed", Kind: "field", Before: present, After: present, MappingKnown: true, ControlRenamed: true},
	}, map[string]string{"optional_empty": "no_change", "required_empty": "user_input_required", "locked_empty": "operator_review", "question_added": "user_input_required", "question_removed": "no_change", "document_added": "operator_review", "document_removed": "no_change", "second_otp": "user_input_required", "login_control_renamed": "selector_repair"}
}
func TestAssessmentRejectsPaidModelAndDuplicateCaseIDs(t *testing.T) {
	c := Client{Provider: "openrouter", Model: "paid/model", Key: "test"}
	cases, _ := mutationCases()
	if _, e := c.AssessChanges(context.Background(), cases); e == nil {
		t.Fatal("paid model allowed")
	}
	cases[1].ID = cases[0].ID
	if _, e := c.AssessChanges(context.Background(), cases); e == nil {
		t.Fatal("duplicate ID accepted")
	}
}
func TestLiveFreeChangeAssessment(t *testing.T) {
	if os.Getenv("KYC_LIVE_CHANGE_TEST") != "true" {
		t.Skip("explicit free-model evaluation opt-in required")
	}
	cases, want := mutationCases()
	run := store.AgentRun{ID: store.NewID(), Provider: "gemini", RequestedModel: "gemini-3.5-flash-lite", Scope: "synthetic", Status: "RUNNING", StartedAt: time.Now().UTC()}
	c := Client{Provider: run.Provider, Model: run.RequestedModel, Key: os.Getenv("KYC_GEMINI_API_KEY"), GeminiFreeTierConfirmed: os.Getenv("KYC_GEMINI_FREE_TIER_CONFIRMED") == "true", Observe: func(u Usage) {
		run.HTTPStatus = 200
		run.ResolvedModel = u.Model
		run.TotalTokens = u.TotalTokens
		run.InputTokens = u.InputTokens
		run.OutputTokens = u.OutputTokens
		run.ReportedCostUSD = u.ReportedCostUSD
	}}
	decisions, err := c.AssessChanges(context.Background(), cases)
	run.Status = "FAILED"
	run.ErrorCode = "provider"
	end := time.Now().UTC()
	run.FinishedAt = &end
	passed := err == nil
	for _, d := range decisions {
		t.Logf("%s -> %s", d.ID, d.Action)
		if want[d.ID] != d.Action {
			passed = false
			t.Errorf("%s expected %s", d.ID, want[d.ID])
		}
	}
	if passed {
		run.Status = "VERIFIED"
		run.ErrorCode = ""
	}
	if path := os.Getenv("KYC_CHANGE_REPORT"); path != "" {
		raw, _ := json.MarshalIndent(struct {
			Run       store.AgentRun   `json:"run"`
			Decisions []ChangeDecision `json:"decisions"`
		}{run, decisions}, "", "  ")
		if e := os.WriteFile(path, raw, 0600); e != nil {
			t.Fatal("safe report failed")
		}
	}
	t.Logf("provider=%s status=%s tokens=%d http=%d", run.Provider, run.Status, run.TotalTokens, run.HTTPStatus)
	if err != nil {
		t.Fatal("model assessment failed; no retry attempted")
	}
	if !passed {
		t.Fatal("assessment mismatch; no activation")
	}
}
