package store

import (
	"context"
	"testing"
	"time"
)

func TestClaimJobFor_LaneFilter(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	if got, _ := m.ClaimJobFor(ctx, "w", []string{"personal"}); got != nil {
		t.Fatalf("personal lane must not claim an identity job, got %+v", got)
	}
	got, _ := m.ClaimJobFor(ctx, "w", []string{"identity"})
	if got == nil || got.Step != "identity" {
		t.Fatalf("identity lane should claim it, got %+v", got)
	}
}

func TestFencedCompleteAndFail(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	first, _ := m.ClaimJob(ctx, "w1")
	// Reaped and re-claimed: attempt 2 belongs to w2.
	_, _ = m.RecoverStaleJobs(ctx, 0)
	second, _ := m.ClaimJob(ctx, "w2")
	if second == nil || second.Attempts != 2 {
		t.Fatalf("expected re-claim with attempt 2, got %+v", second)
	}
	if ok, _ := m.CompleteClaimedJob(ctx, j.ID, "w1", first.Attempts); ok {
		t.Fatal("stale claim must not complete the job")
	}
	if ok, _ := m.RenewJobLease(ctx, j.ID, "w1", first.Attempts); ok {
		t.Fatal("stale claim must not renew")
	}
	if ok, _ := m.FailClaimedJob(ctx, j.ID, "w2", second.Attempts, "boom", true, 0); !ok {
		t.Fatal("current claim must be able to record its outcome")
	}
	got, _ := m.GetJob(ctx, "t1", a.ID, j.ID)
	if got.Status != JobFailed || got.LastError != "boom" {
		t.Fatalf("got %+v", got)
	}
}

func TestCreateApplication_UniquePerTenantCNIC(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	if _, err := m.CreateApplication(ctx, Application{Tenant: "t1", CNIC: a.CNIC}); err != ErrConflict {
		t.Fatalf("second application for the same CNIC must conflict, got %v", err)
	}
	if _, err := m.CreateApplication(ctx, Application{Tenant: "t2", CNIC: a.CNIC}); err != nil {
		t.Fatalf("another tenant may onboard the same CNIC: %v", err)
	}
	got, err := m.GetApplicationByCNIC(ctx, "t1", a.CNIC)
	if err != nil || got.ID != a.ID {
		t.Fatalf("lookup by CNIC: %+v %v", got, err)
	}
}

func TestStatusScanFeed_CadenceAcrossTenants(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a, _ := m.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "1", Status: "SUBMITTED"})
	b, _ := m.CreateApplication(ctx, Application{Tenant: "t2", CNIC: "2", Status: "SUBMITTED"})
	_, _ = m.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "3", Status: "IN_PROGRESS"})
	due, _ := m.ListApplicationsDueForStatusScan(ctx, []string{"SUBMITTED"}, 30*time.Minute, 10)
	if len(due) != 2 {
		t.Fatalf("both tenants' submitted apps are due, got %d", len(due))
	}
	_ = m.MarkStatusScanned(ctx, a.ID, time.Now())
	due, _ = m.ListApplicationsDueForStatusScan(ctx, []string{"SUBMITTED"}, 30*time.Minute, 10)
	if len(due) != 1 || due[0].ID != b.ID {
		t.Fatalf("a was just scanned; only b is due, got %+v", due)
	}
}
