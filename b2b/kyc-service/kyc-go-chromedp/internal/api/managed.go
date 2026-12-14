package api

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

//go:embed hosted.html
var hostedHTML []byte

func (s *Server) WithManaged(m *custody.Manager, origin string) *Server {
	s.managed = m
	if m != nil && m.Brand == nil {
		// The OTP email names the partner whose published theme has a display name (H11).
		m.Brand = s.partnerDisplayName
	}
	// No background CDC registration during the pyPSX email any more (it was
	// warmSignup, owner 2026-10-27, for speed): it registered the first email
	// step's contact, which a partner's app can fill. The applicant now types the
	// email and mobile for their CDC KYC application at the CDC step (owner,
	// 2026-11-13), so registration starts when they send them.
	s.hostedOrigin = strings.TrimRight(origin, "/")
	return s
}
func (s *Server) ConfigureManagedFromEnv() error {
	if os.Getenv("KYC_MANAGED_ONBOARDING") != "true" {
		return nil
	}
	key, e := hex.DecodeString(os.Getenv("KYC_JOURNEY_SIGNING_KEY"))
	u, ue := url.Parse(os.Getenv("KYC_HOSTED_ORIGIN"))
	repo, ok := s.st.(store.ManagedRepository)
	if e != nil || len(key) != 32 || ue != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) || !ok || s.creds == nil || os.Getenv("KYC_VERIFICATION_FROM") == "" || os.Getenv("KYC_VERIFICATION_RESEND_KEY") == "" {
		return errors.New("managed KYC requires vault, repository, HTTPS origin, 32-byte hex signing key and verification email configuration")
	}
	s.WithManaged(&custody.Manager{Repo: repo, Key: key, Mail: custody.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM")}}, u.Scheme+"://"+u.Host)
	if custody.DevAcceptAnyCode() {
		log.Printf("[hosted] DEV: any 6 digits pass as the pyPSX email code (KYC_DEV_ACCEPT_ANY_CODE, hosted page on this machine only)")
	}
	return nil
}
func (s *Server) managedPartner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A path that is no route goes on to its JSON 404 (owner D3, 2026-11-29); every
		// other write is the hosted page's.
		if s.managed != nil && r.Method != "GET" && r.Method != "HEAD" && r.URL.Path != "/v1/kyc/applications" && !strings.HasSuffix(r.URL.Path, "/handoff") &&
			apiPathKnown(r.URL.Path) {
			writeErr(w, 403, "PYPSX-2424", "This step continues on the hosted verification page; partners cannot set or supply CDC passwords.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) handoff(w http.ResponseWriter, r *http.Request) {
	if s.managed == nil {
		writeErr(w, 503, "PYPSX-2901", "hosted onboarding is not enabled")
		return
	}
	p, _ := principalFrom(r)
	a, e := s.st.GetApplication(r.Context(), p.Tenant, chi.URLParam(r, "id"))
	if e != nil {
		// Waiting for its CNIC (option (a), unbound.go): the page asks for it.
		u, ok := s.unboundFor(r.Context(), p.Tenant, chi.URLParam(r, "id"))
		if !ok {
			writeErr(w, 404, "PYPSX-2201", "application not found")
			return
		}
		a = unboundApplication(u)
	}
	// The body was ignored until 2026-11-29; it takes an optional return_url now
	// (owner D8). An empty body is still an empty request.
	var b struct {
		ReturnURL string `json:"return_url"`
	}
	if !decodeUI(w, r, &b, 4096) {
		return
	}
	s.hostedHandoff(w, r, p, a, b.ReturnURL)
}

// hostedHandoff makes the link to pyPSX's hosted page for a, with an optional
// return_url the page sends the person back to when they finish or leave (owner D8,
// 2026-11-29). Only a URL the partner registered for its tenant in
// KYC_PARTNER_RETURN_URLS, byte for byte: never an open redirect.
func (s *Server) hostedHandoff(w http.ResponseWriter, r *http.Request, p Principal, a store.Application, returnURL string) {
	if returnURL != "" && !s.returnRegistered(r.Context(), a.Tenant, returnURL) {
		refuseUI(w, 422, "return_url_not_registered", "return_url must be one of the return addresses registered for your KYC key.", "return_url")
		return
	}
	t, e := s.managed.HandoffReturn(r.Context(), a, returnURL)
	if e != nil {
		writeErr(w, 503, "PYPSX-2901", "handoff unavailable")
		return
	}
	if a.CNIC != "" {
		s.setOnboardingMode(r.Context(), p.Tenant, a.ID, store.ModeHosted)
	}
	out := map[string]any{"url": s.hostedLink(r.Context(), a, t), "expires_in": 600}
	if asked := aliasFrom(r.Context()); asked != "" {
		out["resolved_application_id"] = a.ID
	}
	// The no-redirect mode (pypsx-embed.js), only for a tenant with registered embed
	// origins (KYC_PARTNER_EMBED_ORIGINS); the same one-time token.
	if u := s.embedLink(r.Context(), a, t); u != "" {
		out["embed_url"] = u
	}
	writeJSON(w, 201, out)
}
func (s *Server) hosted(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Framed only by an origin the tenant registered for the no-redirect mode, named on
	// this load (embedAncestor); else by nobody. X-Frame-Options has no allow-list, so it
	// is sent only when nobody may frame the page.
	ancestors := "'none'"
	if _, parent := s.embedAncestor(r); parent != "" && r.Method == "GET" && r.URL.Path == "/kyc/hosted/" {
		ancestors = parent
	} else {
		w.Header().Set("X-Frame-Options", "DENY")
	}
	w.Header().Set("Content-Security-Policy", hostedCSP(ancestors))
	if s.managed == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/kyc/hosted/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// A partner's published theme (partner_settings.go): its stylesheet is a file, so
		// the CSP stays as it is, and it is in the first response, so no flash of pyPSX's.
		if tid, th, ok := s.requestTheme(r); ok {
			w.Write(brandPage(hostedPage, tid, th))
			return
		}
		w.Write(hostedPage)
		return
	}
	if r.Method == "POST" && (r.Header.Get("Origin") != s.hostedOrigin || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")) {
		writeErr(w, 403, "PYPSX-2424", "same-origin verification required")
		return
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, hostedBodyLimit(chi.URLParam(r, "action"))))
	if e != nil {
		writeErr(w, 413, "PYPSX-2401", "body too large")
		return
	}
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	var b map[string]json.RawMessage
	if json.Unmarshal(raw, &b) != nil {
		writeErr(w, 422, "PYPSX-2401", "invalid request")
		return
	}
	str := func(k string) string { var v string; json.Unmarshal(b[k], &v); return v }
	action := chi.URLParam(r, "action")
	if r.Method != "POST" && action != "state" && action != "journey" && action != "forms" {
		writeErr(w, 405, "PYPSX-2401", "POST required")
		return
	}
	if action == "exchange" {
		t, e := s.managed.Exchange(r.Context(), str("token"))
		if e != nil {
			writeErr(w, 403, "PYPSX-2427", linkUsed)
			return
		}
		// Embedded: only this tenant's links open in this tenant's frame.
		embedTenant, embedded := s.embedRequest(r)
		if embedded {
			if hv, err := s.managed.Get(r.Context(), t); err != nil || hv.Tenant != embedTenant {
				writeErr(w, 403, "PYPSX-2427", linkUsed)
				return
			}
		}
		http.SetCookie(w, &http.Cookie{Name: "kyc_user", Value: t, Path: "/kyc/hosted/", HttpOnly: true, Secure: strings.HasPrefix(s.hostedOrigin, "https:"), SameSite: http.SameSiteStrictMode, MaxAge: 1800})
		// The same browser verified this application before: straight to its page,
		// no CNIC and no code again (owner, 2026-11-12).
		if !s.managed.VerifyOnDevice(r.Context(), t, s.deviceToken(r)) && s.managed.VerifyByPartner(r.Context(), t) {
			// Any other device: the partner's link vouches for a person pyPSX proved
			// before (owner, 2026-12-10, custody/partner_trust.go). This browser is
			// remembered too, so its idle limit resumes without a new link.
			if d, err := s.managed.RememberDevice(r.Context(), t, s.deviceToken(r)); err == nil {
				s.setDeviceCookie(w, r, d, 30*24*3600)
			}
		}
		// Review handoffs retain a still-valid proof; ordinary entry transfers do not.
		_, proofErr := s.managed.Authorize(r.Context(), t)
		out := map[string]any{"ready": true, "verified": proofErr == nil}
		// No CNIC yet (option (a)): the first screen asks for it once, not "again".
		if hv, err := s.managed.Get(r.Context(), t); err == nil {
			out["cnic_bound"] = hv.CNIC != ""
		}
		if embedded {
			// The in-frame session token: kept in the framed page's memory only.
			out["session_token"] = t
		}
		// The first screen's paths and boxes (owner, 2026-12-01; D11): a new browser on
		// a fresh link is never asked a saved intake again (Case A).
		if hv, err := s.managed.Get(r.Context(), t); err == nil {
			out["entry"] = s.entryFor(r.Context(), hv.Tenant, hv.AppID)
		}
		writeJSON(w, 200, out)
		return
	}
	if action == "forget_device" {
		// "Not you? Sign out on this device" (owner, 2026-11-12), with or without a live session.
		session, _ := s.hostedSession(r)
		_ = s.managed.ForgetDevice(r.Context(), s.deviceToken(r), session)
		s.setDeviceCookie(w, r, "", -1)
		s.setHostedCookie(w, "kyc_user", "", -1)
		writeJSON(w, 200, map[string]bool{"signed_out": true})
		return
	}
	var c *http.Cookie
	e = http.ErrNoCookie
	if t, ok := s.hostedSession(r); ok {
		c, e = &http.Cookie{Name: "kyc_user", Value: t}, nil
	} else if t, ok := s.resumeOnDevice(w, r); ok {
		c, e = &http.Cookie{Name: "kyc_user", Value: t}, nil
	}
	if e != nil {
		// No partner link was opened in this browser: the page is closed to
		// visitors (owner, 2026-11-07, "i dont want random people coming onto this
		// website and entering their information"). The page shows only this.
		writeErr(w, 403, "PYPSX-2427", noLink)
		return
	}
	if action == "entry" {
		// The first screen's descriptor (kycstate.EntryFor), before the email code: the
		// page shown again after a 403 draws it from here.
		hv, err := s.managed.Get(r.Context(), c.Value)
		if err != nil {
			writeErr(w, 403, "PYPSX-2427", sessionEnded)
			return
		}
		writeJSON(w, 200, map[string]any{"entry": s.entryFor(r.Context(), hv.Tenant, hv.AppID)})
		return
	}
	if action == "email" {
		// No CNIC from the partner's app (option (a), owner 2026-12-05): the one typed here
		// is the application's from now on (unbound.go).
		boundApp := ""
		if hv, err := s.managed.Get(r.Context(), c.Value); err == nil && hv.CNIC == "" {
			typed := cgp.Digits(str("cnic"))
			if len(typed) != 13 {
				writeErr(w, 422, "PYPSX-2412", "Enter the 13 digits of your CNIC.")
				return
			}
			a, err := s.bindUnbound(r.Context(), c.Value, hv, typed)
			switch {
			case errors.Is(err, errUnboundGone), errors.Is(err, custody.ErrEnded):
				writeErr(w, 403, "PYPSX-2427", sessionEnded)
				return
			case errors.Is(err, custody.ErrCNIC):
				writeErr(w, 422, "PYPSX-2429", cnicTaken)
				return
			case err != nil:
				writeErr(w, 503, "PYPSX-2901", "Verification unavailable. Try again in a minute.")
				return
			}
			boundApp = a.ID
		}
		// The CNIC the partner's app started the application with, typed again
		// (owner, 2026-11-07). No code is sent until it matches; three misses end
		// the session (custody.ConfirmCNIC).
		switch e = s.managed.ConfirmCNIC(r.Context(), c.Value, str("cnic")); {
		case errors.Is(e, custody.ErrEnded):
			writeErr(w, 403, "PYPSX-2427", cnicLocked)
			return
		case errors.Is(e, custody.ErrCNIC):
			writeErr(w, 422, "PYPSX-2429", cnicMismatch)
			return
		case e != nil:
			writeErr(w, 503, "PYPSX-2901", "Verification unavailable. Try again in a minute.")
			return
		}
		// A new CDC account: the person picks Sahulat or Normal on the same card
		// (owner, 2026-11-12). Refused before any code is sent when it is neither.
		if str("path") == "new" {
			if _, terr := policy.Normalize(str("account_type")); terr != nil {
				writeErr(w, 422, "PYPSX-2422", terr.Error())
				return
			}
			if hv, err := s.managed.Get(r.Context(), c.Value); err == nil {
				if err := s.chooseAccountType(r.Context(), hv.Tenant, hv.AppID, str("account_type")); err != nil {
					writeErr(w, 503, "PYPSX-2901", "Could not save the account type. Try again in a minute.")
					return
				}
			}
		}
		e = s.managed.Begin(r.Context(), c.Value, str("path"), str("email"), str("mobile"))
		if errors.Is(e, custody.ErrEnded) {
			writeErr(w, 403, "PYPSX-2427", sessionEnded)
			return
		}
		if errors.Is(e, custody.ErrMismatch) {
			writeErr(w, 422, "PYPSX-2428", mismatchDetail(e))
			return
		}
		// Say what happened (2026-10-29: a DNS failure on the laptop showed as
		// "Verification unavailable. Check your details"). Neither answer says
		// whether the CNIC is known: delivery and the daily limit are about sending.
		if errors.Is(e, custody.ErrDelivery) {
			writeErr(w, 503, "PYPSX-2901", "We could not send the verification email just now. Check your internet connection and press Send again in a minute.")
			return
		}
		var limit *custody.SendLimitError
		if errors.As(e, &limit) {
			wait := time.Duration(limit.RetryAfterSeconds) * time.Second
			msg := "Wait a minute, then press Send again."
			if wait > 2*time.Minute {
				msg = "Today's limit of verification emails is reached. Try again after " + time.Now().Add(wait).In(karachi).Format("02/01/2006 15:04") + " (Pakistan time)."
			}
			writeJSON(w, 429, map[string]any{"code": "PYPSX-2904", "detail": msg, "retry_after_seconds": limit.RetryAfterSeconds})
			return
		}
		if errors.Is(e, custody.ErrDenied) || errors.Is(e, custody.ErrLimited) {
			writeJSON(w, 200, map[string]any{"signed_in": false, "detail": "If the details match, a verification code will arrive by email."})
			return
		}
		if e != nil {
			status := 422
			if errors.Is(e, custody.ErrLimited) {
				status = 429
			}
			writeErr(w, status, "PYPSX-2424", "Verification unavailable. Check your details or try again later.")
			return
		}
		out := map[string]any{"signed_in": false, "detail": "If the details match, a verification code will arrive by email."}
		if boundApp != "" {
			out["application_id"] = boundApp // an embedding page is told (pypsx-embed.js event "application")
		}
		writeJSON(w, 200, out)
		return
	}
	if action == "verify" {
		var consent bool
		json.Unmarshal(b["consent"], &consent)
		if e = s.managed.Verify(r.Context(), c.Value, str("code"), consent); e != nil {
			writeErr(w, 403, "PYPSX-2424", "code invalid or expired")
			return
		}
		// The hosted page's one sign-up tick (owner, 2026-10-27), recorded as the
		// partner UI records it, so CDC's agreements and pyPSX's declarations are
		// covered here too (bundledTermsVersion) and no later page asks again.
		if version := str("terms_version"); consent && coveredTermsVersions[version] {
			if hv, err := s.managed.Get(r.Context(), c.Value); err == nil {
				refs := s.bundledReferences(r.Context())
				_, _ = s.uiMetadata(r.Context(), hv.Tenant, hv.AppID, func(m *uiMeta) error {
					now := time.Now().UTC()
					m.TermsAcceptedAt, m.TermsVersion, m.CDCConsents = &now, version, refs
					return nil
				})
			}
		}
		if hv, err := s.managed.Get(r.Context(), c.Value); err == nil {
			s.warmOnReturn(r.Context(), hv.Tenant, hv.AppID)
		}
		if d, err := s.managed.RememberDevice(r.Context(), c.Value, s.deviceToken(r)); err == nil {
			s.setDeviceCookie(w, r, d, int(30*24*time.Hour/time.Second))
		}
		writeJSON(w, 200, map[string]bool{"verified": true, "signed_in": true})
		return
	}
	v, e := s.managed.Authorize(r.Context(), c.Value)
	if e != nil && s.sessionGone(r.Context(), c.Value) {
		// The session ended (idle limit): a remembered device opens a new one.
		if t, ok := s.resumeOnDevice(w, r); ok {
			c = &http.Cookie{Name: "kyc_user", Value: t}
			v, e = s.managed.Authorize(r.Context(), t)
		} else {
			writeErr(w, 403, "PYPSX-2427", sessionEnded)
			return
		}
	}
	if e != nil {
		writeErr(w, 403, "PYPSX-2424", "verify your email to continue")
		return
	}
	if t, embedded := s.embedRequest(r); embedded && v.Tenant != t {
		// A frame of one tenant never acts on another tenant's application.
		writeErr(w, 403, "PYPSX-2427", sessionEnded)
		return
	}
	// The cookie lives as long as the session does (custody idleLimit).
	http.SetCookie(w, &http.Cookie{Name: "kyc_user", Value: c.Value, Path: "/kyc/hosted/", HttpOnly: true, Secure: strings.HasPrefix(s.hostedOrigin, "https:"), SameSite: http.SameSiteStrictMode, MaxAge: 1800})
	app, e := s.st.GetApplication(r.Context(), v.Tenant, v.AppID)
	if e != nil {
		writeErr(w, 404, "PYPSX-2201", "application not found")
		return
	}
	// The hosted page's own state may carry the person's own typed values (verifyInputs).
	s.verifiedCommand(w, r.WithContext(context.WithValue(r.Context(), hostedPageKey{}, true)), action, raw, b, v, app)
}

