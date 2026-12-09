package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// fakeResetProvider hands out reset windows on a fakeIDSession and answers the
// sign-in check with verifyOK / verifyErr.
type fakeResetProvider struct {
	sess      *fakeIDSession
	windows   map[string]*SignupWindow
	begun     int
	closed    int
	verifyOK  bool
	verifyErr error
	verified  []string // passwords the sign-in check was run with
}

func (p *fakeResetProvider) Begin(_ context.Context, key, _ string) (*SignupWindow, error) {
	p.begun++
	if p.windows == nil {
		p.windows = map[string]*SignupWindow{}
	}
	w := &SignupWindow{Session: p.sess, ctx: context.Background(), lastUsed: time.Now()}
	p.windows[key] = w
	return w, nil
}

func (p *fakeResetProvider) Current(key string) (*SignupWindow, bool) {
	w, ok := p.windows[key]
	return w, ok
}

func (p *fakeResetProvider) Close(key string) {
	if w, ok := p.windows[key]; ok {
		w.Close()
		delete(p.windows, key)
		p.closed++
	}
}

func (p *fakeResetProvider) VerifyLogin(_ context.Context, _, _, password string) (bool, error) {
	p.verified = append(p.verified, password)
	return p.verifyOK, p.verifyErr
}

func resetJob(t *testing.T, st store.Store, payload string) store.Job {
	t.Helper()
	j, err := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: PasswordResetStep, Payload: []byte(payload)})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func runReset(t *testing.T, st store.Store, prov *fakeResetProvider, payload string) (map[string]any, error) {
	t.Helper()
	j := resetJob(t, st, payload)
	err := PasswordReset(prov, st)(context.Background(), j)
	if err == nil {
		_ = st.CompleteJob(context.Background(), j.ID)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", j.ID)
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	return res, err
}

const resetPayloadOK = `{"sub_step":"reset","email_otp":"111111","sms_otp":"222222","password":"NewPass#12ab"}`

func TestPasswordReset_SendCodesThenReset(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}, verifyOK: true}

	res, err := runReset(t, st, prov, `{"sub_step":"send_codes"}`)
	if err != nil || res["next"] != "reset" {
		t.Fatalf("send_codes: %v %v", err, res)
	}
	gen := prov.sess.submits[0]
	if gen.PageID != "94" || gen.Request != "GenerateOTP" || gen.Items["P94_USER"] != "4210100000011" {
		t.Fatalf("Generate OTP: %+v", gen)
	}

	res, err = runReset(t, st, prov, resetPayloadOK)
	if err != nil || res["next"] != "sign_in" || res["verified"] != true {
		t.Fatalf("reset: %v %v", err, res)
	}
	sub := prov.sess.submits[1]
	if sub.Request != "Submit" || !sub.SkipNavigate || sub.RequireItem != "P94_EMAIL_OTP" ||
		sub.Items["P94_EMAIL_OTP"] != "111111" || sub.Items["P94_SMS_OTP"] != "222222" ||
		sub.Items["P94_PWD"] != "NewPass#12ab" || sub.Items["P94_PWD_2"] != "NewPass#12ab" || sub.Items["P94_USER"] != "4210100000011" {
		t.Fatalf("Reset Password: %+v", sub)
	}
	if len(prov.verified) != 1 || prov.verified[0] != "NewPass#12ab" {
		t.Fatalf("the new password must be proven by signing in: %v", prov.verified)
	}
	if len(prov.windows) != 0 {
		t.Fatal("the reset window must be closed once done")
	}
	// Registration and sign-in are untouched.
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "" || app.Status != "IN_PROGRESS" {
		t.Fatalf("a reset must not move the application: %s / %s", app.Status, app.CurrentPage)
	}
}

func TestPasswordReset_UnknownCNIC(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{submitErr: cgp.NewValidationError("94", "GenerateOTP", []string{"User Does Not Exist"})}}
	_, err := runReset(t, st, prov, `{"sub_step":"send_codes"}`)
	if !isTerminal(err) || !strings.Contains(err.Error(), "Register instead") {
		t.Fatalf("want terminal 'register instead', got %v", err)
	}
	if len(prov.windows) != 0 {
		t.Fatal("window must be closed")
	}
}

func TestPasswordReset_ResendWaits30Seconds(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}}
	if _, err := runReset(t, st, prov, `{"sub_step":"send_codes"}`); err != nil {
		t.Fatal(err)
	}
	_, err := runReset(t, st, prov, `{"sub_step":"resend"}`)
	if !isTerminal(err) || !strings.Contains(err.Error(), "30 seconds") {
		t.Fatalf("want the 30-second wait, got %v", err)
	}
	if prov.begun != 1 {
		t.Fatalf("no second Generate OTP may reach CDC: begun=%d", prov.begun)
	}
}

