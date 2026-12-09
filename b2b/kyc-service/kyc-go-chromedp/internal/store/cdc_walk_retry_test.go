package store

import (
	"context"
	"testing"
	"time"
)

// Owner, 2026-11-12: a login failure skips that account for a few hours; CDC's
// portal down means the whole walk runs again later. Both are bounded per day.
func TestCDCWalkRetryAndSkip(t *testing.T) {
	ctx := context.Background()
	repo := NewMemory()
	now := time.Date(2026, 11, 11, 23, 0, 0, 0, time.UTC) // 04:00 Karachi
	if ok, _ := ClaimCDCWalk(ctx, repo, now); !ok {
		t.Fatal("not claimed")
	}
	if due, _ := ClaimSkippedCDCAccounts(ctx, repo, now); len(due) != 0 {
		t.Fatal("skipped accounts taken while the walk runs")
	}
	// Portal down: a retry at 04:30, claimable then and not before.
	for i := 1; i <= MaxCDCWalkRetries; i++ {
		at := now.Add(time.Duration(i) * 30 * time.Minute)
		if booked, err := RetryCDCWalk(ctx, repo, now, at); err != nil || !booked {
			t.Fatalf("retry %d: %v %v", i, booked, err)
		}
		if ok, _ := ClaimCDCWalk(ctx, repo, at.Add(-time.Minute)); ok {
			t.Fatal("retry claimed early")
		}
		if ok, _ := ClaimCDCWalk(ctx, repo, at); !ok {
			t.Fatalf("retry %d not claimed", i)
		}
	}
	if booked, _ := RetryCDCWalk(ctx, repo, now, now.Add(3*time.Hour)); booked {
		t.Fatal("more retries than MaxCDCWalkRetries")
	}
	if ok, _ := ClaimCDCWalk(ctx, repo, now.Add(5*time.Hour)); ok {
		t.Fatal("a failed day was claimed again")
	}

	// One account skipped for four hours, tried once more, then given up.
	if tries, booked, _ := SkipCDCTestAccount(ctx, repo, "fp1", now.Add(4*time.Hour), true); tries != 1 || !booked {
		t.Fatalf("first skip: %d %v", tries, booked)
	}
	if due, _ := ClaimSkippedCDCAccounts(ctx, repo, now.Add(3*time.Hour)); len(due) != 0 {
		t.Fatal("skipped account taken early")
	}
	if due, _ := ClaimSkippedCDCAccounts(ctx, repo, now.Add(4*time.Hour)); len(due) != 1 || due[0] != "fp1" {
		t.Fatalf("due: %v", due)
	}
	if due, _ := ClaimSkippedCDCAccounts(ctx, repo, now.Add(5*time.Hour)); len(due) != 0 {
		t.Fatal("taken twice")
	}
	if tries, booked, _ := SkipCDCTestAccount(ctx, repo, "fp1", now.Add(8*time.Hour), true); tries != 2 || booked {
		t.Fatalf("second failure: %d %v (want given up)", tries, booked)
	}
	// The next day starts clean.
	if ok, _ := ClaimCDCWalk(ctx, repo, now.Add(24*time.Hour)); !ok {
		t.Fatal("next day not claimed")
	}
	if tries, booked, _ := SkipCDCTestAccount(ctx, repo, "fp1", now.Add(28*time.Hour), true); tries != 1 || !booked {
		t.Fatalf("next day: %d %v", tries, booked)
	}
}
