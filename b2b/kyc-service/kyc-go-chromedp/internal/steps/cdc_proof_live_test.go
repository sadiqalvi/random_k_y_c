package steps

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// TestLiveRepairProofReadOnly is the repair agent end to end against the real
// CDC portal, read only (AUTONOMOUS_REPAIR_PLAN 3.6 step 2). The memory store
// starts on a map where page 50's issue-date field has an old name; CDC's real
// page (a saved read-only walk) shows the current name. The real model must
// find the rename, the replay must pass, and one read-only sign-in of a
// registered test account must show CDC's live page matching the candidate.
// Nothing is written to CDC; nothing leaves the memory store.
//
//	KYC_LIVE_REPAIR_PROOF_TEST=true TEST_IDS_FILE=testdata/cdc-walk.local.json \
//	KYC_LIVE_REPAIR_WALK_REPORT=testdata/cdc-walk-observations.local.json \
//	KYC_GEMINI_API_KEY=... KYC_GEMINI_FREE_TIER_CONFIRMED=true \
//	go test ./internal/steps -run TestLiveRepairProofReadOnly -v
func TestLiveRepairProofReadOnly(t *testing.T) {
	if os.Getenv("KYC_LIVE_REPAIR_PROOF_TEST") != "true" {
		t.Skip("explicit read-only live repair proof required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	ids, err := LoadRepairIdentities(os.Getenv("TEST_IDS_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(os.Getenv("KYC_LIVE_REPAIR_WALK_REPORT"))
	if err != nil {
		t.Fatal("walk report unavailable")
	}
	var report struct {
		Observations []cdcmap.Observation `json:"observations"`
	}
	if json.Unmarshal(raw, &report) != nil {
		t.Fatal("invalid walk report")
	}
	model, err := autorepair.ModelFromEnv("")
	if err != nil {
		t.Skip(err.Error())
	}

	st := store.NewMemory()
	shipped := cdcmap.Baseline()
	// The outdated map records the field at 50.1 as CDC renders it, under an
	// old name, so CDC's real page shows a rename pair (removed + added).
	outdated, _, err := cdcmap.Apply(shipped, cdcmap.Patch{Base: shipped.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpSetVariant, Page: "50", Key: "uin_date_of_issue", Step: "50.1", Control: &cdcmap.Control{Kind: "text", Required: true, Visible: true}},
		{Op: cdcmap.OpRenameField, Page: "50", Key: "uin_date_of_issue", Name: "P50_ISSUE_DATE_OLD"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProvenCDCMap(ctx, outdated, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.ActivateCDCMap(ctx, shipped.Version(), outdated.Version()); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range report.Observations {
		if o.Page == "50" && o.Step == "50.1" && o.Complete {
			o.Version = outdated.Version()
			if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
				t.Fatal(err)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("the walk report has no complete page 50.1 reading")
	}
	open, _ := st.OpenCDCChanges(ctx)
	t.Logf("open changes against the outdated map: %+v", open)

	pool := browser.NewPool(1, browser.Config{Headless: true, UserAgent: os.Getenv("CGP_UA")})
	defer pool.Close()
	limiter := ratelimit.NewMemory()
	defer limiter.Close()
	pace := LimiterPacer(limiter, []ratelimit.Bucket{{Key: "acct:repair-proof", RatePerMin: 20, Burst: 1}})
	r := &autorepair.Runner{Store: st, Model: model, Identities: ids, Reader: ProofReader{RC: RuntimeConfig{Store: st, Pool: pool, Endpoints: cgp.DefaultEndpoints(), Pace: pace}}, Logf: t.Logf}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListCDCRepairs(ctx, 10)
	if len(list) != 1 {
		t.Fatalf("repairs: %+v", list)
	}
	t.Logf("summary:\n%s", list[0].Summary)
	if list[0].Status != store.RepairReleased || !strings.Contains(list[0].Summary, "stage 2 passed") {
		t.Fatalf("not released after a live read-only proof: %s", list[0].Status)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	released, _ := st.LoadCDCMap(ctx, active)
	p, _ := released.Page("50")
	ok := false
	for _, f := range p.Fields {
		ok = ok || f.Name == "P50_UIN_DATE_OF_ISSUE"
	}
	if !ok {
		t.Fatal("the released map does not carry CDC's current name")
	}
}
