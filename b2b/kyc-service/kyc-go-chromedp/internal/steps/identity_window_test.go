package steps

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// wizardProvider is a WarmSessionProvider + IdentityWarmWindow with in-memory
// Proceed_Biometric / positioned bookkeeping — the fake counterpart of BrowserIdentitySessionProvider.
type wizardProvider struct {
	sess       *fakeIDSession
	instance   string
	bioFired   bool
	positioned string
	closed     int
	tornDown   int
	getCalls   int
}

func (p *wizardProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return p.sess, func() {}, nil
}

func (p *wizardProvider) GetOrOpen(context.Context, string, string) (cgp.IdentitySession, string, func(), error) {
	p.getCalls++
	return p.sess, p.instance, func() {}, nil
}

func (p *wizardProvider) CloseWindow(string) { p.closed++ }

func (p *wizardProvider) TearDownWindow(string) {
	p.tornDown++
	p.closed++
}

func (p *wizardProvider) MarkBioFired(string) { p.bioFired = true }

func (p *wizardProvider) EnsureWizardReady(_ context.Context, _ string, sess cgp.IdentitySession, c cgp.IdentityContext, channelStep string) (cgp.IdentityContext, error) {
	flow := cgp.IdentityFlow{S: sess}
	if !p.bioFired {
		_, fired, err := clearStep1(context.Background(), flow, c)
		if err != nil {
			return c, err
		}
		if !fired {
			next, err := flow.AcknowledgeBiometric(context.Background(), c)
			if err != nil {
				return c, ackStep1Error(err)
			}
			c = next
		}
		p.bioFired = true
	}
	if channelStep == "" || channelStep == cgp.StepBiometric {
		return c, nil
	}
	if p.positioned == channelStep {
		return c.WithStep(channelStep), nil
	}
	next, err := flow.GotoStep(context.Background(), c, channelStep)
	if err != nil {
		return c, err
	}
	p.positioned = channelStep
	return next, nil
}

func TestIdentityWindow_BIONextOnceBeforeEmailSend(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &wizardProvider{sess: fs, instance: "INST"}
	h := Identity(prov, st)
	if err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`)); err != nil {
		t.Fatalf("email_send: %v", err)
	}
	if !prov.bioFired {
		t.Fatal("Proceed_Biometric must mark the window as bio-fired")
	}
	if prov.positioned != cgp.StepEmail {
		t.Fatalf("window must be positioned on email step, got %q", prov.positioned)
	}
	var bio, emailOTP int
	for _, s := range fs.submits {
		switch s.Request {
		case "Proceed_Biometric":
			bio++
		case "EMAIL_OTP":
			emailOTP++
		}
	}
	if bio != 1 {
		t.Fatalf("Proceed_Biometric must run exactly once before email_send, got %d submits=%+v", bio, fs.submits)
	}
	if emailOTP != 1 {
		t.Fatalf("EMAIL_OTP must run once, got %d", emailOTP)
	}
	if len(fs.submits) < 2 || fs.submits[0].Request != "Proceed_Biometric" || fs.submits[1].Request != "EMAIL_OTP" {
		// GotoStep is a Get, not a Submit — order is Proceed_Biometric then EMAIL_OTP.
		t.Fatalf("expected Proceed_Biometric then EMAIL_OTP, got %+v", fs.submits)
	}
}

func TestIdentityWindow_EmailSendPositionsBeforeOTP(t *testing.T) {
	// Window already had Proceed_Biometric (e.g. bio_ack job) but has NOT been positioned
	// onto step 2. email_send must GotoStep (Get) before EMAIL_OTP, and must NOT
	// fire Proceed_Biometric again — "email_send does not run on a window that hasn't been
	// positioned" without positioning first.
	st := newIDStore(t)
	fs := &fakeIDSession{pages: map[string]string{}}
	prov := &wizardProvider{sess: fs, instance: "INST", bioFired: true}
	h := Identity(prov, st)
	if err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`)); err != nil {
		t.Fatalf("email_send: %v", err)
	}
	for _, s := range fs.submits {
		if s.Request == "Proceed_Biometric" {
			t.Fatal("Proceed_Biometric must not re-fire on an already-activated window")
		}
	}
	var emailOTP int
	for _, s := range fs.submits {
		if s.Request == "EMAIL_OTP" {
			emailOTP++
			if !strings.Contains(s.URL, "p50_current_step=2") {
				t.Fatalf("EMAIL_OTP must run on positioned step 2, url=%q", s.URL)
			}
		}
	}
	if emailOTP != 1 {
		t.Fatalf("EMAIL_OTP must run once after positioning, got %d submits=%+v", emailOTP, fs.submits)
	}
	if prov.positioned != cgp.StepEmail {
		t.Fatalf("positioned=%q, want %q", prov.positioned, cgp.StepEmail)
	}
}

func TestIdentityWindow_ValidationErrorDoesNotCloseWindow(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{submitErr: cgp.NewValidationError("50", "Proceed_Email_Verification", []string{"Invalid OTP"})}
	prov := &wizardProvider{sess: fs, instance: "INST", bioFired: true, positioned: cgp.StepEmail}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_verify","otp":"000000"}`))
	var te interface{ Terminal() }
	_ = te
	if err == nil {
		t.Fatal("expected validation error")
	}
	if prov.closed != 0 || prov.tornDown != 0 {
		t.Fatalf("validation error must keep the window: closed=%d tornDown=%d", prov.closed, prov.tornDown)
	}
}

