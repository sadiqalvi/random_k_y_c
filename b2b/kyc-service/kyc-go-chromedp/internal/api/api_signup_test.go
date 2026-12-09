package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestSignupRoutes_EnqueueAuthAndTenant(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	routes := []struct {
		path string
		body string
		step string
	}{
		{"/warm", `{}`, "signup"},
		{"/identity", `{"email":"a@b.com","mobile":"0300"}`, "signup"},
		{"/password", `{"password":"TestPass@CDC12"}`, "signup"},
		{"/otp", `{"email_otp":"123456","sms_otp":"654321"}`, "signup"},
		{"/otp/resend", `{}`, "signup"},
		{"/account-type", `{"account_type":"ASN"}`, "account_type"},
		{"/biometric/check", `{}`, "biometric"},
		{"/cancel", `{}`, "signup"},
	}
	for _, tc := range routes {
		path := "/v1/kyc/applications/" + app.ID + tc.path
		rec = do(t, h, "POST", path, tc.body, "good", "s3cret")
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%s: want 202, got %d body=%s", tc.path, rec.Code, rec.Body.String())
		}
		var er enqueueResp
		_ = json.Unmarshal(rec.Body.Bytes(), &er)
		if er.Step != tc.step || er.JobID == "" {
			t.Fatalf("%s: resp=%+v want step %s", tc.path, er, tc.step)
		}

		rec = do(t, h, "POST", path, tc.body, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s auth: want 401, got %d", tc.path, rec.Code)
		}
		rec = do(t, h, "POST", path, tc.body, "readonly", "s3cret")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s scope: want 403, got %d", tc.path, rec.Code)
		}
		rec = do(t, h, "POST", path, tc.body, "other", "s3cret")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s tenant: want 404, got %d", tc.path, rec.Code)
		}
	}
}

func TestSignupIdentity_DoesNotCollideWithPage50StepsIdentity(t *testing.T) {
	// SOP-12 /identity enqueues signup; /steps/identity still enqueues identity.
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/identity", `{"email":"a@b.com","mobile":"1"}`, "good", "s3cret")
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	if er.Step != "signup" {
		t.Fatalf("registration /identity must enqueue signup, got %q", er.Step)
	}

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity", `{"sub_step":"email_send"}`, "good", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	if er.Step != "identity" {
		t.Fatalf("page-50 /steps/identity must enqueue identity, got %q", er.Step)
	}
}

func TestSignupWarm_InjectsSubStep(t *testing.T) {
	h, st := newTestServerWithStore()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/warm", `{"intermediary_code":"X"}`, "good", "s3cret")
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	job, err := st.GetJob(context.Background(), "t1", app.ID, er.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(job.Payload), `"sub_step":"warm"`) && !strings.Contains(string(job.Payload), `"sub_step": "warm"`) {
		t.Fatalf("payload=%s", job.Payload)
	}
}

// CDC's password policy is enforced before anything is queued.
func TestSignupPassword_PolicyRefusedUpFront(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	path := "/v1/kyc/applications/" + app.ID + "/password"
	for body, want := range map[string]string{
		`{"password":"short1!A"}`:            "", // 8 chars: ok on length, only 1 digit
		`{"password":"alllower12!"}`:         "uppercase",
		`{"password":"ALLUPPER12!"}`:         "lowercase",
		`{"password":"NoSpecial12"}`:         "special",
		`{"password":"Way2Long!Password99"}`: "8-16",
		`{}`:                                 "password required",
	} {
		rec = do(t, h, "POST", path, body, "good", "s3cret")
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: got %d %s (want 422 mentioning %q)", body, rec.Code, rec.Body, want)
		}
	}
	if rec = do(t, h, "POST", path, `{"password":"Good@Pass12"}`, "good", "s3cret"); rec.Code != http.StatusAccepted {
		t.Fatalf("compliant password: %d %s", rec.Code, rec.Body)
	}
}
