package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Identity is the CGP page-50 (Identity Verification) job handler — Stage 1 of the
// two-stage design (KYC_SERVICE.md §14.2): live verification of email / mobile /
// IBAN against the portal. Each API call enqueues ONE sub-step, because the two
// OTP sub-steps pause for a human-relayed code that arrives out-of-band; the
// client carries page-50 query state (instance + current_step) across the pauses.
//
// Sub-steps (payload.sub_step):
//
//	sign_in         the sign-in check: home + page 50 in one login, answers "next"
//	                (account_type | issue_date | biometric | identity | form |
//	                submitted); keeps the session warm only when identity work is left
//	issue_date      step 1: type the CNIC's date of issuance and press Next (CDC
//	                checks it; Asaan accounts then go on to email, Normal accounts
//	                also need the liveness check in CDC Access)
//	read_state      one GET of page 50 (flags + values on the current sub-step) —
//	                the Identity-card warm path; does NOT fire BIO_Next
//	read_state_full merge every sub-step (status text + IBAN); use when the card
//	                needs verbatim portal sentences, not for first paint
//	bio_ack         "Proceed" after the liveness check: checks CDC shows step 1
//	                cleared, then BIO_Next (refused while CDC says it is not)
//	email_send      dispatch the e-mail OTP
//	email_verify    submit the e-mail OTP
//	sms_send        dispatch the mobile OTP
//	sms_verify      submit the mobile OTP
//	iban_verify     RAAST-verify the IBAN (final sub-step)
//
// Every page-50 write (bio_ack, email/SMS send + verify, IBAN) is refused until CDC
// shows step 1 cleared (identity_gate.go): IssueDatePendingError while it needs
// the date of issuance, BiometricPendingError while a Normal account needs the
// liveness check.
//
// The session is opened via an IdentitySessionProvider (single-identity login +
// a page-50 driver). Provider Open failures on bad credentials are terminal;
// transient browser/network errors are retried by the worker.
type identityPayload struct {
	ForceFresh  bool   `json:"force_fresh,omitempty"`
	Password    string `json:"password"`
	SubStep     string `json:"sub_step"`
	Instance    string `json:"instance"`     // page-50 "session" query param, carried across OTP pauses
	CurrentStep string `json:"current_step"` // p50_current_step

	Email string `json:"email,omitempty"`
	OTP   string `json:"otp,omitempty"`

	Mobile              string `json:"mobile,omitempty"`
	BelongsTo           string `json:"belongs_to,omitempty"`
	RelativeCNIC        string `json:"relative_cnic,omitempty"`
	RelativeName        string `json:"relative_name,omitempty"`
	DeclarationAccepted bool   `json:"declaration_accepted,omitempty"`

	IBAN string `json:"iban,omitempty"`

	IssueDate string `json:"issue_date,omitempty"` // DD/MM/YYYY or YYYY-MM-DD
}

// IdentitySessionProvider opens an authenticated CGP session for driving page 50.
// The returned release MUST be called by the caller when done. Implemented by
// BrowserIdentitySessionProvider in production (browser pool + single-identity
// login); a fake in tests.
type IdentitySessionProvider interface {
	Open(ctx context.Context, cnic, password string) (cgp.IdentitySession, func(), error)
}

// WarmSessionProvider reuses an active warm browser session across interactive sub-steps.
type WarmSessionProvider interface {
	GetOrOpen(ctx context.Context, cnic, password string) (cgp.IdentitySession, string, func(), error)
	CloseWindow(cnic string)
}

// IdentityWarmWindow is the held page-50 window with BIO_Next-once + channel
// positioning bookkeeping (Python _IdentityWindow / start_identity sequencing).
// Production BrowserIdentitySessionProvider implements it; plain fakes need not.
type IdentityWarmWindow interface {
	WarmSessionProvider
	EnsureWizardReady(ctx context.Context, cnic string, sess cgp.IdentitySession, c cgp.IdentityContext, channelStep string) (cgp.IdentityContext, error)
	MarkBioFired(cnic string)
}

// WindowTeardownProvider tears a warm window down without re-parking a dead cookie.
type WindowTeardownProvider interface {
	TearDownWindow(cnic string)
}

