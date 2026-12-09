package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Registering again once the CDC account exists is refused with a clear
// "already registered — sign in" error, at every registration sub-step and at
// every later stage; nothing is sent to CDC. Only a second tap on Register right
// after it went through still succeeds.
func TestSignup_RegisteringAgainIsRefused(t *testing.T) {
	for _, page := range []string{progressSignupComplete, "awaiting_biometric", "identity:complete"} {
		m := store.NewMemory()
		job := seedApp(t, m)
		job.Step = "signup"
		_ = m.UpdateProgress(context.Background(), job.Tenant, job.ApplicationID, page)
		sess := &fakeSignupSession{}
		h := Signup(newFakeSignupProvider(sess), m, "A5YQC6H0LH1IW")
		for _, body := range []string{
			`{"sub_step":"submit_identity","email":"a@b.com","mobile":"03001234567"}`,
			`{"sub_step":"submit_password","password":"Good@Pass12"}`,
			`{"sub_step":"resend_otp"}`,
			`{"sub_step":"start","email":"a@b.com","mobile":"03001234567","password":"Good@Pass12"}`,
		} {
			job.Payload = []byte(body)
			err := h(context.Background(), job)
			if err == nil || !strings.Contains(err.Error(), "already registered on CDC") {
				t.Fatalf("%s at %s: %v", body, page, err)
			}
		}
		job.Payload = []byte(`{"sub_step":"warm"}`)
		if err := h(context.Background(), job); err != nil {
			t.Fatalf("warm at %s: %v", page, err)
		}
		if len(sess.submits) != 0 {
			t.Fatalf("at %s nothing may reach CDC: %d submits", page, len(sess.submits))
		}
		job.Payload = []byte(`{"sub_step":"register","email_otp":"111111","sms_otp":"222222"}`)
		err := h(context.Background(), job)
		if page == progressSignupComplete && err != nil {
			t.Fatalf("second Register tap: %v", err)
		}
		if page != progressSignupComplete && (err == nil || !strings.Contains(err.Error(), "already registered on CDC")) {
			t.Fatalf("register at %s: %v", page, err)
		}
	}
}
