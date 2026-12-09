package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testCDCWalkSchedule(t *testing.T, repo ManagedRepository) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 10, 28, 23, 0, 0, 0, time.UTC)
	if ok, err := ClaimCDCWalk(ctx, repo, now.Add(-time.Minute)); err != nil || ok {
		t.Fatal("walk before 04:00 Karachi", err)
	}
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := ClaimCDCWalk(ctx, repo, now)
			if err != nil {
				t.Error(err)
			}
			if ok {
				claimed.Add(1)
			}
		}()
	}
	wg.Wait()
	if claimed.Load() != 1 {
		t.Fatal("walk was claimed more than once")
	}
	if err := FinishCDCWalk(ctx, repo, now, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := ClaimCDCWalk(ctx, repo, now.Add(time.Hour)); err != nil || ok {
		t.Fatal("failed walk retried on restart")
	}
	if ok, err := ClaimCDCWalk(ctx, repo, now.Add(24*time.Hour)); err != nil || !ok {
		t.Fatal("next day not claimed")
	}
}
func TestMemoryCDCWalkSchedule(t *testing.T) { testCDCWalkSchedule(t, NewMemory()) }
func TestPostgresCDCWalkSchedule(t *testing.T) {
	p := cdcPostgresForTest(t)
	_, err := p.pool.Exec(context.Background(), `DELETE FROM kyc_managed_state WHERE key='cdc:readonly-walk'`)
	if err != nil {
		t.Fatal(err)
	}
	testCDCWalkSchedule(t, p)
}
