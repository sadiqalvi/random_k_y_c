package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestCDCWaitingReachesPublicAndSealedJourney(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011"})
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity"})
	c, _ := st.ClaimJob(ctx, "worker")
	if _, err := st.PinClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.HoldClaimedCDCJob(ctx, j.ID, c.WorkerID, c.Attempts, "50"); err != nil || !ok {
		t.Fatal("cannot hold", err)
	}
	for _, read := range []func() map[string]any{func() map[string]any {
		j, err := s.journeyFor(ctx, a.Tenant, a)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}, func() map[string]any { return s.safeJourney(ctx, a) }} {
		out := read()
		if out["next"] != "waiting_for_cdc_update" || out["action"] != "wait" || out["detail"] != cdcmap.WaitingDetail {
			t.Fatalf("wrong waiting journey: %v", out)
		}
	}
	if got := jobStatus(store.Job{Status: store.JobWaitingCDC}); got.Done || got.Succeeded {
		t.Fatal("holding is terminal")
	}
}

func TestCDCContinuationKeepsOriginalPollingIdentity(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011"})
	first, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity"})
	second, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", CDCContinuationOf: first.ID})
	_ = st.SetJobResult(ctx, first.ID, `{"next":"continuing","continuation_job_id":"`+second.ID+`"}`)
	_ = st.SetJobResult(ctx, second.ID, `{"next":"form"}`)
	_ = st.CompleteJob(ctx, second.ID)
	first, _ = st.GetJob(ctx, a.Tenant, a.ID, first.ID)
	resolved, err := s.cdcContinuation(ctx, first)
	if err != nil || resolved.ID != first.ID || resolved.Status != store.JobCompleted {
		t.Fatal("continuation polling failed", err)
	}
	var result map[string]string
	if json.Unmarshal([]byte(resolved.Result), &result) != nil || result["next"] != "form" {
		t.Fatal("did not return successor result")
	}
}
