package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// stubAuth: "good"/"s3cret" => tenant t1 with all scopes; a read-only key; else 401.
type stubAuth struct{}

func (stubAuth) Authenticate(keyID, secret string) (Principal, error) {
	switch {
	case keyID == "good" && secret == "s3cret":
		return Principal{Tenant: "t1", Scopes: []string{"kyc:write", "kyc:read", "kyc:admin"}}, nil
	case keyID == "readonly" && secret == "s3cret":
		return Principal{Tenant: "t1", Scopes: []string{"kyc:read"}}, nil
	case keyID == "other" && secret == "s3cret":
		return Principal{Tenant: "t2", Scopes: []string{"kyc:write", "kyc:read", "kyc:admin"}}, nil
	}
	return Principal{}, ErrUnauthorized
}

func newTestServer() http.Handler {
	return New(store.NewMemory(), stubAuth{}).Router()
}

func do(t *testing.T, h http.Handler, method, path, body, keyID, secret string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if keyID != "" {
		req.Header.Set("PYPSX-ORG-API-KEY-ID", keyID)
		req.Header.Set("PYPSX-ORG-API-SECRET-KEY", secret)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthz(t *testing.T) {
	if rec := do(t, newTestServer(), "GET", "/healthz", "", "", ""); rec.Code != 200 {
		t.Fatalf("healthz = %d", rec.Code)
	}
}

func TestAuth_MissingCreds(t *testing.T) {
	rec := do(t, newTestServer(), "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}

func TestCreateAndGetApplication(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000001-1"}`, "good", "s3cret")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d body=%s", rec.Code, rec.Body.String())
	}
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	if app.ID == "" || app.CNIC != "4210100000011" || app.Status != "IN_PROGRESS" {
		t.Fatalf("unexpected app: %+v", app)
	}
	// Get it back.
	rec = do(t, h, "GET", "/v1/kyc/applications/"+app.ID, "", "good", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("get = %d", rec.Code)
	}
}

func TestCreate_BadCNIC(t *testing.T) {
	rec := do(t, newTestServer(), "POST", "/v1/kyc/applications", `{"cnic":"123"}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d", rec.Code)
	}
}

func TestScope_ReadonlyCannotWrite(t *testing.T) {
	rec := do(t, newTestServer(), "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "readonly", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", rec.Code)
	}
}

func TestTenantIsolation(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	// Tenant t2 must NOT see t1's application (404 across tenants).
	rec = do(t, h, "GET", "/v1/kyc/applications/"+app.ID, "", "other", "s3cret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant get: want 404, got %d", rec.Code)
	}
}

func TestEnqueueStep_WriteBeforeExecute(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity", `{"foo":"bar"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("enqueue = %d body=%s", rec.Code, rec.Body.String())
	}
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	if er.JobID == "" || er.Step != "identity" || er.Status != store.JobPending {
		t.Fatalf("unexpected enqueue resp: %+v", er)
	}

	// Admin view shows the application + the enqueued job.
	rec = do(t, h, "GET", "/v1/admin/kyc/applications/"+app.ID, "", "good", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"identity"`) {
		t.Fatalf("admin get = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEnqueueStep_UnknownStep(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/invalid_step_name", `{}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for unknown step, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminList(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	rec := do(t, h, "GET", "/v1/admin/kyc/applications?limit=10", "", "good", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("admin list = %d", rec.Code)
	}
	var out struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Total != 1 {
		t.Fatalf("want total 1, got %d", out.Total)
	}
}

// --- step "checker": job status polling -------------------------------------

// newTestServerWithStore returns the router plus the backing store so a test can
// drive a job to COMPLETED/FAILED the way the worker would.
func newTestServerWithStore() (http.Handler, store.Store) {
	st := store.NewMemory()
	return New(st, stubAuth{}).Router(), st
}

func seedAppAndJob(t *testing.T, h http.Handler) (appID, jobID string) {
	t.Helper()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity", `{"sub_step":"email_send"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("enqueue = %d body=%s", rec.Code, rec.Body.String())
	}
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	return app.ID, er.JobID
}

func TestGetJob_PendingThenCompleted(t *testing.T) {
	h, st := newTestServerWithStore()
	appID, jobID := seedAppAndJob(t, h)

	// Freshly enqueued: PENDING, not done.
	rec := do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs/"+jobID, "", "readonly", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("get job = %d body=%s", rec.Code, rec.Body.String())
	}
	var js jobStatusResp
	_ = json.Unmarshal(rec.Body.Bytes(), &js)
	if js.Status != store.JobPending || js.Done || js.Succeeded {
		t.Fatalf("pending job: %+v", js)
	}

	// Worker records a success detail, then completes it.
	ctx := context.Background()
	if err := st.SetJobResult(ctx, jobID, `{"ok":true,"sub_step":"email_send","detail":"email OTP sent to ap***t@example.com"}`); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, jobID); err != nil {
		t.Fatal(err)
	}

	rec = do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs/"+jobID, "", "readonly", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &js)
	if !js.Done || !js.Succeeded || js.Status != store.JobCompleted {
		t.Fatalf("completed job not reflected: %+v", js)
	}
	// Result must pass through as JSON (not a quoted string) and CompleteJob must
	// have preserved the earlier SetJobResult.
	var res struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(js.Result, &res); err != nil {
		t.Fatalf("result not JSON: %s (%v)", string(js.Result), err)
	}
	if !res.OK || !strings.Contains(res.Detail, "OTP sent") {
		t.Fatalf("result detail = %+v", res)
	}
}

func TestGetJob_FailedSurfacesError(t *testing.T) {
	h, st := newTestServerWithStore()
	appID, jobID := seedAppAndJob(t, h)
	if err := st.FailJob(context.Background(), jobID, "cgp validation 50/EMAIL_OTP: invalid email", true, 0); err != nil {
		t.Fatal(err)
	}
	rec := do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs/"+jobID, "", "readonly", "s3cret")
	var js jobStatusResp
	_ = json.Unmarshal(rec.Body.Bytes(), &js)
	if !js.Done || js.Succeeded || js.Status != store.JobFailed {
		t.Fatalf("failed job: %+v", js)
	}
	if !strings.Contains(js.Error, "invalid email") {
		t.Fatalf("error not surfaced: %q", js.Error)
	}
}

func TestGetJob_NotFoundAndCrossTenant(t *testing.T) {
	h, _ := newTestServerWithStore()
	appID, jobID := seedAppAndJob(t, h)

	// Unknown job id.
	if rec := do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs/deadbeef", "", "readonly", "s3cret"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job: want 404, got %d", rec.Code)
	}
	// Another tenant must not read t1's job.
	if rec := do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs/"+jobID, "", "other", "s3cret"); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant job: want 404, got %d", rec.Code)
	}
}

