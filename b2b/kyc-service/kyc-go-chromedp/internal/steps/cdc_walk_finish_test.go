package steps

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// 2026-11-22: after the 04:00 walk read every account, the day's walk stayed
// RUNNING. The 10 s for the writes after the walk were counted from before it
// (about 10 minutes), so FinishCDCWalk always ran on an ended context.
func TestDailyWalkIsMarkedDoneAfterALongWalk(t *testing.T) {
	oldWalk, oldTimeout := walkAccountsFn, walkFinishTimeout
	t.Cleanup(func() { walkAccountsFn, walkFinishTimeout = oldWalk, oldTimeout })
	walkFinishTimeout = 50 * time.Millisecond
	walkAccountsFn = func(context.Context, RuntimeConfig, string, map[string]bool) ([]WalkReport, walkOutcome, error) {
		time.Sleep(200 * time.Millisecond) // longer than the writes may take
		return nil, walkOutcome{}, nil
	}
	st := store.NewMemory()
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC) // 05:00 in Karachi
	dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", now)
	var state store.CDCWalkState
	_ = st.ManagedUpdate(context.Background(), "cdc:readonly-walk", func(raw *json.RawMessage) error {
		return json.Unmarshal(*raw, &state)
	})
	if state.Day != "2026-11-22" || state.Status != "COMPLETED" {
		t.Fatalf("after the walk: %+v, want COMPLETED", state)
	}
}