// Identity returns the page-50 job handler.
func Identity(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p identityPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.SubStep == "" {
			return worker.Terminal("identity: missing sub_step in payload")
		}
		if p.Password == "" {
			return worker.Terminal("identity: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("identity: application not found")
		}

		wp, warm := prov.(WarmSessionProvider)

		var sess cgp.IdentitySession
		var release func()
		if p.ForceFresh {
			if drop, ok := prov.(interface{ TearDownWindow(string) }); ok {
				drop.TearDownWindow(SessionKey(job.Tenant, app.CNIC))
			}
		}
		var warmInstance string
		if warm {
			sess, warmInstance, release, err = wp.GetOrOpen(ctx, SessionKey(job.Tenant, app.CNIC), p.Password)
		} else {
			sess, release, err = prov.Open(ctx, SessionKey(job.Tenant, app.CNIC), p.Password)
		}
		if err != nil {
			var pending *cgp.LoginRequirementsError
			if errors.As(err, &pending) {
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "next": "login_requirements", "requirements": journey.Login(pending.Fields, pending.StructureChanged), "detail": pending.Error()}))
				return worker.Terminal(pending.Error())
			}
			if isBadCredentials(err) {
				return worker.Terminal("identity: CGP login failed (bad credentials?)")
			}
			return err // transient -> retry
		}
		defer release()
		if p.ForceFresh && p.SubStep == "verify_credentials" {
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"next": "resume", "detail": "CDC sign-in verified. Continue with the saved application."}))
			// Read CDC's home now (submitted? corrections? Normal or Sahulat?) so
			// the pages follow what CDC already has (2026-10-29). Best effort.
			_, _ = st.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "resume", Payload: []byte(`{}`)})
			return nil
		}

		subStep := strings.ToLower(strings.TrimSpace(p.SubStep))
		// Each mutating sub-step lives on its OWN page-50 sub-step page (email→2,
		// mobile→3, IBAN→4); its field only renders there. When the client doesn't pin
		// current_step (it carries it across OTP pauses, but the first call has none),
		// default to the sub-step's own page — NOT step 1 — otherwise EMAIL_OTP is
		// submitted on the biometric page with no email field and CDC never sends it.
		step := p.CurrentStep
		if step == "" {
			step = defaultStepFor(subStep)
		}
		// The live window's instance wins: a client echoing the instance from an
		// earlier read_state is stale the moment that window was re-logged-in.
		instance := preferInstance(warmInstance, p.Instance)
		// The type on record (CDC's, whenever CDC showed one: recordGate) stands in
		// for a page 50 that renders none, so step 1 knows a liveness check is due.
		c := cgp.IdentityContext{CNIC: app.CNIC, Instance: instance, CurrentStep: step, AccountType: app.AccountType}
		flow := cgp.IdentityFlow{S: sess}

		iww, hasWizard := prov.(IdentityWarmWindow)
		tearDown, hasTearDown := prov.(WindowTeardownProvider)

		// closeWarm tears the window down. Validation errors must NEVER reach here
		// (Python provide_*_otp: CgpValidationError keeps the window). Challenge /
		// unavailable / session-expired drop the parked cookie too.
		closeWarm := func(dropParked bool) {
			if !warm {
				return
			}
			if dropParked && hasTearDown {
				tearDown.TearDownWindow(SessionKey(job.Tenant, app.CNIC))
				return
			}
			wp.CloseWindow(SessionKey(job.Tenant, app.CNIC))
		}

		// runFlow runs one page-50 operation. A wrong OTP (ValidationError) keeps the
		// warm window alive. Challenge / unavailable / session-expired tear it down;
		// session-dead additionally re-logs in once and retries (Python provide_*_otp
		// + existing warm recovery).
		runFlow := func(op func(f cgp.IdentityFlow, c cgp.IdentityContext) error) error {
			err := op(flow, c)
			if err == nil || !warm {
				return err
			}
			var ve *cgp.ValidationError
			if errors.As(err, &ve) {
				return err // keep window — applicant can retype
			}
			if !shouldTearDownWindow(err) {
				return err
			}
			lvlog("identity: warm session unusable (%v) — tearing window down", err)
			closeWarm(true)
			if !isSessionDead(err) {
				return err
			}
			lvlog("identity: warm session dead — re-logging in and retrying once")
			s2, inst2, rel2, e2 := wp.GetOrOpen(ctx, SessionKey(job.Tenant, app.CNIC), p.Password)
			if e2 != nil {
				return err // surface the original (retryable) error
			}
			defer rel2()
			c2 := c
			if inst2 != "" {
				c2.Instance = inst2 // a fresh login carries a fresh APEX instance
			}
			return op(cgp.IdentityFlow{S: s2}, c2)
		}

		// readyForChannel fires BIO_Next once (if needed) then GETs onto the channel
		// sub-step before any OTP send/verify — Python _position_next_channel. Both
		// paths refuse while CDC shows step 1 not cleared (clearStep1).
		readyForChannel := func(f cgp.IdentityFlow, c cgp.IdentityContext, channel string) (cgp.IdentityContext, error) {
			// A profile pyPSX registered gets its CDC account type first (#432).
			if _, err := healAccountType(ctx, app, f, c); err != nil {
				return c, err
			}
			if !hasWizard {
				if _, _, err := clearStep1(ctx, f, c); err != nil {
					return c, err
				}
				return c.WithStep(channel), nil
			}
			return iww.EnsureWizardReady(ctx, SessionKey(job.Tenant, app.CNIC), f.S, c, channel)
		}

		// fail ends a page-50 write: the step-1 gate says what to do (the date of
		// issuance, or the liveness check) and parks the application; everything
		// else goes through the usual classification.
		fail := func(err error) error {
			if isStep1Pending(err) {
				return step1PendingOutcome(ctx, st, job, subStep, err, func() { closeWarm(false) })
			}
			return classify(err)
		}

		switch subStep {
		case "sign_in", "signin", "login", "session_check":
			// One login answers where the applicant goes (Python: the identity check
			// rides on the sign-in; there is no second loader for the identity page).
			// The session stays warm only when identity work is left.
			var g gateResult
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				var e error
				g, e = signInGate(ctx, app, f, c.Instance)
				if e == nil {
					// The KYC contact of record needs page 50's values (kyc_contact.go).
					g.State = page50ContactValues(ctx, st, app, f, identityContextFromHome(app.CNIC, g.Home, c.Instance), g.State)
				}
				return e
			}); err != nil {
				return classify(err)
			}
			recordGate(ctx, st, job, g.Next, g.State)
			// #510 (Phase B1): a kept sign-in (reuse) reads CDC's home here and queues no
			// home read of its own. When it shows another broker's application, that is
			// recorded now, so the journey stops (pending) or connects (opened) right
			// after this sign-in, as it does after a password sign-in's home read.
			if other := otherBroker(g.Home, app); other != "" {
				noteHome(ctx, st, app, g.Home)
				_, _ = st.MergeAndStorePortalFacts(ctx, job.Tenant, job.ApplicationID, map[string]any{"cdc_profile": map[string]any{
					"account_type": g.Home.AccountType, "submitted": g.Home.HasSubmittedApplication(), "elsewhere": other,
					"read_at": time.Now().UTC().Format(time.RFC3339)}})
			}
			keepWarm := g.Next == nextIdentity || g.Next == nextIssueDate
			if !keepWarm {
				closeWarm(false) // nothing to drive now: park the cookie, free the browser
			} else if g.BioFired && hasWizard {
				iww.MarkBioFired(SessionKey(job.Tenant, app.CNIC)) // CDC already moved on
			}
			setJobResult(ctx, st, job.ID, gateResultJSONPending("sign_in", g.Next, g.State, g.Pending,
				preferInstance(g.Home.Instance, instance), map[string]any{
					"warm": keepWarm, "profile_created": g.Healed,
					"account_type_choices": []string{policy.AccountType},
				}))
			return nil

		case "issue_date", "cnic_issue_date", "date_of_issuance", "doi":
			// Step 1: the CNIC's date of issuance, then step 1's Next. CDC checks the
			// date; its answer (moved on to email, or kept on step 1) decides.
			date, derr := cgp.ParseIssueDate(p.IssueDate, time.Now())
			if derr != nil {
				return worker.Terminal("identity/issue_date: " + derr.Error())
			}
			var vs cgp.VerificationState
			var fired bool
			err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				var e error
				// A profile pyPSX registered gets its CDC account type first (#432).
				if _, e = healAccountType(ctx, app, f, c); e != nil {
					return e
				}
				c = c.WithStep(cgp.StepBiometric)
				if vs, e = f.ReadState(ctx, c); e != nil {
					return e
				}
				if policy.CheckType(vs.AccountType) != nil {
					return worker.Terminal(policy.ErrAccountType.Error())
				}
				if !biometricCleared(vs) {
					if !biometricKnown(vs) {
						return &cgp.SessionExpiredError{}
					}
					if vs, fired, e = askStep1(ctx, f, c, vs, date); e != nil {
						return e
					}
				}
				// Step 1 is cleared: the identity screen needs every channel's
				// value and CDC's sentence, as the sign-in check gives them.
				full := f.ReadStateAcrossSubSteps(ctx, c)
				full.Biometric, full.Step1Passed = vs.Biometric, vs.Step1Passed
				full = mergeIssueDate(full, vs) // #471: never the pre-press lock over the later read
				if full.AccountType == "" {
					full.AccountType = vs.AccountType
				}
				if full.BiometricText == "" {
					full.BiometricText = vs.BiometricText
				}
				full.PressedTo = vs.PressedTo
				vs = full
				return nil
			})
			// Step 1's Next went out and CDC answered: the v2 contract beside Go's
			// decision (contract_shadow.go); it decides only under enforcement.
			if vs.PressedTo != "" {
				r := shadowPage50(job.ApplicationID, "next", step1Evidence(vs, ""), err == nil, map[bool]string{true: "cleared", false: "not_cleared"}[err == nil])
				if err == nil {
					err = enforcedStep1(r, vs)
				}
			}
			if err != nil {
				var bp *cgp.BiometricPendingError
				if errors.As(err, &bp) {
					// CDC took the date; a Normal account also needs the liveness check
					// in CDC Access. The date step itself succeeded.
					closeWarm(false)
					recordGate(ctx, st, job, nextBiometric, vs)
					setJobResult(ctx, st, job.ID, gateResultJSONPending("issue_date", nextBiometric, vs, err, instance,
						map[string]any{"issue_date_accepted": true, "liveness_required": true, "detail": "CNIC date of issuance sent to CDC. " + err.Error()}))
					return nil
				}
				return fail(err)
			}
			if fired && hasWizard {
				iww.MarkBioFired(SessionKey(job.Tenant, app.CNIC))
			}
			noteBiometricCleared(ctx, st, job)
			next := identityNext(vs)
			recordGate(ctx, st, job, next, vs)
			setJobResult(ctx, st, job.ID, gateResultJSON("issue_date", next, vs, instance, nil))
			return nil

		case "read_state", "state", "warmup", "resume":
			// Python start_identity / IdentityFlow.read_state: ONE GET, no BIO_Next,
			// no across-sub-step crawl. The Y/N flags are on every render; crawling
			// 50.1–50.4 is for verbatim status text / IBAN (read_state_full) and
			// must not block the first Identity-card paint on a live browser where
			// Get is serialised (opMu) — four navigations turned a ~15s warm into
			// a multi-minute hold that also pinned the per-app claim lock.
			state, err := flow.ReadState(ctx, c)
			if err != nil {
				return err // transient transport → retry
			}
			if policy.CheckType(state.AccountType) != nil {
				return worker.Terminal(policy.ErrAccountType.Error())
			}
			next := identityNext(state)
			setJobResult(ctx, st, job.ID, gateResultJSON("read_state", next, state, instance, nil))
			recordGate(ctx, st, job, next, state)
			if next == nextBiometric {
				closeWarm(false)
			}
			return nil

		case "read_state_full", "state_full", "full_state":
			state := flow.ReadStateAcrossSubSteps(ctx, c)
			if policy.CheckType(state.AccountType) != nil {
				return worker.Terminal(policy.ErrAccountType.Error())
			}
			next := identityNext(state)
			setJobResult(ctx, st, job.ID, gateResultJSON("read_state", next, state, instance, nil))
			recordGate(ctx, st, job, next, state)
			return nil

		case "bio_ack", "acknowledge_biometric", "biometric", "proceed":
			// "Proceed" after the applicant says they finished the biometric in CDC's
			// app: check CDC agrees, and only then BIO_Next (Python acknowledge_biometric
			// runs only after biometric_scan confirmed). CDC accepts BIO_Next either
			// way, so firing it unchecked reported "acknowledged" for a biometric that
			// was never done (live 2026-09-26).
			var vs cgp.VerificationState
			pressedTo := "" // where CDC's answer to step 1's Next sent the applicant, when known
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				if hasWizard {
					if _, e := iww.EnsureWizardReady(ctx, SessionKey(job.Tenant, app.CNIC), f.S, c, cgp.StepBiometric); e != nil {
						return e
					}
				} else {
					step1, fired, e := clearStep1(ctx, f, c)
					if e != nil {
						return e
					}
					if fired {
						pressedTo = step1.PressedTo
					}
					if !fired {
						if _, e := f.AcknowledgeBiometric(ctx, c.WithStep(cgp.StepBiometric)); e != nil {
							return ackStep1Error(e)
						}
					}
				}
				vs, _ = f.ReadState(ctx, c.WithStep(cgp.StepBiometric)) // flags for the result
				return nil
			}); err != nil {
				return fail(err)
			}
			vs.PressedTo = pressedTo
			r := shadowPage50(job.ApplicationID, "next", step1Evidence(vs, ""), true, "cleared")
			if e := enforcedStep1(r, vs); e != nil {
				return fail(e)
			}
			if hasWizard {
				iww.MarkBioFired(SessionKey(job.Tenant, app.CNIC))
			}
			if !biometricCleared(vs) {
				vs.Step1Passed = true // the gate just saw it cleared
			}
			next := identityNext(vs)
			recordGate(ctx, st, job, next, vs)
			setJobResult(ctx, st, job.ID, gateResultJSON("bio_ack", next, vs, instance, nil))
			return nil

		case "email_send", "email_otp", "send_email_otp":
			if p.Email == "" {
				return worker.Terminal("identity/email_send: missing email")
			}
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				// Position onto step 2 BEFORE EMAIL_OTP — sending from step 1 hangs
				// (Python _advance_to_next_channel / live 2026-09-06).
				ready, e := readyForChannel(f, c, cgp.StepEmail)
				if e != nil {
					return e
				}
				// FireChangeFor on P50_EMAIL_ADDRESS always rides with SendEmailOTP,
				// including reverify of an already-verified address (Python reverify).
				_, e = f.SendEmailOTP(ctx, ready, p.Email)
				return e
			}); err != nil {
				return fail(err)
			}
			noteBiometricCleared(ctx, st, job)
			setJobResult(ctx, st, job.ID, okResult("email_send", "email OTP sent to "+maskEmail(p.Email)))
			return nil

		case "email_verify", "verify_email_otp", "verify_email":
			if p.OTP == "" {
				return worker.Terminal("identity/email_verify: missing otp")
			}
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				ready, e := readyForChannel(f, c, cgp.StepEmail)
				if e != nil {
					return e
				}
				_, e = f.VerifyEmailOTP(ctx, ready, p.OTP)
				return e
			}); err != nil {
				return fail(err)
			}
			noteBiometricCleared(ctx, st, job)
			// CDC accepted its code for this email: one channel of the KYC contact
			// (kyc_contact.go). The page sends the email it was sent to with the code.
			if p.Email != "" {
				recordKYCChannel(ctx, st, app, "email", p.Email, "CDC email code")
			}
			setJobResult(ctx, st, job.ID, okResult("email_verify", "email address verified"))
			return nil

		case "sms_send", "mobile_otp", "send_sms_otp", "send_mobile_otp":
			if p.Mobile == "" {
				return worker.Terminal("identity/sms_send: missing mobile")
			}
			// CDC's mobile step as a person goes through it (read live 2026-11-13 with
			// cdc-walk -probe-change, CDC_PROTECTED I12): the number is submitted first
			// (CDC's own change handler checks it and submits the page), and only then
			// does CDC draw "Generate OTP" and the code box. The session used to abort
			// that page submit, so CDC never recorded the number's owner and answered
			// every mobile press with "Mobile Number Belongs To must be selected". A
			// number CDC already verified is not sent again (I10).
			var after cgp.VerificationState
			mode := "sms"
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				ready, e := readyForChannel(f, c, cgp.StepMobile)
				if e != nil {
					return e
				}
				now, re := f.ReadState(ctx, ready)
				if re == nil && isVerified(now.Mobile) && sameMobile(now.MobileValue, p.Mobile) {
					mode, after = "already", now
					return nil
				}
				if re != nil || !now.OffersSMSSend {
					if _, e = f.SubmitMobileNumber(ctx, ready, p.Mobile); e != nil {
						return e
					}
					if after, e = f.ReadState(ctx, ready); e != nil {
						return e
					}
					if isVerified(after.Mobile) {
						mode = "verified" // CDC verified the number on its own submit
						return nil
					}
					if after.MobileByPMD() {
						// Still only "Verify Mobile Number": press it with the number and
						// its owner, as a person does next (owner on CDC's own page,
						// 2026-11-18: the number re-typed, then Verify, and only then did
						// "Generate OTP" appear). A SIM not registered to the CNIC is
						// refused here ("not registered with the CNIC") and CDC opens
						// Belongs To; the person then chooses the owner and sends again.
						_, pressErr := f.VerifyMobileByPMD(ctx, ready, p.Mobile, p.BelongsTo, p.RelativeCNIC, p.RelativeName, p.DeclarationAccepted)
						var ve *cgp.ValidationError
						if errors.As(pressErr, &ve) {
							return cgp.NewValidationError("50", "Proceed_Mobile_Verification", []string{ownerHint(cdcWords(ve))})
						}
						if after, e = f.ReadState(ctx, ready); e != nil {
							if pressErr != nil {
								return pressErr
							}
							return e
						}
						if isVerified(after.Mobile) {
							mode = "verified"
							return nil
						}
						if pressErr != nil && !after.OffersSMSSend {
							return pressErr
						}
					}
					if !after.OffersSMSSend {
						return cgp.NewValidationError("50", "SMS_OTP", []string{mobileRefusal(after)})
					}
				}
				_, e = f.SendSMSOTP(ctx, ready, p.Mobile, p.BelongsTo, p.RelativeCNIC, p.RelativeName, p.DeclarationAccepted)
				return e
			}); err != nil {
				return fail(err)
			}
			noteBiometricCleared(ctx, st, job)
			if mode == "sms" {
				setJobResult(ctx, st, job.ID, okResult("sms_send", "mobile OTP sent to "+maskPhone(p.Mobile)))
				return nil
			}
			// Verified with no code: the contact's mobile channel, and the identity
			// snapshot so the screen moves on to what is left.
			recordKYCChannel(ctx, st, app, "mobile", p.Mobile, "CDC mobile check")
			detail := "CDC verified your mobile number " + maskPhone(p.Mobile) + "; no code was needed."
			if mode == "already" {
				detail = "Your mobile number " + maskPhone(p.Mobile) + " is already verified with CDC; no code is needed."
			}
			next := identityNext(after)
			recordGate(ctx, st, job, next, after)
			setJobResult(ctx, st, job.ID, gateResultJSON("sms_send", next, after, instance,
				map[string]any{"detail": detail, "otp_required": false, "mobile_verified": true}))
			return nil

		case "sms_verify", "verify_sms_otp", "verify_mobile_otp", "verify_mobile":
			if p.OTP == "" {
				return worker.Terminal("identity/sms_verify: missing otp")
			}
			// The mobile number is REQUIRED here, not just at send: CGP does not
			// pre-fill P50_MOBILE_NUMBER on the verify page's fresh render, so without
			// it the portal rejects the OTP with "Provided Mobile Number is not
			// registered with the CNIC" (see VerifySMSOTP). The client must resend the
			// same number it used for sms_send.
			if p.Mobile == "" {
				return worker.Terminal("identity/sms_verify: missing mobile (resend the number used for sms_send; CGP does not retain it across the OTP pause)")
			}
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				ready, e := readyForChannel(f, c, cgp.StepMobile)
				if e != nil {
					return e
				}
				_, e = f.VerifySMSOTP(ctx, ready, p.Mobile, p.OTP, p.BelongsTo, p.RelativeCNIC, p.RelativeName, p.DeclarationAccepted)
				return e
			}); err != nil {
				return fail(err)
			}
			noteBiometricCleared(ctx, st, job)
			// A SIM registered to the CNIC (or the declared owner's): the other channel.
			recordKYCChannel(ctx, st, app, "mobile", p.Mobile, "CDC SMS code")
			setJobResult(ctx, st, job.ID, okResult("sms_verify", "mobile number verified"))
			return nil

		case "iban_verify", "verify_iban", "iban":
			if p.IBAN == "" {
				return worker.Terminal("identity/iban_verify: missing iban")
			}
			ibanWarning := ""
			if err := runFlow(func(f cgp.IdentityFlow, c cgp.IdentityContext) error {
				ready, e := readyForChannel(f, c, cgp.StepIBAN)
				if e != nil {
					return e
				}
				// Already verified on CDC with this same IBAN: done, no submit. CDC then
				// no longer shows Proceed_RAAST_Verification, so a submit was held as a
				// "changed page" (2026-10-28 14:05). A different verified IBAN is left
				// to CDC's own answer below, as before.
				if now, re := f.ReadState(ctx, ready); re == nil && isVerified(now.IBAN) && cgp.NormalizeIBAN(now.IBANValue) == cgp.NormalizeIBAN(p.IBAN) {
					return nil
				}
				// Best-effort bank-name lookup (never block on it).
				bank, _ := f.LookupBankName(ctx, ready, p.IBAN)
				// Retain only the optional lookup label for the entered IBAN.
				// It is not proof CDC selected that bank: the existing
				// already-verified guard below may refer to an earlier IBAN.
				// Preserve the original nonblocking lookup behavior.
				if bank != "" {
					_, _ = st.MergeAndStorePortalFacts(ctx, job.Tenant, job.ApplicationID, map[string]any{"bank_lookup": map[string]any{"iban": p.IBAN, "name": bank}})
				}
				// Never sent without the bank name: CDC refuses it (H38, errNoBankName).
				if bank == "" {
					return errNoBankName
				}
				_, e = f.VerifyIBAN(ctx, ready, p.IBAN, bank)
				// "IBAN is already verified" is success, not failure (Python submit_iban,
				// live 2026-09-17).
				if isIBANAlreadyVerified(e) {
					return nil
				}
				if e != nil {
					return e
				}
				// CDC moving on is not its verdict: it can accept the press and still
				// show "IBAN has not been verified" on page 50.4 (2026-11-20, 10bcfca1).
				// CDC lets the application go on with it (read 2026-11-23: the hub's
				// "Submit Asset Class" enabled and page 62 opened with the IBAN still
				// not verified), so the person goes on too, told CDC's words (owner,
				// 2026-11-23, option A; known-issues #453).
				now, re := f.ReadState(ctx, ready.WithStep(cgp.StepIBAN))
				if re == nil {
					// Every signal 50.4 carries, for the log (2026-11-23). CDC normally
					// answers here, on the refresh after the press; when it has not,
					// the submission checks again (runner.checkIBAN).
					log.Printf("[identity] application %s: IBAN after the press: %s", job.ApplicationID, now.IBANSignals)
				}
				if re == nil && now.IBAN != nil && !*now.IBAN {
					ibanWarning = strings.TrimSpace(now.IBANText)
					if ibanWarning == "" {
						ibanWarning = "IBAN has not been verified."
					}
				}
				// The v2 contract (P50_RAAST_CHECK) beside Go's reading; under
				// enforcement it words the warning, and the step still goes on (D4).
				r := shadowPage50(job.ApplicationID, "verify_iban", ibanEvidence(now, re, bank, ""), ibanWarning == "", map[bool]string{true: "verified", false: "warned"}[ibanWarning == ""])
				if contractsEnforceP50() {
					var perr error
					if ibanWarning, perr = enforcedIBANWarning(r, now); perr != nil {
						return perr // bankNameOutcome below: retried, then bank_not_found
					}
				}
				if re == nil {
					notePage50(ctx, st, job.Tenant, job.ApplicationID, "iban_press", "Proceed_RAAST_Verification", now, app.AccountType)
				}
				return nil
			}); err != nil {
				if isBankNameMissing(err) {
					return bankNameOutcome(ctx, st, job, err)
				}
				return fail(err)
			}
			noteBiometricCleared(ctx, st, job)
			if warm {
				wp.CloseWindow(SessionKey(job.Tenant, app.CNIC)) // identity done — park cookie, free browser + pool slot
			}
			if ibanWarning != "" {
				// Done on CDC's side, its own check of the account not confirmed:
				// iban_verified false is the partner's warning (cdc_checks.iban
				// "unconfirmed", the job read's state iban_not_verified).
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "sub_step": "iban_verify", "iban_verified": false,
					"detail": "IBAN " + maskIBAN(p.IBAN) + " sent; CDC has not verified it: " + maskDigits.ReplaceAllString(ibanWarning, "#")}))
			} else {
				setJobResult(ctx, st, job.ID, okResult("iban_verify", "IBAN "+maskIBAN(p.IBAN)+" verified; identity complete"))
			}
			if err := st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "identity:complete"); err != nil {
				return err
			}
			// Next comes the form, so read NADRA's details and every form page now
			// (restored from the parked cookie) and then go offline (owner,
			// 2026-10-28: nothing fetched NADRA after the IBAN; then: read all the
			// pages at once, silently). Best effort: the form step can still ask.
			_, _ = st.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "schema", Payload: []byte(`{"sub_step":"form_pages","offline_after":true}`)})
			return nil

		case "release", "close", "done", "leave", "next":
			// Explicit warm-session teardown — the frontend calls this when the user
			// moves off the Identity page ("Next") or a first-time applicant's NADRA
			// fetch is done, so the applicant "goes back to offline mode" and the
			// browser + pool slot are freed immediately instead of idling out.
			if warm {
				wp.CloseWindow(SessionKey(job.Tenant, app.CNIC))
			}
			setJobResult(ctx, st, job.ID, `{"ok":true,"sub_step":"release","detail":"warm session released; identity is now offline"}`)
			return nil

		default:
			return worker.Terminal("identity: unknown sub_step " + p.SubStep)
		}
	}
}

