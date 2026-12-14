package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The silent ops hold (owner, 2026-12-14): a submission whose stop is pyPSX's to fix is
// held (WAITING_PYPSX), never failed, and nothing reaches the partners' error log (D8).

func held(t *testing.T, m *store.Memory, j store.Job) store.OpsHold {
	t.Helper()
	h, err := m.GetOpsHold(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("no hold record: %v", err)
	}
	return h
}

func partnerLog(m *store.Memory, j store.Job) []store.ErrorEntry {
	got, _ := m.ErrorsFor(context.Background(), j.Tenant, j.ApplicationID, time.Time{}, 0)
	return got
}

// b4931fa1, 2026-12-09 (#525): CDC refused the mailing province, a question pyPSX fills.
// Held at once (a retry would fail the same way), the question named on the hold, the team
// nudged, and not a word in the partner's log.
func TestPoolHoldsPyPSXFilledRefusal(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		return Terminal("submission: action required in personal: " + cgp.NewValidationError("52", "Proceed_mobile", []string{"Mailing Address Province must be filled"}).Error())
	})
	var nudged atomic.Int32
	cfg := testConfig()
	cfg.Build = "build-a"
	cfg.OnOpsHold = func(store.Job) { nudged.Add(1) }
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobWaitingPyPSX })
	h := held(t, m, j)
	if h.Fault != opshold.FaultPyPSXField || h.Page != "52" || h.Field != "mailing_province" || h.Build != "build-a" || h.Attempts != 1 {
		t.Fatalf("hold %+v", h)
	}
	if h.Signature != "pypsx_filled_field|52|mailing_province" || h.RetryAt != nil {
		t.Fatalf("signature %q retry %v", h.Signature, h.RetryAt)
	}
	if got := partnerLog(m, j); len(got) != 0 {
		t.Fatalf("the partner's log has the hold: %+v", got)
	}
	if nudged.Load() != 1 {
		t.Fatalf("the team was nudged %d times", nudged.Load())
	}
	events, _ := m.JobEventsSince(context.Background(), time.Time{}, 10)
	if len(events) != 1 || events[0].Outcome != store.OutcomeHeld {
		t.Fatalf("run log %+v", events)
	}
}

// An error errlog cannot name: tried UnclassifiedTries times (D3), then held; its retries
// never reach the partner's log either.
func TestPoolHoldsUnclassifiedAfterThreeTries(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	var tries atomic.Int32
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		tries.Add(1)
		return errors.New("submission: nil map somewhere")
	})
	cfg := testConfig()
	cfg.MaxAttempts = 8
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobWaitingPyPSX })
	if n := tries.Load(); n != opshold.UnclassifiedTries {
		t.Fatalf("tried %d times, want %d", n, opshold.UnclassifiedTries)
	}
	if h := held(t, m, j); h.Fault != opshold.FaultUnclassified {
		t.Fatalf("hold %+v", h)
	}
	if got := partnerLog(m, j); len(got) != 0 {
		t.Fatalf("the partner's log has pyPSX's faults: %+v", got)
	}
}

// A panic runs the same code again: held after the first.
func TestPoolHoldsPanicAtOnce(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	var tries atomic.Int32
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		tries.Add(1)
		var m map[string]int
		m["x"] = 1
		return nil
	})
	cfg := testConfig()
	cfg.MaxAttempts = 8
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobWaitingPyPSX })
	if h := held(t, m, j); h.Fault != opshold.FaultPanic || tries.Load() != 1 {
		t.Fatalf("hold %+v after %d tries", h, tries.Load())
	}
}

// D1: CDC not answering after every try is held with an automatic retry in 30 minutes. The
// retries before it are logged as before (cdc_unavailable, "pyPSX tries again"); the hold not.
func TestPoolHoldsCDCDownWithAutomaticRetry(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		return &cgp.UnavailableError{Msg: "submission: open page 62: CDC did not answer 56/ within 30s"}
	})
	cfg := testConfig()
	cfg.MaxAttempts = 3
	start := time.Now()
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobWaitingPyPSX })
	h := held(t, m, j)
	if h.Fault != opshold.FaultCDCDown || h.RetryAt == nil {
		t.Fatalf("hold %+v", h)
	}
	if d := h.RetryAt.Sub(start); d < 29*time.Minute || d > 31*time.Minute {
		t.Fatalf("next try in %s, want 30 minutes", d)
	}
	got := partnerLog(m, j)
	if len(got) != 2 {
		t.Fatalf("partner log %+v, want the two retries only", got)
	}
	for _, e := range got {
		if e.Kind != errlog.CDCDown || e.Outcome != store.OutcomeRetry {
			t.Fatalf("partner log %+v", got)
		}
	}
}

