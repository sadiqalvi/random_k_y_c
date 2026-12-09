package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Progress markers written via UpdateProgress so a repeated registration step
// can return StepAlreadyPerformed without re-driving CGP.
const (
	progressSignupAwaitingPassword = "signup:awaiting_password"
	progressSignupAwaitingOTP      = "signup:awaiting_otp"
	progressSignupComplete         = "signup:complete"
)

// Signup is the CGP account-registration job handler (pages 63->65->66). It runs
// BEFORE identity: the identity/personal/etc. steps all log into an account that
// must already exist, and this is where a brand-new applicant's account is created.
//
// Sub-steps (payload.sub_step) — port of runtime warm / submit_identity /
// submit_password / provide_otp / resend_otp / cancel_active, plus the legacy
// bundled start:
//
//	warm              open signup-1 (Cloudflare pre-clear); no personal data
//	submit_identity   page 63 only (CNIC+email+mobile)
//	submit_password   page 65 only (password → OTP dispatched)
//	start / begin     legacy: page 63 then 65 in one job
//	register / otp    page 66 — OTP + agreement
//	resend_otp        page 66 — re-send
//	cancel            tear the warm window down (+ abandon when not yet registered)
//
// Registration OTP error policy matches identity (runtime.provide_otp): a wrong
// OTP (ValidationError) keeps the window; challenge / session-expired tears it down.
func Signup(prov SignupSessionProvider, st store.Store, defaultIntermediary string) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		started := time.Now().UTC()
		timings := map[string]any{"job_started_at": started}
		defer func() {
			timings["job_finished_at"], timings["job_elapsed_ms"] = time.Now().UTC(), time.Since(started).Milliseconds()
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			saved, e := st.GetJob(c, job.Tenant, job.ApplicationID, job.ID)
			if e != nil {
				return
			}
			result := map[string]any{}
			_ = json.Unmarshal([]byte(saved.Result), &result)
			if result == nil {
				result = map[string]any{}
			}
			result["timings"] = timings
			encoded, e := json.Marshal(result)
			if e == nil {
				_ = st.SetJobResult(c, job.ID, string(encoded))
			}
		}()

		var p signupPayload
		_ = json.Unmarshal(job.Payload, &p)
		subStep := strings.ToLower(strings.TrimSpace(p.SubStep))
		if subStep == "" {
			return worker.Terminal("signup: missing sub_step in payload")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("signup: application not found")
		}
		cnic := cgp.Digits(app.CNIC)
		finishBackground := func() {
			if repo, ok := st.(store.ManagedRepository); ok {
				_ = (&custody.Manager{Repo: repo}).BackgroundCompleted(ctx, job.Tenant, job.ApplicationID)
			}
		}
		advanceBackground := func(phase string) error {
			if p.BackgroundID == "" {
				return nil
			}
			repo, ok := st.(store.ManagedRepository)
			if !ok || subStep != "start" {
				return worker.Terminal("background registration scope unavailable")
			}
			if err := (&custody.Manager{Repo: repo}).BackgroundAdvance(ctx, job.Tenant, job.ApplicationID, p.BackgroundID, p.Email, p.Mobile, phase); err != nil {
				return worker.Terminal("background registration stopped after contact change or expiry")
			}
			return nil
		}

		// The registration window is this broker's alone: keyed by broker + CNIC,
		// so another broker onboarding the same CNIC can never drive it.
		key := SessionKey(job.Tenant, cnic)
		intermediary := strings.TrimSpace(p.IntermediaryCode)
		if intermediary == "" && app.BrokerCode != "" {
			if b, ok := reference.BrokerByCode(app.BrokerCode); ok {
				intermediary = b.IntermediaryID
			}
		}
		if intermediary == "" {
			intermediary = defaultIntermediary
		}

		switch subStep {
		case "agreement":
			// A held window is read where it stands. Once it has closed (15 min warm
			// TTL), a registration CDC already holds is reopened on page 66, the same
			// way Register and resend do (2026-10-27: the person could not load the
			// agreement at all after the window closed).
			win, err := otpWindow(ctx, prov, st, job, app, key, intermediary, p)
			if err != nil {
				return err
			}
			unhold, e := holdSignup(ctx, win)
			if e != nil {
				return e
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			reader, ok := win.Session.(consentReader)
			if !ok {
				return worker.Terminal("CDC agreement reader unavailable")
			}
			// Read where the window stands first. Navigate only a reopened window that
			// is not on page 66 yet: one comment warns navigation could resend codes,
			// while opening page 66 sent none when checked live (cgp.SignupContext).
			if c := heldRegistrationConsent(ctx, st, job, win.Session); c != nil {
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "consent": c}))
				return nil
			}
			sc, ok := win.Context()
			if !ok || !sc.Reopened {
				return worker.Terminal("CDC consent text is unavailable; review required")
			}
			return consentResult(ctx, st, job, reader, sc.RegistrationURL(), "66")

		case "prepare_identity":
			if app.CDCAccountExists() || app.CurrentPage == progressSignupAwaitingOTP || app.CurrentPage == progressSignupComplete {
				return nil
			}
			if p.Email == "" || p.Mobile == "" {
				return worker.Terminal("signup preparation requires contact details")
			}
			win, e := beginSignupIdentity(ctx, prov, key, intermediary)
			if e != nil {
				return e
			}
			unhold, e := holdSignup(ctx, win)
			if e != nil {
				return e
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			preparer, ok := win.Session.(interface {
				PrepareSignupIdentity(context.Context, cgp.SignupContext) error
			})
			if !ok {
				return worker.Terminal("safe signup preparation unavailable")
			}
			if e = preparer.PrepareSignupIdentity(ctx, cgp.SignupContext{CNIC: cnic, Email: p.Email, Mobile: p.Mobile, IntermediaryCode: intermediary}); e != nil {
				return e
			}
			timings["prefilled_at"] = time.Now().UTC()
			setJobResult(ctx, st, job.ID, okResult("signup_prepare", "CDC fields prepared; waiting for pyPSX verification. No CDC submit was sent."))
			return nil
		case "warm":
			// runtime.warm — pre-clear Cloudflare on signup-1; idempotent reuse.
			if app.CDCAccountExists() {
				setJobResult(ctx, st, job.ID, okResult("signup_warm", "not needed: the CDC account already exists"))
				return nil
			}
			if win, ok := prov.Current(key); ok && win.Alive() {
				setJobResult(ctx, st, job.ID, okResult("signup_warm", "already warm"))
				return nil
			}
			if _, err := prov.Begin(ctx, key, intermediary); err != nil {
				return err
			}
			setJobResult(ctx, st, job.ID, okResult("signup_warm", "signup browser warm on page 63"))
			return nil

		case "submit_identity", "identity":
			// runtime.submit_identity — page 63 only. Repeats during registration
			// (double taps, a page refresh) are normal: once the details are in, a
			// repeat SUCCEEDS without touching CDC and says which screen is next.
			// Only details sent before the password with a different email/mobile
			// (a typo fixed) run page 63 again; page 63 alone creates nothing on CDC.
			// Once the CDC account exists, registering again is refused: the
			// applicant signs in instead.
			switch {
			case app.CDCAccountExists():
				return worker.Terminal(alreadyRegistered)
			case app.CurrentPage == progressSignupAwaitingOTP:
				setJobResult(ctx, st, job.ID, stageResult("signup_identity", codesWaiting, "codes", true))
				return nil
			case app.CurrentPage == progressSignupAwaitingPassword && signupWindowOpen(prov, key) && sameSignupDetails(prov, key, p):
				setJobResult(ctx, st, job.ID, stageResult("signup_identity", "details already accepted; set a password to continue", "password", true))
				return nil
			}
			if p.Email == "" || p.Mobile == "" {
				return worker.Terminal("signup/submit_identity: missing email or mobile")
			}
			win, err := beginSignupIdentity(ctx, prov, key, intermediary)
			if err != nil {
				return err
			}
			unhold, err := holdSignup(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			flow := cgp.SignupFlow{S: win.Session}
			sc := cgp.SignupContext{
				CNIC: cnic, Email: p.Email, Mobile: p.Mobile,
				IntermediaryCode: intermediary,
			}
			if err = advanceBackground("identity_inflight"); err != nil {
				return err
			}
			sc, err = flow.SubmitIdentity(ctx, sc)
			if err != nil && registrationPending(err) {
				// CDC already holds a registration for this CNIC (password set, codes
				// sent) — typically ours, whose window was lost (worker restart, idle
				// timeout). Page 63 cannot be redone, so continue at page 66 with the
				// codes CDC already sent; resend_otp asks for fresh ones.
				if err = advanceBackground("password_inflight"); err != nil {
					return err
				}
				_ = advanceBackground("awaiting_otp")
				sc.Reopened = true
				win.Save(sc)
				_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)
				setJobResult(ctx, st, job.ID, stageResult("signup_identity", codesWaiting, "codes", true))
				return nil
			}
			if err != nil {
				prov.Close(key)
				if userExists(err) {
					if repo, ok := st.(store.ManagedRepository); ok {
						if e := (&custody.Manager{Repo: repo}).Existing(ctx, job.Tenant, job.ApplicationID); e != nil {
							return e
						}
					}
					setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"next": "existing_account", "detail": "CDC already has an account. Sign in or recover it; registration was stopped."}))
					return worker.Terminal(alreadyRegistered + " (CDC: User Already Exist)")
				}
				return classify(err)
			}
			timings["identity_ready_at"] = time.Now().UTC()
			win.Save(sc)
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingPassword)
			setJobResult(ctx, st, job.ID, stageResult("signup_identity",
				"account details accepted; set a password to continue", "password", false))
			return nil

		case "submit_password", "password":
			// runtime.submit_password — page 65 only; OTP dispatched on arrival at 66.
			// A repeat after CDC has the password (double tap, refresh) succeeds and
			// points at the codes screen: CDC keeps the FIRST password; the codes
			// were sent then (resend_otp asks for new ones).
			if app.CDCAccountExists() {
				return worker.Terminal(alreadyRegistered)
			}
			if app.CurrentPage == progressSignupAwaitingOTP {
				setJobResult(ctx, st, job.ID, stageResult("signup_password",
					"CDC already has the password from the first attempt and has sent both codes: enter them, or ask for new ones with resend", "codes", true))
				return nil
			}
			if p.Password == "" {
				return worker.Terminal("signup/submit_password: missing password")
			}
			if err := cgp.ValidatePassword(p.Password); err != nil {
				return worker.Terminal("signup/submit_password: " + err.Error())
			}
			win, ok := prov.Current(key)
			if ok {
				if _, have := win.Context(); !have || !win.Alive() {
					ok = false
				}
			}
			if !ok {
				// The window that took the details is gone (refresh after an idle
				// timeout, worker restart). Before the password nothing is held on
				// CDC, so page 63 is redone with the details already given.
				email, mobile := lastSignupDetails(ctx, st, job.Tenant, job.ApplicationID)
				if app.CurrentPage != progressSignupAwaitingPassword || email == "" || mobile == "" {
					return worker.Terminal("signup/submit_password: send the registration details first (POST .../identity)")
				}
				nw, err := beginSignupIdentity(ctx, prov, key, intermediary)
				if err != nil {
					return err
				}
				sc := cgp.SignupContext{CNIC: cnic, Email: email, Mobile: mobile, IntermediaryCode: intermediary}
				sc, err = (cgp.SignupFlow{S: nw.Session}).SubmitIdentity(ctx, sc)
				if err != nil && registrationPending(err) {
					if err = advanceBackground("password_inflight"); err != nil {
						return err
					}
					_ = advanceBackground("awaiting_otp")
					sc.Reopened = true
					nw.Save(sc)
					_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)
					setJobResult(ctx, st, job.ID, stageResult("signup_password", codesWaiting, "codes", true))
					return nil
				}
				if err != nil {
					prov.Close(key)
					if userExists(err) {
						if repo, ok := st.(store.ManagedRepository); ok {
							if e := (&custody.Manager{Repo: repo}).Existing(ctx, job.Tenant, job.ApplicationID); e != nil {
								return e
							}
						}
						setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"next": "existing_account", "detail": "CDC already has an account. Sign in or recover it; registration was stopped."}))
						return worker.Terminal(alreadyRegistered + " (CDC: User Already Exist)")
					}
					return classify(err)
				}
				timings["identity_ready_at"] = time.Now().UTC()
				nw.Save(sc)
				win = nw
			}
			unhold, err := holdSignup(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			sc, ok := win.Context()
			if !ok {
				return worker.Terminal("signup/submit_password: signup not initialised — run submit_identity first")
			}
			flow := cgp.SignupFlow{S: win.Session}
			if err = advanceBackground("password_inflight"); err != nil {
				return err
			}
			sc, err = flow.SubmitPassword(ctx, sc, p.Password)
			if err != nil {
				// Validation / other CGP errors on password tear the window down
				// (runtime.submit_password drops the window on any CgpError).
				prov.Close(key)
				return classify(err)
			}
			win.Save(sc)
			_ = advanceBackground("awaiting_otp")
			timings["cdc_otp_ack_at"] = time.Now().UTC()
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)
			setJobResult(ctx, st, job.ID, withConsent(stageResult("signup_password",
				"CDC sent a code to the email and one to the mobile: enter both", "codes", false), heldRegistrationConsent(ctx, st, job, win.Session)))
			return nil

		case "start", "begin", "create":
			if app.CDCAccountExists() {
				return worker.Terminal(alreadyRegistered)
			}
			if alreadyPast(app.CurrentPage, progressSignupAwaitingOTP) {
				return classify(&cgp.StepAlreadyPerformed{
					Step:    "start",
					Message: "registration start already completed; awaiting OTP",
					State:   map[string]any{"current_page": app.CurrentPage},
				})
			}
			if p.Email == "" || p.Mobile == "" {
				return worker.Terminal("signup/start: missing email or mobile")
			}
			if p.Password == "" {
				return worker.Terminal("signup/start: missing password")
			}
			// Validate the password locally FIRST — a policy rejection must not spin up
			// a browser or reserve the CNIC on page 63.
			if err := cgp.ValidatePassword(p.Password); err != nil {
				return worker.Terminal("signup/start: " + err.Error())
			}
			win, err := beginSignupIdentity(ctx, prov, key, intermediary)
			if err != nil {
				return err // transient (browser/nav) → retry
			}
			unhold, err := holdSignup(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			flow := cgp.SignupFlow{S: win.Session}
			sc := cgp.SignupContext{
				CNIC: cnic, Email: p.Email, Mobile: p.Mobile,
				IntermediaryCode: intermediary,
			}
			if preparer, ok := win.Session.(interface {
				PrepareSignupIdentity(context.Context, cgp.SignupContext) error
			}); ok {
				_ = preparer.PrepareSignupIdentity(ctx, sc)
			}
			// Page 63 — reserves the CNIC; this is where "User Already Exist" surfaces.
			if err = advanceBackground("identity_inflight"); err != nil {
				return err
			}
			sc, err = flow.SubmitIdentity(ctx, sc)
			if err != nil && registrationPending(err) {
				// CDC already holds a registration for this CNIC (password set, codes
				// sent) — typically ours, whose window was lost (worker restart, idle
				// timeout). Page 63 cannot be redone, so continue at page 66 with the
				// codes CDC already sent; resend_otp asks for fresh ones.
				if err = advanceBackground("password_inflight"); err != nil {
					return err
				}
				_ = advanceBackground("awaiting_otp")
				sc.Reopened = true
				win.Save(sc)
				_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)
				setJobResult(ctx, st, job.ID, stageResult("signup_identity", codesWaiting, "codes", true))
				return nil
			}
			if err != nil {
				prov.Close(key)
				if userExists(err) {
					if repo, ok := st.(store.ManagedRepository); ok {
						if e := (&custody.Manager{Repo: repo}).Existing(ctx, job.Tenant, job.ApplicationID); e != nil {
							return e
						}
					}
					setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"next": "existing_account", "detail": "CDC already has an account. Sign in or recover it; registration was stopped."}))
					return worker.Terminal(alreadyRegistered + " (CDC: User Already Exist)")
				}
				return classify(err)
			}
			timings["identity_ready_at"] = time.Now().UTC()
			win.Save(sc)
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingPassword)
			// Page 65 — password; arriving at page 66 dispatches the OTP.
			if err = advanceBackground("password_inflight"); err != nil {
				return err
			}
			sc, err = flow.SubmitPassword(ctx, sc, p.Password)
			if err != nil {
				prov.Close(key)
				return classify(err)
			}
			win.Save(sc)
			_ = advanceBackground("awaiting_otp")
			timings["cdc_otp_ack_at"] = time.Now().UTC()
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupAwaitingOTP)
			setJobResult(ctx, st, job.ID, withConsent(okResult("signup_start",
				"account details accepted; OTP sent to "+maskEmail(p.Email)+" and "+maskPhone(p.Mobile)), heldRegistrationConsent(ctx, st, job, win.Session)))
			return nil

		case "register", "verify", "complete", "submit_otp", "otp":
			if app.CurrentPage == progressSignupComplete {
				// A second tap on Register while the first was finishing.
				finishBackground()
				setJobResult(ctx, st, job.ID, stageResult("signup_register", "your CDC account already exists; sign in to continue Sahulat onboarding", "sign_in", true))
				return nil
			}
			if app.CDCAccountExists() {
				return worker.Terminal(alreadyRegistered)
			}
			// CDC's page 66 now asks for BOTH codes (email and SMS). A lone legacy
			// "otp" is taken as the email code.
			emailOTP := strings.TrimSpace(firstNonEmpty(p.EmailOTP, p.OTP))
			smsOTP := strings.TrimSpace(p.SMSOTP)
			if emailOTP == "" || smsOTP == "" {
				return worker.Terminal("signup/register: CDC needs both codes — send email_otp (the code CDC emailed) and sms_otp (the code it sent by SMS)")
			}
			win, err := otpWindow(ctx, prov, st, job, app, key, intermediary, p)
			if err != nil {
				return err
			}
			unhold, err := holdSignup(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			sc, ok := win.Context()
			if !ok {
				return worker.Terminal("signup/register: signup not initialised — run the start sub-step first")
			}
			// A reopened window is blank until Register navigates, so read page 66
			// from its address there (opening it sends no codes, cgp.SignupContext);
			// a window already on page 66 is read where it stands (2026-10-27).
			agreementURL := ""
			if sc.Reopened && p.AgreementVersion != "" {
				if reader, ok := win.Session.(consentReader); ok {
					if text, e := reader.ReadConsentText(ctx, "", "P66_"); e != nil || strings.TrimSpace(text) == "" {
						agreementURL = sc.RegistrationURL()
					}
				}
			}
			if e := verifyConsentVersion(ctx, win.Session, agreementURL, "66", p.AgreementVersion); e != nil {
				return e
			}
			flow := cgp.SignupFlow{S: win.Session}
			agreed := p.Agreed == nil || *p.Agreed
			if _, err := flow.Register(ctx, sc, emailOTP, smsOTP, agreed); err != nil {
				// Same policy as identity OTP: ValidationError keeps the window;
				// session-dead / challenge / unavailable tears it down.
				if keepSignupWindow(err) {
					return classify(err)
				}
				prov.Close(key)
				if isSessionDead(err) {
					return worker.Terminal("signup/register: the OTP page expired before Register — restart account creation and request a fresh OTP")
				}
				return classify(err)
			}
			prov.Close(key) // account created — free the browser + pool slot
			// CDC accepted its email code and the SMS code together: the email and
			// mobile registered on page 63 are the contact of record (kyc_contact.go).
			recordKYCContact(ctx, st, app, sc.Email, sc.Mobile, "CDC registration")
			setJobResult(ctx, st, job.ID, stageResult("signup_register",
				"CDC account created; sign in to continue Sahulat onboarding", "sign_in", false))
			_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, progressSignupComplete)
			finishBackground()
			return nil

		case "resend_otp", "resend":
			if app.CDCAccountExists() {
				return worker.Terminal(alreadyRegistered)
			}
			win, err := otpWindow(ctx, prov, st, job, app, key, intermediary, p)
			if err != nil {
				return err
			}
			unhold, err := holdSignup(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			timings["browser_locked_at"] = time.Now().UTC()
			sc, ok := win.Context()
			if !ok {
				return worker.Terminal("signup/resend: signup not initialised — run the start sub-step first")
			}
			flow := cgp.SignupFlow{S: win.Session}
			if _, err := flow.ResendOTP(ctx, sc); err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, withConsent(okResult("signup_resend", "a fresh OTP was sent to your email and mobile"), heldRegistrationConsent(ctx, st, job, win.Session)))
			return nil

		case "cancel", "release", "close", "abort":
			// runtime.cancel_active: refuse once the CDC account exists.
			if app.CurrentPage == progressSignupComplete {
				return classify(&cgp.StepAlreadyPerformed{
					Step:    "cancel",
					Message: "CDC account already created — nothing to cancel; continue from biometric",
				})
			}
			if win, ok := prov.Current(key); ok {
				if unhold, err := holdSignup(ctx, win); err == nil {
					defer unhold()
					timings["browser_locked_at"] = time.Now().UTC()
				}
			}
			prov.Close(key)
			_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.Failed)
			setJobResult(ctx, st, job.ID, `{"ok":true,"sub_step":"cancel","detail":"signup session closed"}`)
			return nil

		default:
			return worker.Terminal("signup: unknown sub_step " + p.SubStep)
		}
	}
}

