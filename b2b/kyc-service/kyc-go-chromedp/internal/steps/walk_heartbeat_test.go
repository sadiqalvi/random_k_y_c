package steps

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/heartbeat"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type pings struct {
	mu   sync.Mutex
	got  []string
	body []string
}

func (p *pings) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, strings.TrimPrefix(r.URL.Path, "/hc"))
		p.body = append(p.body, string(b))
		p.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (p *pings) seq() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.got))
	for i, g := range p.got {
		if g == "" {
			g = "success"
		}
		out[i] = strings.TrimPrefix(g, "/")
	}
	return strings.Join(out, ",")
}

// withWalk stubs the CDC visit and points the heartbeat at a local server.
func withWalk(t *testing.T, fn func(ctx context.Context, only map[string]bool) ([]WalkReport, walkOutcome, error)) *pings {
	t.Helper()
	p := &pings{}
	srv := p.server(t)
	oldWalk, oldHB := walkAccountsFn, heartbeatFn
	t.Cleanup(func() { walkAccountsFn, heartbeatFn = oldWalk, oldHB })
	walkAccountsFn = func(ctx context.Context, _ RuntimeConfig, _ string, only map[string]bool) ([]WalkReport, walkOutcome, error) {
		return fn(ctx, only)
	}
	heartbeatFn = func() *heartbeat.Client {
		c, err := heartbeat.New(srv.URL + "/hc")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return p
}

var fourAM = time.Date(2026, 11, 26, 23, 0, 0, 0, time.UTC) // 04:00 in Karachi

// The dead-man's switch (5.3): /start on the claim, success on COMPLETED (skipped
// accounts with a try booked included: not a failure yet), /fail when the walk ends
// in error. A portal-down retry sends no second ping until its own /start.
func TestWalkHeartbeat(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		p := withWalk(t, func(context.Context, map[string]bool) ([]WalkReport, walkOutcome, error) {
			return []WalkReport{{Label: "form-saved"}}, walkOutcome{Skipped: []walkIdentityRef{{Fingerprint: "fp", Label: "iban-pending"}}}, nil
		})
		st := store.NewMemory()
		dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM)
		if p.seq() != "start,success" || !strings.Contains(p.body[1], "walk COMPLETED") || !strings.Contains(p.body[1], "iban-pending") {
			t.Fatalf("pings %s, body %q", p.seq(), p.body)
		}
	})
	t.Run("error", func(t *testing.T) {
		p := withWalk(t, func(context.Context, map[string]bool) ([]WalkReport, walkOutcome, error) {
			return nil, walkOutcome{}, errors.New("context deadline exceeded")
		})
		st := store.NewMemory()
		dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM)
		if p.seq() != "start,fail" || !strings.Contains(p.body[1], "walk ERROR") {
			t.Fatalf("pings %s %q", p.seq(), p.body)
		}
	})
	t.Run("portal down, retried", func(t *testing.T) {
		p := withWalk(t, func(context.Context, map[string]bool) ([]WalkReport, walkOutcome, error) {
			return nil, walkOutcome{PortalDown: true}, errors.New("CDC portal unavailable")
		})
		st := store.NewMemory()
		dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM)
		if p.seq() != "start" {
			t.Fatalf("a booked retry must not alarm: %s", p.seq())
		}
		// The retries run; after the last one, the watchdog is told.
		for i := 0; i < store.MaxCDCWalkRetries; i++ {
			dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM.Add(time.Duration(i+1)*31*time.Minute))
		}
		if !strings.HasSuffix(p.seq(), "fail") || !strings.Contains(p.body[len(p.body)-1], "PORTAL_DOWN") {
			t.Fatalf("after the last retry: %s", p.seq())
		}
	})
}