func TestIdentityWindow_SessionExpiredTearsDownWindow(t *testing.T) {
	st := newIDStore(t)
	dead := &fakeIDSession{submitErr: &cgp.SessionExpiredError{}}
	live := &fakeIDSession{}
	// First GetOrOpen returns dead; after TearDown, re-login returns live.
	prov := &recoveringWizardProvider{
		sessions:   []*fakeIDSession{dead, live},
		instance:   "INST",
		bioFired:   true,
		positioned: cgp.StepEmail,
	}
	h := Identity(prov, st)
	if err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_verify","otp":"123456"}`)); err != nil {
		t.Fatalf("session-expired recovery should succeed: %v", err)
	}
	if prov.tornDown != 1 {
		t.Fatalf("session-expired must TearDownWindow once, got %d", prov.tornDown)
	}
}

func TestIdentityWindow_ChallengeTearsDownWithoutReloginRetry(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{submitErr: &cgp.ChallengeError{Msg: "cf"}}
	prov := &wizardProvider{sess: fs, instance: "INST", bioFired: true, positioned: cgp.StepEmail}
	err := Identity(prov, st)(context.Background(), idJob(`{"password":"pw","sub_step":"email_verify","otp":"123456"}`))
	if err == nil {
		t.Fatal("expected challenge error")
	}
	if prov.tornDown != 1 {
		t.Fatalf("challenge must tear down the window, tornDown=%d", prov.tornDown)
	}
	if prov.getCalls != 1 {
		t.Fatalf("challenge must NOT re-login (getCalls=%d)", prov.getCalls)
	}
}

func TestIdentity_IBANAlreadyVerifiedIsSuccess(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{submitErr: cgp.NewValidationError("50", "Proceed_RAAST_Verification", []string{"IBAN is already verified"})}
	prov := &wizardProvider{sess: fs, instance: "INST", bioFired: true, positioned: cgp.StepIBAN}
	if err := Identity(prov, st)(context.Background(), idJob(`{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)); err != nil {
		t.Fatalf("already-verified IBAN must be success, got %v", err)
	}
	if prov.closed != 1 {
		t.Fatalf("identity complete still closes the warm window, closed=%d", prov.closed)
	}
}

func TestIsIBANAlreadyVerified(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{cgp.NewValidationError("50", "Proceed_RAAST_Verification", []string{"IBAN is already verified"}), true},
		{cgp.NewValidationError("50", "Proceed_RAAST_Verification", []string{"not a valid IBAN"}), false},
		{&cgp.StepError{Page: "50", Request: "Proceed_RAAST_Verification", Message: "IBAN is already verified"}, true},
		{errors.New("other"), false},
	}
	for _, tc := range cases {
		if got := isIBANAlreadyVerified(tc.err); got != tc.want {
			t.Fatalf("isIBANAlreadyVerified(%v)=%v want %v", tc.err, got, tc.want)
		}
	}
}

func TestShouldTearDownWindow(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{cgp.NewValidationError("50", "EMAIL_OTP", []string{"bad"}), false},
		{&cgp.SessionExpiredError{}, true},
		{&cgp.ChallengeError{Msg: "x"}, true},
		{&cgp.UnavailableError{}, true},
		{context.DeadlineExceeded, true},
	}
	for _, tc := range cases {
		if got := shouldTearDownWindow(tc.err); got != tc.want {
			t.Fatalf("shouldTearDownWindow(%v)=%v want %v", tc.err, got, tc.want)
		}
	}
}

// recoveringWizardProvider hands out sessions in order and tracks TearDown.
type recoveringWizardProvider struct {
	sessions   []*fakeIDSession
	instance   string
	bioFired   bool
	positioned string
	getCalls   int
	tornDown   int
	closed     int
}

func (p *recoveringWizardProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return p.next(), func() {}, nil
}

func (p *recoveringWizardProvider) GetOrOpen(context.Context, string, string) (cgp.IdentitySession, string, func(), error) {
	return p.next(), p.instance, func() {}, nil
}

func (p *recoveringWizardProvider) next() *fakeIDSession {
	i := p.getCalls
	p.getCalls++
	if i < len(p.sessions) {
		return p.sessions[i]
	}
	return p.sessions[len(p.sessions)-1]
}

func (p *recoveringWizardProvider) CloseWindow(string) { p.closed++ }

func (p *recoveringWizardProvider) TearDownWindow(string) {
	p.tornDown++
	p.closed++
}

func (p *recoveringWizardProvider) MarkBioFired(string) { p.bioFired = true }

func (p *recoveringWizardProvider) EnsureWizardReady(_ context.Context, _ string, sess cgp.IdentitySession, c cgp.IdentityContext, channelStep string) (cgp.IdentityContext, error) {
	flow := cgp.IdentityFlow{S: sess}
	if !p.bioFired {
		next, err := flow.AcknowledgeBiometric(context.Background(), c)
		if err != nil {
			return c, err
		}
		c = next
		p.bioFired = true
	}
	if channelStep == "" || channelStep == cgp.StepBiometric || p.positioned == channelStep {
		if channelStep != "" && channelStep != cgp.StepBiometric {
			return c.WithStep(channelStep), nil
		}
		return c, nil
	}
	next, err := flow.GotoStep(context.Background(), c, channelStep)
	if err != nil {
		return c, err
	}
	p.positioned = channelStep
	return next, nil
}
