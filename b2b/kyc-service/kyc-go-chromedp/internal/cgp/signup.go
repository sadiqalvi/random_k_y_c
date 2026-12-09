package cgp

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// CGP account registration — pages 63 -> 65 -> 66 (port of flow/signup.py). This
// is the flow that CREATES a new CDC Centralized Gateway account before any KYC
// wizard step can run; the identity/personal/etc. steps all LOG IN to an account
// that must already exist, and this is where it comes from.
//
//	GET  signup-1?p63_code=<intermediary>&63pxid=&session=<instance>
//	POST page 63  Next    -> redirect signup-2  (reserves the CNIC; answers
//	                         "User Already Exist")
//	                         items: P63_USER, P63_EMAIL, P63_MOBILE
//	POST page 65  Next    -> redirect signup-3 &success_msg="OTP has been sent…"
//	                         items: P65_PWD, P65_PWD_2   (dispatches the OTP)
//	POST page 66  Register-> account created
//	                         items: P66_OTP, P66_AGREEMENT
//
// State travels forward in the redirect query string (p65_* then p66_*), so each
// page takes its inputs from the previous page's redirect — SignupContextFromQuery.
//
// Two separate codes are required on page 66: email in P66_OTP and SMS in
// P66_OTP_SMS (live 2026-09-26). The older either-code behaviour is historical.
const (
	Signup1 = "/cdc/cgp/r/centralized-gateway-portal/signup-1" // page 63: CNIC + email + mobile
	Signup2 = "/cdc/cgp/r/centralized-gateway-portal/signup-2" // page 65: password
	Signup3 = "/cdc/cgp/r/centralized-gateway-portal/signup-3" // page 66: OTP + Register
)

// CGP's stated password policy, mirrored so a bad password never costs a round trip
// (and never consumes a single-use submission token).
const (
	passwordMin = 8
	passwordMax = 16
)

// PasswordPolicyError is a local rejection of a password against CGP's policy —
// surfaced before any browser work.
type PasswordPolicyError struct{ Reason string }

func (e *PasswordPolicyError) Error() string { return e.Reason }