// hostedPageKey marks a request from pyPSX's own hosted page (not the partner's
// secure fields, whose state is the partner's to read).
type hostedPageKey struct{}

// verifyInputs are the values the person already gave for CDC's checks (the intake,
// or the boxes of the Verify panel): the hosted page fills its Verify boxes with them,
// so nothing given at the start is asked again, after a reload too (owner, 2026-12-06).
// Only the person's own page, after the email code, gets them; never logged.
func (s *Server) verifyInputs(ctx context.Context, v custody.Session) map[string]string {
	in := s.identityInputs(ctx, v.Tenant, v.AppID)
	out := map[string]string{}
	for _, k := range []string{"issue_date", "iban", "email", "mobile"} {
		if in[k] != "" {
			out[k] = in[k]
		}
	}
	return out
}

// karachi is the time zone the limit reset is shown in.
var karachi = func() *time.Location {
	l, e := time.LoadLocation("Asia/Karachi")
	if e != nil {
		return time.FixedZone("PKT", 5*3600)
	}
	return l
}()

// detailsMismatch: pyPSX holds this CNIC with another email or mobile (custody.Begin).
const detailsMismatch = "These details do not match the ones pyPSX has for this CNIC. Use the email and mobile number you used with pyPSX before. If they have changed, contact support."

