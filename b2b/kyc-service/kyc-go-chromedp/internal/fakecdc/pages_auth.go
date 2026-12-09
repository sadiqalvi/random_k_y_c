package fakecdc

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Page addresses (cdcmap/pages/*.json paths). Page 139's address is not in the
// map (never read live, G16): MODEL.
const (
	slugStart = "cgp-start-profile" // MODEL: page 139, the Start dialog
)

var getHandlers map[string]getHandler
var acceptHandlers map[string]acceptHandler

func init() {
	getHandlers = map[string]getHandler{
		"login":                             {"9999", false, (*Server).getLogin},
		"signup-1":                          {"63", false, (*Server).getSignup1},
		"signup-2":                          {"65", false, (*Server).getSignup2},
		"signup-3":                          {"66", false, (*Server).getSignup3},
		"cgp-reset-password":                {"94", false, (*Server).getReset},
		"home":                              {"1", true, (*Server).getHome},
		slugStart:                           {"139", true, (*Server).getStart},
		"cgp-account-type":                  {"113", true, (*Server).getAccountType},
		"profile-validation":                {"50", true, (*Server).getP50},
		"identity-verification":             {"85", true, (*Server).getP85},
		"personal-info":                     {"52", true, formGet("52")},
		"other-details":                     {"54", true, formGet("54")},
		"risk-profiling":                    {"55", true, formGet("55")},
		"investor-documents":                {"56", true, (*Server).getHub},
		"cgp-asset-class":                   {"62", true, (*Server).getP62},
		"info":                              {"86", true, (*Server).getP86},
		"congratulation":                    {"87", true, (*Server).getP87},
		"affidavit-solemn-affirmation-form": {"146", true, (*Server).getP146},
	}
	for slug, pg := range uploadSlugs {
		getHandlers[slug] = getHandler{pg, true, uploadGet(pg)}
	}
	acceptHandlers = map[string]acceptHandler{
		"9999": {false, (*Server).postLogin},
		"63":   {false, (*Server).postSignup1},
		"65":   {false, (*Server).postSignup2},
		"66":   {false, (*Server).postSignup3},
		"94":   {false, (*Server).postReset},
		"1":    {true, (*Server).postHome},
		"139":  {true, (*Server).postStart},
		"113":  {true, (*Server).postAccountType},
		"50":   {true, (*Server).postP50},
		"52":   {true, formPost("52")},
		"54":   {true, formPost("54")},
		"55":   {true, formPost("55")},
		"56":   {true, (*Server).postHub},
		"62":   {true, (*Server).postP62},
		"86":   {true, (*Server).postP86},
		"146":  {true, (*Server).postP146},
	}
	for _, pg := range uploadSlugs {
		acceptHandlers[pg] = acceptHandler{true, uploadPost(pg)}
	}
}

func q(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

// ---- 9999: sign in ---------------------------------------------------------

func (s *Server) getLogin(ss *session, _ *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "9999", "", qv)
	// The reCAPTCHA token the worker waits for (over 1500 characters, cgp.Login).
	token := strings.Repeat("t", 1600)
	return s.html(r, page{ID: "9999", Title: "Login",
		Values:  map[string]string{},
		Extra:   []string{"P9999_TOKEN"},
		Body:    fmt.Sprintf(`<script>document.getElementById('P9999_TOKEN').value=%q;</script><a href="%s">Forgot Password?</a>`, token, portal+"cgp-reset-password?session="+ss.ID),
		Buttons: []button{{Label: "Sign In", Request: "LOGIN"}},
	}), "ok"
}

func (s *Server) postLogin(sub *submission) (map[string]any, string) {
	if sub.Request != "LOGIN" {
		return errorsJSON("Invalid Request"), "refused"
	}
	cnic := digits(sub.Items["P9999_USERNAME"])
	a := s.accounts[cnic]
	if a == nil || !a.Registered || a.Password != sub.Items["P9999_PASSWORD"] {
		return errorsJSON("Invalid Login Credentials"), "bad_credentials"
	}
	sub.ss.CNIC = cnic
	return redirect(portal + "home?session=" + sub.ss.ID), "signed_in"
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---- 63, 65, 66: registration (CDC_PROTECTED P1-P11) -------------------------

func (s *Server) getSignup1(ss *session, _ *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "63", "", qv)
	return s.html(r, page{ID: "63", Title: "Sign Up", Values: map[string]string{},
		Buttons: []button{{Label: "Next", Request: "Next"}}}), "ok"
}

func (s *Server) postSignup1(sub *submission) (map[string]any, string) {
	cnic := digits(sub.Items["P63_USER"])
	email, mobile := strings.TrimSpace(sub.Items["P63_EMAIL"]), strings.TrimSpace(sub.Items["P63_MOBILE"])
	if len(cnic) != 13 {
		return itemError("P63_USER", "The CNIC/NICOP must be of 13 digits"), "bad_cnic"
	}
	if a := s.accounts[cnic]; a != nil && a.Registered {
		// "User Already Exist" in the redirect's notification_msg (requireSlug).
		return redirect(pageURL("signup-1", q("p63_code", sub.r.Query["p63_code"], "notification_msg", b64("User Already Exist"), "session", sub.ss.ID))), "user_exists"
	}
	if len(digits(mobile)) != 11 || !strings.HasPrefix(mobile, "03") {
		return redirect(pageURL("signup-1", q("notification_msg", b64("Invalid Mobile Number"), "session", sub.ss.ID))), "bad_mobile"
	}
	// Pressing 63 does not keep the ID on CDC (P11): only the window holds it.
	sub.ss.Signup = &signup{CNIC: cnic, Email: email, Mobile: mobile}
	return redirect(pageURL("signup-2", q("p65_user", cnic, "p65_email", email, "p65_mobile", mobile, "p65_code", sub.r.Query["p63_code"], "65pxid", "", "session", sub.ss.ID))), "ok"
}

func (s *Server) getSignup2(ss *session, _ *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "65", "", qv)
	if ss.Signup == nil && qv.Get("p65_user") != "" {
		ss.Signup = &signup{CNIC: digits(qv.Get("p65_user")), Email: qv.Get("p65_email"), Mobile: qv.Get("p65_mobile")}
	}
	return s.html(r, page{ID: "65", Title: "Sign Up", Values: map[string]string{},
		Buttons: []button{{Label: "Next", Request: "Next"}}}), "ok"
}

func (s *Server) sendSignupCodes(su *signup) {
	sc := s.account(su.CNIC).Scenario
	su.Email6.Sends++
	su.SMS6.Sends++
	su.Email6.Code = codeFor(sc.EmailCode, su.Email6.Sends, "246810")
	su.SMS6.Code = codeFor(sc.SMSCode, su.SMS6.Sends, "135790")
	su.Email6.SentAt, su.SMS6.SentAt = s.now(), s.now()
}

func (s *Server) postSignup2(sub *submission) (map[string]any, string) {
	su := sub.ss.Signup
	if su == nil {
		return errorsJSON("Your session has expired. Please sign in again."), "no_signup"
	}
	p1, p2 := sub.Items["P65_PWD"], sub.Items["P65_PWD_2"]
	if p1 == "" || p1 != p2 {
		return itemError("P65_PWD_2", "Confirmation password does not match with the password."), "pwd_mismatch"
	}
	su.Password, su.PasswordSet = p1, true
	s.sendSignupCodes(su) // P2: this Next sends both codes
	return redirect(pageURL("signup-3", q("p66_user", su.CNIC, "p66_email", su.Email, "p66_mobile", su.Mobile, "p66_code", sub.r.Query["p65_code"], "66pxid", "", "session", sub.ss.ID, "success_msg", b64("OTP has been sent to your registered Email and M obile number")))), "codes_sent"
}

func (s *Server) getSignup3(ss *session, _ *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "66", "", qv)
	if ss.Signup == nil && qv.Get("p66_user") != "" {
		// A reopened window (P7): CDC still holds the registration this browser
		// does not; opening page 66 sends no codes (P5).
		ss.Signup = s.pendingSignup(digits(qv.Get("p66_user")))
	}
	p := page{ID: "66", Title: "Sign Up", Values: map[string]string{},
		Buttons: []button{{Label: "Resend OTP", Request: "OTP"}, {Label: "Register", Request: "Register"}},
		Body:    `<p class="consent">I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions</p>`}
	if m := qv.Get("success_msg"); m != "" {
		p.Success = "OTP has been sent to your registered Email and M obile number"
	}
	return s.html(r, p), "ok"
}

// pendingSignup: the registration a CNIC's last page-65 Next left on CDC.
func (s *Server) pendingSignup(cnic string) *signup {
	for _, ss := range s.sessions {
		if ss.Signup != nil && ss.Signup.CNIC == cnic && ss.Signup.PasswordSet {
			return ss.Signup
		}
	}
	return nil
}

func (s *Server) codeOK(o otp, typed string, ttl time.Duration) (ok, expired bool) {
	typed = strings.TrimSpace(typed)
	// AcceptAnyCode (fake-cdc -accept-any-code, owner 2026-12-05, laptop testing): any digits
	// pass once a code was sent; an expired code is still refused (-ExpireCodes tests resend).
	if o.Code == "" || (typed != o.Code && !(s.AcceptAnyCode && typed != "" && strings.Trim(typed, "0123456789") == "")) {
		return false, false
	}
	if s.now().Sub(o.SentAt) > ttl {
		return false, true
	}
	return true, false
}

func (s *Server) postSignup3(sub *submission) (map[string]any, string) {
	su := sub.ss.Signup
	if su == nil || !su.PasswordSet {
		return errorsJSON("Your session has expired. Please sign in again."), "no_signup"
	}
	a := s.account(su.CNIC)
	switch sub.Request {
	case "OTP":
		s.sendSignupCodes(su)
		return redirect(pageURL("signup-3", q("p66_user", su.CNIC, "p66_email", su.Email, "p66_mobile", su.Mobile, "session", sub.ss.ID, "success_msg", b64("OTPs have been sent to your registered Email and Mobile number")))), "codes_resent"
	case "Register":
	default:
		return errorsJSON("Invalid Request"), "refused"
	}
	ttl := a.Scenario.codeTTL()
	var errs []apexError
	if ok, exp := s.codeOK(su.Email6, sub.Items["P66_OTP"], ttl); !ok {
		msg := "OTP doesn't match. Please input correct Email OTP."
		if exp {
			msg = "OTP has expired. Please generate a new OTP." // MODEL: CDC's expiry words were never read
		}
		errs = append(errs, apexError{Message: msg, PageItem: "P66_OTP", Location: []string{"inline"}})
	}
	if ok, exp := s.codeOK(su.SMS6, sub.Items["P66_OTP_SMS"], ttl); !ok {
		msg := "OTP doesn't match. Please input correct SMS OTP."
		if exp {
			msg = "OTP has expired. Please generate a new OTP."
		}
		errs = append(errs, apexError{Message: msg, PageItem: "P66_OTP_SMS", Location: []string{"inline"}})
	}
	if sub.Items["P66_AGREEMENT"] != "Y" {
		errs = append(errs, apexError{Message: "Please accept the terms and conditions", PageItem: "P66_AGREEMENT", Location: []string{"inline"}})
	}
	if len(errs) > 0 {
		return map[string]any{"errors": errs}, "wrong_codes"
	}
	a.Email, a.Mobile, a.Password, a.Registered = su.Email, su.Mobile, su.Password, true
	sub.ss.Signup = nil
	sub.ss.CNIC = a.CNIC // CDC signs the person in by itself (I14, signup-autologin)
	// F10: where Register lands was never read live. MODEL: home, signed in.
	return redirect(portal + "home?session=" + sub.ss.ID), "registered"
}

// ---- 94: forgot password (P12) ------------------------------------------------

func (s *Server) getReset(ss *session, _ *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "94", "", qv)
	return s.html(r, page{ID: "94", Title: "Reset Password", Values: map[string]string{},
		Buttons: []button{{Label: "Generate OTP", Request: "GenerateOTP"}, {Label: "Reset Password", Request: "Submit"}}}), "ok"
}

func (s *Server) postReset(sub *submission) (map[string]any, string) {
	cnic := digits(sub.Items["P94_USER"])
	a := s.accounts[cnic]
	switch sub.Request {
	case "GenerateOTP":
		if len(cnic) != 13 {
			return itemError("P94_USER", "The CNIC/NICOP must be of 13 digits"), "bad_cnic"
		}
		if a == nil || !a.Registered {
			return itemError("P94_USER", "User Does Not Exist"), "no_user"
		}
		if su := sub.ss.Signup; su != nil && su.CNIC == cnic && s.now().Sub(su.Email6.SentAt) < 30*time.Second {
			return errorsJSON(fmt.Sprintf("Please try again in %d seconds", 30-int(s.now().Sub(su.Email6.SentAt).Seconds()))), "too_soon"
		}
		su := &signup{CNIC: cnic, Email: a.Email, Mobile: a.Mobile, PasswordSet: true}
		if old := sub.ss.Signup; old != nil && old.CNIC == cnic {
			su.Email6.Sends, su.SMS6.Sends = old.Email6.Sends, old.SMS6.Sends
		}
		s.sendSignupCodes(su)
		sub.ss.Signup = su
		return redirect(pageURL("cgp-reset-password", q("session", sub.ss.ID, "success_msg", b64("OTP has been sent to your registered Email and M obile number")))), "codes_sent"
	case "Submit":
		su := sub.ss.Signup
		if su == nil || a == nil {
			return errorsJSON("Please generate OTP first"), "no_codes"
		}
		ttl := a.Scenario.codeTTL()
		var errs []apexError
		if ok, _ := s.codeOK(su.Email6, sub.Items["P94_EMAIL_OTP"], ttl); !ok {
			errs = append(errs, apexError{Message: "Entered OTP is incorrect. Kindly Provide Valid OTP", PageItem: "P94_EMAIL_OTP"})
		}
		if ok, _ := s.codeOK(su.SMS6, sub.Items["P94_SMS_OTP"], ttl); !ok {
			errs = append(errs, apexError{Message: "Entered OTP is incorrect. Kindly Provide Valid OTP", PageItem: "P94_SMS_OTP"})
		}
		if sub.Items["P94_PWD"] == "" || sub.Items["P94_PWD"] != sub.Items["P94_PWD_2"] {
			errs = append(errs, apexError{Message: "Confirmation password does not match with the password.", PageItem: "P94_PWD_2"})
		}
		if len(errs) > 0 {
			return map[string]any{"errors": errs}, "refused"
		}
		a.Password = sub.Items["P94_PWD"]
		sub.ss.Signup = nil
		return redirect(pageURL("login", q("session", sub.ss.ID, "success_msg", b64("Password has been Reset Successfully.")))), "reset"
	}
	return errorsJSON("Invalid Request"), "refused"
}