// defaultStepFor maps an identity sub-step (any alias) to the page-50 sub-step page
// its fields render on, so a client that doesn't carry current_step still lands on
// the right page. Email→2, mobile→3, IBAN→4; everything else (biometric, read_state,
// release) starts at step 1.
func defaultStepFor(subStep string) string {
	switch subStep {
	case "email_send", "email_otp", "send_email_otp", "email_verify", "verify_email_otp", "verify_email":
		return cgp.StepEmail
	case "sms_send", "mobile_otp", "send_sms_otp", "send_mobile_otp", "sms_verify", "verify_sms_otp", "verify_mobile_otp", "verify_mobile":
		return cgp.StepMobile
	case "iban_verify", "verify_iban", "iban":
		return cgp.StepIBAN
	default:
		return cgp.StepBiometric
	}
}

// setJobResult records a step's success detail on the job, best-effort: the CDC
// work already succeeded, so a failure to write the convenience result must never
// fail the job (and in unit tests the job may not be persisted at all).
func setJobResult(ctx context.Context, st store.Store, jobID, result string) {
	if jobID == "" {
		return
	}
	_ = st.SetJobResult(ctx, jobID, result)
}

// okResult is the standard success envelope a partner polls for.
func okResult(subStep, detail string) string {
	b, _ := json.Marshal(map[string]any{"ok": true, "sub_step": subStep, "detail": detail})
	return string(b)
}