// kycContactInput is the email and mobile the applicant typed for their CDC KYC
// application at the registration step (owner, 2026-11-13: never the first pyPSX
// email step's, which a partner's app can fill). CDC registers them on page 63
// and sends its email code and an SMS code to them; once both codes are accepted
// they are the contact of record (steps.recordKYCContact). Saved for the review.
func (s *Server) kycContactInput(w http.ResponseWriter, r *http.Request, v custody.Session, rawEmail, rawMobile string) (string, string, bool) {
	email, mobile, ok := custody.ValidKYCContact(rawEmail, rawMobile)
	if !ok {
		writeErr(w, 422, "PYPSX-2413", "Enter your own email and the mobile number registered to your CNIC (03XXXXXXXXX). CDC sends a code to each, and CDC and your broker will contact you there.")
		return "", "", false
	}
	if e := s.saveIdentityInputs(r.Context(), v, map[string]json.RawMessage{"email": rawValue(email), "mobile": rawValue(mobile)}); e != nil {
		writeErr(w, 503, "PYPSX-2901", "Cannot save identity details.")
		return "", "", false
	}
	return email, mobile, true
}

// kycContactView is the contact of record, masked, for the page: confirmed once
// it is the one on the CDC KYC application.
func kycContactView(p custody.Person) map[string]any {
	return map[string]any{"email": custody.MaskEmail(p.Email), "mobile": custody.MaskMobile(p.Mobile), "confirmed": p.KYC}
}