// keepSignupWindow mirrors identity OTP policy for registration Register:
// CgpValidationError keeps the window; Challenge / Unavailable / SessionExpired do not.
func keepSignupWindow(err error) bool {
	// A map hold sends no Register and must preserve the warm OTP page, for the
	// same reason validation does (CDC_PROTECTED P6/G1).
	var hold *cdcmap.HoldError
	if errors.As(err, &hold) {
		return true
	}
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		return true
	}
	return false
}

// holdSignup takes the registration window's lease for the rest of the job, so a
// Resend and a Register (or a Cancel) never interleave on the same page-66 render.
func holdSignup(ctx context.Context, win *SignupWindow) (func(), error) {
	if err := win.Acquire(ctx); err != nil {
		if errors.Is(err, errWindowClosed) {
			return func() {}, worker.Terminal("signup: the registration page expired — restart account creation")
		}
		return func() {}, err
	}
	return win.ReleaseLease, nil
}

// codesWaiting is what a repeat of an earlier registration step says once CDC
// holds the registration and has sent the codes.
const codesWaiting = "CDC already has these details and has sent the codes: enter the email and SMS codes, or ask for new ones with resend"

// stageResult is a registration step's result: what happened, which screen comes
// next ("password", "codes", "account_type"), and whether this was a repeat of a
// step already done (no CDC call was made).
func stageResult(subStep, detail, next string, already bool) string {
	b, _ := json.Marshal(map[string]any{"ok": true, "sub_step": subStep, "detail": detail, "next": next, "already_done": already})
	return string(b)
}

