package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// The silent ops hold as the person and the partner read it (owner, 2026-12-14): a
// submission held for pyPSX's team is a send in progress, everywhere; never a failure,
// never a reason, never the team's own words.

// heldApp makes an application whose submission is held for pyPSX (claimed, then held as the
// worker does), with the team's result on the job.
func heldApp(t *testing.T, st *store.Memory) (store.Application, store.Job) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", BrokerCode: "00208", Status: "IN_PROGRESS", CurrentPage: "submission:personal"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateProgress(ctx, "t1", a.ID, "submission:personal")
	// A hosted application: the partner reads its masked view (safeApp), as every live one.
	if err := st.ManagedUpdate(ctx, "partner-ui:t1:"+a.ID, func(raw *json.RawMessage) error { *raw = json.RawMessage(`{"enabled":true}`); return nil }); err != nil {
		t.Fatal(err)
	}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "submission", Payload: []byte(`{}`)})
	c, _ := st.ClaimJobFor(ctx, "w", nil)
	_ = st.SetJobResult(ctx, j.ID, `{"ok":false,"sub_step":"submission","phase":"personal","completed":["status_check"],"held_for_ops":true,"fault":"pypsx_filled_field","section":"personal","problems":[{"section":"personal","message":"cgp validation 52/Proceed_mobile: Mailing Address Province must be filled"}]}`)
	if ok, err := st.HoldClaimedOpsJob(ctx, j.ID, "w", c.Attempts, store.OpsHoldSpec{Fault: "pypsx_filled_field", Signature: "pypsx_filled_field|52|mailing_province",
		Reason: "submission: held for pyPSX in personal: cgp validation 52/Proceed_mobile: Mailing Address Province must be filled"}); err != nil || !ok {
		t.Fatal("hold", err)
	}
	return a, j
}

