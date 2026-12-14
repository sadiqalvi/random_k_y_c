package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func testConfig() Config {
	c := DefaultConfig()
	c.Concurrency = 2
	c.PollInterval = 10 * time.Millisecond
	c.ReaperInterval = 20 * time.Millisecond
	c.StaleAfter = 30 * time.Millisecond
	c.HeartbeatInterval = 10 * time.Millisecond
	c.ClaimHeartbeat = 0 // tests drive TouchClaimedJob explicitly when needed
	c.JobTimeout = 0
	c.BaseBackoff = 10 * time.Millisecond
	c.MaxBackoff = 40 * time.Millisecond
	c.MaxAttempts = 3
	c.Logger = log.New(io.Discard, "", 0)
	return c
}

func seed(t *testing.T, m *store.Memory, step string) store.Job {
	t.Helper()
	a, _ := m.CreateApplication(context.Background(), store.Application{Tenant: "t1", CNIC: "4210100000011"})
	j, _ := m.EnqueueJob(context.Background(), store.Job{ApplicationID: a.ID, Tenant: "t1", Step: step})
	return j
}

// runUntil runs the pool until cond() or a timeout, then cancels.
func runUntil(t *testing.T, p *Pool, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); p.Run(ctx) }()
	deadline := time.After(3 * time.Second)
	for {
		if cond() {
			break
		}
		select {
		case <-deadline:
			cancel()
			wg.Wait()
			t.Fatal("condition not met before timeout")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	wg.Wait()
}

func jobStatus(m *store.Memory, tenant, appID, id string) string {
	jobs, _ := m.ListJobs(context.Background(), tenant, appID)
	for _, j := range jobs {
		if j.ID == id {
			return j.Status
		}
	}
	return ""
}

func TestPool_HandlerSuccess(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "ok")
	var ran int32
	reg := NewRegistry()
	reg.Register("ok", func(ctx context.Context, job store.Job) error {
		atomic.AddInt32(&ran, 1)
		return nil
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobCompleted })
	if atomic.LoadInt32(&ran) != 1 {
		t.Fatalf("handler ran %d times, want 1", ran)
	}
}

func TestPool_UnknownStepIsTerminal(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "mystery")
	p := New(m, NewRegistry(), testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
}

func TestPool_TerminalErrorNotRetried(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "reject")
	var calls int32
	reg := NewRegistry()
	reg.Register("reject", func(ctx context.Context, job store.Job) error {
		atomic.AddInt32(&calls, 1)
		return Terminal("CGP rejected")
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	if c := atomic.LoadInt32(&calls); c != 1 {
		t.Fatalf("terminal handler called %d times, want 1 (no retry)", c)
	}
}

func TestPool_RetryThenDeadLetter(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "flaky")
	var calls int32
	reg := NewRegistry()
	reg.Register("flaky", func(ctx context.Context, job store.Job) error {
		atomic.AddInt32(&calls, 1)
		return errors.New("transient boom") // never a TerminalError
	})
	cfg := testConfig() // MaxAttempts=3
	p := New(m, reg, cfg, nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	// Attempts increments on each claim; with MaxAttempts=3 it dead-letters when
	// attempts reaches 3, so the handler runs 3 times.
	if c := atomic.LoadInt32(&calls); c != 3 {
		t.Fatalf("flaky handler called %d times, want 3 before DLQ", c)
	}
}

func TestPool_PrepareInjectsPayload(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "needs-prep")
	var seen string
	reg := NewRegistry()
	reg.Register("needs-prep", func(ctx context.Context, job store.Job) error {
		seen = string(job.Payload)
		return nil
	})
	p := New(m, reg, testConfig(), nil)
	p.Prepare = func(_ context.Context, job store.Job) (store.Job, error) {
		job.Payload = []byte(`{"password":"from-vault"}`)
		return job, nil
	}
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobCompleted })
	if seen != `{"password":"from-vault"}` {
		t.Fatalf("handler saw %q, want the prepared payload", seen)
	}
}

func TestPool_PrepareTerminalErrorDeadLetters(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "ok")
	var ran int32
	reg := NewRegistry()
	reg.Register("ok", func(context.Context, store.Job) error { atomic.AddInt32(&ran, 1); return nil })
	p := New(m, reg, testConfig(), nil)
	p.Prepare = func(_ context.Context, job store.Job) (store.Job, error) {
		return job, Terminal("no credential parked")
	}
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	if atomic.LoadInt32(&ran) != 0 {
		t.Fatal("handler must not run when Prepare returns a terminal error")
	}
}

func TestPool_OnSuccessRunsAfterComplete(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "ok")
	reg := NewRegistry()
	reg.Register("ok", func(context.Context, store.Job) error { return nil })
	var purged int32
	p := New(m, reg, testConfig(), nil)
	p.OnSuccess = func(_ context.Context, job store.Job) { atomic.AddInt32(&purged, 1) }
	runUntil(t, p, func() bool { return atomic.LoadInt32(&purged) == 1 })
	if jobStatus(m, "t1", j.ApplicationID, j.ID) != store.JobCompleted {
		t.Fatal("job should be completed before OnSuccess")
	}
}

// heartbeat sink for the test.
type hbSink struct{ n int32 }

func (h *hbSink) Beat(context.Context, string) error { atomic.AddInt32(&h.n, 1); return nil }