var (
	reHasUpper   = regexp.MustCompile(`[A-Z]`)
	reHasLower   = regexp.MustCompile(`[a-z]`)
	reDigit      = regexp.MustCompile(`[0-9]`)
	reHasSpecial = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// ValidatePassword enforces CGP's policy (port of signup.validate_password):
// 8-16 chars, >=1 uppercase, >=1 lowercase, >=2 digits, >=1 special.
func ValidatePassword(password string) error {
	var problems []string
	if len(password) < passwordMin || len(password) > passwordMax {
		problems = append(problems, fmt.Sprintf("must be %d-%d characters", passwordMin, passwordMax))
	}
	if !reHasUpper.MatchString(password) {
		problems = append(problems, "needs an uppercase letter")
	}
	if !reHasLower.MatchString(password) {
		problems = append(problems, "needs a lowercase letter")
	}
	if len(reDigit.FindAllString(password, -1)) < 2 {
		problems = append(problems, "needs at least 2 digits")
	}
	if !reHasSpecial.MatchString(password) {
		problems = append(problems, "needs a special character")
	}
	if len(problems) > 0 {
		return &PasswordPolicyError{Reason: "password " + strings.Join(problems, "; ")}
	}
	return nil
}

// SignupContext carries the registration state across pages 63/65/66. The value the
// three pages actually validate (CNIC/email/mobile/intermediary) is ours; the
// SSP-protected blob and P*_PASSWORDPOLICY are server-rendered and APEX serialises
// them from the DOM when the browser runs apex.submit.
type SignupContext struct {
	CNIC             string
	Email            string
	Mobile           string
	IntermediaryCode string
	Instance         string
	PXID             string
	// Reopened marks a window rebuilt for a registration CDC already holds
	// (password set, codes sent) after our original window was lost: it is not
	// sitting on page 66, so Register navigates there first. Opening page 66
	// does not send codes (the page-65 Next did); verified live 2026-09-26.
	Reopened bool
}

// RegistrationURL is page 66 for a reopened window (Register and ResendOTP use
// the same address). Opening it sends no codes (verified live 2026-09-26).
func (c SignupContext) RegistrationURL() string { return c.pageURL(Signup3, "p66") }

// PasswordURL is page 65's address for this registration.
func (c SignupContext) PasswordURL() string { return c.pageURL(Signup2, "p65") }

// firstURL is page 63's bare GET — no personal data, just the intermediary code.
func (c SignupContext) firstURL() string {
	v := url.Values{}
	v.Set("p63_code", c.IntermediaryCode)
	v.Set("63pxid", c.PXID)
	if c.Instance != "" {
		v.Set("session", c.Instance)
	}
	return Signup1 + "?" + v.Encode()
}

// SignupWarmURL is page 63's bare GET path (just the intermediary code — no
// personal data) used to pre-clear Cloudflare and open the browser context before
// the applicant has typed anything.
func SignupWarmURL(intermediary string) string {
	return SignupContext{IntermediaryCode: intermediary}.firstURL()
}

// pageURL builds a signup-2/-3 URL carrying the p{prefix}_* params (e.g. "p65").
func (c SignupContext) pageURL(path, prefix string) string {
	v := url.Values{}
	v.Set(prefix+"_user", c.CNIC)
	v.Set(prefix+"_email", c.Email)
	v.Set(prefix+"_mobile", c.Mobile)
	v.Set(prefix+"_code", c.IntermediaryCode)
	v.Set(prefix[1:]+"pxid", c.PXID) // "65pxid" / "66pxid"
	if c.Instance != "" {
		v.Set("session", c.Instance)
	}
	return path + "?" + v.Encode()
}

// SignupContextFromQuery rebuilds the context from a redirect's query params. The
// values come off queryOf (raw, not unescaped), so each is URL-unescaped here before
// pageURL re-encodes it — otherwise an email's %40 would double-encode.
func SignupContextFromQuery(q map[string]string, prefix string, prev SignupContext) SignupContext {
	get := func(key, def string) string {
		v, ok := q[key]
		if !ok || v == "" {
			return def
		}
		if dec, err := url.QueryUnescape(v); err == nil {
			return dec
		}
		return v
	}
	return SignupContext{
		CNIC:             get(prefix+"_user", prev.CNIC),
		Email:            get(prefix+"_email", prev.Email),
		Mobile:           get(prefix+"_mobile", prev.Mobile),
		IntermediaryCode: get(prefix+"_code", prev.IntermediaryCode),
		Instance:         get("session", prev.Instance),
		PXID:             get(prefix[1:]+"pxid", ""),
	}
}

// SignupFlow drives the three registration pages over a Session (the browser's own
// context, un-authenticated — signup precedes any account). Each method submits ONE
// page; the caller (a job per API call) holds the browser warm across the OTP pause
// between page 65 and page 66.
type SignupFlow struct{ S Session }

// SubmitIdentity submits page 63 (CNIC + email + mobile). This is the step that
// reserves the CNIC and the one that answers "User Already Exist" — surfaced as a
// ValidationError from the redirect's notification_msg.
func (f SignupFlow) SubmitIdentity(ctx context.Context, sc SignupContext) (SignupContext, error) {
	res, err := mappedSubmit(ctx, f.S, SubmitSpec{
		URL:     sc.firstURL(),
		PageID:  "63",
		Request: "Next",
		Items: map[string]string{
			"P63_USER":   sc.CNIC,
			"P63_EMAIL":  sc.Email,
			"P63_MOBILE": sc.Mobile,
		},
		ExpectRedirect: true,
	})
	if err != nil {
		return sc, err
	}
	if err := requireSlug(res, "signup-2", "63"); err != nil {
		return sc, err
	}
	return SignupContextFromQuery(res.NextQuery, "p65", sc), nil
}

// SubmitPassword submits page 65 (password + confirm). Arriving at page 66 is what
// dispatches the OTP, and CGP says so on THIS redirect ("OTP has been sent to your
// registered Email and Mobile number"), so Expect confirms the dispatch here.
// Validated locally first: a policy rejection must not spin up a render.
func (f SignupFlow) SubmitPassword(ctx context.Context, sc SignupContext, password string) (SignupContext, error) {
	if err := ValidatePassword(password); err != nil {
		return sc, err
	}
	res, err := mappedSubmit(ctx, f.S, SubmitSpec{
		URL:     sc.pageURL(Signup2, "p65"),
		PageID:  "65",
		Request: "Next",
		Items:   map[string]string{"P65_PWD": password, "P65_PWD_2": password},
		Expect:  "been sent", // "OTP has been sent" / "OTPs have been sent" (both seen live)
	})
	if err != nil {
		return sc, err
	}
	if err := requireSlug(res, "signup-3", "65"); err != nil {
		return sc, err
	}
	return SignupContextFromQuery(res.NextQuery, "p66", sc), nil
}

// Register submits page 66 (the Register button) — creates the account. It submits
// on the page the warm browser is ALREADY on (SkipNavigate): the page-65 redirect
// left it on page 66 with the OTP already dispatched, and re-navigating there risks
// re-dispatching the OTP and stranding the code the user just entered. RequireItem
// guards that the window really is on page 66 (else SessionExpired → the caller asks
// the user to resend and retry).
//
// Two OTP fields (CDC changed page 66; live 2026-09-26): P66_OTP takes the code
// CDC EMAILED and P66_OTP_SMS the code it TEXTED. CDC validates each against its
// own channel ("OTP doesn't match. Please input correct Email OTP." on P66_OTP,
// "... correct SMS OTP." on P66_OTP_SMS), so both are required. The old single
// "Email / SMS OTP" box (Python's flow/signup.py) no longer exists. No password
// input on page 66 — it was set on page 65 and is already server-side state.
func (f SignupFlow) Register(ctx context.Context, sc SignupContext, emailOTP, smsOTP string, agreed bool) (SubmitResult, error) {
	if !agreed {
		return SubmitResult{}, &StepError{Page: "66", Request: "Register",
			Message: "please accept the policy/agreement to continue"}
	}
	emailCode, smsCode := strings.TrimSpace(emailOTP), strings.TrimSpace(smsOTP)
	if emailCode == "" || smsCode == "" {
		return SubmitResult{}, NewValidationError("66", "Register",
			[]string{"enter both codes: the one CDC emailed and the one it sent by SMS"})
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL:     sc.pageURL(Signup3, "p66"), // used only if the caller does not SkipNavigate
		PageID:  "66",
		Request: "Register", // the button carries its own process name
		Items: map[string]string{
			"P66_OTP":                   emailCode,
			"P66_OTP_SMS":               smsCode,
			"P66_AGREEMENT":             "Y", // checkbox value; data-unchecked-value="N"
			"P66_AGREEMENT_HIDDENVALUE": "Y",
		},
		ExpectRedirect: true,
		SkipNavigate:   !sc.Reopened,
		RequireItem:    "P66_OTP",
	})
}

