package store

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func cdcRaceClaim(t *testing.T, st Store, maps CDCMaps) (Application, Job, *Job) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_hold_race_" + NewID(), Payload: []byte(`{"revision":"old"}`)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.ClaimJobFor(ctx, "hold-worker", []string{j.Step})
	if err != nil || c == nil {
		t.Fatal("claim failed", err)
	}
	if _, err := maps.PinClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts); err != nil {
		t.Fatal(err)
	}
	return a, j, c
}
func testCDCHoldReleaseBoundary(t *testing.T, st Store, maps CDCMaps, watch CDCWatch) {
	t.Helper()
	ctx := context.Background()
	initial, err := maps.LoadCDCMap(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	candidate := candidateCDCMap(t)
	if err := maps.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		a, j, c := cdcRaceClaim(t, st, maps)
		start := make(chan struct{})
		done := make(chan error, 2)
		go func() {
			<-start
			_, err := watch.HoldClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts, "52")
			done <- err
		}()
		go func() { <-start; done <- maps.ActivateCDCMap(ctx, initial.Version(), candidate.Version()) }()
		close(start)
		for n := 0; n < 2; n++ {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		jobs, err := st.ListJobs(ctx, a.Tenant, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		successors := 0
		for _, job := range jobs {
			if job.Status == JobWaitingCDC {
				t.Fatal("concurrent release lost a hold")
			}
			if job.Status == JobPending {
				successors++
				if job.CDCContinuationOf != j.ID || job.CDCMapVersion != candidate.Version() {
					t.Fatal("invalid successor at release boundary")
				}
			}
			_ = st.CompleteJob(ctx, job.ID)
		}
		if successors != 1 {
			t.Fatalf("successors = %d", successors)
		}
		if err := maps.ActivateCDCMap(ctx, candidate.Version(), initial.Version()); err != nil {
			t.Fatal(err)
		}
	}
}
func testCDCLateHoldAfterNewEdit(t *testing.T, st Store, maps CDCMaps, watch CDCWatch) {
	t.Helper()
	ctx := context.Background()
	initial, err := maps.LoadCDCMap(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	candidate := candidateCDCMap(t)
	if err := maps.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	a, j, c := cdcRaceClaim(t, st, maps)
	// This edit arrives while the old job is still CLAIMED, so normal enqueue
	// coalescing cannot yet see the old job as WAITING_CDC.
	latest, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: j.Step, Payload: []byte(`{"revision":"new"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := maps.ActivateCDCMap(ctx, initial.Version(), candidate.Version()); err != nil {
		t.Fatal(err)
	}
	if _, err := watch.HoldClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts, "52"); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListJobs(ctx, a.Tenant, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Status == JobPending && job.ID != latest.ID {
			t.Fatal("late hold revived an older claimed snapshot")
		}
		if job.Status == JobWaitingCDC {
			t.Fatal("obsolete job left waiting")
		}
	}
}
func TestMemoryCDCHoldReleaseBoundary(t *testing.T) {
	st := NewMemory()
	testCDCHoldReleaseBoundary(t, st, st, st)
}
func TestPostgresCDCHoldReleaseBoundary(t *testing.T) {
	st := cdcPostgresForTest(t)
	testCDCHoldReleaseBoundary(t, st, st, st)
}
func TestMemoryCDCLateHoldAfterNewEdit(t *testing.T) {
	st := NewMemory()
	testCDCLateHoldAfterNewEdit(t, st, st, st)
}
func TestPostgresCDCLateHoldAfterNewEdit(t *testing.T) {
	st := cdcPostgresForTest(t)
	testCDCLateHoldAfterNewEdit(t, st, st, st)
}
