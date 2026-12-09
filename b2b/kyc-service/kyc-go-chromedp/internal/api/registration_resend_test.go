package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// sentJob is a finished job that sent CDC's codes ago.
func sentJob(step, payload, result string, ago time.Duration) store.Job {
	at := time.Now().Add(-ago)
	return store.Job{Step: step, Payload: []byte(payload), Result: result, Status: store.JobCompleted, CreatedAt: at.Add(-8 * time.Second), UpdatedAt: at}
}

// A page-66 resend waits a minute from the last send, the FIRST one too (owner, 2026-12-03:
// only resends counted, so the first Resend could be pressed at once, while CDC's codes
// were still on their way). What sends no code counts for nothing.
func TestRegistrationResendGap(t *testing.T) {
	now := time.Now()
	start := sentJob("signup", `{"sub_step":"start"}`, `{"ok":true,"sub_step":"signup_start"}`, 20*time.Second)
	near := func(got, want time.Duration) bool { return got > want-2*time.Second && got <= want+time.Second }
	for name, c := range map[string]struct {
		jobs []store.Job
		want time.Duration
	}{
		"nothing sent":                {nil, 0},
		"the first send":              {[]store.Job{start}, 40 * time.Second},
		"the first send, long ago":    {[]store.Job{sentJob("signup", `{"sub_step":"start"}`, `{"ok":true}`, 2*time.Minute)}, 0},
		"page 65 on its own":          {[]store.Job{sentJob("signup", `{"sub_step":"submit_password"}`, `{"ok":true}`, 10*time.Second)}, 50 * time.Second},
		"CDC already held it":         {[]store.Job{sentJob("signup", `{"sub_step":"start"}`, `{"ok":true,"already_done":true}`, 5*time.Second)}, 0},
		"the agreement's read":        {[]store.Job{sentJob("signup", `{"sub_step":"agreement"}`, `{"ok":true}`, 5*time.Second)}, 0},
		"a failed registration":       {[]store.Job{{Step: "signup", Payload: []byte(`{"sub_step":"start"}`), Status: store.JobFailed, UpdatedAt: now}}, 0},
		"a resend just pressed":       {[]store.Job{start, {Step: "signup", Payload: []byte(`{"sub_step":"resend_otp"}`), Status: store.JobPending, CreatedAt: now}}, time.Minute},
		"a recovery's send elsewhere": {[]store.Job{sentJob("password_reset", `{"sub_step":"send_codes"}`, `{"ok":true}`, time.Second)}, 0},
	} {
		if got := registrationWait(c.jobs, now); !near(got, c.want) && got != c.want {
			t.Errorf("%s: wait %v, want %v", name, got, c.want)
		}
	}
}

// The code form's data: kind, when the codes end, how long until new ones.
func TestCodeTiming(t *testing.T) {
	now := time.Now()
	waiting := store.Application{CurrentPage: "signup:awaiting_otp"}
	c := codesFor(waiting, []store.Job{sentJob("signup", `{"sub_step":"start"}`, `{"ok":true}`, 30*time.Second)}, now)
	if c == nil || c.Kind != "registration" || c.CodeExpiresAt == nil || c.ResendWaitSeconds < 28 || c.ResendWaitSeconds > 31 ||
		*c.ExpiresInSeconds < 208 || *c.ExpiresInSeconds > 211 || c.CodeExpiresAt.Sub(now.Add(-30*time.Second)).Round(time.Second) != kycstate.CodeTTL {
		t.Fatalf("registration: %+v", c)
	}
	if c = codesFor(waiting, []store.Job{sentJob("signup", `{"sub_step":"start"}`, `{"ok":true}`, 5*time.Minute)}, now); *c.ExpiresInSeconds != 0 || c.ResendWaitSeconds != 0 {
		t.Fatalf("expired: %+v", c)
	}
	// CDC already held the registration: no send was seen, so no time is made up.
	if c = codesFor(waiting, []store.Job{sentJob("signup", `{"sub_step":"start"}`, `{"ok":true,"already_done":true}`, time.Second)}, now); c == nil || c.CodeExpiresAt != nil || c.ExpiresInSeconds != nil || c.ResendWaitSeconds != 0 {
		t.Fatalf("unseen send: %+v", c)
	}
	reset := sentJob(steps.PasswordResetStep, `{"sub_step":"send_codes"}`, `{"ok":true,"next":"reset"}`, 10*time.Second)
	if c = codesFor(store.Application{CurrentPage: "signup:complete"}, []store.Job{reset}, now); c == nil || c.Kind != "recovery" || c.ResendWaitSeconds < 18 || c.ResendWaitSeconds > 21 {
		t.Fatalf("recovery: %+v", c)
	}
	// A wrong recovery code keeps the form; a finished recovery ends it.
	wrong := store.Job{Step: steps.PasswordResetStep, Payload: []byte(`{"sub_step":"reset"}`), Result: `{"ok":false,"next":"reset"}`, Status: store.JobFailed, CreatedAt: now, UpdatedAt: now}
	if c = codesFor(store.Application{}, []store.Job{reset, wrong}, now); c == nil || c.Kind != "recovery" || c.ExpiresInSeconds == nil {
		t.Fatalf("after a wrong code: %+v", c)
	}
	done := store.Job{Step: steps.PasswordResetStep, Payload: []byte(`{"sub_step":"reset"}`), Result: `{"ok":true,"next":"sign_in"}`, Status: store.JobCompleted, CreatedAt: now, UpdatedAt: now}
	if c = codesFor(store.Application{}, []store.Job{reset, done}, now); c != nil {
		t.Fatalf("after recovery: %+v", c)
	}
	if c = codesFor(store.Application{CurrentPage: "signup:complete"}, nil, now); c != nil {
		t.Fatalf("no codes waiting: %+v", c)
	}
}