// mismatchDetail names the contact to use, masked (owner, 2026-11-13). Once
// CDC confirmed the contact on the KYC application, that is the one to use.
func mismatchDetail(e error) string {
	var me *custody.MismatchError
	if !errors.As(e, &me) || (me.Email == "" && me.Mobile == "") {
		return detailsMismatch
	}
	var use []string
	if me.Email != "" {
		use = append(use, me.Email)
	}
	if me.Mobile != "" {
		use = append(use, me.Mobile)
	}
	if me.KYC {
		// Wording: owner, 2026-11-19 (H35). This is the only place the record is shown
		// before sign-in, masked, and only after a wrong try.
		return "These details do not match. Use the email and mobile number you gave on your CDC account application: " + strings.Join(use, ", ") + ". pyPSX, CDC and your broker use these for everything. If they have changed, contact support."
	}
	return "These details do not match the ones pyPSX has for this CNIC. Use the email and mobile number you used with pyPSX before (" + strings.Join(use, ", ") + "). If they have changed, contact support."
}

// noLink: the page was opened without the partner's link (or in another browser).
const noLink = "This page opens only from the app you are opening your account with. Go back to that app and start your account opening there."

// linkUsed: the link's one-time token expired (10 minutes) or was already opened.
const linkUsed = "This link has expired or was already used. Go back to your app and open the verification page again."

