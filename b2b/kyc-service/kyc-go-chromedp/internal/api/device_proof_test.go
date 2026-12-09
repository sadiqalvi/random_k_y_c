package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// deviceVisitor: the email code was typed and the browser remembered, two days ago; the
// person comes back on a fresh link in the same browser (7e80b24e, #518).
type deviceVisitor struct {
	t       *testing.T
	s       *Server
	h       http.Handler
	st      store.Store
	m       *custody.Manager
	v       *vault.Vault
	app     store.Application
	cookies map[string]*http.Cookie
	now     time.Time
}

func (d *deviceVisitor) call(action, body string) *httptest.ResponseRecorder {
	d.t.Helper()
	r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://kyc.example.test")
	for _, c := range d.cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	d.h.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		d.cookies[c.Name] = c
	}
	return rec
}

func (d *deviceVisitor) open() *httptest.ResponseRecorder {
	d.t.Helper()
	tok, e := d.m.Handoff(context.Background(), d.app)
	if e != nil {
		d.t.Fatal(e)
	}
	delete(d.cookies, "kyc_user")
	return d.call("exchange", `{"token":"`+tok+`"}`)
}

func (d *deviceVisitor) state() map[string]any {
	d.t.Helper()
	rec := d.call("state", `{}`)
	var out map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		d.t.Fatalf("state: %d %s", rec.Code, rec.Body.String())
	}
	return out
}