// ResendOTP fires page 66's "Resend OTP" button (its process is literally named
// OTP). Unlike Register this DELIBERATELY re-arrives at page 66 to dispatch a fresh
// code, so it navigates rather than skipping.
func (f SignupFlow) ResendOTP(ctx context.Context, sc SignupContext) (SubmitResult, error) {
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL:     sc.pageURL(Signup3, "p66"),
		PageID:  "66",
		Request: "OTP",
		Items:   map[string]string{},
		Expect:  "been sent", // "OTP has been sent" / "OTPs have been sent" (both seen live)
	})
}

// requireSlug is signup's redirect-target guard (port of SignupFlow._require_slug):
// every real capture of a rejected signup used a redirect whose notification_msg
// carries CGP's own reason (e.g. "User Already Exist", "Invalid Mobile Number"), so
// a redirect that did NOT reach the expected next page is decoded into a
// ValidationError rather than a bare "expected a redirect to …".
func requireSlug(res SubmitResult, slug, page string) error {
	if strings.Contains(res.Redirect, slug) {
		return nil
	}
	if len(res.Errors) > 0 {
		return &ValidationError{
			StepError:    StepError{Page: page, Request: "Next", Message: strings.Join(res.Errors, "; ")},
			PortalErrors: res.Errors,
		}
	}
	if note := DecodeRedirectParam(res.Redirect, "notification_msg"); note != "" {
		return &ValidationError{
			StepError:    StepError{Page: page, Request: "Next", Message: note},
			PortalErrors: []string{note},
		}
	}
	if msg, ok := res.NextQuery["notification_msg"]; ok && msg != "" {
		if dec, err := url.QueryUnescape(msg); err == nil && dec != "" {
			msg = dec
		}
		return &ValidationError{
			StepError:    StepError{Page: page, Request: "Next", Message: msg},
			PortalErrors: []string{msg},
		}
	}
	return &StepError{Page: page, Request: "Next",
		Message: "expected a redirect to " + slug + " (got: " + truncate(res.Redirect, 200) + ")"}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
