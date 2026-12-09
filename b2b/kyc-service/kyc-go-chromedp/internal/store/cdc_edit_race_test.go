package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func testCDCReleaseEditRace(t *testing.T, st Store, maps CDCMaps, watch CDCWatch) {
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
		a, err := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
		if err != nil {
			t.Fatal(err)
		}
		old, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_edit_race", Payload: []byte(`{"revision":"old"}`)})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := st.ClaimJobFor(ctx, "edit-worker", []string{"cdc_edit_race"})
		if err != nil || claim == nil {
			t.Fatal("claim failed", err)
		}
		if _, err := maps.PinClaimedCDCJob(ctx, old.ID, claim.WorkerID, claim.Attempts); err != nil {
			t.Fatal(err)
		}
		if _, err := watch.HoldClaimedCDCJob(ctx, old.ID, claim.WorkerID, claim.Attempts, "52"); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan error, 2)
		go func() {
			<-start
			_, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_edit_race", Payload: []byte(`{"revision":"new"}`)})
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
		runnable := 0
		for _, j := range jobs {
			if j.Status == JobPending || j.Status == JobRetry || j.Status == JobWaitingCDC {
				runnable++
				var payload struct {
					Revision string `json:"revision"`
				}
				_ = json.Unmarshal(j.Payload, &payload)
				if payload.Revision != "new" {
					t.Fatal("release revived stale applicant input")
				}
			}
			_ = st.CompleteJob(ctx, j.ID)
		}
		if runnable != 1 {
			t.Fatalf("runnable jobs = %d", runnable)
		}
		if err := maps.ActivateCDCMap(ctx, candidate.Version(), initial.Version()); err != nil {
			t.Fatal(err)
		}
	}
}
func TestMemoryCDCReleaseDoesNotReviveOlderInput(t *testing.T) {
	st := NewMemory()
	testCDCReleaseEditRace(t, st, st, st)
}
func TestPostgresCDCReleaseDoesNotReviveOlderInput(t *testing.T) {
	st := cdcPostgresForTest(t)
	testCDCReleaseEditRace(t, st, st, st)
}