// Gap #8: a skipped account's own later try runs its response checks too.
func TestRetriedAccountGetsItsResponseChecks(t *testing.T) {
	t.Setenv("KYC_CDC_RESPONSE_CHECKS", "")
	var checks []bool
	_ = withWalk(t, func(ctx context.Context, only map[string]bool) ([]WalkReport, walkOutcome, error) {
		checks = append(checks, responseChecksWanted(ctx))
		if only == nil {
			return nil, walkOutcome{Skipped: []walkIdentityRef{{Fingerprint: "fp", Label: "iban-pending"}}}, nil
		}
		return []WalkReport{{Label: "iban-pending"}}, walkOutcome{}, nil
	})
	st := store.NewMemory()
	dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM)
	// Its try is booked 4 hours on, off DeepSeek's peak; run the tick then.
	dailyWalkTick(context.Background(), RuntimeConfig{Store: st}, st, "", fourAM.Add(12*time.Hour))
	if len(checks) != 2 || !checks[0] || !checks[1] {
		t.Fatalf("response checks on the night and on the retry: %v", checks)
	}
}

// E22 / audit fix 3: the night's budget covers every account's own limit.
func TestWalkBudgetCoversEveryAccount(t *testing.T) {
	if need := time.Duration(store.MaxActiveTestAccounts) * walkAccountTimeout; WalkBudget < need+walkOverhead || WalkBudget > 3*time.Hour {
		t.Fatalf("WalkBudget %s for %d accounts at %s", WalkBudget, store.MaxActiveTestAccounts, walkAccountTimeout)
	}
}

// Gate 6b: the exact ping sequence of a night with a portal outage and a skipped
// account, through the account's own try (heartbeat package doc). The night's
// success never hides what the try finds: a crash is /fail, a rebooked try a /log,
// a clean try a success.
func TestWalkHeartbeatRetrySequence(t *testing.T) {
	skipped := walkOutcome{Skipped: []walkIdentityRef{{Fingerprint: "fp", Label: "iban-pending"}}}
	for _, tc := range []struct {
		name     string
		retry    func() ([]WalkReport, walkOutcome, error)
		wantSeq  string
		wantLast string
	}{
		{"the try crashes", func() ([]WalkReport, walkOutcome, error) {
			return nil, walkOutcome{}, errors.New("chrome did not start")
		}, "start,start,success,fail", "walk RETRY_ERROR"},
		{"the try walks the account", func() ([]WalkReport, walkOutcome, error) {
			return []WalkReport{{Label: "iban-pending"}}, walkOutcome{}, nil
		}, "start,start,success,success", "walk RETRY_COMPLETED"},
		{"the try is skipped again: its tries are used up", func() ([]WalkReport, walkOutcome, error) {
			return nil, skipped, nil
		}, "start,start,success,fail", "walk PARTIAL_ERROR"},
		{"the try finds CDC down", func() ([]WalkReport, walkOutcome, error) {
			return nil, walkOutcome{PortalDown: true}, nil
		}, "start,start,success,log", "walk RETRY_PORTAL_DOWN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			night := 0
			p := withWalk(t, func(_ context.Context, only map[string]bool) ([]WalkReport, walkOutcome, error) {
				if only != nil {
					return tc.retry()
				}
				night++
				if night == 1 { // 04:00: CDC's login page does not load
					return nil, walkOutcome{PortalDown: true}, errors.New("CDC portal unavailable")
				}
				return []WalkReport{{Label: "form-saved"}}, skipped, nil // 04:31: one account skipped
			})
			st := store.NewMemory()
			rc := RuntimeConfig{Store: st}
			dailyWalkTick(context.Background(), rc, st, "", fourAM)
			if p.seq() != "start" {
				t.Fatalf("portal down, retry booked: %s (the retry's /start comes next)", p.seq())
			}
			dailyWalkTick(context.Background(), rc, st, "", fourAM.Add(31*time.Minute))
			if p.seq() != "start,start,success" || !strings.Contains(p.body[2], "walk COMPLETED") || !strings.Contains(p.body[2], "iban-pending") {
				t.Fatalf("the retried night: %s %q", p.seq(), p.body)
			}
			// The account's own try: 4 hours on, off DeepSeek's peak (09:00 PKT at the
			// earliest here). Run the tick well after it.
			dailyWalkTick(context.Background(), rc, st, "", fourAM.Add(12*time.Hour))
			if p.seq() != tc.wantSeq || !strings.Contains(p.body[len(p.body)-1], tc.wantLast) {
				t.Fatalf("after the try: %s, last body %q; want %s ending %q", p.seq(), p.body[len(p.body)-1], tc.wantSeq, tc.wantLast)
			}
		})
	}
}