// Both Resends through the hosted routes: refused early with the seconds to wait, queued
// after it (S6: registration's is resend_codes, recovery's is recover).
func TestHostedResendRoutes(t *testing.T) {
	ctx := context.Background()
	refused := func(rec *httptest.ResponseRecorder, atMost int) {
		t.Helper()
		var b struct {
			Code, State string
			Retry       int `json:"retry_after_seconds"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		if rec.Code != http.StatusTooManyRequests || b.Code != "PYPSX-2904" || b.State != "try_later" || b.Retry < 1 || b.Retry > atMost {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	send := func(st *store.Memory, app store.Application, step, payload, result string, ago time.Duration) {
		t.Helper()
		st.SetClock(func() time.Time { return time.Now().Add(-ago) })
		j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: step, Payload: []byte(payload)})
		_ = st.SetJobResult(ctx, j.ID, result)
		_ = st.CompleteJob(ctx, j.ID)
		st.SetClock(time.Now)
	}
	_, st, app, call := hostedFixture(t)
	mem := st.(*store.Memory)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_otp")
	send(mem, app, "signup", `{"sub_step":"start"}`, `{"ok":true,"sub_step":"signup_start"}`, 5*time.Second)
	refused(call("resend_codes", `{}`), 60)
	var s struct{ Codes codeTiming }
	if rec := call("state", `{}`); json.Unmarshal(rec.Body.Bytes(), &s) != nil || s.Codes.Kind != "registration" || s.Codes.CodeExpiresAt == nil || s.Codes.ResendWaitSeconds < 50 {
		t.Fatalf("state: %+v", s.Codes)
	}

	_, st, app, call = hostedFixture(t)
	mem = st.(*store.Memory)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_otp")
	send(mem, app, "signup", `{"sub_step":"start"}`, `{"ok":true,"sub_step":"signup_start"}`, 2*time.Minute)
	if rec := call("resend_codes", `{}`); rec.Code != 202 {
		t.Fatalf("resend after the wait: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("register/resend", `{}`); rec.Code != 404 { // Elements' name, never a hosted route
		t.Fatalf("register/resend: %d", rec.Code)
	}

	_, st, app, call = hostedFixtureOn(t, "existing")
	mem = st.(*store.Memory)
	send(mem, app, steps.PasswordResetStep, `{"sub_step":"send_codes"}`, `{"ok":true,"next":"reset"}`, 5*time.Second)
	refused(call("recover", `{}`), 30)
	if rec := call("resend_codes", `{}`); rec.Code != 409 || !strings.Contains(rec.Body.String(), "no_pending_registration") {
		t.Fatalf("resend_codes in a recovery: %d %s", rec.Code, rec.Body.String())
	}
	_, st, app, call = hostedFixtureOn(t, "existing")
	mem = st.(*store.Memory)
	send(mem, app, steps.PasswordResetStep, `{"sub_step":"send_codes"}`, `{"ok":true,"next":"reset"}`, 40*time.Second)
	if rec := call("recover", `{}`); rec.Code != 202 {
		t.Fatalf("recovery's resend: %d %s", rec.Code, rec.Body.String())
	}
}