// cnicMismatch and cnicLocked: the CNIC typed is not the application's (ConfirmCNIC).
const cnicMismatch = "This CNIC does not match the one you gave your app. Check it and try again."

// cnicTaken: the page was opened without a CNIC and another tab gave it another one first.
const cnicTaken = "This page was already used with another CNIC. Go back to your app and open the verification page again."
const cnicLocked = "The CNIC did not match after several tries. Go back to your app and open the verification page again."

// sessionEnded is said when the hosted session is gone: only the partner's app can
// open a new one, so no code is pretended to be on its way (2026-10-28).
const sessionEnded = "Your secure session has ended. Go back to your app and open the verification page again to continue. Your answers are saved."

// verifiedCommand is called only after person verification and application binding.
// Both hosted and sealed transports use these same leases, guards and vault operations.
func (s *Server) verifiedCommand(w http.ResponseWriter, r *http.Request, action string, raw []byte, b map[string]json.RawMessage, v custody.Session, app store.Application) {
	str := func(k string) string { var value string; json.Unmarshal(b[k], &value); return value }
	route := chi.NewRouteContext()
	route.URLParams.Add("id", v.AppID)
	r = r.WithContext(context.WithValue(contextWithPrincipal(r.Context(), Principal{Tenant: v.Tenant, Scopes: []string{"kyc:read", "kyc:write"}}), chi.RouteCtxKey, route))
	if action == "state" {
		s.driveVerification(r.Context(), v, app) // the page 50 chain from the intake (Phase B1, verify_chain.go)
		jobs, e := s.st.ListJobs(r.Context(), v.Tenant, v.AppID)
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "progress unavailable")
			return
		}
		store.NewestJobs(jobs)
		codes := codesFor(app, jobs, time.Now())
		out := []jobStatusResp{}
		for i, j := range jobs {
			if i >= 10 {
				break
			}
			out = append(out, s.pageJob(r.Context(), j))
		}
		p, _ := s.managed.Person(r.Context(), app.CNIC)
		available := false
		if reader, ok := s.creds.(interface {
			RetainedCredentialAvailable(context.Context, string) (bool, error)
		}); ok && !p.Stale && !p.ProvenAt.IsZero() {
			var err error
			available, err = reader.RetainedCredentialAvailable(r.Context(), app.CNIC)
			if err != nil {
				writeErr(w, 503, "PYPSX-2901", "credential service unavailable")
				return
			}
		}
		// cdc_checks: what CDC's page 50 last showed (words only). The mobile box is
		// no longer filled from the first email step (it was, 2026-10-27): the
		// applicant types the KYC contact (owner, 2026-11-13). kyc_contact: the
		// contact of record, masked, and whether CDC confirmed it.
		state := map[string]any{"application": publicApp(app), "stage": v.Stage, "return_url": v.ReturnURL, "path": v.Path, "reconnect_required": p.Stale, "credential_available": available, "jobs": out, "cdc_checks": s.cdcChecks(r.Context(), app), "cdc_profile": s.cdcProfile(r.Context(), app), "kyc_contact": kycContactView(p)}
		if codes != nil {
			state["codes"] = codes // the code form's expiry and Resend (code_timing.go)
		}
		s.withStatusCheck(r.Context(), app, state) // a submitted application's CDC status, read on view (status_check.go)
		if hosted, _ := r.Context().Value(hostedPageKey{}).(bool); hosted {
			state["verify_inputs"] = s.verifyInputs(r.Context(), v)
		}
		s.withCanonical(r.Context(), app, state, false) // the hosted page's drawer (canonical.go)
		// The page routes its steps by the canonical journey (F22, overhaul 5.4);
		// cdc_checks are CDC's page 50 flags from the canonical truth, as safeJourney's.
		state["canonical_journey"] = true
		if j, ok := state["canonical"].(*kycstate.Journey); ok {
			state["cdc_checks"] = canonicalChecks(r.Context(), s, app, *j)
		}
		writeJSON(w, 200, state)
		return
	}
	if action == "journey" {
		s.getJourney(w, r)
		return
	}
	if action == "forms" {
		model, e := s.hostedFormModel(r.Context(), v.Tenant, v.AppID)
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "form unavailable")
			return
		}
		if v.Stage == "review" {
			details, e := s.reviewDetails(r.Context(), v, app)
			if e != nil {
				writeErr(w, 503, "PYPSX-2901", "Review unavailable.")
				return
			}
			model["review_details"] = details
		}
		writeJSON(w, 200, model)
		return
	}
	if action == "answers" {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		s.saveJourneyAnswers(w, r)
		return
	}
	// CDC may prove the password with what this step queues, in kyc-worker, minutes or a
	// day later: the proof then needs this person's enrollment, and this signed-in session
	// (a remembered device's too, owner H4) keeps it current (#518).
	if provingAction[action] {
		if e := s.managed.RefreshEnrollment(r.Context(), v); errors.Is(e, custody.ErrDenied) {
			writeErr(w, 403, "PYPSX-2424", "verify your email to continue")
			return
		} else if e != nil {
			writeErr(w, 503, "PYPSX-2901", "Verification unavailable. Try again in a minute.")
			return
		}
	}
	if action == "reuse" {
		p, e := s.managed.Person(r.Context(), app.CNIC)
		available, ok := s.creds.(interface {
			RetainedCredentialAvailable(context.Context, string) (bool, error)
		})
		yes := false
		if ok && e == nil && !p.Stale && !p.ProvenAt.IsZero() {
			yes, e = available.RetainedCredentialAvailable(r.Context(), app.CNIC)
		}
		if e != nil || !yes {
			refuse(w, 409, "PYPSX-2425", "password_needed", "Reconnect with your current CDC password or use recovery.")
			return
		}
		if e = s.st.SetCredentialLinked(r.Context(), v.Tenant, v.AppID, true); e != nil {
			writeErr(w, 503, "PYPSX-2901", "link unavailable")
			return
		}
		app.CredentialLinkedAt = &p.ProvenAt
		next, j := s.startSignIn(r.Context(), v.Tenant, app)
		writeJSON(w, 200, map[string]string{"next": next, "job_id": j})
		return
	}
	lease, err := s.managed.AcquireAction(r.Context(), v.Tenant, v.AppID)
	if err != nil {
		refuse(w, 409, "PYPSX-2425", "busy", "Another request is being saved. Refresh progress before continuing.")
		return
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.managed.ReleaseAction(ctx, v.Tenant, v.AppID, lease)
	}()
	// Finish vault/queue writes before the 30-second action lease can expire.
	actx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(actx)
	// A running CDC job: a repeat of the same step returns it (double taps stay
	// idempotent); a different step is refused below, after the step is known.
	// 2026-10-27: an issue date sent while sign-in ran got the sign-in job back,
	// was never sent to CDC, and the page moved on when sign-in finished.
	var running *store.Job
	if jobs, err := s.st.ListJobs(r.Context(), v.Tenant, v.AppID); err != nil {
		writeErr(w, 503, "PYPSX-2901", "progress unavailable")
		return
	} else {
		for _, j := range jobs {
			// A submission held for pyPSX's team (opshold) is still being sent: the person's
			// page refuses other steps as it does while it runs, and a second Submit gets it back.
			if activeJob(j.Status) || (j.Step == "submission" && j.Status == store.JobWaitingPyPSX) {
				running = &j
				break
			}
		}
	}

	// Background registration can fail before email proof finishes. Return its
	// durable failure to the private controller rather than silently replaying a
	// CDC write merely because the user has just completed email verification.
	if action == "register" && app.CurrentPage != "signup:awaiting_otp" {
		jobs, e := s.st.ListJobs(r.Context(), v.Tenant, v.AppID)
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "progress unavailable")
			return
		}
		store.NewestJobs(jobs)
		for _, j := range jobs {
			var p struct {
				Background string `json:"background_registration"`
				Email      string `json:"email"`
				Mobile     string `json:"mobile"`
			}
			_ = json.Unmarshal(j.Payload, &p)
			if p.Background == "" || p.Email != v.Email || p.Mobile != v.Mobile {
				continue
			}
			if j.Status == "FAILED" || j.Status == "SUPERSEDED" {
				writeJSON(w, 202, enqueueResp{JobID: j.ID, Step: j.Step, Status: j.Status})
				return
			}
			break
		}
	}
	// A section save or a document changes pyPSX's draft only, and CDC's form read
	// never writes the draft (steps/schema.go), so they go while the form is read
	// (2026-11-22, partner report H48 and the wait after opening the form: the
	// prefill now answers at once when the form was read before, and the read runs
	// on). Any other running job, the submission above all, still refuses them.
	// Phase B1 (owner, 2026-11-30): the person fills the form while the verification
	// chain runs (verify_chain.go), so a draft-only action also goes while a
	// verification step runs (sign-up, sign-in, page 50, a reset, a home read): none
	// of those reads the form's answers or the documents. A submission or a broker
	// request reads them, so they still refuse it.
	if running != nil && draftOnlyAction[action] && (formReadJob(*running) || verificationJob(*running)) {
		running = nil
	}
	if running != nil { // as before, nothing more is queued while a CDC job runs; now said plainly
		refuseRunning(w, *running)
		return
	}
	if handled := s.hostedDownstream(w, r, action, b, raw, v, app); handled {
		return
	}
	// Hosted operations use the same validation, vault parking and job contracts
	// as the API. No partner-controlled raw sub_step/password override is passed.
	payload := map[string]any{}
	step := ""
	switch action {
	case "identity":
		email, mobile, ok := s.kycContactInput(w, r, v, str("email"), str("mobile"))
		if !ok {
			return
		}
		step = "signup"
		payload = map[string]any{"sub_step": "submit_identity", "email": email, "mobile": mobile}
	case "password", "register":
		if action == "password" && app.CurrentPage != "signup:awaiting_password" && app.CurrentPage != "signup:awaiting_otp" {
			refuse(w, 409, "PYPSX-2425", "contact_needed", "Continue with your contact details first.")
			return
		}
		if app.CurrentPage == "signup:awaiting_otp" {
			if action == "register" {
				writeJSON(w, 200, map[string]string{"next": "codes"})
				return
			}
			refuse(w, 409, "PYPSX-2425", "registration_pending", "CDC already holds the original password. Continue with the codes; do not create a new password.")
			return
		}
		if v.Path != "new" || app.CDCAccountExists() {
			// state: the partner's page can send the person to sign-in (H31, 2026-11-18).
			refuse(w, 409, "PYPSX-2425", "already_registered", "use existing account sign-in")
			return
		}
		// Starting registration needs the KYC email and mobile the applicant typed;
		// checked before a password is reserved, so a refusal leaves nothing behind.
		starting := action == "register" && app.CurrentPage != "signup:awaiting_password"
		kycEmail, kycMobile := "", ""
		if starting {
			var ok bool
			if kycEmail, kycMobile, ok = s.kycContactInput(w, r, v, str("email"), str("mobile")); !ok {
				return
			}
		}
		parked, ok := s.creds.(interface {
			ParkedPassword(context.Context, string, string) (string, error)
		})
		if !ok {
			writeErr(w, 503, "PYPSX-2901", "vault unavailable")
			return
		}
		pw, e := parked.ParkedPassword(r.Context(), v.Tenant, v.AppID)
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "pending credential unavailable")
			return
		}
		if pw == "" {
			reserved, re := s.managed.ReserveGeneration(r.Context(), v.Tenant, v.AppID)
			if re != nil || !reserved {
				refuse(w, 409, "PYPSX-2425", "registration_pending", "Registration is already preparing a password. Resume or contact support.")
				return
			}
			pw, e = custody.Password()
		}
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "password generation unavailable")
			return
		}
		step = "signup"
		payload = map[string]any{"sub_step": "submit_password", "password": pw}
		if starting {
			payload["sub_step"], payload["email"], payload["mobile"] = "start", kycEmail, kycMobile
		}
	case "sign_in":
		if app.CurrentPage == "signup:awaiting_otp" || (v.Path == "new" && !app.CDCAccountExists()) {
			refuse(w, 409, "PYPSX-2425", "registration_pending", "Finish or recover the pending registration without replacing its original password.")
			return
		}
		pw := str("password")
		if pw == "" {
			writeErr(w, 422, "PYPSX-2413", "current CDC password required")
			return
		}
		if e := s.managed.AttemptPassword(r.Context(), app.CNIC); e != nil {
			refuse(w, 429, "PYPSX-2904", "try_later", "Too many sign-in attempts. Try again later.")
			return
		}
		step = "identity"
		payload = map[string]any{"sub_step": "verify_credentials", "password": pw, "force_fresh": true}
	case "otp":
		agreementVersion, accepted := str("agreement_version"), rawAccepted(b, "agreement_accepted")
		if !accepted && agreementVersion == "" {
			// The combined sign-up tick covers page 66 when it named a known text.
			if bv, ok := s.bundledConsent(r.Context(), v, "66"); ok {
				if e := s.acceptBundledConsent(r.Context(), v, "66", bv); e != nil {
					writeErr(w, 422, "PYPSX-2426", e.Error())
					return
				}
				agreementVersion, accepted = bv, true
			} else {
				writeErr(w, 422, "PYPSX-2426", "Accept the pyPSX and CDC terms on the details page first.")
				return
			}
		} else if e := s.acceptHostedConsent(r.Context(), v, "66", agreementVersion, accepted); e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return
		}
		if strings.TrimSpace(str("email_otp")) == "" || strings.TrimSpace(str("sms_otp")) == "" {
			writeErr(w, 422, "PYPSX-2413", "Both CDC codes are required.")
			return
		}
		if !accepted {
			writeErr(w, 422, "PYPSX-2413", "registration agreement required")
			return
		}
		step = "signup"
		payload = map[string]any{"sub_step": "register", "email_otp": str("email_otp"), "sms_otp": str("sms_otp"), "agreed": accepted, "agreement_version": agreementVersion}
	case "recover":
		if app.CurrentPage == "signup:awaiting_otp" || (v.Path == "new" && !app.CDCAccountExists()) {
			refuse(w, 409, "PYPSX-2425", "registration_pending", "Pending registration requires its original codes or support review.")
			return
		}
		// Recovery's Resend is this same action (S6): CDC takes a send every 30 seconds, and
		// a job refused for it would take the code form away (its result has no next step).
		if jobs, e := s.st.ListJobs(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 503, "PYPSX-2901", "progress unavailable")
			return
		} else if wait := steps.ResetResendWait(jobs, time.Now()); wait > 0 && running == nil {
			refuseResend(w, wait)
			return
		}
		step = "password_reset"
		payload["sub_step"] = "send_codes"
	case "reset":
		if app.CurrentPage == "signup:awaiting_otp" || (v.Path == "new" && !app.CDCAccountExists()) {
			refuse(w, 409, "PYPSX-2425", "registration_pending", "Pending registration cannot replace its password through recovery.")
			return
		}
		if strings.TrimSpace(str("email_otp")) == "" || strings.TrimSpace(str("sms_otp")) == "" {
			writeErr(w, 422, "PYPSX-2413", "Both CDC codes are required.")
			return
		}
		if e := s.managed.AttemptPassword(r.Context(), app.CNIC); e != nil {
			refuse(w, 429, "PYPSX-2904", "try_later", "Too many recovery attempts. Try again later.")
			return
		}
		pw, e := custody.Password()
		if e != nil {
			writeErr(w, 503, "PYPSX-2901", "password generation unavailable")
			return
		}
		step = "password_reset"
		payload = map[string]any{"sub_step": "reset", "email_otp": str("email_otp"), "sms_otp": str("sms_otp"), "password": pw}
	case "resend_codes":
		// Page 66 "Resend OTP" for a registration CDC already holds (2026-10-27): codes
		// from an earlier session expire, and the warm start skips awaiting_otp so it
		// never writes page 63/65 twice. Only the person asks for this (no unsolicited
		// resend, MANAGED_KYC_SOP). No email/mobile is passed: the worker reuses the
		// details of the job CDC registered with, never ones supplied now.
		if app.CurrentPage != "signup:awaiting_otp" || app.CDCAccountExists() {
			refuse(w, 409, "PYPSX-2425", "no_pending_registration", "No CDC registration is waiting for its codes.")
			return
		}
		if wait := s.registrationResendWait(r.Context(), v.Tenant, v.AppID); wait > 0 {
			refuseResend(w, wait)
			return
		}
		step = "signup"
		payload = map[string]any{"sub_step": "resend_otp"}
	case "issue_date":
		step = "identity"
		payload = map[string]any{"sub_step": "issue_date", "issue_date": str("issue_date")}
		// The date given to page 50 is the one 52.1 gets (Stage 2: a date corrected here
		// was not carried to the form; hosted_forms.go issueDateFromPage50).
		if date, err := cgp.ParseIssueDate(str("issue_date"), time.Now()); err == nil {
			if e := s.saveIdentityInputs(r.Context(), v, map[string]json.RawMessage{"issue_date": rawValue(date)}); e != nil {
				writeErr(w, 503, "PYPSX-2901", "Could not save the date. Try again in a minute.")
				return
			}
		}
	case "resume":
		step = "resume"
	default:
		writeErr(w, 422, "PYPSX-2401", "unsupported action")
		return
	}
	payload["credential_version"] = v.Version
	if running != nil {
		var cur struct {
			SubStep string `json:"sub_step"`
		}
		_ = json.Unmarshal(running.Payload, &cur)
		if want, _ := payload["sub_step"].(string); running.Step == step && cur.SubStep == want {
			writeJSON(w, 202, enqueueResp{JobID: running.ID, Step: running.Step, Status: publicJobStatus(running.Status)})
			return
		}
		refuseRunning(w, *running)
		return
	}
	data, _ := json.Marshal(payload)
	s.enqueueNamedStep(w, r, step, data)
}