// sameSignupDetails reports whether p carries the email and mobile the open
// registration window was started with.
func sameSignupDetails(prov SignupSessionProvider, key string, p signupPayload) bool {
	win, ok := prov.Current(key)
	if !ok {
		return false
	}
	sc, ok := win.Context()
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(sc.Email), strings.TrimSpace(p.Email)) &&
		cgp.Digits(sc.Mobile) == cgp.Digits(p.Mobile)
}

// registrationPending reports CDC's page-63 answer for a CNIC whose registration
// is already under way ("User profile creation is already in process through an
// intermediary"): the password was set and the codes sent.
// alreadyRegistered is the answer to a registration attempt for a CNIC that
// already has a CDC account (ours, or CDC page 63's "User Already Exist").
const alreadyRegistered = "signup: this CNIC is already registered on CDC. Sign in with the CDC password instead (POST .../credentials/link); registration cannot be done twice"

// userExists reports CDC's page-63 answer for a CNIC that already has an account.
func userExists(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "already exist")
}

func registrationPending(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "already in process")
}

// otpWindow returns the registration window to enter (or resend) the codes on.
// When ours was lost after the password step (worker restart, idle timeout) but
// CDC still holds the registration, a fresh window is opened on page 66 from the
// details the applicant registered with (this payload, else their last page-63
// job). Opening page 66 sends nothing; only its Register / Resend buttons act.
func otpWindow(ctx context.Context, prov SignupSessionProvider, st store.Store, job store.Job, app store.Application, key, intermediary string, p signupPayload) (*SignupWindow, error) {
	if win, ok := prov.Current(key); ok && win.Alive() {
		if _, ok := win.Context(); ok {
			return win, nil
		}
	}
	if app.CurrentPage != progressSignupAwaitingOTP {
		return nil, worker.Terminal("signup: no registration is waiting for its codes — send the registration details (POST .../identity) and the password first")
	}
	email, mobile := p.Email, p.Mobile
	if email == "" || mobile == "" {
		email, mobile = lastSignupDetails(ctx, st, job.Tenant, job.ApplicationID)
	}
	if email == "" || mobile == "" {
		return nil, worker.Terminal("signup: the registration page expired — send the registration details again (POST .../identity)")
	}
	win, err := prov.Begin(ctx, key, intermediary)
	if err != nil {
		return nil, err
	}
	win.Save(cgp.SignupContext{CNIC: app.CNIC, Email: email, Mobile: mobile, IntermediaryCode: intermediary, Reopened: true})
	return win, nil
}