// identityStateMap is the read-state snapshot for the frontend Identity card.
// Current values are MASKED — enough for the applicant to recognise which field is
// which and choose one to edit, without persisting full PII in the job log.
// next_step is "1" while page 50 shows step 1 (date of issuance / liveness check)
// not cleared: nothing after it can be driven yet.
func identityStateMap(s cgp.VerificationState, instance string) map[string]any {
	nextStep := s.NextStep()
	step1Cleared := biometricCleared(s)
	if biometricKnown(s) && !step1Cleared && step1Pending(s) != nil {
		nextStep = cgp.StepBiometric
	}
	done, left := channelStatus(s)
	if done == nil {
		done = []string{}
	}
	if left == nil {
		left = []string{}
	}
	return map[string]any{
		// Plain booleans, so a screen can show what CDC already verified as
		// verified from the start (the strings below are both non-empty).
		// biometric_verified (kept for existing frontends) = step 1 cleared: the
		// date of issuance, plus the liveness check on a Normal account.
		"biometric_verified":  step1Cleared,
		"cnic_verified":       step1Cleared,
		"issue_date_required": biometricKnown(s) && !step1Cleared && s.IssueDateNeeded(),
		"issue_date_verified": step1Cleared || s.IssueDateVerified(),
		"liveness_required":   s.IsNormal() && !livenessVerified(s),
		"liveness_verified":   livenessVerified(s),
		"email_verified":      isVerified(s.Email),
		"mobile_verified":     isVerified(s.Mobile),
		"iban_verified":       isVerified(s.IBAN),
		"verified":            done, // of email / mobile / iban
		"to_verify":           left,
		"ok":                  true,
		"sub_step":            "read_state",
		"next_step":           nextStep,
		"complete":            s.Complete(),
		"account_type":        s.AccountType,
		"instance":            instance,
		"biometric":           boolState(s.Biometric),
		"email":               boolState(s.Email),
		"mobile":              boolState(s.Mobile),
		"iban":                boolState(s.IBAN),
		"email_value":         maskEmail(s.EmailValue),
		"mobile_value":        maskPhone(s.MobileValue),
		"iban_value":          maskIBAN(s.IBANValue),
		"biometric_status":    s.BiometricText,
		"email_status":        s.EmailText,
		"mobile_status":       s.MobileText,
		"iban_status":         s.IBANText,
		// CNIC is the non-editable primary key — the frontend renders it read-only
		// (no Edit button). It is not part of the page read; the partner already
		// holds it from application creation.
		"cnic_editable": false,
	}
}

