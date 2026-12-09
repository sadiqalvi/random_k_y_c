package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestForgotPassword_Routes(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	for _, tc := range []struct{ path, body string }{
		{"/forgot-password", `{}`},
		{"/forgot-password/resend", `{}`},
		{"/forgot-password/reset", `{"email_otp":"111111","sms_otp":"222222","new_password":"NewPass#12ab","confirm_password":"NewPass#12ab"}`},
		{"/forgot-password/cancel", `{}`},
	} {
		path := "/v1/kyc/applications/" + app.ID + tc.path
		rec = do(t, h, "POST", path, tc.body, "good", "s3cret")
		var er enqueueResp
		_ = json.Unmarshal(rec.Body.Bytes(), &er)
		if rec.Code != http.StatusAccepted || er.Step != "password_reset" || er.JobID == "" {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if rec = do(t, h, "POST", path, tc.body, "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s auth: want 401, got %d", tc.path, rec.Code)
		}
		if rec = do(t, h, "POST", path, tc.body, "other", "s3cret"); rec.Code != http.StatusNotFound {
			t.Fatalf("%s tenant: want 404, got %d", tc.path, rec.Code)
		}
	}
}

// Mistakes the API can see are a 422 at once; nothing is queued.
func TestForgotPassword_ResetChecksUpFront(t *testing.T) {
	h, st := newTestServerWithStore()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	for body, code := range map[string]string{
		`{"sms_otp":"2","new_password":"NewPass#12ab","confirm_password":"NewPass#12ab"}`:               "PYPSX-2413",
		`{"email_otp":"1","sms_otp":"2","confirm_password":"NewPass#12ab"}`:                             "PYPSX-2413",
		`{"email_otp":"1","sms_otp":"2","new_password":"NewPass#12ab"}`:                                 "PYPSX-2413",
		`{"email_otp":"1","sms_otp":"2","new_password":"NewPass#12ab","confirm_password":"Other#12ab"}`: "PYPSX-2421",
		`{"email_otp":"1","sms_otp":"2","new_password":"weakpass","confirm_password":"weakpass"}`:       "PYPSX-2420",
	} {
		rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/forgot-password/reset", body, "good", "s3cret")
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), code) {
			t.Fatalf("%s: want 422 %s, got %d %s", body, code, rec.Code, rec.Body.String())
		}
	}
	jobs, _ := st.ListJobs(context.Background(), "t1", app.ID)
	if len(jobs) != 0 {
		t.Fatalf("nothing may be queued: %d jobs", len(jobs))
	}
}

// The new password is parked in the vault, never stored in the job; the
// confirmation is not kept at all.
func TestForgotPassword_ResetParksNewPassword(t *testing.T) {
	fs := newFakeStasher()
	h, st := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/forgot-password/reset",
		`{"email_otp":"111111","sms_otp":"222222","new_password":"NewPass#12ab","confirm_password":"NewPass#12ab"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body.String())
	}
	if fs.stashed[app.ID] != "NewPass#12ab" {
		t.Fatalf("new password not parked: %v", fs.stashed)
	}
	jobs, _ := st.ListJobs(context.Background(), "t1", app.ID)
	if len(jobs) != 1 {
		t.Fatalf("jobs: %d", len(jobs))
	}
	p := string(jobs[0].Payload)
	if strings.Contains(p, "NewPass") || !strings.Contains(p, `"password_parked"`) || !strings.Contains(p, `"sub_step":"reset"`) {
		t.Fatalf("payload: %s", p)
	}
}
