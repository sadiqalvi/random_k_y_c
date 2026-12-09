package autorepair

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// fakeDeepSeek answers like DeepSeek: OpenAI shape plus prefix-cache counts.
func fakeDeepSeek(t *testing.T, calls *int, decide func([]repair.CDCCase) []repair.CDCDecision) repair.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model          string                     `json:"model"`
			Messages       []struct{ Content string } `json:"messages"`
			ResponseFormat map[string]string          `json:"response_format"`
		}
		_ = json.Unmarshal(raw, &body)
		if body.ResponseFormat["type"] != "json_object" || body.Model != "deepseek-flash" || !strings.Contains(body.Messages[0].Content, "json") {
			t.Errorf("DeepSeek request: %s", raw)
		}
		var in struct {
			Cases []repair.CDCCase `json:"cases"`
		}
		_ = json.Unmarshal([]byte(body.Messages[1].Content), &in)
		out, _ := json.Marshal(map[string]any{"decisions": decide(in.Cases)})
		resp, _ := json.Marshal(map[string]any{"model": "deepseek-flash", "choices": []any{map[string]any{"message": map[string]string{"content": string(out)}}},
			"usage": map[string]int{"prompt_tokens": 1000, "completion_tokens": 200, "total_tokens": 1200, "prompt_cache_hit_tokens": 800, "prompt_cache_miss_tokens": 200}})
		w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	return repair.Client{Provider: "deepseek", Model: "deepseek-flash", Key: "k", DeepSeekPaidApproved: true, HTTP: &http.Client{Transport: rewrite{srv.URL}}}
}

func TestDeepSeekSettlesWhatTheFreeAgentCannot(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
		t.Fatal(err)
	}
	// The free agent answers with a class that does not fit the detector.
	free := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision {
		var out []repair.CDCDecision
		for _, x := range c {
			out = append(out, repair.CDCDecision{ID: x.ID, Class: "new_step"})
		}
		return out
	}}
	paid := 0
	deep := fakeDeepSeek(t, &paid, func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") })
	offPeak := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC) // Saturday
	reader := &fakeReader{page: func(*cdcmap.Snapshot) cdcmap.Observation {
		return reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
	}}
	r := &Runner{Store: st, Model: free.client(t), Escalation: &deep, DeepSeekDailyUSD: 0.5, Reader: reader, Identities: registered(), Now: func() time.Time { return offPeak }}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	rep := repairs(t, st)[0]
	if rep.Status != store.RepairReleased || paid != 1 || !strings.Contains(rep.Summary, "deepseek was asked because") {
		t.Fatalf("escalation: %s paid=%d %q", rep.Status, paid, rep.Summary)
	}
	days, _ := st.RepairUsageSince(ctx, offPeak.Add(-time.Hour))
	byProvider := map[string]store.RepairUsageDay{}
	for _, d := range days {
		byProvider[d.Provider] = d
	}
	ds := byProvider["deepseek"]
	// 800 cached at 0.003, 200 missed at 0.15, 200 out at 0.60 per 1M, off-peak.
	want := (800*0.003 + 200*0.15 + 200*0.60) / 1e6
	if byProvider["openrouter"].Requests != 1 || ds.Requests != 1 || ds.CacheHitTokens != 800 || ds.CostUSD < want*0.99 || ds.CostUSD > want*1.01 || ds.PeakRequests != 0 {
		t.Fatalf("usage: %+v", days)
	}
	log, _ := st.CDCChangeLog(ctx, 10)
	if len(log) != 1 || log[0].Category != "renamed" || log[0].Page != "50" {
		t.Fatalf("change log: %+v", log)
	}
}

func TestDeepSeekWaitsForOffPeakUnlessPeopleAreHeld(t *testing.T) {
	st := store.NewMemory()
	deep := repair.Client{Provider: "deepseek", Model: "deepseek-flash"}
	peak := time.Date(2026, 10, 30, 7, 0, 0, 0, time.UTC) // Friday 07:00 UTC
	if !DeepSeekPeak(peak) || DeepSeekPeak(time.Date(2026, 10, 31, 7, 0, 0, 0, time.UTC)) || DeepSeekPeak(peak.Add(3*time.Hour)) {
		t.Fatal("peak windows")
	}
	if Cost("deepseek", "deepseek-flash", repair.Usage{CacheMissTokens: 1e6}, peak) != 2*Cost("deepseek", "deepseek-flash", repair.Usage{CacheMissTokens: 1e6}, peak.Add(3*time.Hour)) {
		t.Fatal("peak should cost double")
	}
	r := &Runner{Store: st, Escalation: &deep, Now: func() time.Time { return peak }}
	if ok, why := r.escalationAllowed(context.Background(), false); ok || !strings.Contains(why, "off-peak") {
		t.Fatalf("non-blocking change at peak: %v %q", ok, why)
	}
	if ok, _ := r.escalationAllowed(context.Background(), true); !ok {
		t.Fatal("people are held: DeepSeek may run at peak")
	}
	r.DeepSeekPeak = "never"
	if ok, _ := r.escalationAllowed(context.Background(), true); ok {
		t.Fatal("never means never at peak")
	}
	// The daily cap.
	r.DeepSeekPeak, r.DeepSeekDailyUSD = "always", 0.01
	_ = st.RecordRepairUsage(context.Background(), store.RepairUsage{At: peak, Provider: "deepseek", Purpose: "escalate", CostUSD: 0.02, Outcome: "ok"})
	if ok, why := r.escalationAllowed(context.Background(), true); ok || !strings.Contains(why, "cap") {
		t.Fatalf("cap: %v %q", ok, why)
	}
	if NextOffPeak(peak) != time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC) {
		t.Fatalf("next off-peak: %v", NextOffPeak(peak))
	}
}

func TestDeepSeekNeedsTheOwnersApproval(t *testing.T) {
	c := repair.Client{Provider: "deepseek", Model: "deepseek-flash", Key: "k"}
	if c.CheckFreeOnly() == nil {
		t.Fatal("DeepSeek ran without KYC_DEEPSEEK_PAID_APPROVED")
	}
	c.DeepSeekPaidApproved = true
	if c.CheckFreeOnly() != nil {
		t.Fatal("approved DeepSeek refused")
	}
	c.Model = "deepseek-reasoner"
	if c.CheckFreeOnly() == nil {
		t.Fatal("an unlisted DeepSeek model ran")
	}
}
