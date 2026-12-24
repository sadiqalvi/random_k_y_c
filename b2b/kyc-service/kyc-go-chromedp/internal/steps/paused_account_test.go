package steps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// known-issues #558 (owner, 2026-12-23): a paused test account is left alone by the
// 30-minute status scans as well as by the nightly walk, everyone else is scanned as
// before, and it is due again as soon as it is active.
func TestPausedTestAccountIsNotScanned(t *testing.T) {
	ctx := context.Background()
	loc := pakistanTime()
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, loc) // a Monday
	st := store.NewMemory()
	st.SetClock(func() time.Time { return now })
	fp := saveAccount(t, st, "4210100000011", "p1", "paused-one", store.StageBrokerDone, false)
	saveAccount(t, st, "4210100000022", "p2", "active-one", store.StageSubmitted, true)
	apps := map[string]string{}
	for _, cnic := range []string{"4210100000011", "4210100000022", "4210100000033"} { // the last is nobody's test account
		a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: cnic, Status: string(ledger.Submitted)})
		if err != nil {
			t.Fatal(err)
		}
		apps[cnic] = a.ID
	}
	scans := func(cnic string) int {
		jobs, _ := st.ListJobs(ctx, "t1", apps[cnic])
		return len(jobs)
	}
	if n := EnqueueDueStatusScans(ctx, st, 30*time.Minute, now, loc); n != 2 || scans("4210100000011") != 0 || scans("4210100000022") != 1 || scans("4210100000033") != 1 {
		t.Fatalf("queued %d: paused %d, active %d, applicant %d", n, scans("4210100000011"), scans("4210100000022"), scans("4210100000033"))
	}
	if err := st.SetCDCTestAccountActive(ctx, fp, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if n := EnqueueDueStatusScans(ctx, st, 30*time.Minute, now, loc); n != 1 || scans("4210100000011") != 1 {
		t.Fatalf("active again: queued %d, its scans %d", n, scans("4210100000011"))
	}
}

// The night's walk names a paused account and does not count it as skipped or failed, so
// the watchdog hears success.
func TestWalkNamesPausedAccounts(t *testing.T) {
	n := newWalkNight(t, nil)
	saveAccount(t, n.rc.Store.(*store.Memory), "4210100000099", "p", "paused-one", store.StageBrokerDone, false)
	_, out, err := walkAccounts(context.Background(), n.rc, n.file, n.all())
	if err != nil || len(out.Skipped) != 0 || len(out.Paused) != 1 || out.Paused[0] != "paused-one" {
		t.Fatalf("paused %v, skipped %v, err %v", out.Paused, out.Skipped, err)
	}
	if body := walkSummary("COMPLETED", time.Now(), nil, out, nil, nil); !strings.Contains(body, "paused by the owner, not walked: paused-one\n") {
		t.Fatalf("report:\n%s", body)
	}
}
