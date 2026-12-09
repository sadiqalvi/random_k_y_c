package steps

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The sign-up walk must stop on page 66. Pressing Register would create the CDC
// account and spend the owner's fresh CNIC; Resend would text them for nothing.
func TestSignupWalkNeverRegisters(t *testing.T) {
	raw, err := os.ReadFile("cdc_signup_walk.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, banned := range []string{".Register(", ".ResendOTP(", `"Register"`, `"OTP"`} {
		if strings.Contains(src, banned) {
			t.Errorf("the sign-up walk must not use %s", banned)
		}
	}
	// Read-only is on before page 66 is read.
	if strings.Index(src, "enableReadOnly") > strings.Index(src, "RegistrationURL()") {
		t.Error("page 66 is read before the tab refuses every send")
	}
}

func TestSignupWalkEvery(t *testing.T) {
	cases := map[string]time.Duration{"": 7 * 24 * time.Hour, "1": 24 * time.Hour, "0": 0, "junk": 7 * 24 * time.Hour, "-3": 7 * 24 * time.Hour}
	for v, want := range cases {
		t.Setenv("KYC_CDC_SIGNUP_WALK_DAYS", v)
		if got := signupWalkEvery(); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