func TestListJobsForPartner(t *testing.T) {
	h, _ := newTestServerWithStore()
	appID, jobID := seedAppAndJob(t, h)
	rec := do(t, h, "GET", "/v1/kyc/applications/"+appID+"/jobs", "", "readonly", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("list jobs = %d", rec.Code)
	}
	var out struct {
		Jobs []jobStatusResp `json:"jobs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Jobs) != 1 || out.Jobs[0].JobID != jobID {
		t.Fatalf("want the one enqueued job, got %+v", out.Jobs)
	}
}

// fakeMinter returns a deterministic key pair and records the call.
type fakeMinter struct{ lastPartner, lastEnv string }

func (m *fakeMinter) MintKey(_ context.Context, partnerID, environment, _ string, _ []string) (string, string, error) {
	m.lastPartner, m.lastEnv = partnerID, environment
	return "KYC_TEST", "secret-shown-once", nil
}

func TestMintKey_InternalToken(t *testing.T) {
	fm := &fakeMinter{}
	h := New(store.NewMemory(), stubAuth{}).WithKeyMinting("s3rv1ce", fm).Router()

	// no token -> 401
	req := httptest.NewRequest("POST", "/v1/internal/kyc/keys", strings.NewReader(`{"partner_id":"p1"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: want 401, got %d", rec.Code)
	}

	// valid token -> 201 with the one-time secret
	req = httptest.NewRequest("POST", "/v1/internal/kyc/keys", strings.NewReader(`{"partner_id":"p1","environment":"live"}`))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "secret-shown-once") || !strings.Contains(rec.Body.String(), "KYC_TEST") {
		t.Fatalf("missing minted creds: %s", rec.Body.String())
	}
	if fm.lastPartner != "p1" || fm.lastEnv != "live" {
		t.Fatalf("minter got partner=%q env=%q", fm.lastPartner, fm.lastEnv)
	}
}

