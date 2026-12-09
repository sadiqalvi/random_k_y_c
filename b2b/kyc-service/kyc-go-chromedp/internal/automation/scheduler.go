// Package automation schedules free-only synthetic repair exercises. It never
// drives a real applicant, changes a live workflow or deploys generated code.
package automation

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/workflow"
	"log"
	"time"
)

type Scheduler struct {
	Store  store.AgentSchedulerStore
	Client repair.Client
}

func (s Scheduler) Validate() error {
	if s.Store == nil || s.Client.Key == "" {
		return errors.New("scheduler store and provider key required")
	}
	return s.Client.CheckFreeOnly()
}

// Tick has no retry/fallback. The durable claim includes a quota reservation and
// RUNNING history before any model request; competing workers get no claim.
func (s Scheduler) Tick(ctx context.Context) error {
	if err := s.Validate(); err != nil {
		return err
	}
	run, err := s.Store.ClaimAgentSchedule(ctx, s.Client.Provider, s.Client.Model)
	if err != nil || run == nil {
		return err
	}
	op, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	base, evidence, verify := Exercise()
	client := s.Client
	client.Observe = func(u repair.Usage) {
		run.HTTPStatus = 200
		run.ResolvedModel = u.Model
		run.InputTokens = u.InputTokens
		run.OutputTokens = u.OutputTokens
		run.TotalTokens = u.TotalTokens
		run.ReportedCostUSD = u.ReportedCostUSD
	}
	patch, diagnosis := client.Diagnose(op, base, evidence)
	version := ""
	run.Status = "FAILED"
	run.ErrorCode = "provider"
	if diagnosis == nil {
		raw, _ := json.Marshal(patch)
		candidate, e := workflow.Candidate(base, evidence, raw, verify)
		if e != nil {
			run.ErrorCode = "invalid_patch"
		} else {
			run.Status = "VERIFIED"
			run.ErrorCode = ""
			version = candidate.Version()
		}
	} else {
		var he *repair.HTTPError
		if errors.As(diagnosis, &he) {
			run.HTTPStatus = he.Status
			if he.Status == 429 {
				run.Status = "QUOTA_BLOCKED"
				run.ErrorCode = "quota"
			}
		}
		if errors.Is(diagnosis, context.Canceled) || errors.Is(diagnosis, context.DeadlineExceeded) {
			run.ErrorCode = "transport"
		}
	}
	end := time.Now().UTC()
	run.FinishedAt = &end
	// Shutdown cancellation must not strand history; bounded cleanup uses a fresh
	// context, while the database lease still fences stale completions.
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	return s.Store.FinishAgentSchedule(finish, *run, version)
}
func (s Scheduler) Run(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			log.Print("agent scheduler: tick failed (no automatic model retry)")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Exercise is a synthetic page transition, not CDC's page map. The independent
// executor knows which control advances, and tests preservation of other rules.
// Its success oracle is not part of the model's structural evidence.
func Exercise() (workflow.Definition, workflow.Evidence, workflow.Verify) {
	base := workflow.Definition{AccountType: "ASN", Rules: []workflow.Rule{
		{ID: "fixture-next", Page: "fixture-start", Selector: "#btn_Next", Success: "fixture-done"},
		{ID: "fixture-consent", Page: "fixture-done", Selector: "#consent", Success: "fixture-end"},
	}}
	e := workflow.Evidence{BaseVersion: base.Version(), RuleID: "fixture-next", ControlIDs: []string{"btn_Cancel", "btn_Proceed"}}
	verify := func(d workflow.Definition) error {
		if d.Validate() != nil || len(d.Rules) != 2 || d.Rules[1] != base.Rules[1] {
			return errors.New("fixture invariant failed")
		}
		// Executing a control produces a state; cancellation and absent controls fail.
		actions := map[string]string{"#btn_Cancel": "fixture-cancelled", "#btn_Proceed": "fixture-done"}
		if actions[d.Rules[0].Selector] != d.Rules[0].Success {
			return errors.New("fixture postcondition failed")
		}
		return nil
	}
	return base, e, verify
}