func TestHeldSubmissionReadsAsSending(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	a, j := heldApp(t, st)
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
	// The application: being sent.
	app := get("/v1/kyc/applications/" + a.ID)
	if app["status"] != "submitting" || app["stage_key"] != "submitting" || app["stage"] != "Sending to CDC" {
		t.Fatalf("application %v %v %v", app["status"], app["stage_key"], app["stage"])
	}
	// The job, alone and in the list: running, no error, no reason, only where the send is.
	first := func(m map[string]any) map[string]any { // the masked view answers {"jobs":[...]} for one job too
		if list, ok := m["jobs"].([]any); ok && len(list) > 0 {
			return list[0].(map[string]any)
		}
		return m
	}
	for _, body := range []map[string]any{first(get("/v1/kyc/applications/" + a.ID + "/jobs/" + j.ID)), first(get("/v1/kyc/applications/" + a.ID + "/jobs"))} {
		raw, _ := json.Marshal(body)
		if body["status"] != store.JobClaimed || (body["done"] != nil && body["done"] != false) || body["error"] != nil || (body["state"] != nil && body["state"] != "ok") {
			t.Fatalf("job %s", raw)
		}
		for _, leak := range []string{"WAITING_PYPSX", "held_for_ops", "pypsx_filled_field", "Province", "problems", "fault"} {
			if bytes.Contains(raw, []byte(leak)) {
				t.Fatalf("the job shows %q: %s", leak, raw)
			}
		}
		if res, ok := body["result"].(map[string]any); ok && res["phase"] != "personal" {
			t.Fatalf("progress lost: %s", raw)
		}
	}
	// A hosted application's partner cannot submit through the API (own_app_retired); on an
	// API-made one, Submit again gets the held job back and queues nothing (the draft is not
	// even complete).
	pa, pj := heldAppAgain(t, st)
	rec := do(t, h, "POST", "/v1/kyc/applications/"+pa.ID+"/submit", `{"declaration_accepted":true}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), pj.ID) || strings.Contains(rec.Body.String(), "WAITING_PYPSX") {
		t.Fatalf("submit again: %d %s", rec.Code, rec.Body.String())
	}
	if jobs, _ := st.ListJobs(context.Background(), "t1", pa.ID); len(jobs) != 1 {
		t.Fatalf("%d jobs", len(jobs))
	}
	// Its raw read (an admin key's) shows the held job running, without the team's words.
	rec = do(t, h, "GET", "/v1/admin/kyc/applications/"+pa.ID, "", "good", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), pj.ID) || strings.Contains(rec.Body.String(), "WAITING_PYPSX") || strings.Contains(rec.Body.String(), "held_for_ops") {
		t.Fatalf("admin read %s", rec.Body.String())
	}
	// The canonical journey's signals: running, not failed. Webhooks: nothing to send.
	stored, _ := st.GetApplication(context.Background(), "t1", a.ID)
	sig := feed.Signals(context.Background(), st, stored, time.Now())
	if !sig.SubmissionRunning || sig.SubmissionFailed {
		t.Fatalf("signals running=%v failed=%v", sig.SubmissionRunning, sig.SubmissionFailed)
	}
	if cat, action := webhooks.Category(stored, "submitting"); cat != "" || action {
		t.Fatalf("a webhook would go: %q %v", cat, action)
	}
	if strings.HasPrefix(stored.CurrentPage, "submission:action_required:") || stored.LastError != "" {
		t.Fatalf("application %s %q", stored.CurrentPage, stored.LastError)
	}
	if got, _ := st.ErrorsFor(context.Background(), "t1", a.ID, time.Time{}, 0); len(got) != 0 {
		t.Fatalf("partner error log %+v", got)
	}
}

// D4: the hosted page's calm line, from the server, after two hours of sending; not before,
// and not for a wait on CDC's form (its own sentence).
func TestLongWaitNotice(t *testing.T) {
	st := store.NewMemory()
	s := New(st, stubAuth{})
	_, j := heldApp(t, st)
	held, _ := st.GetJob(context.Background(), "t1", j.ApplicationID, j.ID)
	defer func(old func() time.Time) { jobNow = old }(jobNow)
	jobNow = func() time.Time { return held.CreatedAt.Add(opshold.LongWait - time.Minute) }
	if n := s.pageJob(context.Background(), held).Notice; n != "" {
		t.Fatalf("notice before two hours: %q", n)
	}
	jobNow = func() time.Time { return held.CreatedAt.Add(opshold.LongWait) }
	if n := s.pageJob(context.Background(), held).Notice; n != opshold.LongWaitNotice {
		t.Fatalf("notice %q", n)
	}
	waiting := held
	waiting.Status = store.JobWaitingCDC
	if n := s.pageJob(context.Background(), waiting).Notice; n != "" {
		t.Fatalf("notice on a wait for CDC's form: %q", n)
	}
	done := held
	done.Status = store.JobCompleted
	if n := s.pageJob(context.Background(), done).Notice; n != "" {
		t.Fatalf("notice on a finished send: %q", n)
	}
}

func opsPost(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// D5: the team's routes. Internal token only; list, show, replay (refused on the same build
// without a reason), release, the breaker.
func TestOpsHoldRoutes(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	_, j := heldApp(t, st)
	if rec := httptest.NewRecorder(); true {
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/internal/kyc/ops/holds", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("no token: %d", rec.Code)
		}
	}
	rec := doInternal(t, h, "GET", "/v1/internal/kyc/ops/holds")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), j.ID) || strings.Contains(rec.Body.String(), "4210100000011") {
		t.Fatalf("list %d %s", rec.Code, rec.Body.String())
	}
	if rec := doInternal(t, h, "GET", "/v1/internal/kyc/ops/holds/"+j.ID); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"audit"`) {
		t.Fatalf("show %d %s", rec.Code, rec.Body.String())
	}
	if rec := doInternal(t, h, "GET", "/v1/internal/kyc/ops/holds/nope"); rec.Code != 404 {
		t.Fatalf("unknown %d", rec.Code)
	}
	if rec := opsPost(t, h, "/v1/internal/kyc/ops/holds/"+j.ID+"/replay", `{}`); rec.Code != 422 {
		t.Fatalf("replay with no name: %d %s", rec.Code, rec.Body.String())
	}
	rec = opsPost(t, h, "/v1/internal/kyc/ops/holds/"+j.ID+"/replay", `{"by":"sadiq","why":"province wait fixed"}`)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "check_job_id") {
		t.Fatalf("replay %d %s", rec.Code, rec.Body.String())
	}
	if rec := opsPost(t, h, "/v1/internal/kyc/ops/holds/"+j.ID+"/replay", `{"by":"sadiq","why":"again"}`); rec.Code != 409 || !strings.Contains(rec.Body.String(), "PYPSX-2303") {
		t.Fatalf("second replay %d %s", rec.Code, rec.Body.String())
	}
	if rec := doInternal(t, h, "GET", "/v1/internal/kyc/ops/breaker"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"tripped":false`) {
		t.Fatalf("breaker %d %s", rec.Code, rec.Body.String())
	}
	if rec := opsPost(t, h, "/v1/internal/kyc/ops/breaker/clear", `{"by":"sadiq","why":"x"}`); rec.Code != 409 {
		t.Fatalf("clear an untripped breaker: %d", rec.Code)
	}
	_, j2 := heldAppAgain(t, st)
	if rec := opsPost(t, h, "/v1/internal/kyc/ops/holds/"+j2.ID+"/release", `{"by":"sadiq","why":"the person's own answer"}`); rec.Code != 200 {
		t.Fatalf("release %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := st.GetJob(context.Background(), "t1", j2.ApplicationID, j2.ID); got.Status != store.JobFailed {
		t.Fatalf("released job %s", got.Status)
	}
}

func heldAppAgain(t *testing.T, st *store.Memory) (store.Application, store.Job) {
	t.Helper()
	ctx := context.Background()
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000022", BrokerCode: "00208", Status: "IN_PROGRESS"})
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "submission", Payload: []byte(`{}`)})
	c, _ := st.ClaimJobFor(ctx, "w", []string{"submission"})
	if c == nil || c.ID != j.ID {
		t.Fatal("claim")
	}
	if ok, _ := st.HoldClaimedOpsJob(ctx, j.ID, "w", c.Attempts, store.OpsHoldSpec{Fault: "pypsx_internal", Signature: "pypsx_internal|asset_class|"}); !ok {
		t.Fatal("hold")
	}
	return a, j
}