// classify turns a flow error into a worker outcome, mirroring the Python worker's
// error taxonomy (cgp/errors.go). TERMINAL (never retried — retrying can't help and
// can loop forever on CGP's HTTP-200-on-failure): a CGP validation rejection (the
// user's input is wrong), an APEX protected-item rejection (deterministic), a
// precondition StepError, and the deferred live-submit sentinel. RETRYABLE (ride
// the worker's exponential backoff): a Cloudflare challenge, a portal outage, an
// expired APEX session, and any transport/network error.
func classify(err error) error {
	if err == nil {
		return nil
	}
	// Validation first: it embeds StepError, so it must be matched before the
	// generic StepError branch to surface CGP's own inline message.
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		return worker.Terminal(ve.Error())
	}
	var pe *cgp.ProtectedItemError
	if errors.As(err, &pe) {
		return worker.Terminal(pe.Error())
	}
	// Wave 5: idempotent step guard and biometric throttle are terminal (same
	// place validation is terminal — retrying cannot help).
	var already *cgp.StepAlreadyPerformed
	if errors.As(err, &already) {
		return worker.Terminal(already.Error())
	}
	var throttled *cgp.ScanThrottled
	if errors.As(err, &throttled) {
		return worker.Terminal(throttled.Error())
	}
	if isStep1Pending(err) {
		return worker.Terminal(err.Error())
	}
	// Explicitly retryable CGP conditions — return as-is so the pool requeues them
	// with backoff (a challenge must never be hammered in a tight loop; the backoff
	// is what keeps a datacenter IP from being blocked).
	var ce *cgp.ChallengeError
	var ue *cgp.UnavailableError
	var xe *cgp.SessionExpiredError
	if errors.As(err, &ce) || errors.As(err, &ue) || errors.As(err, &xe) {
		return err
	}
	var se *cgp.StepError
	if errors.As(err, &se) {
		return worker.Terminal(se.Error())
	}
	if errors.Is(err, ErrLiveSubmitDeferred) {
		return worker.Terminal(err.Error())
	}
	return err // retryable (transport/network/unknown)
}

