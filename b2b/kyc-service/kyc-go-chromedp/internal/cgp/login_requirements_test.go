package cgp

import (
	"context"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Mutate a real local login DOM and execute the actual CGP Login driver.
// No real credentials, codes, portal or model request are involved.
func TestLoginDOMMutationsExposeRequirements(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	for _, tc := range []struct {
		name, user, extra string
		pending           bool
	}{
		{"baseline", "P9999_USERNAME", "", false},
		{"explicit_rejection", "P9999_USERNAME", "", false},
		{"generic_failure", "P9999_USERNAME", "", false},
		{"renamed_username", "P9999_USER_V2", "", true},
		{"optional_empty", "P9999_USERNAME", `<label for="P9999_NOTE">Optional note</label><input id="P9999_NOTE">`, false},
		{"required_empty", "P9999_USERNAME", `<label for="P9999_QUESTION">New required question</label><input id="P9999_QUESTION" required>`, true},
		{"dual_after_submit", "P9999_USERNAME", "", true},
		{"required_locked", "P9999_USERNAME", `<label for="P9999_LOCKED">Missing locked value</label><input id="P9999_LOCKED" required readonly>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := `<!doctype html><html><body><form id="wwvFlowForm"><label for="` + tc.user + `">CNIC</label><input id="` + tc.user + `"><label for="P9999_PASSWORD">Password</label><input type="password" id="P9999_PASSWORD">` + tc.extra + `</form><script>window.apex={item:(id)=>({getValue:()=>id==='P9999_TOKEN'?'x'.repeat(1601):document.getElementById(id).value,setValue:(v)=>{document.getElementById(id).value=v}}),submit:()=>{location.href='/home'}};</script></body></html>`
			if tc.name == "dual_after_submit" {
				page = strings.Replace(page, "location.href='/home'", `document.body.innerHTML='<form><label for="P9999_EMAIL_OTP">Email code</label><input id="P9999_EMAIL_OTP" required><label for="P9999_SMS_OTP">SMS code</label><input id="P9999_SMS_OTP" required></form>'`, 1)
			}
			if tc.name == "explicit_rejection" {
				page = strings.Replace(page, "location.href='/home'", `document.body.insertAdjacentHTML('beforeend','<div class="t-Alert-body">Invalid Login Credentials</div>')`, 1)
			}
			if tc.name == "generic_failure" {
				page = strings.Replace(page, "location.href='/home'", `document.body.insertAdjacentHTML('beforeend','<div class="t-Alert-body">Service temporarily unavailable</div>')`, 1)
			}
			server := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				if strings.Contains(r.URL.Path, "home") {
					w.Write([]byte(`<html><body>Authenticated home</body></html>`))
					return
				}
				w.Write([]byte(page))
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			pool := browser.NewPool(1, browser.Config{Headless: true})
			defer pool.Close()
			sess, e := pool.Acquire(ctx, "synthetic-login", time.Minute)
			if e != nil {
				t.Fatal(e)
			}
			defer sess.Release()
			endpoints := DefaultEndpoints()
			endpoints.BaseURL = server.URL
			endpoints.LoginPath = "/login"
			endpoints.Intermediary = ""
			result, e := Login(sess.Ctx, endpoints, "4210100000011", "synthetic-test")
			if tc.name == "explicit_rejection" {
				var rejected *CredentialRejectedError
				if !errors.As(e, &rejected) || result.OK {
					t.Fatal("explicit rejection not distinguished", e)
				}
				return
			}
			if tc.name == "generic_failure" {
				if e != nil || result.OK {
					t.Fatal("unknown login failure misclassified", e)
				}
				return
			}
			var changed *LoginRequirementsError
			if tc.pending {
				if !errors.As(e, &changed) || len(changed.Fields) == 0 || result.OK {
					t.Fatal("portal change not surfaced", e)
				}
				if tc.name == "dual_after_submit" && len(changed.Fields) != 2 {
					t.Fatal("second OTP not exposed")
				}
				for _, f := range changed.Fields {
					if f.Value != "" {
						t.Fatal("value retained in public challenge")
					}
				}
			} else if e != nil || !result.OK {
				t.Fatal("unchanged/optional form failed", e)
			}
		})
	}
}

// Known-issues #369: CDC's sign-in refusal is logged, never a CNIC or number in it.
func TestLoginRefusalMasksNumbers(t *testing.T) {
	got := reDigitRun.ReplaceAllString("Password for 4210112345671 has expired. Call 021-111-111-500 @ login", "#")
	if got != "Password for # has expired. Call #-#-#-# @ login" {
		t.Fatalf("%q", got)
	}
}
