package steps

// The owner's email and SMS code runs from the admin page (owner, 2026-11-23:
// "what would be the best is that i can tap those runs on the admin page, and
// enter the otp on the admin page and submit it there. that way i can personally
// run it every few days ... when i do this test via the admin page the logs are
// saved on our autonomous daily run"). The nightly checks send only values CDC
// must refuse; a real code needs a person, so it runs here.
//
// One run: sign in to the test account, send the email or mobile the owner typed
// (CDC's own email step, or the mobile number then "Generate OTP"), wait up to
// store.CodeRunWait in the same CDC session for the code the owner types on the
// admin page (CDC refused a code generated in another sign-in, 2026-11-13), then
// verify it. CDC may verify a number without a code (CDC_PROTECTED I6, I12); the
// run then ends there. Each of CDC's answers is recorded like a nightly check
// (source "admin"), so its words are compared with the earlier ones.

import (
	"context"
	"errors"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// RunTestCodeRuns takes queued code runs every 10 seconds, one at a time.
func RunTestCodeRuns(ctx context.Context, rc RuntimeConfig) {
	cs, ok := rc.Store.(store.TestCodeRunStore)
	if !ok || rc.TestAccountSealer == nil || rc.Pool == nil {
		return
	}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		for {
			run, claimed, err := cs.ClaimTestCodeRun(ctx)
			if err != nil || !claimed {
				break
			}
			status, words := runTestCodeRun(ctx, rc, cs, run)
			if err := cs.UpdateTestCodeRun(context.WithoutCancel(ctx), run.ID, status, words); err != nil {
				lvlog("code run %s not closed", run.ID)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// codeRunCDC is what a code run does on CDC, behind an interface for tests.
type codeRunCDC interface {
	State(ctx context.Context) (cgp.VerificationState, error)
	SendEmail(ctx context.Context, email string) error
	VerifyEmail(ctx context.Context, code string) error
	SubmitMobile(ctx context.Context, mobile string) error
	VerifyMobileNoCode(ctx context.Context, mobile, owner string) error
	SendSMS(ctx context.Context, mobile, owner string) error
	VerifySMS(ctx context.Context, mobile, code, owner string) error
}

func runTestCodeRun(ctx context.Context, rc RuntimeConfig, cs store.TestCodeRunStore, run store.TestCodeRun) (status, words string) {
	ts, ok := rc.Store.(store.CDCTestAccountStore)
	if !ok {
		return store.CodeRunFailed, "test accounts unavailable"
	}
	accounts, err := ts.CDCTestAccounts(ctx)
	if err != nil {
		return store.CodeRunFailed, "test accounts unavailable"
	}
	var account *store.CDCTestAccount
	for i := range accounts {
		if accounts[i].Fingerprint == run.Fingerprint {
			account = &accounts[i]
		}
	}
	if account == nil {
		return store.CodeRunFailed, "test account not found"
	}
	cnic, d, sealed, err := store.OpenTestAccountDetails(ctx, rc.TestAccountSealer, *account)
	if err != nil || !sealed || d.Password == "" {
		return store.CodeRunFailed, "the test account has no saved CDC password"
	}
	value, err := store.OpenCodeRunValue(ctx, rc.TestAccountSealer, run)
	if err != nil {
		return store.CodeRunFailed, "the value could not be read (vault key changed?)"
	}
	if err := rc.Pace.wait(ctx); err != nil {
		return store.CodeRunFailed, "stopped"
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-code-run", store.CodeRunWait+10*time.Minute)
	if err != nil {
		return store.CodeRunFailed, "browser unavailable"
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, store.CodeRunWait+10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(cnic), d.Password)
	if err != nil || !login.OK {
		return store.CodeRunFailed, "CDC refused the sign-in: " + login.Refusal
	}
	f := cgp.IdentityFlow{S: newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)}
	c := cgp.IdentityContext{CNIC: cgp.Digits(cnic), Instance: readProfileInstance(browser)}
	acct := responseAccount{Fingerprint: run.Fingerprint, Label: account.Label}
	home, err := readHome(ctx, f.S, c.Instance)
	if why := codeRunRefused(home, err); why != "" {
		return store.CodeRunFailed, why
	}
	acct.AccountType, c.AccountType = home.AccountType, home.AccountType
	waitCode := func() (string, error) {
		_ = cs.UpdateTestCodeRun(ctx, run.ID, store.CodeRunWaiting, "CDC sent a code. Type it on the admin page.")
		deadline := time.Now().Add(store.CodeRunWait)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			stored, err := cs.TakeTestCodeRunCode(ctx, run.ID)
			if err == nil && stored != "" {
				_ = cs.UpdateTestCodeRun(ctx, run.ID, store.CodeRunVerifying, "")
				return store.OpenCodeRunCode(ctx, rc.TestAccountSealer, run, stored)
			}
			cgp.SleepCtx(ctx, 2*time.Second)
		}
		return "", errors.New("no code was typed within 10 minutes")
	}
	return codeRun(ctx, rc.Store, liveCodeRunCDC{f: f, c: c}, acct, run.Channel, value, run.BelongsTo, waitCode)
}

// codeRunRefused says why nothing may be sent on this account ("" when it may). A
// home that cannot be read is refused too (2026-11-24): until then the run went on
// without knowing whether CDC holds an application.
func codeRunRefused(home cgp.ResumeState, err error) string {
	switch {
	case err != nil:
		return "CDC's home could not be read, so nothing was sent. Start the run again"
	case home.LockedForTests():
		return "CDC's home shows a submitted or opened application: page 50 cannot be changed"
	}
	return ""
}

// codeRun is one run's steps on CDC: send, wait for the owner's code, verify.
func codeRun(ctx context.Context, st store.Store, c codeRunCDC, acct responseAccount, channel, value, owner string, waitCode func() (string, error)) (status, words string) {
	rec := func(check, sent string, err error, verdict string, extra string) string {
		outcome, w := outcomeOf(err)
		if w == "" {
			w = extra
		}
		recordResponse(ctx, st, nil, acct, store.CDCResponse{Check: check, Sent: sent, Outcome: outcome, Words: w, Verdict: verdict, Source: "admin"})
		return w
	}
	verified := func(email bool) (bool, string) {
		vs, err := c.State(ctx)
		if err != nil {
			return false, ""
		}
		if email {
			return isVerified(vs.Email), vs.EmailText
		}
		return isVerified(vs.Mobile), vs.MobileText
	}
	// Marked before anything is sent: the walk must not read it as CDC's change.
	if channel == "email" || channel == "mobile" {
		expectFlag(ctx, st, acct, channel)
	}
	switch channel {
	case "email":
		err := c.SendEmail(ctx, value)
		ok, text := verified(true)
		w := rec("admin_email_send", "the email typed on the admin page", err, map[bool]string{true: "verified", false: "not_verified"}[ok], text)
		if err != nil {
			return store.CodeRunFailed, "CDC refused the email: " + w
		}
		if ok {
			return store.CodeRunDone, "CDC verified the email without a code. CDC: " + text
		}
		code, err := waitCode()
		if err != nil {
			return store.CodeRunFailed, err.Error()
		}
		err = c.VerifyEmail(ctx, code)
		ok, text = verified(true)
		w = rec("admin_email_verify", "the code CDC emailed", err, map[bool]string{true: "verified", false: "not_verified"}[ok], text)
		if err != nil || !ok {
			return store.CodeRunFailed, "CDC did not verify the email. CDC: " + w
		}
		return store.CodeRunDone, "Email verified. CDC: " + w
	case "mobile":
		if owner == "" {
			owner = cgp.OwnerSelf
		}
		err := c.SubmitMobile(ctx, value)
		ok, text := verified(false)
		w := rec("admin_mobile_number", "the mobile typed on the admin page", err, map[bool]string{true: "verified", false: "not_verified"}[ok], text)
		if err != nil {
			return store.CodeRunFailed, "CDC refused the number: " + w
		}
		if ok {
			return store.CodeRunDone, "CDC verified the number without a code. CDC: " + text
		}
		// Only "Verify Mobile Number" drawn: CDC checks the SIM without a code
		// first (identity.go sms_send, CDC_PROTECTED I12).
		if vs, e := c.State(ctx); e == nil && vs.MobileByPMD() {
			err = c.VerifyMobileNoCode(ctx, value, owner)
			ok, text = verified(false)
			rec("admin_mobile_no_code", "Verify Mobile Number without a code", err, map[bool]string{true: "verified", false: "not_verified"}[ok], text)
			if ok {
				return store.CodeRunDone, "CDC verified the number without a code. CDC: " + text
			}
		}
		err = c.SendSMS(ctx, value, owner)
		w = rec("admin_mobile_send", "Generate OTP", err, "", "")
		if err != nil {
			return store.CodeRunFailed, "CDC did not send an SMS code: " + w
		}
		code, err := waitCode()
		if err != nil {
			return store.CodeRunFailed, err.Error()
		}
		err = c.VerifySMS(ctx, value, code, owner)
		ok, text = verified(false)
		w = rec("admin_mobile_verify", "the code CDC sent by SMS", err, map[bool]string{true: "verified", false: "not_verified"}[ok], text)
		if err != nil || !ok {
			return store.CodeRunFailed, "CDC did not verify the number. CDC: " + w
		}
		return store.CodeRunDone, "Mobile verified. CDC: " + w
	}
	return store.CodeRunFailed, "unknown channel"
}

// liveCodeRunCDC is codeRunCDC on a signed-in session.
type liveCodeRunCDC struct {
	f cgp.IdentityFlow
	c cgp.IdentityContext
}

func (l liveCodeRunCDC) State(ctx context.Context) (cgp.VerificationState, error) {
	return l.f.ReadStateAcrossSubSteps(ctx, l.c), nil
}

func (l liveCodeRunCDC) SendEmail(ctx context.Context, email string) error {
	_, err := l.f.SendEmailOTP(ctx, l.c.WithStep(cgp.StepEmail), email)
	return err
}

func (l liveCodeRunCDC) VerifyEmail(ctx context.Context, code string) error {
	_, err := l.f.VerifyEmailOTP(ctx, l.c.WithStep(cgp.StepEmail), code)
	return err
}

func (l liveCodeRunCDC) SubmitMobile(ctx context.Context, mobile string) error {
	_, err := l.f.SubmitMobileNumber(ctx, l.c.WithStep(cgp.StepMobile), mobile)
	return err
}

func (l liveCodeRunCDC) VerifyMobileNoCode(ctx context.Context, mobile, owner string) error {
	_, err := l.f.VerifyMobileByPMD(ctx, l.c.WithStep(cgp.StepMobile), mobile, owner, "", "", true)
	return err
}

func (l liveCodeRunCDC) SendSMS(ctx context.Context, mobile, owner string) error {
	_, err := l.f.SendSMSOTP(ctx, l.c.WithStep(cgp.StepMobile), mobile, owner, "", "", true)
	return err
}

func (l liveCodeRunCDC) VerifySMS(ctx context.Context, mobile, code, owner string) error {
	_, err := l.f.VerifySMSOTP(ctx, l.c.WithStep(cgp.StepMobile), mobile, code, owner, "", "", true)
	return err
}
