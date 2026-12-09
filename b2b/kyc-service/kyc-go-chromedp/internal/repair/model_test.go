package repair

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/workflow"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestModelAdapters(t *testing.T) {
	d := workflow.Definition{AccountType: "ASN", Rules: []workflow.Rule{{ID: "personal-next", Page: "personal", Selector: "#Next", Success: "profession"}}}
	e := workflow.Evidence{BaseVersion: d.Version(), RuleID: "personal-next", ControlIDs: []string{"Proceed"}}
	for _, provider := range []string{"gemini", "openrouter"} {
		t.Run(provider, func(t *testing.T) {
			patch, _ := json.Marshal(workflow.Patch{BaseVersion: d.Version(), RuleID: e.RuleID, Selector: "#Proceed"})
			c := Client{Provider: provider, Model: map[string]string{"gemini": "gemini-2.5-flash", "openrouter": "openrouter/free"}[provider], GeminiFreeTierConfirmed: true, Key: "test-secret", HTTP: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "test-secret") {
					t.Fatal("key in prompt")
				}
				if provider == "openrouter" {
					var request map[string]any
					_ = json.Unmarshal(body, &request)
					route := request["provider"].(map[string]any)
					price := route["max_price"].(map[string]any)
					if route["allow_fallbacks"] != false || route["data_collection"] != "deny" || price["prompt"] != float64(0) || price["completion"] != float64(0) || request["model"] != "openrouter/free" {
						t.Fatal("paid fallback or pricing guard absent")
					}
				}
				var response any
				if provider == "gemini" {
					response = map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]string{"text": string(patch)}}}}}}
				} else {
					response = map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(patch)}}}}
				}
				raw, _ := json.Marshal(response)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})}}
			p, err := c.Diagnose(context.Background(), d, e)
			if err != nil || p.Selector != "#Proceed" {
				t.Fatalf("%+v %v", p, err)
			}
		})
	}
}

func TestFreeOnlyBlocksBeforeNetwork(t *testing.T) {
	for _, c := range []Client{{Provider: "openrouter", Model: "deepseek/deepseek-r1"}, {Provider: "gemini", Model: "gemini-2.5-flash"}, {Provider: "gemini", Model: "gemini-pro", GeminiFreeTierConfirmed: true}} {
		if c.CheckFreeOnly() == nil {
			t.Fatalf("allowed paid or unconfirmed configuration: %s", c.Model)
		}
	}
}

func TestQuotaStopsWithoutRetry(t *testing.T) {
	d := workflow.Definition{AccountType: "ASN", Rules: []workflow.Rule{{ID: "next", Page: "personal", Selector: "#Next", Success: "profession"}}}
	calls := 0
	c := Client{Provider: "openrouter", Model: "openrouter/free", Key: "fake", HTTP: &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader("private provider body"))}, nil
	})}}
	_, err := c.Diagnose(context.Background(), d, workflow.Evidence{BaseVersion: d.Version(), RuleID: "next", ControlIDs: []string{"Proceed"}})
	if calls != 1 || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

// DeepSeek thinks at "high" unless told otherwise and bills it as output; on
// 2026-10-30 that spent every token and answered nothing. Thinking is off by
// default, and a cut-off answer says why.
func TestDeepSeekThinkingOffByDefault(t *testing.T) {
	d := workflow.Definition{AccountType: "ASN", Rules: []workflow.Rule{{ID: "personal-next", Page: "personal", Selector: "#Next", Success: "profession"}}}
	e := workflow.Evidence{BaseVersion: d.Version(), RuleID: "personal-next", ControlIDs: []string{"Proceed"}}
	patch, _ := json.Marshal(workflow.Patch{BaseVersion: d.Version(), RuleID: e.RuleID, Selector: "#Proceed"})
	for _, tc := range []struct {
		thinking, finish, content string
		check                     func(map[string]any) bool
		ok                        bool
	}{
		{"", "stop", string(patch), func(r map[string]any) bool { th, _ := r["thinking"].(map[string]any); return th["type"] == "disabled" && r["reasoning_effort"] == nil }, true},
		{"low", "stop", string(patch), func(r map[string]any) bool { return r["reasoning_effort"] == "low" && r["max_tokens"] == float64(16384) && r["thinking"] == nil }, true},
		{"low", "length", "", func(map[string]any) bool { return true }, false},
	} {
		var sent map[string]any
		c := Client{Provider: "deepseek", Model: "deepseek-flash", DeepSeekPaidApproved: true, DeepSeekThinking: tc.thinking, Key: "k", HTTP: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &sent)
			raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": tc.content}, "finish_reason": tc.finish}}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
		})}}
		_, err := c.Diagnose(context.Background(), d, e)
		if (err == nil) != tc.ok || !tc.check(sent) {
			t.Fatalf("thinking %q: err %v, request %v", tc.thinking, err, sent)
		}
		if !tc.ok && !strings.Contains(err.Error(), "thinking") {
			t.Fatalf("cut-off answer not explained: %v", err)
		}
	}
	if _, err := (Client{Provider: "deepseek", Model: "deepseek-flash", DeepSeekPaidApproved: true, DeepSeekThinking: "max", Key: "k"}).Diagnose(context.Background(), d, e); err == nil {
		t.Fatal("unknown thinking level accepted")
	}
}
