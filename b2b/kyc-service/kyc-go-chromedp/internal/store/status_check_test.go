package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

// The status check on view (owner, 2026-12-13; api/status_check.go): a read of a
// submitted application queues one CDC status read when the last one is older than the
// window, and the claim is atomic, so reads at the same moment queue one.
func claimStatusCheckContract(t *testing.T, st Store, tenant, cnic, cnic2 string) {
	t.Helper()
	ctx := context.Background()
	every := 10 * time.Minute
	a, err := st.CreateApplication(ctx, Application{Tenant: tenant, CNIC: cnic, Status: string(ledger.Submitted)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	claim := func(at time.Time) bool {
		t.Helper()
		ok, err := st.ClaimStatusCheck(ctx, a.ID, at, every)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	// Never read: due, once.
	if !claim(now) {
		t.Fatal("a submitted application never read is due")
	}
	if claim(now.Add(time.Second)) {
		t.Fatal("claimed twice within the window")
	}
	got, err := st.GetApplication(ctx, tenant, a.ID)
	if err != nil || got.LastStatusScanAt == nil || got.LastStatusScanAt.Sub(now).Abs() > time.Second {
		t.Fatalf("the claim stamps last_status_scan_at (the 30-minute scans count from it): %v %v", got.LastStatusScanAt, err)
	}
	// The last scan is old but CDC was read two minutes ago (a submission's own read).
	if err := st.MarkStatusScanned(ctx, a.ID, now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCDCStatus(ctx, tenant, a.ID, "Approval Pending at Intermediary", "2026-1", nil, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if claim(now) {
		t.Fatal("claimed although CDC was read two minutes ago")
	}
	// Both older than the window: due again, and only one of eight readers at once gets it.
	if err := st.RecordCDCStatus(ctx, tenant, a.ID, "Approval Pending at Intermediary", "2026-1", nil, now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := st.ClaimStatusCheck(ctx, a.ID, now, every); err == nil && ok {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d readers at once claimed the read, want 1", won.Load())
	}
	// Only a submitted application is read.
	b, err := st.CreateApplication(ctx, Application{Tenant: tenant, CNIC: cnic2, Status: string(ledger.InProgress)})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClaimStatusCheck(ctx, b.ID, now, every); err != nil || ok {
		t.Fatalf("an application in progress was claimed: %v %v", ok, err)
	}
}

func TestClaimStatusCheck_Memory(t *testing.T) {
	claimStatusCheckContract(t, NewMemory(), "t1", "4210100000011", "4210100000012")
}

func TestPostgres_ClaimStatusCheck(t *testing.T) {
	p := pgForTest(t)
	stamp := time.Now().Format("150405")
	claimStatusCheckContract(t, p, "pgtest-"+NewID()[:8], "42101"+stamp+"31", "42101"+stamp+"32")
}
