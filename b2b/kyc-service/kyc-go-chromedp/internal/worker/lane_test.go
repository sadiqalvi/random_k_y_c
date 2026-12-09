package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A hung page must not occupy another page's workers: lane A's only worker is
// stuck, yet lane B still completes its job.
func TestLanes_HungLaneDoesNotBlockOtherLane(t *testing.T) {
	m := store.NewMemory()
	hung := seed(t, m, "page-a")
	// A different application, so the serial-per-application rule is not what is
	// being exercised.
	a2, _ := m.CreateApplication(context.Background(), store.Application{Tenant: "t1", CNIC: "4210100000029"})

	release := make(chan struct{})
	started := make(chan struct{})
	lanes := []Lane{
		{Name: "a", Workers: 1, Handlers: map[string]Handler{"page-a": func(ctx context.Context, _ store.Job) error {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		}}},
		{Name: "b", Workers: 1, Handlers: map[string]Handler{"page-b": func(context.Context, store.Job) error { return nil }}},
	}
	pools := BuildLanePools(m, lanes, testConfig(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go RunLanes(ctx, pools)
	// Verify isolation while A is actually hung. Scheduler startup order is not
	// part of the contract, especially when loading an immutable map at dispatch.
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("lane a never entered its handler")
	}
	other, _ := m.EnqueueJob(context.Background(), store.Job{ApplicationID: a2.ID, Tenant: "t1", Step: "page-b"})

	deadline := time.After(3 * time.Second)
	for jobStatus(m, "t1", other.ApplicationID, other.ID) != store.JobCompleted {
		select {
		case <-deadline:
			t.Fatal("lane b's job never completed while lane a was hung")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if s := jobStatus(m, "t1", hung.ApplicationID, hung.ID); s != store.JobClaimed {
		t.Fatalf("hung job should still be CLAIMED by lane a, got %s", s)
	}
	close(release)
}

// A lane only ever claims its own steps.
func TestLanes_ClaimOnlyOwnSteps(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "not-mine")
	var ran int32
	pools := BuildLanePools(m, []Lane{{Name: "mine", Workers: 1, Handlers: map[string]Handler{
		"mine": func(context.Context, store.Job) error { atomic.AddInt32(&ran, 1); return nil },
	}}}, testConfig(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	RunLanes(ctx, pools)
	if s := jobStatus(m, "t1", j.ApplicationID, j.ID); s != store.JobPending {
		t.Fatalf("a job for another lane must stay PENDING, got %s", s)
	}
	if ran != 0 {
		t.Fatal("handler must not run for a foreign step")
	}
}

func TestLanes_DuplicateStepPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("two lanes claiming one step must panic at build time")
		}
	}()
	h := func(context.Context, store.Job) error { return nil }
	BuildLanePools(store.NewMemory(), []Lane{
		{Name: "x", Handlers: map[string]Handler{"s": h}},
		{Name: "y", Handlers: map[string]Handler{"s": h}},
	}, testConfig(), nil)
}

// When a running job's claim is reaped and re-claimed, the first run is cancelled
// and its outcome discarded — the re-claim's outcome is the one recorded.
func TestPool_LostClaimCancelsAndDiscards(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "slow")
	cfg := testConfig()
	cfg.ClaimHeartbeat = 20 * time.Millisecond
	cfg.ReaperInterval = time.Hour // we reap by hand
	cfg.StaleAfter = time.Hour
	// One slot, busy with the first run: with testConfig's two slots the free one
	// polls every 10 ms and could claim the reaped job before "other-worker" below
	// (failed on main CI 2026-11-19, run #331: "expected to re-claim the reaped
	// job"; 200 local runs passed).
	cfg.Concurrency = 1
	started := make(chan struct{}, 2)
	var firstCancelled int32
	reg := NewRegistry()
	var runs int32
	reg.Register("slow", func(ctx context.Context, job store.Job) error {
		n := atomic.AddInt32(&runs, 1)
		started <- struct{}{}
		if n == 1 {
			<-ctx.Done()
			atomic.StoreInt32(&firstCancelled, 1)
			return ctx.Err()
		}
		return nil
	})
	p := New(m, reg, cfg, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Run(ctx)
	<-started
	// Simulate a stale-claim reap + re-claim by another worker.
	if _, err := m.RecoverStaleJobs(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.ClaimJob(context.Background(), "other-worker"); got == nil {
		t.Fatal("expected to re-claim the reaped job")
	}
	deadline := time.After(2 * time.Second)
	for atomic.LoadInt32(&firstCancelled) == 0 {
		select {
		case <-deadline:
			t.Fatal("first run was not cancelled after its claim was lost")
		case <-time.After(5 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond)
	if s := jobStatus(m, "t1", j.ApplicationID, j.ID); s != store.JobClaimed {
		t.Fatalf("the re-claimer owns the job; the loser must not record an outcome (status=%s)", s)
	}
}