// boundMinter also makes keys tied to a trading key, as auth's minter does.
type boundMinter struct {
	fakeMinter
	bound []KeyBinding
}

func (m *boundMinter) MintBoundKey(_ context.Context, partnerID, environment, _ string, _ []string, b KeyBinding) (string, string, error) {
	m.lastPartner, m.lastEnv = partnerID, environment
	m.bound = append(m.bound, b)
	return "KYC_TEST", "secret-shown-once", nil
}

// Owner H3 (2026-12-02): no new own-app key; a hosted key bound to a trading key is still made.
func TestMintKey_OwnAppKeysFrozen(t *testing.T) {
	for _, c := range []struct {
		name, env, body string
		code, minted    int
	}{
		{"own app, whole request", "", `{"partner_id":"p1","partner_ui":true,"trading_key_id":"k1","broker_code":"00208"}`, 403, 0},
		{"own app, nothing else", "", `{"partner_id":"p1","partner_ui":true}`, 403, 0},
		{"own app, other value of the switch", "true", `{"partner_id":"p1","partner_ui":true,"trading_key_id":"k1","broker_code":"00208"}`, 403, 0},
		{"hosted, bound", "", `{"partner_id":"p1","partner_ui":false,"trading_key_id":"k1","broker_code":"00208"}`, 201, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("KYC_OWN_APP_KEYS", c.env)
			m := &boundMinter{}
			h := New(store.NewMemory(), stubAuth{}).WithKeyMinting("s3rv1ce", m).Router()
			req := httptest.NewRequest("POST", "/v1/internal/kyc/keys", strings.NewReader(c.body))
			req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.code || len(m.bound) != c.minted {
				t.Fatalf("%d (want %d), minted %d (want %d): %s", rec.Code, c.code, len(m.bound), c.minted, rec.Body.String())
			}
			if c.code == 403 {
				var b struct{ Code, State string }
				_ = json.Unmarshal(rec.Body.Bytes(), &b)
				if b.Code != "PYPSX-2430" || b.State != "own_app_keys_closed" || strings.Contains(rec.Body.String(), "secret") {
					t.Fatalf("refusal: %s", rec.Body.String())
				}
			}
		})
	}
}

// The rehearsal's switch (KYC_OWN_APP_KEYS=on) reopened own-app keys for journeys 10 to 11.
// Since Step 2b (2026-12-08) the mode is gone and the switch is not read: still refused.
func TestMintKey_OwnAppKeysRehearsalSwitch(t *testing.T) {
	t.Setenv("KYC_OWN_APP_KEYS", "on")
	m := &boundMinter{}
	h := New(store.NewMemory(), stubAuth{}).WithKeyMinting("s3rv1ce", m).Router()
	req := httptest.NewRequest("POST", "/v1/internal/kyc/keys", strings.NewReader(`{"partner_id":"p1","partner_ui":true}`))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(m.bound) != 0 || !strings.Contains(rec.Body.String(), "own_app_keys_closed") {
		t.Fatalf("want 403 own_app_keys_closed, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMintKey_DisabledWhenNoToken(t *testing.T) {
	h := newTestServer() // no WithKeyMinting
	req := httptest.NewRequest("POST", "/v1/internal/kyc/keys", strings.NewReader(`{"partner_id":"p1"}`))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "anything")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("route should be unregistered (404), got %d", rec.Code)
	}
}

// --- credential vault routes ------------------------------------------------

type fakeStasher struct {
	stashed  map[string]string // appID -> password
	purged   map[string]bool
	failNext bool
}

