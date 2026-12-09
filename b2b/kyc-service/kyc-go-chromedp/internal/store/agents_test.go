package store

import (
	"context"
	"testing"
	"time"
)

func testRun(at time.Time) AgentRun {
	end := at.Add(time.Second)
	return AgentRun{ID: NewID(), Provider: "openrouter", RequestedModel: "openrouter/free", Status: "CANDIDATE", Scope: "synthetic", StartedAt: at, FinishedAt: &end, TotalTokens: 10}
}
func TestAgentProgressKarachiDayAndFullTotals(t *testing.T) {
	st := NewMemory()
	ctx := context.Background()
	day := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	start, end := AgentDay(day)
	for i := 0; i < 105; i++ {
		r := testRun(start.Add(time.Duration(i) * time.Minute))
		if err := st.SaveAgentRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.SaveAgentRun(ctx, testRun(start.Add(-time.Second)))
	_ = st.SaveAgentRun(ctx, testRun(end))
	p, err := st.AgentProgress(ctx, day)
	if err != nil || p.Total != 105 || len(p.Runs) != 100 || p.TotalTokens != 1050 || p.CostUnknown != 105 || p.Timezone != "Asia/Karachi" {
		t.Fatalf("%+v %v", p, err)
	}
	if !start.Equal(time.Date(2026, 10, 21, 19, 0, 0, 0, time.UTC)) {
		t.Fatal(start)
	}
}
func TestAgentRunCannotRewriteCompletedHistory(t *testing.T) {
	st := NewMemory()
	ctx := context.Background()
	r := testRun(time.Now())
	r.Status = "RUNNING"
	r.FinishedAt = nil
	if err := st.SaveAgentRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Status = "QUOTA_BLOCKED"
	r.ErrorCode = "quota"
	end := r.StartedAt.Add(time.Second)
	r.FinishedAt = &end
	if err := st.SaveAgentRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAgentRun(ctx, r); err != ErrConflict {
		t.Fatalf("history rewritten: %v", err)
	}
	r.ID = NewID()
	r.ErrorCode = "unsafe arbitrary error text"
	if err := st.SaveAgentRun(ctx, r); err == nil {
		t.Fatal("unrestricted error text stored")
	}
}

func TestAgentProgressPostgres(t *testing.T) {
	st := pgForTest(t)
	ctx := context.Background()
	// A separate historical day avoids touching application data or operator runs.
	at := time.Date(2001, 1, 1, 1, 0, 0, 0, time.UTC)
	r := testRun(at)
	if err := st.SaveAgentRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	p, err := st.AgentProgress(ctx, at)
	if err != nil || p.Total < 1 {
		t.Fatalf("total=%d err=%v", p.Total, err)
	}
	if err := st.SaveAgentRun(ctx, r); err != ErrConflict {
		t.Fatalf("terminal run overwritten: %v", err)
	}
}
