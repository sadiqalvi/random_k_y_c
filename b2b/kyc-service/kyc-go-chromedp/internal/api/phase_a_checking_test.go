package api

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Partner report #5 (2026-11-30): after the sign-in, the hosted page queued CDC's
// page 50 read itself, and the issue-date step showed until it ended. Now kyc-api
// queues it for every client (D11) and the journey says checking_cdc meanwhile;
// at most one read in ten minutes, and a failed read lets the steps show.
// Phase B1 (owner, 2026-11-30): the read is never a wait: canonical next is the
// form throughout, checking_cdc is the flag, and the drawer draws no step while it
// runs (the issue date once a read failed).
func TestPage50ReadIsQueuedByTheServer(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	ctx := context.Background()
	// Signed in on CDC (a position past sign-up), page 50 never read.
	if e := f.s.st.UpdateProgress(ctx, "t1", f.app.ID, "resume:home"); e != nil {
		t.Fatal(e)
	}
	reads := func() []store.Job {
		t.Helper()
		jobs, _ := f.s.st.ListJobs(ctx, "t1", f.app.ID)
		var out []store.Job
		for _, j := range jobs {
			if j.Step == "identity" && feed.Page50ReadSubStep(j.Payload) {
				out = append(out, j)
			}
		}
		return out
	}
	next := func() (string, bool) {
		t.Helper()
		app, _ := f.s.st.GetApplication(ctx, "t1", f.app.ID)
		j := f.s.canonicalFor(ctx, app, true)
		if j.Next != "personal" {
			t.Fatalf("form-first: canonical next %s", j.Next)
		}
		return j.Drawer.Step, j.CheckingCDC
	}
	if n, checking := next(); n != "" || !checking || len(reads()) != 1 {
		t.Fatalf("first read: drawer step=%s checking=%v reads=%d", n, checking, len(reads()))
	}
	if n, _ := next(); n != "" || len(reads()) != 1 {
		t.Fatalf("second read queued again: drawer step=%s reads=%d", n, len(reads()))
	}
	// The read failed: the steps show, and no new read is queued within ten minutes.
	if e := f.s.st.FailJob(ctx, reads()[0].ID, "synthetic", true, 0); e != nil {
		t.Fatal(e)
	}
	if n, checking := next(); n != "issue_date" || checking || len(reads()) != 1 {
		t.Fatalf("after a failed read: drawer step=%s checking=%v reads=%d", n, checking, len(reads()))
	}
}
