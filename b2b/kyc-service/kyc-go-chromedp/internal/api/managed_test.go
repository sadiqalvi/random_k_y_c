package api

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type verificationMail struct{ code, to string }

func (m *verificationMail) Send(_ context.Context, to, code string) error {
	m.code, m.to = code, to
	return nil
}
func TestManagedHostedCustodyAndGeneratedPassword(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	h := srv.Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	for _, path := range []string{"credentials", "credentials/link", "credentials/reuse", "password", "steps/identity", "forgot-password/reset"} {
		method := "POST"
		if path == "credentials" {
			method = "PUT"
		}
		r := do(t, h, method, "/v1/kyc/applications/"+app.ID+"/"+path, `{"password":"partner-chosen"}`, "good", "s3cret")
		if r.Code != 403 {
			t.Fatalf("partner mutation %s: %d", path, r.Code)
		}
	}
	hand := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/handoff", `{}`, "good", "s3cret")
	if hand.Code != 201 {
		t.Fatal(hand.Code)
	}
	var link struct {
		URL string `json:"url"`
	}
	json.Unmarshal(hand.Body.Bytes(), &link)
	token := strings.Split(link.URL, "#")[1]
	var cookie *http.Cookie
	call := func(action, body, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := call("exchange", `{"token":"`+token+`"}`, "https://kyc.example.test")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	cookie = rec.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe cookie")
	}
	if rec = call("state", `{}`, "https://kyc.example.test"); rec.Code != 403 {
		t.Fatal("unverified state leaked")
	}
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"new","email":"owner@example.test","mobile":"03000000000"}`, "https://evil.example.test"); rec.Code != 403 {
		t.Fatal("CSRF")
	}
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"new","email":"owner@example.test","mobile":"03000000000"}`, "https://kyc.example.test"); rec.Code != 200 || mail.code == "" {
		t.Fatal("verification email")
	}
	if rec = call("verify", `{"code":"`+mail.code+`","consent":true}`, "https://kyc.example.test"); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	finishFixtureWarm(t, st, app)
	st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_password")
	if rec = call("password", `{"password":"partner-chosen"}`, "https://kyc.example.test"); rec.Code != 202 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	secret, e := v.Get(ctx, app.Tenant, app.ID)
	if e != nil || cgp.ValidatePassword(secret.Password) != nil || secret.Password == "partner-chosen" {
		t.Fatal("not a generated credential")
	}
	jobs, _ := st.ListJobs(ctx, app.Tenant, app.ID)
	jobs = registrationJobs(jobs)
	if len(jobs) != 1 || strings.Contains(string(jobs[0].Payload), secret.Password) || strings.Contains(rec.Body.String(), secret.Password) {
		t.Fatal("password leaked to job or response")
	}
	first := secret.Password
	call("password", `{}`, "https://kyc.example.test")
	secret, _ = v.Get(ctx, app.Tenant, app.ID)
	if secret.Password != first {
		t.Fatal("duplicate changed pending password")
	}
	// A genuinely retained credential plus verified person record enables another tenant.
	if e = v.Retain(ctx, app.CNIC, app.Tenant, app.ID, vault.Secret{Password: first}); e != nil {
		t.Fatal(e)
	}
	if e = m.Prove(ctx, app); e != nil {
		t.Fatal(e)
	}
	second := createApp(t, h, "other")
	hand = do(t, h, "POST", "/v1/kyc/applications/"+second.ID+"/handoff", `{}`, "good", "s3cret")
	if hand.Code != 404 {
		t.Fatal("cross tenant handoff")
	}
	m.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	hand = do(t, h, "POST", "/v1/kyc/applications/"+second.ID+"/handoff", `{}`, "other", "s3cret")
	if hand.Code != 201 {
		t.Fatal("new tenant handoff denied")
	}
	json.Unmarshal(hand.Body.Bytes(), &link)
	token = strings.Split(link.URL, "#")[1]
	cookie = nil
	rec = call("exchange", `{"token":"`+token+`"}`, "https://kyc.example.test")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	cookie = rec.Result().Cookies()[0]
	if rec = call("reuse", `{}`, "https://kyc.example.test"); rec.Code != 403 {
		t.Fatal("new tenant reused before OTP")
	}
	// The mobile pyPSX holds must match too (owner, 2026-10-29).
	if rec = call("email", `{"cnic":"`+app.CNIC+`","path":"returning","email":"owner@example.test","mobile":"03111111111"}`, "https://kyc.example.test"); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2428") {
		t.Fatal("a different mobile was not refused", rec.Code)
	}
	rec = call("email", `{"cnic":"`+app.CNIC+`","path":"returning","email":"owner@example.test","mobile":"+923000000000"}`, "https://kyc.example.test")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	rec = call("verify", `{"code":"`+mail.code+`","consent":true}`, "https://kyc.example.test")
	if rec.Code != 200 {
		t.Fatal("new tenant OTP failed", rec.Code)
	}
	rec = call("reuse", `{"application_id":"`+app.ID+`"}`, "https://kyc.example.test")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), first) {
		t.Fatal("verified reuse failed or leaked password", rec.Code)
	}
	linked, e := st.GetApplication(ctx, "t2", second.ID)
	if e != nil || linked.CredentialLinkedAt == nil {
		t.Fatal("grant linked wrong tenant")
	}
	// No network or CDC mutation occurs in this test.
}
func TestManagedBrokerCatalogueAndChoice(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	base, _ := custody.BrokerList(ctx, st)
	b := custody.Broker{Broker: base[0].Broker, Enabled: true, Reason: "Add synthetic test broker"}
	b.Code = "12345"
	b.Name = "Synthetic test broker"
	b.IntermediaryID = "TESTINTERMEDIARY"
	if e := custody.SaveBroker(ctx, st, b); e != nil {
		t.Fatal(e)
	}
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	if rec.Code != 422 {
		t.Fatal("missing broker choice")
	}
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","broker_code":"12345"}`, "good", "s3cret")
	if rec.Code != 201 {
		t.Fatal(rec.Code)
	}
	b.Enabled = false
	if e := custody.SaveBroker(ctx, st, b); e != nil {
		t.Fatal(e)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000012","broker_code":"12345"}`, "good", "s3cret")
	if rec.Code != 422 {
		t.Fatal("disabled broker accepted")
	}
	_ = time.Second
}

type brokerTestMinter struct{}

func (brokerTestMinter) MintKey(context.Context, string, string, string, []string) (string, string, error) {
	return "", "", nil
}
func TestInternalBrokerWriteRequiresServiceToken(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("internal-test", brokerTestMinter{}).Router()
	body := `{"code":"12345","name":"Synthetic broker","intermediary_id":"TESTINTERMEDIARY","enabled":true,"reason":"Verified synthetic broker binding"}`
	for _, token := range []string{"", "wrong", "internal-test"} {
		req := httptest.NewRequest("POST", "/v1/internal/kyc/brokers", strings.NewReader(body))
		req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := 401
		if token == "internal-test" {
			want = 200
		}
		if rec.Code != want {
			t.Fatal("internal broker authorization", rec.Code)
		}
	}
}
