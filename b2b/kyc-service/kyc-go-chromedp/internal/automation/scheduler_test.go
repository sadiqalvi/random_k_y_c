package automation

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/workflow"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestScheduledRepairVerificationAndQuota(t *testing.T) {
	for _, tc := range []struct {
		name, selector, want string
		status               int
	}{{"correct", "#btn_Proceed", "VERIFIED", 200}, {"decoy", "#btn_Cancel", "FAILED", 200}, {"unobserved", "#arbitrary", "FAILED", 200}, {"quota", "", "QUOTA_BLOCKED", 429}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemory()
			st.ControlAgentSchedule(ctx, "resume")
			st.ControlAgentSchedule(ctx, "run_now")
			calls := 0
			base, e, _ := Exercise()
			patch, _ := json.Marshal(workflow.Patch{BaseVersion: base.Version(), RuleID: e.RuleID, Selector: tc.selector})
			response, _ := json.Marshal(map[string]any{"model": "free/test:free", "choices": []any{map[string]any{"message": map[string]string{"content": string(patch)}}}, "usage": map[string]any{"total_tokens": 42, "cost": 0}})
			scheduler := Scheduler{Store: st, Client: repair.Client{Provider: "openrouter", Model: "openrouter/free", Key: "test", HTTP: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				calls++
				state, _ := st.AgentSchedule(ctx)
				if state.Active == nil || len(state.Requests) != 1 {
					t.Fatal("request sent before durable reservation")
				}
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(response)))}, nil
			})}}}
			if err := scheduler.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			progress, _ := st.AgentProgress(ctx, time.Now())
			if calls != 1 || progress.Counts[tc.want] != 1 || progress.Runs[0].HTTPStatus != tc.status {
				t.Fatal(calls, progress)
			}
			state, _ := st.AgentSchedule(ctx)
			if (state.VerifiedVersion != "") != (tc.want == "VERIFIED") {
				t.Fatal(state)
			}
			if err := scheduler.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatal("duplicate dispatch")
			}
		})
	}
}
func TestPaidConfigCannotClaimOrSend(t *testing.T) {
	st := store.NewMemory()
	s := Scheduler{Store: st, Client: repair.Client{Provider: "openrouter", Model: "paid/model", Key: "test"}}
	if s.Tick(context.Background()) == nil {
		t.Fatal("paid allowed")
	}
	state, _ := st.AgentSchedule(context.Background())
	if len(state.Requests) != 0 {
		t.Fatal("reserved invalid config")
	}
}

// Explicit opt-in only; never sends a provider request during the normal suite.
func TestLiveFreeScheduler(t *testing.T) {
	if os.Getenv("KYC_LIVE_MODEL_TEST") != "true" {
		t.Skip("explicit live model opt-in required")
	}
	dsn := os.Getenv("KYC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("disposable test database required")
	}
	ctx := context.Background()
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal("test DB unavailable")
	}
	defer st.Close()
	var database string
	if err = st.Pool().QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil || database != "kyc_agent_test" {
		t.Fatal("requires disposable database named kyc_agent_test")
	}
	client := repair.Client{Provider: "gemini", Model: "gemini-3.5-flash-lite", Key: os.Getenv("KYC_GEMINI_API_KEY"), GeminiFreeTierConfirmed: os.Getenv("KYC_GEMINI_FREE_TIER_CONFIRMED") == "true"}
	scheduler := Scheduler{Store: st, Client: client}
	if err = scheduler.Validate(); err != nil {
		t.Fatal("free-only config unavailable")
	}
	if _, err = st.ControlAgentSchedule(ctx, "resume"); err != nil {
		t.Fatal(err)
	}
	defer st.ControlAgentSchedule(context.Background(), "pause")
	if _, err = st.ControlAgentSchedule(ctx, "run_now"); err != nil {
		t.Fatal(err)
	}
	if err = scheduler.Tick(ctx); err != nil {
		t.Fatal("scheduled run failed to persist")
	}
	state, err := st.AgentSchedule(ctx)
	if err != nil || state.Last == nil {
		t.Fatal("missing run history")
	}
	t.Logf("provider=%s status=%s tokens=%d http=%d", state.Last.Provider, state.Last.Status, state.Last.TotalTokens, state.Last.HTTPStatus)
	if state.Last.Status != "VERIFIED" {
		t.Fatal("fixture verification did not pass; no retry attempted")
	}
}
