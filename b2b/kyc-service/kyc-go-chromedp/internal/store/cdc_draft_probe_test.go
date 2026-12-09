package store

import (
	"context"
	"sync"
	"testing"
	"time"
)

func draftProbeStores(t *testing.T) map[string]func(*testing.T) ManagedRepository {
	return map[string]func(*testing.T) ManagedRepository{
		"memory":   func(*testing.T) ManagedRepository { return NewMemory() },
		"postgres": func(t *testing.T) ManagedRepository { return cdcPostgresForTest(t) },
	}
}

var tuesdaySlot = DraftProbeSlot{Day: time.Tuesday, Minute: 11 * 60, Window: 4 * time.Hour}

// pkt: 2026-12-08 (a Tuesday) at h:m Karachi.
func pkt(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, karachi) }

// The weekly draft probe's record (Phase B2): once per Karachi week inside the slot,
// never while paused; Finish only for the run claimed; a run left RUNNING is marked at
// the next start; Resume is the owner's.
func TestCDCDraftProbeClaimFinishPauseResume(t *testing.T) {
	for name, open := range draftProbeStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repo := open(t)
			for _, at := range []time.Time{pkt(8, 10, 59), pkt(8, 15, 0), pkt(9, 11, 30), pkt(7, 11, 30)} {
				if ok, err := ClaimCDCDraftProbe(ctx, repo, at, tuesdaySlot, "fp"); err != nil || ok {
					t.Fatalf("claimed outside the slot at %s: %v", at, err)
				}
			}
			if ok, err := ClaimCDCDraftProbe(ctx, repo, pkt(8, 11, 0), tuesdaySlot, "fp"); err != nil || !ok {
				t.Fatal(ok, err)
			}
			st, _ := LoadCDCDraftProbe(ctx, repo)
			if st.Week != "2026-W50" || st.Status != DraftProbeRunning || !st.Holds("fp", pkt(8, 11, 30), 40*time.Minute) || st.Holds("fp", pkt(8, 11, 41), 40*time.Minute) || st.Holds("other", pkt(8, 11, 1), time.Hour) {
				t.Fatalf("%+v", st)
			}
			if ok, _ := ClaimCDCDraftProbe(ctx, repo, pkt(8, 12, 0), tuesdaySlot, "fp"); ok {
				t.Fatal("claimed twice in a week")
			}
			if err := FinishCDCDraftProbe(ctx, repo, pkt(8, 11, 20), "other", CDCDraftProbeState{Status: DraftProbeCompleted}); err != ErrConflict {
				t.Fatalf("another account's finish: %v", err)
			}
			if err := FinishCDCDraftProbe(ctx, repo, pkt(8, 11, 20), "fp", CDCDraftProbeState{Status: DraftProbeNotRestored, Restored: "failed", Drift: []string{"x"}, Paused: "a draft was not put back"}); err != nil {
				t.Fatal(err)
			}
			if err := FinishCDCDraftProbe(ctx, repo, pkt(8, 11, 21), "fp", CDCDraftProbeState{Status: DraftProbeCompleted}); err != ErrConflict {
				t.Fatalf("finished twice: %v", err)
			}
			st, _ = LoadCDCDraftProbe(ctx, repo)
			if st.Status != DraftProbeNotRestored || st.Paused == "" || st.PausedAt.IsZero() || len(st.Drift) != 1 || st.Restored != "failed" {
				t.Fatalf("%+v", st)
			}
			if ok, _ := ClaimCDCDraftProbe(ctx, repo, pkt(15, 11, 0), tuesdaySlot, "fp"); ok {
				t.Fatal("claimed while paused")
			}
			if err := ResumeCDCDraftProbe(ctx, repo); err != nil {
				t.Fatal(err)
			}
			if ok, _ := ClaimCDCDraftProbe(ctx, repo, pkt(15, 11, 0), tuesdaySlot, "fp"); !ok {
				t.Fatal("not claimed after the resume")
			}
			if was, err := RecoverCDCDraftProbe(ctx, repo, pkt(15, 11, 30)); err != nil || !was {
				t.Fatal(was, err)
			}
			st, _ = LoadCDCDraftProbe(ctx, repo)
			if st.Status != DraftProbeFailed || st.Note == "" || st.Week != "2026-W51" {
				t.Fatalf("%+v", st)
			}
			if was, _ := RecoverCDCDraftProbe(ctx, repo, pkt(15, 11, 31)); was {
				t.Fatal("recovered twice")
			}
			if ok, _ := ClaimCDCDraftProbe(ctx, repo, pkt(15, 12, 0), tuesdaySlot, "fp"); ok {
				t.Fatal("a stopped run's week claimed again")
			}
			if err := PauseCDCDraftProbe(ctx, repo, pkt(15, 13, 0), "the start's restore failed"); err != nil {
				t.Fatal(err)
			}
			if ok, _ := ClaimCDCDraftProbe(ctx, repo, pkt(22, 11, 0), tuesdaySlot, "fp"); ok {
				t.Fatal("claimed while paused by the start")
			}
		})
	}
}

// Two workers in the slot at once: one run (Postgres row lock).
func TestCDCDraftProbeClaimIsOnceAcrossWorkers(t *testing.T) {
	repo := cdcPostgresForTest(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	claims := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := ClaimCDCDraftProbe(context.Background(), repo, pkt(8, 11, 5), tuesdaySlot, "fp")
			if err != nil {
				t.Error(err)
			}
			if ok {
				mu.Lock()
				claims++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if claims != 1 {
		t.Fatalf("%d claims", claims)
	}
}

// The ISO week sorts as text across a year's end, in Karachi.
func TestKarachiWeekSortsAcrossTheYear(t *testing.T) {
	a := KarachiWeek(time.Date(2026, 12, 31, 12, 0, 0, 0, karachi))
	b := KarachiWeek(time.Date(2027, 1, 5, 12, 0, 0, 0, karachi))
	c := KarachiWeek(time.Date(2027, 1, 3, 20, 0, 0, 0, time.UTC)) // Monday 01:00 in Karachi
	if !(a < b) || a != "2026-W53" || c != "2027-W01" {
		t.Fatal(a, b, c)
	}
}