func newFakeStasher() *fakeStasher {
	return &fakeStasher{stashed: map[string]string{}, purged: map[string]bool{}}
}

func (f *fakeStasher) StashCredential(_ context.Context, _, appID, password, _ string) error {
	if f.failNext {
		return errContext
	}
	f.stashed[appID] = password
	return nil
}
func (f *fakeStasher) PurgeCredential(_ context.Context, _, appID string) error {
	f.purged[appID] = true
	return nil
}

var errContext = context.Canceled // any non-nil error

func newVaultServer(fs CredentialStasher) (http.Handler, store.Store) {
	st := store.NewMemory()
	return New(st, stubAuth{}).WithCredentialVault(fs).Router(), st
}

func TestPutCredential_Parks(t *testing.T) {
	fs := newFakeStasher()
	h, _ := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/credentials", `{"password":"cgp-pw"}`, "good", "s3cret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("put credential = %d body=%s", rec.Code, rec.Body.String())
	}
	if fs.stashed[app.ID] != "cgp-pw" {
		t.Fatalf("password not stashed: %v", fs.stashed)
	}
}

func TestPutCredential_RequiresPassword(t *testing.T) {
	fs := newFakeStasher()
	h, _ := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	rec = do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/credentials", `{}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d", rec.Code)
	}
}

func TestDeleteCredential_Purges(t *testing.T) {
	fs := newFakeStasher()
	h, _ := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	rec = do(t, h, "DELETE", "/v1/kyc/applications/"+app.ID+"/credentials", "", "good", "s3cret")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete credential = %d", rec.Code)
	}
	if !fs.purged[app.ID] {
		t.Fatal("credential not purged")
	}
}

func TestCredentialRoutes_DisabledWhenNoVault(t *testing.T) {
	h := newTestServer() // no WithCredentialVault
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	rec = do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/credentials", `{"password":"x"}`, "good", "s3cret")
	if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
		t.Fatalf("route should be unregistered, got %d", rec.Code)
	}
}

func TestPutCredential_CrossTenant404(t *testing.T) {
	fs := newFakeStasher()
	h, _ := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	// tenant "other" must not park a credential on t1's application.
	rec = do(t, h, "PUT", "/v1/kyc/applications/"+app.ID+"/credentials", `{"password":"x"}`, "other", "s3cret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant put: want 404, got %d", rec.Code)
	}
}

// --- Wave 3 portal-read routes ------------------------------------------------

func TestPortalReads_ResumeEnqueue(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/resume", `{"password":"pw"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resume enqueue = %d body=%s", rec.Code, rec.Body.String())
	}
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	if er.JobID == "" || er.Step != "resume" || er.Status != store.JobPending {
		t.Fatalf("unexpected: %+v", er)
	}
}

func TestPortalReads_Resume_AuthAndTenant(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/resume", `{}`, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/resume", `{}`, "readonly", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403 for read-only, got %d", rec.Code)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/resume", `{}`, "other", "s3cret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant: want 404, got %d", rec.Code)
	}
}

func TestPortalReads_SchemaAndDocumentsEnqueue(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/schema", `{"password":"pw","sub_step":"nadra"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("schema = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/documents", `{"password":"pw"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("documents list = %d", rec.Code)
	}
	var er enqueueResp
	_ = json.Unmarshal(rec.Body.Bytes(), &er)
	if er.Step != "documents" {
		t.Fatalf("step=%q", er.Step)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/documents/cnic_front/view", `{"password":"pw"}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("view = %d", rec.Code)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/documents/nope/view", `{}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown kind want 422, got %d", rec.Code)
	}
}

func TestPortalReads_StaticReference(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "GET", "/v1/kyc/field-rules?account_type=ASN", "", "readonly", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("field-rules = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"account_type":"ASN"`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
	rec = do(t, h, "GET", "/v1/kyc/doc-rules?account_type=ASN", "", "readonly", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "occupation_groups") {
		t.Fatalf("doc-rules = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "GET", "/v1/kyc/declarations", "", "readonly", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "source_of_income") {
		t.Fatalf("declarations = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "GET", "/v1/kyc/field-rules", "", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}