// lastSignupDetails is the email and mobile of the application's latest
// successful page-63 job (the details CDC's pending registration was made with).
func lastSignupDetails(ctx context.Context, st store.Store, tenant, appID string) (email, mobile string) {
	jobs, err := st.ListJobs(ctx, tenant, appID)
	if err != nil {
		return "", ""
	}
	var at time.Time
	for _, j := range jobs {
		if j.Step != "signup" || j.Status != store.JobCompleted {
			continue
		}
		var p signupPayload
		if json.Unmarshal(j.Payload, &p) != nil || p.Email == "" || p.Mobile == "" {
			continue
		}
		switch p.SubStep {
		case "submit_identity", "identity", "start", "begin", "create":
		default:
			continue
		}
		if j.CreatedAt.After(at) {
			at, email, mobile = j.CreatedAt, p.Email, p.Mobile
		}
	}
	return email, mobile
}

// signupWindowOpen reports whether a live registration window holding the page-63
// context exists for key.
func signupWindowOpen(prov SignupSessionProvider, key string) bool {
	win, ok := prov.Current(key)
	if !ok || !win.Alive() {
		return false
	}
	_, ok = win.Context()
	return ok
}

func alreadyPast(current, marker string) bool {
	rank := func(p string) int {
		switch p {
		case progressSignupAwaitingPassword:
			return 1
		case progressSignupAwaitingOTP:
			return 2
		case progressSignupComplete:
			return 3
		default:
			return 0
		}
	}
	return rank(current) >= rank(marker) && rank(marker) > 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

type signupPayload struct {
	BackgroundID     string `json:"background_registration"`
	SubStep          string `json:"sub_step"`
	AgreementVersion string `json:"agreement_version,omitempty"`
	Email            string `json:"email,omitempty"`
	Mobile           string `json:"mobile,omitempty"`
	Password         string `json:"password,omitempty"`
	OTP              string `json:"otp,omitempty"`
	EmailOTP         string `json:"email_otp,omitempty"`
	SMSOTP           string `json:"sms_otp,omitempty"`
	IntermediaryCode string `json:"intermediary_code,omitempty"`
	// Agreed defaults to true (accept the page-66 agreement); pass false to refuse.
	Agreed *bool `json:"agreed,omitempty"`
}

// SignupLane is registration's own worker lane (pages 63 → 65 → 66). Two workers:
// two applicants can register at once; one applicant's steps stay serial (the
// per-application claim rule plus the registration window's lease).
func SignupLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "page-63-66-signup", Page: "pages 63/65/66 (registration)",
		Handlers:   map[string]worker.Handler{"signup": Signup(d.Signup, d.Store, d.Intermediary)},
		Workers:    2,
		JobTimeout: 3 * time.Minute,
	}
}

// Reuse only an untouched public warm window. Begin deliberately replaces a
// half-finished registration (signup_browser.go); retain that restart guard for
// any window that already has identity context. No lease or expiry is relaxed.
func beginSignupIdentity(ctx context.Context, prov SignupSessionProvider, key, intermediary string) (*SignupWindow, error) {
	if win, ok := prov.Current(key); ok && win.Alive() {
		if _, submitted := win.Context(); !submitted {
			return win, nil
		}
	}
	return prov.Begin(ctx, key, intermediary)
}