func TestPool_LongHandlerNotReaped(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "slow")
	var calls int32
	reg := NewRegistry()
	reg.Register("slow", func(ctx context.Context, job store.Job) error {
		atomic.AddInt32(&calls, 1)
		time.Sleep(150 * time.Millisecond) // longer than StaleAfter (30ms)
		return nil
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobCompleted })
	if c := atomic.LoadInt32(&calls); c != 1 {
		t.Fatalf("slow handler called %d times, want 1 (reaper must not steal an in-flight claim)", c)
	}
}

func TestPool_Heartbeat(t *testing.T) {
	m := store.NewMemory()
	hb := &hbSink{}
	p := New(m, NewRegistry(), testConfig(), hb)
	runUntil(t, p, func() bool { return atomic.LoadInt32(&hb.n) >= 2 })
}

type userActionError struct{}

func (userActionError) Error() string            { return "user verification required" }
func (userActionError) RequiresUserAction() bool { return true }
func TestPool_UserActionIsNotRetried(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "challenge")
	var calls int32
	reg := NewRegistry()
	reg.Register("challenge", func(context.Context, store.Job) error { atomic.AddInt32(&calls, 1); return userActionError{} })
	pool := New(m, reg, testConfig(), nil)
	runUntil(t, pool, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatal("human challenge retried")
	}
}

// Every try of every job goes to the run log, masked (owner, 2026-11-07: "all logs
// for all users are stored so that we can keep track and find errors later on").
func TestPool_EveryTryInTheRunLog(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "flaky")
	var calls int32
	reg := NewRegistry()
	reg.Register("flaky", func(ctx context.Context, job store.Job) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return errors.New("CDC answered: OTP doesn't match for 4210112345671")
		}
		return nil
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobCompleted })
	events, _ := m.JobEventsSince(context.Background(), time.Time{}, 0)
	if len(events) != 2 || events[0].Outcome != store.OutcomeRetry || events[1].Outcome != store.OutcomeCompleted || events[0].Step != "flaky" {
		t.Fatalf("run log %+v", events)
	}
	if strings.Contains(events[0].Error, "4210") || !strings.Contains(events[0].Error, "OTP doesn't match") {
		t.Fatalf("error kept as %q", events[0].Error)
	}
}

// A job that fails for good is told to OnDeadLetter once (owner, 2026-11-23: a
// failed submission emails the owner; steps.SubmissionDeadLetter).
func TestPool_DeadLetterIsTold(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "reject")
	reg := NewRegistry()
	reg.Register("reject", func(ctx context.Context, job store.Job) error { return Terminal("CGP rejected") })
	told := make(chan string, 2)
	cfg := testConfig()
	cfg.OnDeadLetter = func(job store.Job, reason string) { told <- job.ID + " " + reason }
	p := New(m, reg, cfg, nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	select {
	case got := <-told:
		if got != j.ID+" CGP rejected" {
			t.Fatalf("told %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the dead letter was not told")
	}
}

// A failed CDC step reaches the partners' error log as a kind and category only
// (owner, 2026-11-21): never the error's text, which carries CDC's words.
func TestPool_FailedStepInTheErrorLog(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "zakat")
	reg := NewRegistry()
	reg.Register("zakat", func(ctx context.Context, job store.Job) error {
		return Terminal(cgp.NewValidationError("54", "save", []string{"Zakat declaration date 4210112345671 is invalid"}).Error())
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	got, _ := m.ErrorsFor(context.Background(), "t1", j.ApplicationID, time.Time{}, 0)
	if len(got) != 1 || got[0].Kind != errlog.CDCRefused || got[0].Category != "zakat" || got[0].Outcome != store.OutcomeFailed || got[0].JobID != j.ID {
		t.Fatalf("error log %+v", got)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "4210") || strings.Contains(string(raw), "declaration date") {
		t.Fatalf("error text kept: %s", raw)
	}
}

// 2026-12-09, application b4931fa1: CDC refused 52.2 on "Mailing Address Province"
// inside a submission, and the log said only "CDC refused this answer". The entry now
// names the question by pyPSX's key, and, as pyPSX fills the province itself, says
// the fault is pyPSX's rather than telling the person to change an answer.
//
// Since 2026-12-14 (owner, the ops hold) a submission's refusal of a question pyPSX fills is
// held for pyPSX's team, never logged for the partner (TestPoolHoldsPyPSXFilledRefusal); the
// naming is what every other step's entry still gets, so this test runs page 52's own step.
func TestPool_RefusedQuestionIsNamed(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "personal")
	reg := NewRegistry()
	reg.Register("personal", func(ctx context.Context, job store.Job) error {
		return Terminal(cgp.NewValidationError("52", "Proceed_mobile", []string{"Mailing Address Province must be filled"}).Error())
	})
	p := New(m, reg, testConfig(), nil)
	runUntil(t, p, func() bool { return jobStatus(m, "t1", j.ApplicationID, j.ID) == store.JobFailed })
	got, _ := m.ErrorsFor(context.Background(), "t1", j.ApplicationID, time.Time{}, 0)
	if len(got) != 1 || got[0].Field != "mailing_province" || got[0].Category != "address" || got[0].Kind != errlog.PyPSXFault {
		t.Fatalf("error log %+v", got)
	}
	if raw, _ := json.Marshal(got); strings.Contains(strings.ToLower(string(raw)), "must be filled") {
		t.Fatalf("CDC's words kept: %s", raw)
	}
}