// Wrong codes: CDC's words, the window stays for the retyped codes, no sign-in.
func TestPasswordReset_WrongCode(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}, verifyOK: true}
	if _, err := runReset(t, st, prov, `{"sub_step":"send_codes"}`); err != nil {
		t.Fatal(err)
	}
	prov.sess.submitErr = cgp.NewValidationError("94", "Submit", []string{"Entered OTP is incorrect. Kindly Provide Valid OTP"})
	res, err := runReset(t, st, prov, resetPayloadOK)
	if !isTerminal(err) || !strings.Contains(err.Error(), "Entered OTP is incorrect") || res["next"] != "reset" {
		t.Fatalf("want CDC's wrong-code message, got %v %v", err, res)
	}
	if len(prov.verified) != 0 || len(prov.windows) != 1 {
		t.Fatalf("no sign-in, window kept: verified=%v windows=%d", prov.verified, len(prov.windows))
	}
	// Retyped correctly: goes through on the same window.
	prov.sess.submitErr = nil
	if res, err := runReset(t, st, prov, resetPayloadOK); err != nil || res["next"] != "sign_in" {
		t.Fatalf("retry: %v %v", err, res)
	}
}

// A successful reset lands on CDC's sign-in page, which the live session reports
// as an expired session: the sign-in check decides.
func TestPasswordReset_LandingOnLoginIsCheckedBySigningIn(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}, verifyOK: true}
	_, _ = runReset(t, st, prov, `{"sub_step":"send_codes"}`)
	prov.sess.submitErr = &cgp.SessionExpiredError{}
	if res, err := runReset(t, st, prov, resetPayloadOK); err != nil || res["next"] != "sign_in" {
		t.Fatalf("want success proven by sign-in, got %v %v", err, res)
	}
}

func TestPasswordReset_NotConfirmedBySignIn(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}, verifyOK: false}
	_, _ = runReset(t, st, prov, `{"sub_step":"send_codes"}`)
	res, err := runReset(t, st, prov, resetPayloadOK)
	if !isTerminal(err) || !strings.Contains(err.Error(), "did not confirm") || res["ok"] != false {
		t.Fatalf("want 'did not confirm', got %v %v", err, res)
	}
}

// The sign-in check failing on transport is retried without sending the codes again.
func TestPasswordReset_RetryOnlyRechecks(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}, verifyErr: errors.New("reCAPTCHA token never populated")}
	_, _ = runReset(t, st, prov, `{"sub_step":"send_codes"}`)
	if _, err := runReset(t, st, prov, resetPayloadOK); err == nil || isTerminal(err) {
		t.Fatalf("a transport failure of the check must be retryable, got %v", err)
	}
	prov.verifyErr, prov.verifyOK = nil, true
	if res, err := runReset(t, st, prov, resetPayloadOK); err != nil || res["next"] != "sign_in" {
		t.Fatalf("retry: %v %v", err, res)
	}
	n := 0
	for _, s := range prov.sess.submits {
		if s.Request == "Submit" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("Reset Password went out %d times, want once", n)
	}
}

func TestPasswordReset_NeedsCodesAndPassword(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeResetProvider{sess: &fakeIDSession{}}
	for _, p := range []string{
		`{"sub_step":"reset","sms_otp":"2","password":"NewPass#12ab"}`,
		`{"sub_step":"reset","email_otp":"1","sms_otp":"2"}`,
		`{"sub_step":"reset","email_otp":"1","sms_otp":"2","password":"weak"}`,
	} {
		if _, err := runReset(t, st, prov, p); !isTerminal(err) {
			t.Fatalf("%s: want terminal, got %v", p, err)
		}
	}
	if len(prov.sess.submits) != 0 {
		t.Fatal("nothing may reach CDC")
	}
}

// The vault: the reset gets only the password its own request parked (never the
// saved one), and a proven reset replaces the saved password.
func TestPasswordReset_Vault(t *testing.T) {
	ctx := context.Background()
	v, st := retainingVault(t), store.NewMemory()
	app := retainApp(t, st, "t1")
	if err := v.Retain(ctx, app.CNIC, "t1", app.ID, vault.Secret{Password: "OldPass#12ab"}); err != nil {
		t.Fatal(err)
	}
	_ = st.SetCredentialLinked(ctx, "t1", app.ID, true)
	prep := CredentialPreparer(v, st)

	send := store.Job{Tenant: "t1", ApplicationID: app.ID, Step: PasswordResetStep, Payload: []byte(`{"sub_step":"send_codes"}`)}
	got, err := prep(ctx, send)
	if err != nil || strings.Contains(string(got.Payload), "OldPass") {
		t.Fatalf("send_codes must not carry the saved password: %s %v", got.Payload, err)
	}

	_ = v.Put(ctx, "t1", app.ID, vault.Secret{Password: "NewPass#12ab"})
	reset := store.Job{Tenant: "t1", ApplicationID: app.ID, Step: PasswordResetStep,
		Payload: []byte(`{"sub_step":"reset","email_otp":"1","sms_otp":"2","password_parked":true}`)}
	got, err = prep(ctx, reset)
	if err != nil || !strings.Contains(string(got.Payload), "NewPass#12ab") {
		t.Fatalf("reset must carry its own new password: %s %v", got.Payload, err)
	}

	hook := RetainCredentialOnProof(v, st, "declaration")
	hook(ctx, store.Job{Tenant: "t1", ApplicationID: app.ID, Step: PasswordResetStep, Payload: []byte(`{"sub_step":"send_codes","password":"NewPass#12ab"}`)})
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "NewPass#12ab"); ok {
		t.Fatal("sending codes proves nothing")
	}
	hook(ctx, got)
	if ok, _ := v.MatchRetained(ctx, app.CNIC, "NewPass#12ab"); !ok {
		t.Fatal("a proven reset must replace the saved password")
	}
}
