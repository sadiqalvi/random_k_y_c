package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-12-13: "instead of refreshing manually, when a person attempts to check
// their application status we fetch the latest update at that moment", beside the
// 30-minute weekday scans. Reading a submitted application (the application or its
// journey) queues one CDC status read when the last is older than 10 minutes and nothing
// else runs for it; the answer says checking until it ends.
func TestStatusCheckOnView(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", BrokerCode: "00208", Status: string(ledger.Submitted)})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) map[string]any {
		t.Helper()
		rec := do(t, h, "GET", path, "", "good", "s3cret")
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	checking := func(m map[string]any) bool {
		t.Helper()
		c, ok := m["status_check"].(map[string]any)
		if !ok {
			t.Fatalf("no status_check on a submitted application: %v", m)
		}
		return c["checking"] == true
	}
	scans := func() []store.Job {
		jobs, _ := st.ListJobs(ctx, "t1", a.ID)
		var out []store.Job
		for _, j := range jobs {
			if j.Step == steps.StatusScanStep {
				out = append(out, j)
			}
		}
		return out
	}

	// The partner's app reads the application and its journey together: one read.
	app := get("/v1/kyc/applications/" + a.ID)
	journey := get("/v1/kyc/applications/" + a.ID + "/journey")
	if !checking(app) || !checking(journey) || len(scans()) != 1 {
		t.Fatalf("one read queued and both answers say checking: %v %v, %d scans", app["status_check"], journey["status_check"], len(scans()))
	}
	// Read again while it is queued: still one.
	if !checking(get("/v1/kyc/applications/"+a.ID)) || len(scans()) != 1 {
		t.Fatalf("a second read was queued: %d", len(scans()))
	}
	// The read ends: CDC's status is stored now. Not checking, and nothing queued for 10 minutes.
	j := scans()[0]
	_ = st.CompleteJob(ctx, j.ID)
	if err := st.RecordCDCStatus(ctx, "t1", a.ID, "Approval Pending at Intermediary", "2026-158010", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	app = get("/v1/kyc/applications/" + a.ID)
	if checking(app) || len(scans()) != 1 {
		t.Fatalf("queued again inside the window: %v, %d scans", app["status_check"], len(scans()))
	}
	if c := app["status_check"].(map[string]any); c["checked_at"] == nil {
		t.Fatalf("checked_at missing: %v", c)
	}
	// Eleven minutes later (the last scan and CDC's read both older): read again.
	old := time.Now().Add(-11 * time.Minute)
	_ = st.MarkStatusScanned(ctx, a.ID, old)
	_ = st.RecordCDCStatus(ctx, "t1", a.ID, "Approval Pending at Intermediary", "2026-158010", nil, old)
	if !checking(get("/v1/kyc/applications/"+a.ID)) || len(scans()) != 2 {
		t.Fatalf("not read again after the window: %d scans", len(scans()))
	}
	// Another job of the application running (a correction being sent): nothing queued.
	for _, s := range scans() {
		_ = st.CompleteJob(ctx, s.ID)
	}
	_ = st.MarkStatusScanned(ctx, a.ID, old)
	if _, err := st.EnqueueJob(ctx, store.Job{ApplicationID: a.ID, Tenant: "t1", Step: steps.SubmissionStep, Payload: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if checking(get("/v1/kyc/applications/"+a.ID)) || len(scans()) != 2 {
		t.Fatalf("read queued while another job runs: %d scans", len(scans()))
	}
	// KYC_STATUS_CHECK_EVERY=off: only the 30-minute scans read CDC.
	t.Setenv("KYC_STATUS_CHECK_EVERY", "off")
	b, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000012", BrokerCode: "00208", Status: string(ledger.Submitted)})
	if checking(get("/v1/kyc/applications/" + b.ID)) {
		t.Fatal("read on view while switched off")
	}
	// An application not yet submitted: no status_check, nothing queued.
	c, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000013", BrokerCode: "00208", Status: string(ledger.InProgress)})
	t.Setenv("KYC_STATUS_CHECK_EVERY", "")
	if m := get("/v1/kyc/applications/" + c.ID); m["status_check"] != nil {
		t.Fatalf("status_check on an application in progress: %v", m["status_check"])
	}
	if jobs, _ := st.ListJobs(ctx, "t1", c.ID); len(jobs) != 0 {
		t.Fatalf("jobs queued for an application in progress: %+v", jobs)
	}
}

// The hosted page: opening it on a submitted application queues the read, and its
// state says checking, which the page shows and polls until the read ends.
func TestStatusCheckOnTheHostedPage(t *testing.T) {
	f := newUIFixture(t)
	f.verify("new")
	ctx := context.Background()
	if ok, err := f.s.st.TransitionStatus(ctx, f.app.Tenant, f.app.ID, ledger.Submitted); err != nil || !ok {
		t.Fatalf("submit: %v %v", ok, err)
	}
	// Nothing of the application left running from the fixture.
	jobs, _ := f.s.st.ListJobs(ctx, f.app.Tenant, f.app.ID)
	for _, j := range jobs {
		_ = f.s.st.CompleteJob(ctx, j.ID)
	}
	rec := f.hosted("state", map[string]any{})
	if rec.Code != 200 {
		t.Fatal("state", rec.Code, rec.Body.String())
	}
	var state struct {
		StatusCheck *StatusCheck `json:"status_check"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &state)
	if state.StatusCheck == nil || !state.StatusCheck.Checking {
		t.Fatalf("the hosted state of a submitted application: %s", rec.Body.String())
	}
	n := 0
	jobs, _ = f.s.st.ListJobs(ctx, f.app.Tenant, f.app.ID)
	for _, j := range jobs {
		if j.Step == steps.StatusScanStep {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d status reads queued by opening the page, want 1", n)
	}
}

// The masked reads of an application started in the secure fields carry it too.
func TestStatusCheckOnTheMaskedView(t *testing.T) {
	f := newUIFixture(t)
	ctx := context.Background()
	a := f.application0()
	a.Status = string(ledger.Submitted)
	m := f.s.safeApp(ctx, a)
	f.s.withStatusCheck(ctx, a, m)
	if c, ok := m["status_check"].(*StatusCheck); !ok || c == nil {
		t.Fatalf("masked view: %v", m["status_check"])
	}
}