func comeBackOnDevice(t *testing.T) *deviceVisitor {
	t.Helper()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	d := &deviceVisitor{t: t, st: st, v: v, now: time.Now(), cookies: map[string]*http.Cookie{}}
	d.m = &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail, Now: func() time.Time { return d.now }}
	d.s = New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(d.m, "https://kyc.example.test")
	d.h = d.s.Router()
	d.app = createApp(t, d.h, "good")
	d.app.Tenant = "t1"
	d.now = time.Now().Add(-48 * time.Hour)
	d.open()
	if rec := d.call("email", `{"cnic":"`+d.app.CNIC+`","path":"new","email":"owner@example.test","mobile":"03000000000"}`); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := d.call("verify", `{"code":"`+mail.code+`","consent":true,"terms_version":"`+bundledTermsVersion+`"}`); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	finishFixtureWarm(t, st, d.app)
	d.now = time.Now()
	if rec := d.open(); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"verified":true`) {
		t.Fatalf("the remembered browser: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := d.m.Enrolled(context.Background(), d.app.Tenant, d.app.ID); ok {
		t.Fatal("the enrollment outlived 24 hours")
	}
	return d
}

// works is what kyc-worker does with the newest job of step: the vault prepares it, the
// step ends with result, and the vault's hook sees it (cmd/worker's own order).
func (d *deviceVisitor) works(step, result string) {
	d.t.Helper()
	ctx := context.Background()
	jobs, _ := d.st.ListJobs(ctx, d.app.Tenant, d.app.ID)
	store.NewestJobs(jobs)
	for _, j := range jobs {
		if j.Step != step || !activeJob(j.Status) {
			continue
		}
		p, e := steps.CredentialPreparer(d.v, d.st)(ctx, j)
		if e != nil {
			d.t.Fatal(e)
		}
		_ = d.st.SetJobResult(ctx, j.ID, result)
		_ = d.st.CompleteJob(ctx, j.ID)
		steps.RetainCredentialOnProof(d.v, d.st, "declaration", steps.SubmissionStep)(ctx, p)
		return
	}
	d.t.Fatalf("no %s job was queued", step)
}

func TestNewAccountOnARememberedDeviceIsNeverAskedForAPassword(t *testing.T) {
	ctx := context.Background()
	d := comeBackOnDevice(t)
	if rec := d.call("register", `{"email":"owner@example.test","mobile":"03000000000"}`); rec.Code != 202 {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	d.works("signup", `{"ok":true,"sub_step":"signup_start"}`)
	_ = d.st.UpdateProgress(ctx, d.app.Tenant, d.app.ID, "signup:awaiting_otp")
	// A day passes before the codes are typed: the enrollment of that day is over too.
	d.now = d.now.Add(25 * time.Hour)
	if rec := d.open(); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec := d.call("otp", `{"email_otp":"111111","sms_otp":"222222"}`); rec.Code != 202 {
		t.Fatalf("otp: %d %s", rec.Code, rec.Body.String())
	}
	// CDC took both codes: the worker records the contact, then the hook proves.
	if _, e := d.m.RecordKYCContact(ctx, d.app.CNIC, "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	d.works("signup", `{"ok":true,"sub_step":"signup_register","next":"sign_in"}`)
	_ = d.st.UpdateProgress(ctx, d.app.Tenant, d.app.ID, "signup:complete")
	if p, _ := d.m.Person(ctx, d.app.CNIC); p.ProvenAt.IsZero() || p.Stale {
		t.Fatalf("not proven: %+v", p)
	}
	s := d.state()
	if s["credential_available"] != true {
		t.Fatalf("credential_available %v: the page asks for a password nobody made", s["credential_available"])
	}
	// The chain signs in by itself, once (verify_chain.go, reuse): no password box.
	n := 0
	jobs, _ := d.st.ListJobs(ctx, d.app.Tenant, d.app.ID)
	for _, j := range jobs {
		if j.Step == "identity" && subStepOf(j.Payload) == "sign_in" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d sign-ins queued by the chain, want 1", n)
	}
}

func TestRecoveryOnARememberedDeviceEndsSignedIn(t *testing.T) {
	ctx := context.Background()
	d := comeBackOnDevice(t)
	// 7e80b24e as it was left: registered, the password kept, nobody proven.
	if e := d.v.Retain(ctx, d.app.CNIC, d.app.Tenant, d.app.ID, vault.Secret{Password: "Old#Pass12ab"}); e != nil {
		t.Fatal(e)
	}
	_ = d.st.SetCredentialLinked(ctx, d.app.Tenant, d.app.ID, true)
	_ = d.st.UpdateProgress(ctx, d.app.Tenant, d.app.ID, "signup:complete")
	_, _ = d.m.RecordKYCContact(ctx, d.app.CNIC, "owner@example.test", "03000000000")
	if rec := d.call("recover", `{}`); rec.Code != 202 {
		t.Fatalf("recover: %d %s", rec.Code, rec.Body.String())
	}
	d.works("password_reset", `{"ok":true,"sub_step":"send_codes","next":"reset"}`)
	if rec := d.call("reset", `{"email_otp":"111111","sms_otp":"222222"}`); rec.Code != 202 {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body.String())
	}
	d.works("password_reset", `{"ok":true,"sub_step":"reset","next":"sign_in","verified":true}`)
	if p, _ := d.m.Person(ctx, d.app.CNIC); p.ProvenAt.IsZero() || p.Stale {
		t.Fatalf("after recovery: %+v", p)
	}
	if s := d.state(); s["credential_available"] != true || s["reconnect_required"] != false {
		t.Fatalf("available %v, reconnect %v", s["credential_available"], s["reconnect_required"])
	}
}

// A session that ended while the request was on its way proves nothing: no CDC step runs.
func TestProvingActionNeedsTheOpenSession(t *testing.T) {
	ctx := context.Background()
	d := comeBackOnDevice(t)
	v, e := d.m.Authorize(ctx, d.cookies["kyc_user"].Value)
	if e != nil {
		t.Fatal(e)
	}
	_ = d.m.ForgetDevice(ctx, "", d.cookies["kyc_user"].Value)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/kyc/hosted/register", nil)
	d.s.verifiedCommand(rec, r, "register", []byte(`{}`), map[string]json.RawMessage{"email": rawValue("owner@example.test"), "mobile": rawValue("03000000000")}, v, d.app)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "PYPSX-2424") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if jobs, _ := d.st.ListJobs(ctx, d.app.Tenant, d.app.ID); len(registrationJobs(jobs)) != 0 {
		t.Fatal("a CDC step was queued")
	}
}
