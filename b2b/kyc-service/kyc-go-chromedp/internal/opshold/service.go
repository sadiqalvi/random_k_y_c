package opshold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Service is what pyPSX's team does with held submissions: cmd/ops-hold and the internal
// routes (/v1/internal/kyc/ops/*) both call it, so the CLI and a later admin page cannot
// disagree. Every change is written to the ops audit with the operator's name and note.
type Service struct {
	Store store.Store
	Now   func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Errors a caller can tell apart (the route answers 404 or 409 with PYPSX-2303).
var (
	ErrNotHeld        = errors.New("this job is not held for pyPSX (it may have been replayed or released already)")
	ErrReplayPending  = errors.New("a replay of this job is already on its way")
	ErrSameBuild      = errors.New("the worker runs the build this job was held on: say why a replay would pass now (--same-build) or deploy the fix first")
	ErrBreakerTripped = errors.New("the submission lane is paused by the breaker: clear it once the fix is live (breaker-clear), then replay")
	ErrWho            = errors.New("say who you are (--by) and why (--why): both go to the audit")
)

// View is a held job as the team reads it: the error text masked, the age spelled out.
type View struct {
	store.OpsHold
	AgeSeconds int64  `json:"age_seconds"`
	Age        string `json:"age"`
	Coalesced  bool   `json:"coalesced,omitempty"` // its email was folded into the breaker's
}

func (s Service) view(h store.OpsHold, alerts *alertState) View {
	h.Reason = Mask(h.Reason)
	h.ReplayNote = Mask(h.ReplayNote)
	age := s.now().Sub(h.HeldAt)
	v := View{OpsHold: h, AgeSeconds: int64(age.Seconds()), Age: age.Round(time.Minute).String()}
	if alerts != nil && alerts.Jobs[h.JobID] != nil {
		v.Coalesced = alerts.Jobs[h.JobID].Coalesced
	}
	return v
}

// List lists every submission held now, oldest first.
func (s Service) List(ctx context.Context) ([]View, error) {
	hs, err := holds(s.Store)
	if err != nil {
		return nil, err
	}
	list, err := hs.ListOpsHolds(ctx)
	if err != nil {
		return nil, err
	}
	alerts, _ := read[alertState](ctx, s.Store, keyAlerts)
	out := make([]View, 0, len(list))
	for _, h := range list {
		out = append(out, s.view(h, &alerts))
	}
	return out, nil
}

// Show is one job that was ever held, with its audit.
func (s Service) Show(ctx context.Context, jobID string) (View, []store.OpsAudit, error) {
	hs, err := holds(s.Store)
	if err != nil {
		return View{}, nil, err
	}
	h, err := hs.GetOpsHold(ctx, jobID)
	if err != nil {
		return View{}, nil, err
	}
	audit, err := hs.ListOpsAudit(ctx, jobID, 200)
	alerts, _ := read[alertState](ctx, s.Store, keyAlerts)
	for i := range audit {
		audit[i].Note = Mask(audit[i].Note)
	}
	return s.view(h, &alerts), audit, err
}

// ReplayResult says what a replay asked for started.
type ReplayResult struct {
	JobID      string `json:"job_id"`
	CheckJobID string `json:"check_job_id"`
}

// Replay asks for a held job to be sent again once its cause is fixed. It queues the read of
// CDC's home first (D9, a status_scan job, ops_replay_check) and records the request; the
// worker's Loop finishes it: CDC already shows it sent to its broker, the job is completed
// and nothing is sent; else a continuation job runs the whole submission, whose first step
// reads home again and never submits twice (steps.Submission), with page 62's Submit_Update
// still protected (E5). sameBuild must be true, with a reason in why, to replay on the
// build the job was held on.
func (s Service) Replay(ctx context.Context, jobID, by, why string, sameBuild bool) (ReplayResult, error) {
	by, why = strings.TrimSpace(by), strings.TrimSpace(why)
	if by == "" || why == "" {
		return ReplayResult{}, ErrWho
	}
	hs, err := holds(s.Store)
	if err != nil {
		return ReplayResult{}, err
	}
	h, err := hs.GetOpsHold(ctx, jobID)
	if err != nil {
		return ReplayResult{}, err
	}
	if h.Status != store.JobWaitingPyPSX {
		return ReplayResult{}, ErrNotHeld
	}
	if h.ReplayRequestedAt != nil {
		return ReplayResult{}, ErrReplayPending
	}
	if b, err := Breaker(ctx, s.Store); err == nil && b.Tripped {
		return ReplayResult{}, ErrBreakerTripped
	}
	w, _ := Worker(ctx, s.Store)
	if !sameBuild && h.Build != "" && h.Build == w.Build {
		return ReplayResult{}, ErrSameBuild
	}
	check, err := s.Store.EnqueueJob(ctx, store.Job{Tenant: h.Tenant, ApplicationID: h.ApplicationID, Step: StatusScanStep,
		Payload: []byte(`{"sub_step":"` + ReplayCheckSubStep + `"}`)})
	if err != nil {
		return ReplayResult{}, err
	}
	ok, err := hs.RequestOpsReplay(ctx, jobID, by, why, check.ID)
	if err != nil {
		return ReplayResult{}, err
	}
	if !ok {
		return ReplayResult{}, ErrNotHeld
	}
	note := why
	if sameBuild && h.Build == w.Build {
		note = "same build " + h.Build + ": " + why
	}
	_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: by, Action: "replay_requested", JobID: jobID, ApplicationID: h.ApplicationID,
		Tenant: h.Tenant, Fault: h.Fault, Build: w.Build, Note: note + " (CDC's home read first: job " + check.ID + ")"})
	return ReplayResult{JobID: jobID, CheckJobID: check.ID}, nil
}

