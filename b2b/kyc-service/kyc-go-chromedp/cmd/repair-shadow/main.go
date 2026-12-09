// repair-shadow runs one free-only synthetic diagnosis and records safe telemetry.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/workflow"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func run() error {
	provider := flag.String("provider", "gemini", "gemini or openrouter")
	model := flag.String("model", "", "free-only model ID")
	input := flag.String("input", "", "synthetic fixture JSON")
	report := flag.String("report", "", "write safe agent-run JSON to this local path")
	publish := flag.Bool("publish", false, "publish safe telemetry to configured KYC service")
	flag.Parse()
	raw, err := os.ReadFile(*input)
	if err != nil {
		return errors.New("could not read input fixture")
	}
	var fixture struct {
		Definition workflow.Definition `json:"definition"`
		Evidence   workflow.Evidence   `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return errors.New("invalid input fixture")
	}
	key := os.Getenv("KYC_GEMINI_API_KEY")
	if *provider == "openrouter" {
		key = os.Getenv("KYC_OPENROUTER_API_KEY")
	}
	run := store.AgentRun{ID: store.NewID(), Provider: *provider, RequestedModel: *model, Scope: "synthetic", StartedAt: time.Now().UTC(), Status: "RUNNING"}
	// Publishing must work before spending even a free request. The initial row
	// makes a running diagnosis visible; final save updates that same row once.
	if *publish {
		if err := publishRun(run); err != nil {
			return err
		}
	}
	var usage repair.Usage
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client := repair.Client{Observe: func(u repair.Usage) { usage = u }, Provider: *provider, Model: *model, Key: key, GeminiFreeTierConfirmed: os.Getenv("KYC_GEMINI_FREE_TIER_CONFIRMED") == "true"}
	p, err := client.Diagnose(ctx, fixture.Definition, fixture.Evidence)
	run.Status = "CANDIDATE"
	if err == nil {
		raw, _ = json.Marshal(p)
		_, err = workflow.Propose(fixture.Definition, fixture.Evidence, raw)
		if err != nil {
			run.ErrorCode = "invalid_patch"
		}
	}
	if err != nil {
		run.Status = "FAILED"
		if run.ErrorCode == "" {
			run.ErrorCode = "provider"
		}
		var he *repair.HTTPError
		if errors.As(err, &he) {
			run.HTTPStatus = he.Status
		}
		if errors.As(err, &he) && he.Status == 429 {
			run.Status = "QUOTA_BLOCKED"
			run.ErrorCode = "quota"
		}
		if strings.HasPrefix(err.Error(), "free-only policy:") {
			run.Status = "POLICY_BLOCKED"
			run.ErrorCode = "policy"
		}
	}
	end := time.Now().UTC()
	run.FinishedAt = &end
	run.ResolvedModel = usage.Model
	run.InputTokens = usage.InputTokens
	run.OutputTokens = usage.OutputTokens
	run.TotalTokens = usage.TotalTokens
	run.ReportedCostUSD = usage.ReportedCostUSD
	if *report != "" {
		raw, _ = json.MarshalIndent(run, "", "  ")
		if e := os.WriteFile(*report, append(raw, '\n'), 0600); e != nil {
			return errors.New("could not save local agent report")
		}
	}
	if *publish {
		if e := publishRun(run); e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "unverified_candidate", "patch": p, "usage": usage, "run_id": run.ID})
}
func publishRun(run store.AgentRun) error {
	base := strings.TrimRight(os.Getenv("KYC_API_URL"), "/")
	token := os.Getenv("KYC_INTERNAL_TOKEN")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || token == "" {
		return errors.New("report publishing needs KYC_API_URL and KYC_INTERNAL_TOKEN")
	}
	raw, _ := json.Marshal(run)
	// Reporting must finish inside the Broker API KYC client's 15s budget;
	// 10s bounds a stalled collector (internal/kyc/client.go, 2026-10-22).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/internal/kyc/agent-runs", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", token)
	c := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return errors.New("could not publish agent report")
	}
	defer res.Body.Close()
	if res.StatusCode != 201 {
		return fmt.Errorf("agent report publish returned HTTP %d", res.StatusCode)
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
