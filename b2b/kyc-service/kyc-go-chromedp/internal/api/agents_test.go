package api

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentProgressRequiresInternalToken(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	req := httptest.NewRequest("GET", "/v1/internal/kyc/agents/progress", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	rec = do(t, h, "GET", "/v1/internal/kyc/agents/progress", "", "good", "s3cret")
	if rec.Code != 401 {
		t.Fatal("partner key reached global telemetry")
	}
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/agents/progress?date=invalid")
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	at := time.Date(2026, 10, 22, 1, 0, 0, 0, time.UTC)
	end := at.Add(time.Second)
	_ = st.SaveAgentRun(context.Background(), store.AgentRun{ID: store.NewID(), Provider: "openrouter", RequestedModel: "openrouter/free", Status: "QUOTA_BLOCKED", ErrorCode: "quota", Scope: "synthetic", StartedAt: at, FinishedAt: &end})
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/agents/progress?date=2026-10-22")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"QUOTA_BLOCKED":1`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestRecordAgentRunThenReadProgress(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	at := time.Date(2026, 10, 22, 1, 0, 0, 0, time.UTC)
	end := at.Add(time.Second)
	run := store.AgentRun{ID: store.NewID(), Provider: "gemini", RequestedModel: "gemini-3.5-flash-lite", ResolvedModel: "gemini-3.5-flash-lite", Status: "CANDIDATE", Scope: "synthetic", StartedAt: at, FinishedAt: &end, TotalTokens: 284}
	raw, _ := json.Marshal(run)
	req := httptest.NewRequest("POST", "/v1/internal/kyc/agent-runs", strings.NewReader(string(raw)))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/agents/progress?date=2026-10-22")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total_tokens":284`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestScheduleControlsInternalOnly(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	for _, method := range []string{"GET", "POST"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/v1/internal/kyc/agents/schedule", strings.NewReader(`{"action":"resume"}`)))
		if rec.Code != 401 {
			t.Fatal(rec.Code)
		}
	}
	request := func(body string) int {
		req := httptest.NewRequest("POST", "/v1/internal/kyc/agents/schedule", strings.NewReader(body))
		req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := request(`{"action":"run_now"}`); code != 409 {
		t.Fatal(code)
	}
	if code := request(`{"action":"resume"}`); code != 200 {
		t.Fatal(code)
	}
	if code := request(`{"action":"activate"}`); code != 422 {
		t.Fatal(code)
	}
	if code := request(`{"action":"run_now"}`); code != 200 {
		t.Fatal(code)
	}
}
