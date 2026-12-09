package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func candidateCDCMap(t *testing.T) *cdcmap.Snapshot {
	t.Helper()
	var pages []cdcmap.Page
	if err := json.Unmarshal(cdcmap.Baseline().Encode(), &pages); err != nil {
		t.Fatal(err)
	}
	for i := range pages {
		if pages[i].ID == "52" {
			f := pages[i].Fields["P52_FULL_NAME"]
			f.Name = "P52_APPLICANT_NAME"
			f.Variants = nil
			pages[i].Fields["P52_FULL_NAME"] = f
		}
	}
	raw, _ := json.Marshal(pages)
	s, err := cdcmap.DecodeArtifact(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testCDCMaps(t *testing.T, st Store, maps CDCMaps) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_test"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := st.ClaimJobFor(ctx, "cdc-worker", []string{"cdc_test"})
	t.Cleanup(func() { _ = st.CompleteJob(context.Background(), j.ID) })
	if err != nil || claim == nil || claim.ID != j.ID {
		t.Fatalf("claim: %v", err)
	}
	first, err := maps.PinClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := maps.LoadCDCMap(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	candidate := candidateCDCMap(t)
	if err := maps.SaveProvenCDCMap(ctx, candidate, nil); err == nil {
		t.Fatal("nil proof accepted")
	}
	if err := maps.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return errors.New("failed proof") }); err == nil {
		t.Fatal("failed proof accepted")
	}
	if err := maps.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := maps.ActivateCDCMap(ctx, "stale", candidate.Version()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale release: %v", err)
	}
	if err := maps.ActivateCDCMap(ctx, initial.Version(), candidate.Version()); err != nil {
		t.Fatal(err)
	}
	second, err := maps.PinClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts)
	if err != nil || second != first {
		t.Fatal("in-flight job changed map")
	}
	if _, err := maps.PinClaimedCDCJob(ctx, j.ID, "stale-worker", claim.Attempts); !errors.Is(err, ErrConflict) {
		t.Fatal("lost claim could pin")
	}
	if _, err := st.FailClaimedJob(ctx, j.ID, claim.WorkerID, claim.Attempts, "retry", false, 0); err != nil {
		t.Fatal(err)
	}
	retry, err := st.ClaimJobFor(ctx, "cdc-worker-2", []string{"cdc_test"})
	if err != nil || retry == nil {
		t.Fatalf("retry: %v", err)
	}
	pinned, err := maps.PinClaimedCDCJob(ctx, j.ID, retry.WorkerID, retry.Attempts)
	if err != nil || pinned != first {
		t.Fatal("retry changed map")
	}
	stored, err := st.GetJob(ctx, a.Tenant, a.ID, j.ID)
	if err != nil || stored.CDCMapVersion != first {
		t.Fatal("pin not durable in job read")
	}
	if _, err := maps.LoadCDCMap(ctx, initial.Version()); err != nil {
		t.Fatal("previous version lost")
	}
	if err := maps.ActivateCDCMap(ctx, candidate.Version(), initial.Version()); err != nil {
		t.Fatal("rollback failed", err)
	}
	if _, err := st.CompleteClaimedJob(ctx, j.ID, retry.WorkerID, retry.Attempts); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryCDCMaps(t *testing.T)   { st := NewMemory(); testCDCMaps(t, st, st) }
func TestPostgresCDCMaps(t *testing.T) { st := cdcPostgresForTest(t); testCDCMaps(t, st, st) }

func TestPostgresCDCActiveArtifactHashIsChecked(t *testing.T) {
	p := cdcPostgresForTest(t)
	ctx := context.Background()
	original, err := p.LoadCDCMap(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Repeat("f", 64)
	if _, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_maps(version,artifact) VALUES($1,$2::jsonb) ON CONFLICT DO NOTHING`, bad, cdcmap.Baseline().Encode()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE kyc_cdc_release SET active_version=$1 WHERE singleton`, bad); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = p.pool.Exec(ctx, `UPDATE kyc_cdc_release SET active_version=$1 WHERE singleton`, original.Version())
	}()
	if _, err := p.LoadCDCMap(ctx, ""); err == nil {
		t.Fatal("corrupt active artifact was accepted")
	}
}