func (s *Server) registrationResendWait(ctx context.Context, tenant, app string) time.Duration {
	jobs, e := s.st.ListJobs(ctx, tenant, app)
	if e != nil {
		return registrationResendGap // unknown history: refuse rather than risk a burst
	}
	return registrationWait(jobs, time.Now())
}

// The remembered device (custody/device.go, owner 2026-11-12): a cookie only this
// page reads (HttpOnly, same site, /kyc/hosted/), kept 30 days from its last use.
const deviceCookie = "kyc_device"

func (s *Server) setHostedCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/kyc/hosted/", HttpOnly: true, Secure: strings.HasPrefix(s.hostedOrigin, "https:"), SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

// setDeviceCookie sets (or clears) the remembered device. In a partner's frame it is
// embedDeviceCookie (SameSite=None, Partitioned, __Host-); on the page opened on its own
// it stays kyc_device, SameSite=Strict, as before.
func (s *Server) setDeviceCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	if _, embedded := s.embedRequest(r); embedded {
		http.SetCookie(w, &http.Cookie{Name: embedDeviceCookie, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteNoneMode, Partitioned: true, MaxAge: maxAge})
		return
	}
	s.setHostedCookie(w, deviceCookie, value, maxAge)
}

func (s *Server) deviceToken(r *http.Request) string {
	names := []string{deviceCookie, embedDeviceCookie}
	if _, embedded := s.embedRequest(r); embedded {
		names = []string{embedDeviceCookie}
	}
	for _, n := range names {
		if c, e := r.Cookie(n); e == nil && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// hostedSession is the hosted session's token: the kyc_user cookie, else (the embedded
// page, where a third-party cookie may be blocked) the in-frame session header.
func (s *Server) hostedSession(r *http.Request) (string, bool) {
	if c, e := r.Cookie("kyc_user"); e == nil && c.Value != "" {
		return c.Value, true
	}
	if _, embedded := s.embedRequest(r); embedded {
		if t := r.Header.Get(sessionHeader); t != "" {
			return t, true
		}
	}
	return "", false
}

// resumeOnDevice: no live session in this browser, but it verified its
// application before. A new verified session is opened and its cookie set.
func (s *Server) resumeOnDevice(w http.ResponseWriter, r *http.Request) (string, bool) {
	t, e := s.managed.ResumeDevice(r.Context(), s.deviceToken(r))
	if e != nil {
		return "", false
	}
	s.setHostedCookie(w, "kyc_user", t, 1800)
	if _, embedded := s.embedRequest(r); embedded {
		w.Header().Set(sessionHeader, t) // the framed page keeps the new session in memory
	}
	return t, true
}

func (s *Server) sessionGone(ctx context.Context, token string) bool {
	_, e := s.managed.Get(ctx, token)
	return e != nil
}

// provingAction: hosted actions whose CDC job can prove a CDC password (registration,
// sign-in, recovery), so they refresh the enrollment the proof needs.
var provingAction = map[string]bool{"register": true, "password": true, "otp": true, "resend_codes": true, "sign_in": true, "reuse": true, "recover": true, "reset": true}

// draftOnlyAction: hosted actions that write pyPSX's draft and queue nothing on CDC.
var draftOnlyAction = map[string]bool{"save_form": true, "document": true, "delete_document": true, "intake": true} // intake: Phase B1, written before the chain reads it

// verificationJob: a CDC job of the verification chain, which reads no form answer
// or document (Phase B1): sign-up, sign-in and page 50, a password reset, a home read.
func verificationJob(j store.Job) bool {
	switch j.Step {
	case "identity", "signup", "password_reset", "resume":
		return true
	}
	return false
}

// formReadJob: the read of CDC's form pages (prefill), which writes no draft.
func formReadJob(j store.Job) bool {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	return j.Step == "schema" && json.Unmarshal(j.Payload, &p) == nil && p.SubStep == "form_pages"
}

// refuseRunning refuses a step while a CDC job runs, saying which: a running
// submission has its own word (partner report H51, 2026-11-22: the form and its
// prefill were offered while the application was being sent), anything else busy.
func refuseRunning(w http.ResponseWriter, running store.Job) {
	if running.Step == "submission" {
		refuse(w, 409, "PYPSX-2425", "submitting", "Your application is being sent to CDC. Wait until it is done.")
		return
	}
	refuse(w, 409, "PYPSX-2425", "busy", "Another CDC step is still running. Try again in a moment.")
}
