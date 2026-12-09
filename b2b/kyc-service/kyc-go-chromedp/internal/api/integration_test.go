package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// fakeCGPSession is a no-op CGP transport: every submit "succeeds" so the loop can
// be exercised without a browser or a live portal (no real OTP is ever sent).
type fakeCGPSession struct{}

func (fakeCGPSession) Get(_ context.Context, url string) (string, error) {
	if strings.Contains(url, cgp.IdentityPage) { // page 50: biometric already verified
		return `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">`, nil
	}
	return "", nil
}
func (fakeCGPSession) Submit(context.Context, cgp.SubmitSpec) (cgp.SubmitResult, error) {
	return cgp.SubmitResult{OK: true, NextQuery: map[string]string{}}, nil
}
func (fakeCGPSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (fakeCGPSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (fakeCGPSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	return nil, nil
}
func (fakeCGPSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*cgp.PagePrompt, error) {
	return nil, nil
}
func (fakeCGPSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]cgp.DomDiagnostic, error) {
	return nil, nil
}

type fakeCGPProvider struct{}

func (fakeCGPProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return fakeCGPSession{}, func() {}, nil
}

// TestFullLoop_EnqueueWorkerCheck drives the real API + real worker pool + real
// identity handler over an in-memory store: POST a sub-step, let the worker run it,
// then POLL the checker endpoint until the job reports success with its detail.
func TestFullLoop_EnqueueWorkerCheck(t *testing.T) {
	st := store.NewMemory()

	reg := worker.NewRegistry()
	reg.Register("identity", steps.Identity(fakeCGPProvider{}, st))

	cfg := worker.DefaultConfig()
	cfg.PollInterval = 10 * time.Millisecond
	pool := worker.New(st, reg, cfg, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go pool.Run(ctx)

	h := New(st, stubAuth{}).Router()

	// Create the application.
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create app = %d", rec.Code)
	}
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	// Enqueue an email-OTP send sub-step (payload carries the CGP password + email).
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity",
		`{"password":"pw","sub_step":"email_send","email":"applicant@example.com"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("enqueue = %d body=%s", rec.Code, rec.Body.String())
	}
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)

	// Poll the checker until the job is Done (the worker processed it).
	var js jobStatusResp
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec = do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/jobs/"+er.JobID, "", "readonly", "s3cret")
		if rec.Code != 200 {
			t.Fatalf("poll = %d", rec.Code)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &js)
		if js.Done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if !js.Done || !js.Succeeded {
		t.Fatalf("job did not complete successfully in time: %+v", js)
	}
	var res struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(js.Result, &res); err != nil {
		t.Fatalf("result not JSON: %s", string(js.Result))
	}
	if !res.OK {
		t.Fatalf("result not ok: %+v", res)
	}
}