// What the person must fix is never held: a document CDC wants, an answer of theirs CDC
// refused. They fail to the person as before.
func TestPoolPersonStopsStillFail(t *testing.T) {
	for _, reason := range []string{
		"submission: action required in documents: CDC requires CNIC Back",
		"submission: action required in personal: " + cgp.NewValidationError("52", "Proceed_mobile", []string{"Mailing Address City must be filled"}).Error(),
	} {
		m := store.NewMemory()
		j := seed(t, m, opshold.SubmissionStep)
		reg := NewRegistry()
		reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error { return Terminal(reason) })
		runUntil(t, New(m, reg, testConfig(), nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobFailed })
		if _, err := m.GetOpsHold(context.Background(), j.ID); err == nil {
			t.Fatalf("%q was held", reason)
		}
	}
}

// Only the submission is ever held: another step's fault goes on as before.
func TestPoolOtherStepsNeverHeld(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "personal")
	reg := NewRegistry()
	reg.Register("personal", func(ctx context.Context, job store.Job) error { return errors.New("boom") })
	runUntil(t, New(m, reg, testConfig(), nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobFailed })
	if _, err := m.GetOpsHold(context.Background(), j.ID); err == nil {
		t.Fatal("a personal step was held")
	}
}

// KYC_OPS_HOLD=off: the emergency switch puts the old behaviour back.
func TestPoolOpsHoldOffFailsAsBefore(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		return Terminal("submission: action required in personal: " + cgp.NewValidationError("52", "Proceed_mobile", []string{"Mailing Address Province must be filled"}).Error())
	})
	cfg := testConfig()
	cfg.OpsHold = false
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobFailed })
	if got := partnerLog(m, j); len(got) != 1 || got[0].Kind != errlog.PyPSXFault {
		t.Fatalf("partner log %+v", got)
	}
}

// D6, guardrail 1: a paused lane claims nothing; the hook is asked with the lane's steps.
func TestPoolPausedClaimsNothing(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	var ran atomic.Int32
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error { ran.Add(1); return nil })
	var asked atomic.Value
	cfg := testConfig()
	cfg.Steps = []string{opshold.SubmissionStep}
	cfg.Paused = func(_ context.Context, steps []string) bool { asked.Store(steps); return true }
	p := New(m, reg, cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	p.Run(ctx)
	if ran.Load() != 0 || jobStatus(m, j.Tenant, j.ApplicationID, j.ID) != store.JobPending {
		t.Fatal("a paused lane claimed a job")
	}
	if steps, _ := asked.Load().([]string); len(steps) != 1 || steps[0] != opshold.SubmissionStep {
		t.Fatalf("Paused was asked with %v", steps)
	}
}

// A worker that dies during a submission on every try: the reaper holds it after
// UnclassifiedTries, instead of re-queueing it for ever.
func TestReaperHoldsSubmissionInterruptedThreeTimes(t *testing.T) {
	m := store.NewMemory()
	now := time.Now()
	m.SetClock(func() time.Time { return now })
	j := seed(t, m, opshold.SubmissionStep)
	ctx := context.Background()
	for i := 0; i < opshold.UnclassifiedTries; i++ {
		if c, _ := m.ClaimJobFor(ctx, "dead-worker", nil); c == nil {
			t.Fatal("no claim")
		}
		now = now.Add(time.Minute)
		if i < opshold.UnclassifiedTries-1 {
			if n, _ := m.RecoverStaleJobs(ctx, 30*time.Second); n != 1 {
				t.Fatal("not reaped")
			}
		}
	}
	cfg := testConfig()
	cfg.HoldStaleTries = opshold.UnclassifiedTries
	cfg.StaleAfter = 30 * time.Second
	var nudged atomic.Int32
	cfg.OnOpsHold = func(store.Job) { nudged.Add(1) }
	New(m, NewRegistry(), cfg, nil).holdStale(ctx)
	if got := jobStatus(m, j.Tenant, j.ApplicationID, j.ID); got != store.JobWaitingPyPSX {
		t.Fatalf("status %s", got)
	}
	if h := held(t, m, j); h.Fault != opshold.FaultInterrupted || nudged.Load() != 1 {
		t.Fatalf("hold %+v nudged %d", h, nudged.Load())
	}
}

// With the switch off, a stop the submission marks for the team fails at once, as the
// "action required" it replaced did: it is final, never retried.
func TestPoolOpsHoldOffHoldErrorIsFinal(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, opshold.SubmissionStep)
	reg := NewRegistry()
	var tries atomic.Int32
	reg.Register(opshold.SubmissionStep, func(ctx context.Context, job store.Job) error {
		tries.Add(1)
		return &opshold.HoldError{Fault: opshold.FaultInternal, Section: "asset_class", Reason: "submission: held for pyPSX in asset_class: x"}
	})
	cfg := testConfig()
	cfg.OpsHold = false
	cfg.MaxAttempts = 8
	runUntil(t, New(m, reg, cfg, nil), func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobFailed })
	if n := tries.Load(); n != 1 {
		t.Fatalf("tried %d times", n)
	}
}