func isBadCredentials(err error) bool {
	return errors.Is(err, ErrBadCredentials)
}

// ErrBadCredentials is returned by a provider when login did not reach home.
var ErrBadCredentials = errors.New("cgp login failed")

// ErrNoCredential is returned when no password was supplied and there is neither a
// live nor a parked CDC session to reuse — a login is never attempted with an
// empty password (that would only burn a Cloudflare/reCAPTCHA pass and a login
// attempt against the applicant's account).
var ErrNoCredential = errors.New("no CGP credential to log in with")

func isNoCredential(err error) bool { return errors.Is(err, ErrNoCredential) }

// ErrLiveSubmitDeferred is retained for unit tests that inject a fake session
// returning this sentinel (classifyError maps it to terminal). The production
// BrowserIdentitySessionProvider / BrowserSignupSessionProvider always hand out
// liveBrowserSession and never return this error.
var ErrLiveSubmitDeferred = fmt.Errorf("live CGP submit deferred pending disposable-app validation")

// IdentityLane is page 50's own worker lane: email / mobile OTP send + verify, IBAN
// verify, read_state, release. Two workers so two applicants' OTP relays never
// queue behind each other; one applicant's sub-steps stay serial.
func IdentityLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "page-50-identity", Page: "page 50 (identity verification)",
		Handlers:   map[string]worker.Handler{"identity": Identity(d.Identity, d.Store)},
		Workers:    2,
		JobTimeout: formLaneTimeout,
	}
}
