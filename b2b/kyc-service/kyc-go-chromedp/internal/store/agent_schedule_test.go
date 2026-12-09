package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func scheduleFixture() (context.Context, *Memory, *time.Time) {
	now := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	return context.Background(), NewMemory().WithClock(func() time.Time { return now }), &now
}
func TestSchedulePausedDueAndSingleClaim(t *testing.T) {
	ctx, st, now := scheduleFixture()
	s, _ := st.AgentSchedule(ctx)
	if !s.Paused || s.NextRun.In(time.FixedZone("PKT", 18000)).Hour() != 4 {
		t.Fatal(s)
	}
	r, _ := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r != nil {
		t.Fatal("default dispatched")
	}
	st.ControlAgentSchedule(ctx, "resume")
	st.ControlAgentSchedule(ctx, "run_now")
	var count atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
			if e != nil {
				t.Error(e)
			}
			if r != nil {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
	s, _ = st.AgentSchedule(ctx)
	old := *s.Active
	if _, err := st.ControlAgentSchedule(ctx, "run_now"); err != ErrConflict {
		t.Fatal(err)
	}
	// Pausing keeps a bounded in-flight run; it prevents the next dispatch.
	st.ControlAgentSchedule(ctx, "pause")
	*now = now.Add(AgentLease + time.Second)
	r, _ = st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r != nil {
		t.Fatal("paused dispatch")
	}
	old.Status = "VERIFIED"
	end := *now
	old.FinishedAt = &end
	if err := st.FinishAgentSchedule(ctx, old, ""); err != ErrConflict {
		t.Fatal("stale finish", err)
	}
	progress, _ := st.AgentProgress(ctx, *now)
	if progress.Counts["FAILED"] != 1 {
		t.Fatal(progress)
	}
}
func TestScheduleRollingQuotaAnd429Cooldown(t *testing.T) {
	ctx, st, now := scheduleFixture()
	st.ControlAgentSchedule(ctx, "resume")
	for i := 0; i < AgentDailyLimit; i++ {
		st.ControlAgentSchedule(ctx, "run_now")
		r, e := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
		if e != nil || r == nil {
			t.Fatal(i, e)
		}
		r.Status = "FAILED"
		end := *now
		r.FinishedAt = &end
		if e = st.FinishAgentSchedule(ctx, *r, ""); e != nil {
			t.Fatal(e)
		}
		*now = now.Add(time.Minute)
	}
	st.ControlAgentSchedule(ctx, "run_now")
	r, _ := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r != nil {
		t.Fatal("sixth call")
	}
	// Independent provider budget. A 429 blocks even an operator run-now.
	r, _ = st.ClaimAgentSchedule(ctx, "openrouter", "openrouter/free")
	if r == nil {
		t.Fatal("separate provider blocked")
	}
	r.Status = "QUOTA_BLOCKED"
	r.ErrorCode = "quota"
	end := *now
	r.FinishedAt = &end
	if e := st.FinishAgentSchedule(ctx, *r, ""); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(time.Hour)
	st.ControlAgentSchedule(ctx, "run_now")
	r, _ = st.ClaimAgentSchedule(ctx, "openrouter", "openrouter/free")
	if r != nil {
		t.Fatal("429 cooldown bypass")
	}
	*now = now.Add(24 * time.Hour)
	st.ControlAgentSchedule(ctx, "run_now")
	r, _ = st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r == nil {
		t.Fatal("rolling reset")
	}
}
func TestScheduleCopiesAndNoCandidatePromotion(t *testing.T) {
	ctx, st, now := scheduleFixture()
	st.ControlAgentSchedule(ctx, "resume")
	st.ControlAgentSchedule(ctx, "run_now")
	r, _ := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	r.Status = "CANDIDATE"
	stored, _ := st.AgentSchedule(ctx)
	if stored.Active.Status != "RUNNING" {
		t.Fatal("claim leaked mutable state")
	}
	end := *now
	r.FinishedAt = &end
	if e := st.FinishAgentSchedule(ctx, *r, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); e == nil {
		t.Fatal("unverified promotion")
	}
	s, _ := st.AgentSchedule(ctx)
	s.Active.ID = "mutated"
	s.Requests[0].Provider = "mutated"
	actual, _ := st.AgentSchedule(ctx)
	if actual.Active.ID == "mutated" || actual.Requests[0].Provider == "mutated" {
		t.Fatal("shared pointers")
	}
}
func TestSchedulePostgres(t *testing.T) {
	st := pgForTest(t)
	ctx := context.Background()
	// Singleton controls must never be reset in a developer/operator database.
	var database string
	if err := st.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	if database != "kyc_agent_test" {
		t.Skip("requires disposable database named kyc_agent_test")
	}
	// This integration helper requires a disposable KYC_TEST_DATABASE_URL.
	st.pool.Exec(ctx, `DELETE FROM kyc_agent_schedule`)
	s, e := st.AgentSchedule(ctx)
	if e != nil || !s.Paused {
		t.Fatal(s, e)
	}
	st.ControlAgentSchedule(ctx, "resume")
	st.ControlAgentSchedule(ctx, "run_now")
	var count atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
			if e != nil {
				t.Error(e)
			}
			if r != nil {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
	s, e = st.AgentSchedule(ctx)
	if e != nil || s.Active == nil {
		t.Fatal(e)
	}
	r := *s.Active
	r.Status = "VERIFIED"
	end := time.Now().UTC()
	r.FinishedAt = &end
	if e = st.FinishAgentSchedule(ctx, r, ""); e != nil {
		t.Fatal(e)
	}
	if e = st.FinishAgentSchedule(ctx, r, ""); e != ErrConflict {
		t.Fatal(e)
	}
	st.ControlAgentSchedule(ctx, "pause")
}

func TestScheduleDailyBoundaryAndMinimumSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 22, 22, 59, 0, 0, time.UTC)
	st := NewMemory().WithClock(func() time.Time { return now })
	st.ControlAgentSchedule(ctx, "resume")
	r, _ := st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r != nil {
		t.Fatal("ran before 04:00 Karachi")
	}
	now = now.Add(time.Minute)
	r, _ = st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r == nil {
		t.Fatal("missed daily boundary")
	}
	r.Status = "FAILED"
	end := now
	r.FinishedAt = &end
	st.FinishAgentSchedule(ctx, *r, "")
	s, _ := st.AgentSchedule(ctx)
	if !s.NextRun.Equal(now.Add(24 * time.Hour)) {
		t.Fatal("next daily boundary", s.NextRun)
	}
	st.ControlAgentSchedule(ctx, "run_now")
	r, _ = st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r != nil {
		t.Fatal("operator bypassed minimum spacing")
	}
	now = now.Add(time.Minute)
	r, _ = st.ClaimAgentSchedule(ctx, "gemini", "gemini-3.5-flash-lite")
	if r == nil {
		t.Fatal("due operator request lost")
	}
}
