package autorepair

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// F29: a repair that waits for a test identity (db498e57's case: page 52, one
// change, 1156 requests in four days) is assessed once; 288 ticks (a day at 5
// minutes) ask no model again.
func TestWaitingRepairIsAssessedOnce(t *testing.T) {
	ctx := context.Background()
	base := cdcmap.Baseline()
	st := store.NewMemory()
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }}
	clock := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	r := &Runner{Store: st, Model: model.client(t), Now: func() time.Time { return clock }}
	for i := 0; i < 288; i++ {
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(5 * time.Minute)
	}
	if rep := repairs(t, st)[0]; rep.Status != store.RepairWaitingIdentity {
		t.Fatalf("status %s", rep.Status)
	}
	if model.calls != 1 {
		t.Fatalf("model asked %d times in a day for an unchanged waiting repair, want 1", model.calls)
	}
}

// F29: a repair waiting for budget backs off (5 min doubling to 6 h) and asks at
// most the per-repair cap in a day; it never asks on every tick.
func TestBudgetWaitBacksOffAndIsCapped(t *testing.T) {
	b := Budget{}
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	r := &Runner{Now: func() time.Time { return now }}
	perDay := map[string]int{}
	total := 0
	for i := 0; i < 288; i++ {
		if r.modelHold(&b) == "" {
			perDay[now.In(karachi).Format("2006-01-02")]++
			total++
			b.spent("openrouter", 1)
			b.backoff(now)
		}
		now = now.Add(5 * time.Minute)
	}
	for day, n := range perDay {
		if n > defaultRepairDailyRequests {
			t.Fatalf("%s: %d asks, cap %d", day, n, defaultRepairDailyRequests)
		}
	}
	if total < 2 || total > 10 {
		t.Fatalf("%d asks in 24 h of 5-minute ticks; the backoff should leave about 8", total)
	}
	if b.BackoffSecs != int(maxAssessBackoff/time.Second) {
		t.Fatalf("backoff %ds after a day, want the 6 h ceiling", b.BackoffSecs)
	}
	b.settled("k")
	if b.BackoffSecs != 0 || !b.NextAssess.IsZero() {
		t.Fatal("an answer resets the backoff")
	}
}

// F29: DeepSeek is asked at most twice a day for one repair, and Gemini out of
// budget does not escalate an already assessed repair to DeepSeek.
func TestDeepSeekCaps(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	r := &Runner{Now: func() time.Time { return now }}
	b := Budget{}
	for i := 0; i < 2; i++ {
		if why := r.paidHold(&b); why != "" {
			t.Fatalf("ask %d held: %s", i+1, why)
		}
		b.spent("deepseek", 1)
	}
	if r.paidHold(&b) == "" {
		t.Fatal("a third DeepSeek ask for one repair in a day")
	}
	now = now.Add(24 * time.Hour)
	if why := r.paidHold(&b); why != "" {
		t.Fatalf("a new day: %s", why)
	}
	if r.deepSeekDaily() != 10 {
		t.Fatalf("all-repairs DeepSeek cap %d, want 10", r.deepSeekDaily())
	}

	ctx := context.Background()
	base := cdcmap.Baseline()
	st := store.NewMemory()
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
		t.Fatal(err)
	}
	gemini := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }}
	paid := &fakeModel{decide: gemini.decide}
	esc := paid.client(t)
	esc.Provider = "deepseek"
	clock := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC) // off-peak
	r = &Runner{Store: st, Model: gemini.client(t), Escalation: &esc, DeepSeekPeak: "always", DailyRequests: 1, Now: func() time.Time { return clock }}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	// New evidence (another reading) makes a new key; Gemini's one request is used.
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO", "P50_BANK_NAME": ""})); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		clock = clock.Add(5 * time.Minute)
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if paid.calls != 0 {
		t.Fatalf("DeepSeek asked %d times after Gemini ran out for an assessed repair", paid.calls)
	}
}