// ReplaySignature replays every job held now with signature (after one fix). It stops at
// the first refusal that is not "this one is not held any more".
func (s Service) ReplaySignature(ctx context.Context, signature, by, why string, sameBuild bool) ([]ReplayResult, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []ReplayResult
	for _, h := range list {
		if h.Signature != signature || h.ReplayRequestedAt != nil {
			continue
		}
		r, err := s.Replay(ctx, h.JobID, by, why, sameBuild)
		if errors.Is(err, ErrNotHeld) {
			continue
		}
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Release hands a held job back to the person as the failure it would have been without the
// hold (a team decision, never automatic, D7): the job fails, the application shows
// "action required" in the section, the partners' log gets its entry, and the person's
// page asks them to submit again. Used when the cause turns out to be the person's after all.
func (s Service) Release(ctx context.Context, jobID, by, why string) error {
	by, why = strings.TrimSpace(by), strings.TrimSpace(why)
	if by == "" || why == "" {
		return ErrWho
	}
	hs, err := holds(s.Store)
	if err != nil {
		return err
	}
	h, err := hs.GetOpsHold(ctx, jobID)
	if err != nil {
		return err
	}
	if h.Status != store.JobWaitingPyPSX {
		return ErrNotHeld
	}
	res := map[string]any{}
	_ = json.Unmarshal([]byte(h.Result), &res)
	section, _ := res["section"].(string)
	if section == "" {
		section = "submit"
	}
	delete(res, "held_for_ops")
	delete(res, "fault")
	res["ok"], res["sub_step"], res["action_required"], res["section"] = false, SubmissionStep, true, section
	msgs := []string{}
	if probs, ok := res["problems"].([]any); ok {
		for _, p := range probs {
			if m, ok := p.(map[string]any); ok {
				if t, _ := m["message"].(string); t != "" {
					msgs = append(msgs, t)
				}
			}
		}
	}
	if len(msgs) == 0 {
		msgs = []string{"the application was not sent to CDC"}
		res["problems"] = []map[string]string{{"section": section, "message": msgs[0]}}
	}
	b, _ := json.Marshal(res)
	reason := "submission: action required in " + section + ": " + strings.Join(msgs, "; ")
	ok, err := hs.ReleaseOpsHold(ctx, jobID, string(b), reason)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotHeld
	}
	_ = s.Store.UpdateProgress(ctx, h.Tenant, h.ApplicationID, "submission:action_required:"+section)
	_ = s.Store.SetLastError(ctx, h.Tenant, h.ApplicationID, "action required in "+section+": "+strings.Join(msgs, "; "))
	if el, ok := s.Store.(store.ErrorLog); ok {
		kind := errlog.PyPSXFault
		if h.Fault == FaultCDCDown {
			kind = errlog.CDCDown
		}
		_ = el.RecordErrors(ctx, []store.ErrorEntry{{At: s.now().UTC(), Tenant: h.Tenant, ApplicationID: h.ApplicationID, Source: errlog.SourceStep,
			Kind: kind, Category: errlog.StepCategory(SubmissionStep, ""), Field: h.Field, Step: SubmissionStep, JobID: jobID, Outcome: store.OutcomeFailed}})
	}
	return hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: by, Action: "released_to_person", JobID: jobID, ApplicationID: h.ApplicationID,
		Tenant: h.Tenant, Fault: h.Fault, Note: why})
}

// ClearBreaker lets the submission lane claim again, once the cause is fixed. Holds counted
// before the clear never trip it again.
func (s Service) ClearBreaker(ctx context.Context, by, why string) (BreakerState, error) {
	by, why = strings.TrimSpace(by), strings.TrimSpace(why)
	if by == "" || why == "" {
		return BreakerState{}, ErrWho
	}
	var out BreakerState
	err := update(ctx, s.Store, keyBreaker, func(b *BreakerState) error {
		if !b.Tripped {
			return fmt.Errorf("the breaker is not tripped")
		}
		t := s.now().UTC()
		b.Tripped, b.ClearedAt, b.ClearedBy, b.ClearNote = false, &t, by, why
		out = *b
		return nil
	})
	if err != nil {
		return BreakerState{}, err
	}
	if hs, e := holds(s.Store); e == nil {
		_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: by, Action: "breaker_cleared", Fault: out.Signature, Note: why})
	}
	return out, nil
}
