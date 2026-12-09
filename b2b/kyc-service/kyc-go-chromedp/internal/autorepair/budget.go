package autorepair

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/repair"
)

// F29 (2026-11-28, read only): repair db498e57 (page 52, one change, no attempt)
// made 1156 model requests in four days. Tick runs every 5 minutes and work()
// assessed every open repair from scratch, so a repair that waited (identity,
// budget) was asked again on every tick; Gemini's shared 200 a day went to it, and
// errNoBudget then escalated to DeepSeek (paid) on every later tick: 370 paid
// requests. The rules below bound that. A refused answer was already bounded by
// MaxAttempts (3), so it keeps its own path.
const (
	// A repair asks a model at most this many times a Karachi day (a request is
	// one batch of up to 10 cases).
	defaultRepairDailyRequests = 6
	// DeepSeek (paid) per repair per day, and for all repairs per day.
	defaultDeepSeekPerRepair = 2
	defaultDeepSeekDaily     = 10
	// After a budget wait, the next ask waits 5 minutes, doubling to 6 hours.
	minAssessBackoff = 5 * time.Minute
	maxAssessBackoff = 6 * time.Hour
)

// Budget is the per-repair accounting, kept in State (the decisions column).
type Budget struct {
	// AssessedKey names what was assessed: change signature, base map and the
	// cases. The saved decisions are reused while it is the same.
	AssessedKey string    `json:"assessed_key,omitempty"`
	Day         string    `json:"day,omitempty"` // Karachi day of the counts below
	Requests    int       `json:"day_requests,omitempty"`
	Paid        int       `json:"day_paid,omitempty"`
	NextAssess  time.Time `json:"next_assess,omitempty"`
	BackoffSecs int       `json:"backoff_seconds,omitempty"`
}

func assessmentKey(signature, base string, cases []repair.CDCCase) string {
	raw, _ := json.Marshal(cases)
	sum := sha256.Sum256(append([]byte(signature+"\x00"+base+"\x00"), raw...))
	return hex.EncodeToString(sum[:12])
}

func requestsFor(cases []repair.CDCCase) int { return (len(cases) + 9) / 10 }

func (b *Budget) roll(now time.Time) {
	if day := now.In(karachi).Format("2006-01-02"); b.Day != day {
		b.Day, b.Requests, b.Paid = day, 0, 0
	}
}

// hold says why this repair may not ask a model now, or "".
func (r *Runner) modelHold(b *Budget) string {
	now := r.now()
	b.roll(now)
	if now.Before(b.NextAssess) {
		return "the agent asks again after " + b.NextAssess.UTC().Format("15:04 UTC") + " (backoff)"
	}
	if limit := r.repairDailyRequests(); b.Requests >= limit {
		return fmt.Sprintf("this repair used its %d model requests today; the agent continues tomorrow", limit)
	}
	return ""
}

// paidHold says why DeepSeek may not be asked for this repair now, or "". The
// all-repairs cap is the provider's daily reservation (assess, planPages).
func (r *Runner) paidHold(b *Budget) string {
	b.roll(r.now())
	if limit := r.deepSeekPerRepair(); b.Paid >= limit {
		return fmt.Sprintf("DeepSeek was asked %d times for this repair today (the cap)", limit)
	}
	return ""
}

func (b *Budget) spent(provider string, n int) {
	b.Requests += n
	if provider == "deepseek" {
		b.Paid += n
	}
}

// backoff moves NextAssess on after a budget wait: 5 min, then doubling to 6 h.
func (b *Budget) backoff(now time.Time) {
	d := time.Duration(b.BackoffSecs) * time.Second * 2
	if d < minAssessBackoff {
		d = minAssessBackoff
	}
	if d > maxAssessBackoff {
		d = maxAssessBackoff
	}
	b.BackoffSecs = int(d / time.Second)
	b.NextAssess = now.Add(d)
}

func (b *Budget) settled(key string) {
	b.AssessedKey, b.BackoffSecs, b.NextAssess = key, 0, time.Time{}
}

func (r *Runner) repairDailyRequests() int {
	if r.RepairDailyRequests > 0 {
		return r.RepairDailyRequests
	}
	return defaultRepairDailyRequests
}

func (r *Runner) deepSeekPerRepair() int {
	if r.DeepSeekPerRepair > 0 {
		return r.DeepSeekPerRepair
	}
	return defaultDeepSeekPerRepair
}

// deepSeekDaily is the all-repairs daily request cap for DeepSeek (it was 240).
func (r *Runner) deepSeekDaily() int {
	if r.DeepSeekDailyRequests > 0 {
		return r.DeepSeekDailyRequests
	}
	return defaultDeepSeekDaily
}
