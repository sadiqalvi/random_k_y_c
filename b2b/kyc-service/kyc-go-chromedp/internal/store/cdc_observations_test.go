package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func testCDCWatch(t *testing.T, st Store, maps CDCMaps, watch CDCWatch) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_watch_test", Payload: []byte(`{"sub_step":"all"}`)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.ClaimJobFor(ctx, "watch-worker", []string{"cdc_watch_test"})
	t.Cleanup(func() { _ = st.CompleteJob(context.Background(), j.ID) })
	if err != nil || c == nil {
		t.Fatal("could not claim", err)
	}
	version, err := maps.PinClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts)
	if err != nil {
		t.Fatal(err)
	}
	o := cdcmap.Observation{Version: version, Page: "52", Controls: []cdcmap.ObservedControl{{ID: "P52_APPLICANT_NAME", Kind: "text", Required: true, Visible: true}}, Complete: false}
	if err := watch.RecordCDCObservation(ctx, j.ID, "lost-worker", c.Attempts, o); !errors.Is(err, ErrConflict) {
		t.Fatal("stale worker recorded drift")
	}
	if err := watch.RecordCDCObservation(ctx, j.ID, c.WorkerID, c.Attempts, o); err != nil {
		t.Fatal(err)
	}
	if blocked, err := watch.CDCPageBlocked(ctx, "52"); err != nil || !blocked {
		t.Fatal("affected page not blocked")
	}
	if blocked, err := watch.CDCPageBlocked(ctx, "55"); err != nil || blocked {
		t.Fatal("unaffected page blocked")
	}
	if ok, err := watch.HoldClaimedCDCJob(ctx, j.ID, "lost-worker", c.Attempts, "52"); err != nil || ok {
		t.Fatal("stale claim could hold")
	}
	if ok, err := watch.HoldClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts, "52"); err != nil || !ok {
		t.Fatal("hold failed", err)
	}
	waiting, err := st.GetJob(ctx, a.Tenant, a.ID, j.ID)
	if err != nil || waiting.Status != JobWaitingCDC || waiting.Attempts != 0 || waiting.CDCMapVersion != version {
		t.Fatal("hold changed pin or spent retries")
	}
	if claim, err := st.ClaimJobFor(ctx, "other", []string{"cdc_watch_test"}); err != nil || claim != nil {
		t.Fatal("held job ran again")
	}
	// A different identity can still be executing the old map when release lands.
	lateApp, e := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
	if e != nil {
		t.Fatal(e)
	}
	lateJob, e := st.EnqueueJob(ctx, Job{Tenant: lateApp.Tenant, ApplicationID: lateApp.ID, Step: "cdc_late"})
	if e != nil {
		t.Fatal(e)
	}
	late, e := st.ClaimJobFor(ctx, "late-worker", []string{"cdc_late"})
	if e != nil || late == nil {
		t.Fatal("late claim", e)
	}
	if _, e := maps.PinClaimedCDCJob(ctx, lateJob.ID, late.WorkerID, late.Attempts); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		jobs, _ := st.ListJobs(context.Background(), lateApp.Tenant, lateApp.ID)
		for _, job := range jobs {
			_ = st.CompleteJob(context.Background(), job.ID)
		}
	})
	candidate := candidateCDCMap(t)
	if err := maps.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := maps.ActivateCDCMap(ctx, version, candidate.Version()); err != nil {
		t.Fatal(err)
	}
	if e := watch.RecordCDCObservation(ctx, lateJob.ID, late.WorkerID, late.Attempts, o); e != nil {
		t.Fatal(e)
	}
	if blocked, e := watch.CDCPageBlocked(ctx, "52"); e != nil || blocked {
		t.Fatal("stale observation froze current release", e)
	}
	if blocked, e := watch.CDCPageBlocked(ctx, "52", version); e != nil || !blocked {
		t.Fatal("old execution was not held", e)
	}
	if ok, e := watch.HoldClaimedCDCJob(ctx, lateJob.ID, late.WorkerID, late.Attempts, "52"); e != nil || !ok {
		t.Fatal(e)
	}
	stopped, e := st.GetJob(ctx, lateApp.Tenant, lateApp.ID, lateJob.ID)
	if e != nil || stopped.Status != JobSuperseded || stopped.CDCMapVersion != version {
		t.Fatal("old execution did not continue on current release", e)
	}
	next, err := st.ClaimJobFor(ctx, "resumed", []string{"cdc_watch_test"})
	if err != nil || next == nil {
		t.Fatal("no continuation", err)
	}
	if next.ID == j.ID || next.CDCContinuationOf != j.ID || next.CDCMapVersion != candidate.Version() || string(next.Payload) != string(j.Payload) {
		t.Fatal("invalid continuation")
	}
	original, _ := st.GetJob(ctx, a.Tenant, a.ID, j.ID)
	if original.Status != JobSuperseded || original.CDCMapVersion != version {
		t.Fatal("stopped job's original pin changed")
	}
	if _, err := st.CompleteClaimedJob(ctx, next.ID, next.WorkerID, next.Attempts); err != nil {
		t.Fatal(err)
	}
	if err := maps.ActivateCDCMap(ctx, candidate.Version(), version); err != nil {
		t.Fatal(err)
	}
}
func TestMemoryCDCWatch(t *testing.T)   { st := NewMemory(); testCDCWatch(t, st, st, st) }
func TestPostgresCDCWatch(t *testing.T) { st := cdcPostgresForTest(t); testCDCWatch(t, st, st, st) }
