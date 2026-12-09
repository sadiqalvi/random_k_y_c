package steps

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

type fakeClient struct {
	res   HubResult
	err   error
	calls int
}

func (f *fakeClient) LoginAndReadHub(context.Context, string, string) (HubResult, error) {
	f.calls++
	return f.res, f.err
}

func seedApp(t *testing.T, m *store.Memory) store.Job {
	t.Helper()
	a, _ := m.CreateApplication(context.Background(), store.Application{Tenant: "t1", CNIC: "4210100000011"})
	return store.Job{ApplicationID: a.ID, Tenant: "t1", Step: "refresh_hub", Payload: []byte(`{"password":"pw"}`)}
}

func isTerminal(err error) bool {
	var te *worker.TerminalError
	return errors.As(err, &te)
}

func TestRefreshHub_Success(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	client := &fakeClient{res: HubResult{OK: true, Sections: []cgp.HubSection{
		{Label: "Identity Verification", Route: "profile-validation", Disabled: false},
		{Label: "Personal Information", Route: "personal-info", Disabled: true},
	}}}
	if err := RefreshHub(client, m)(context.Background(), job); err != nil {
		t.Fatalf("want success, got %v", err)
	}
	app, _ := m.GetApplication(context.Background(), "t1", job.ApplicationID)
	if app.CurrentPage != "profile-validation" {
		t.Fatalf("current_page = %q, want profile-validation (first enabled)", app.CurrentPage)
	}
}

func TestRefreshHub_LoginFailedIsTerminal(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	client := &fakeClient{res: HubResult{OK: false}}
	err := RefreshHub(client, m)(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("bad-credentials must be terminal, got %v", err)
	}
}

func TestRefreshHub_TransientRetryable(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	client := &fakeClient{err: errors.New("net::ERR_NAME_NOT_RESOLVED")}
	err := RefreshHub(client, m)(context.Background(), job)
	if err == nil || isTerminal(err) {
		t.Fatalf("transient error must be retryable (non-terminal), got %v", err)
	}
}

func TestRefreshHub_MissingPassword(t *testing.T) {
	m := store.NewMemory()
	a, _ := m.CreateApplication(context.Background(), store.Application{Tenant: "t1", CNIC: "4210100000011"})
	job := store.Job{ApplicationID: a.ID, Tenant: "t1", Step: "refresh_hub", Payload: []byte(`{}`)}
	if err := RefreshHub(&fakeClient{}, m)(context.Background(), job); !isTerminal(err) {
		t.Fatalf("missing password must be terminal, got %v", err)
	}
}

func TestBiometric_RefusedWhenNotPending(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m) // app starts IN_PROGRESS, not BIOMETRIC_PENDING
	client := &fakeClient{res: HubResult{OK: true}}
	err := Biometric(client, m, ledger.MaxScansPerDay)(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("scan on a non-BIOMETRIC_PENDING app must be terminal, got %v", err)
	}
	if client.calls != 0 {
		t.Fatal("no browser work should happen when the throttle refuses")
	}
}

func TestBiometric_AllowedConsumesAttempt(t *testing.T) {
	ctx := context.Background()
	m := store.NewMemory()
	job := seedApp(t, m)
	// Move the app into BIOMETRIC_PENDING (legal from IN_PROGRESS).
	if ok, _ := m.TransitionStatus(ctx, "t1", job.ApplicationID, ledger.BiometricPending); !ok {
		t.Fatal("IN_PROGRESS -> BIOMETRIC_PENDING should be legal")
	}
	client := &fakeClient{res: HubResult{OK: true}}
	if err := Biometric(client, m, ledger.MaxScansPerDay)(ctx, job); err != nil {
		t.Fatalf("allowed scan should succeed, got %v", err)
	}
	// Increment-before-boot: the attempt was consumed.
	row, _ := m.GetLedgerRow(ctx, "t1", job.ApplicationID)
	if row.ScansTodayCount != 1 {
		t.Fatalf("scans_today_count = %d, want 1 (attempt consumed)", row.ScansTodayCount)
	}
	if client.calls != 1 {
		t.Fatalf("client called %d times, want 1", client.calls)
	}
}

func TestBrowserClient_RateLimitBlocksBeforePool(t *testing.T) {
	lim := ratelimit.NewMemory()
	// Pre-drain the per-account bucket so the client's Acquire is refused.
	drain := ratelimit.Bucket{Key: "acct:A", RatePerMin: 1, Burst: 1}
	if d, _ := lim.Acquire(context.Background(), drain); !d.Allowed {
		t.Fatal("setup: first token should be allowed")
	}

	// Nil Pool: if the limiter check did NOT short-circuit, Pool.Acquire would
	// panic — so reaching a clean RateLimitError proves the throttle runs first.
	c := &BrowserClient{
		Limiter:          lim,
		AccessAccount:    "A",
		PerAccountPerMin: 1,
	}
	_, err := c.LoginAndReadHub(context.Background(), "42101", "pw")
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("want *RateLimitError, got %v", err)
	}
	if rle.Scope != "acct:A" {
		t.Fatalf("scope = %q, want acct:A", rle.Scope)
	}
	// A RateLimitError must be retryable, not terminal (worker would re-queue).
	var te *worker.TerminalError
	if errors.As(err, &te) {
		t.Fatal("rate-limit error must not be terminal")
	}
}

// --- identity handler ------------------------------------------------------

type fakeIDSession struct {
	pages     map[string]string
	submits   []cgp.SubmitSpec
	submitErr error
	uploads   []cgp.UploadSpec
	buttons   []cgp.Button
	redirect  string // echoed on Submit (e.g. the declaration's congratulation URL)
	// bioPending makes the default page-50 render say the biometric is not verified.
	bioPending bool
	// noBankName: CDC's bank lookup gives no bank name for the IBAN (H38).
	noBankName bool
	// ibanAfter, when set, is the page-50 render once the IBAN press
	// (Proceed_RAAST_Verification) went out (known-issues #453).
	ibanAfter string
	// page50, when set, is served for every page-50 URL not in pages.
	page50 string
	// bioNextStep / bioNextErr answer Proceed_Biometric (step 1's Next): the sub-step CDC's
	// redirect names (f?p form, as CDC sends it), or an error. page50After, when
	// set, is the page-50 render once a Proceed_Biometric went out.
	bioNextStep string
	bioNextErr  error
	page50After string
	bioNexts    int
	// bioNextSuccess, when set, is CDC's success message on Proceed_Biometric with
	// a redirect back to the page that names no sub-step (live 2026-11-13:
	// "CNIC Verified Successfully" to /profile-validation).
	bioNextSuccess string
	// mobileAfter, when set, is the page-50 render once "Verify Mobile Number"
	// (Proceed_Mobile_Verification) went out; mobileVerifies counts those presses.
	mobileAfter    string
	mobileVerifies int
	// mobileVerifyErr, when set, is CDC's answer to "Verify Mobile Number".
	mobileVerifyErr error
	// numberAfter, when set, is the page-50 render once the number was submitted
	// (a ChangeOnly step: CDC's own change handler and page submit).
	numberAfter   string
	numberSubmits int
	// schema, when set, answers ReadPageSchema for a URL; schemaReads counts them.
	schema      func(url string) []cgp.PageSchemaItem
	schemaReads int
}

// page50Verified / page50BioPending are page-50 renders as CDC serves them: the
// biometric flag is on every sub-step.
const (
	page50Verified   = `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">`
	page50BioPending = `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="N">` +
		`<input type="hidden" id="P50_NADRA_VERIFIED_VAL" value="Not Verified">`
)

// Get serves pages[url]; any other page-50 URL gets a page-50 render with the
// biometric flag (verified unless bioPending), as a logged-in session would.
func (f *fakeIDSession) Get(_ context.Context, url string) (string, error) {
	if p, ok := f.pages[url]; ok {
		return p, nil
	}
	if strings.Contains(url, cgp.IdentityPage) {
		if f.ibanAfter != "" {
			for _, s := range f.submits {
				if s.Request == "Proceed_RAAST_Verification" {
					return f.ibanAfter, nil
				}
			}
		}
		if f.numberAfter != "" && f.numberSubmits > 0 && f.mobileVerifies == 0 {
			return f.numberAfter, nil
		}
		if f.mobileAfter != "" && f.mobileVerifies > 0 {
			return f.mobileAfter, nil
		}
		if f.page50After != "" && f.bioNexts > 0 {
			return f.page50After, nil
		}
		if f.page50 != "" {
			return f.page50, nil
		}
		if f.bioPending {
			return page50BioPending, nil
		}
		return page50Verified, nil
	}
	return "", nil
}
func (f *fakeIDSession) Submit(_ context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	f.submits = append(f.submits, spec)
	if spec.ChangeOnly {
		f.numberSubmits++
		return cgp.SubmitResult{OK: true}, nil
	}
	if spec.Request == "Proceed_Mobile_Verification" {
		f.mobileVerifies++
		if f.mobileVerifyErr != nil {
			return cgp.SubmitResult{}, f.mobileVerifyErr
		}
	}
	if spec.Request == "Proceed_Biometric" {
		f.bioNexts++
		if f.bioNextErr != nil {
			return cgp.SubmitResult{}, f.bioNextErr
		}
		if f.bioNextStep != "" {
			return cgp.SubmitResult{OK: true, NextQuery: map[string]string{},
				Redirect: "https://www.asaanconnect.com/cdc/f?p=101:50:INST::NO::p50_uin,p50_current_step:4210100000011," + f.bioNextStep}, nil
		}
		if f.bioNextSuccess != "" {
			return cgp.SubmitResult{OK: true, NextQuery: map[string]string{}, SuccessMessage: f.bioNextSuccess,
				Redirect: "https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/profile-validation"}, nil
		}
	}
	return cgp.SubmitResult{OK: true, Redirect: f.redirect, NextQuery: map[string]string{}}, f.submitErr
}
func (f *fakeIDSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	if f.noBankName {
		return "", nil
	}
	return "STANDARD CHARTERED BANK", nil
}
func (f *fakeIDSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeIDSession) ReadPageSchema(_ context.Context, url, _ string, _ map[string]string) ([]cgp.PageSchemaItem, error) {
	f.schemaReads++
	if f.schema != nil {
		return f.schema(url), nil
	}
	return nil, nil
}
func (f *fakeIDSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*cgp.PagePrompt, error) {
	return nil, nil
}
func (f *fakeIDSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]cgp.DomDiagnostic, error) {
	return nil, nil
}

// DocumentSession methods so fakeIDSession can drive the documents handler too.
func (f *fakeIDSession) GetBytes(context.Context, string) ([]byte, string, error) {
	return []byte("jpegbytes"), "image/jpeg", nil
}
func (f *fakeIDSession) Upload(_ context.Context, _ string, spec cgp.UploadSpec) (cgp.SubmitResult, error) {
	f.uploads = append(f.uploads, spec)
	return cgp.SubmitResult{OK: true}, f.submitErr
}
func (f *fakeIDSession) ReadButtons(context.Context, string) ([]cgp.Button, error) {
	return f.buttons, nil
}

type fakeProvider struct {
	sess     cgp.IdentitySession
	openErr  error
	opened   int
	released int
}

func (p *fakeProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	if p.openErr != nil {
		return nil, func() {}, p.openErr
	}
	p.opened++
	return p.sess, func() { p.released++ }, nil
}

func idJob(payload string) store.Job {
	return store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(payload)}
}

func newIDStore(t *testing.T) store.Store {
	t.Helper()
	st := store.NewMemory()
	if _, err := st.CreateApplication(context.Background(), store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// fakeWarmProvider implements WarmSessionProvider: it hands out sessions in order
// on successive GetOrOpen calls, so a test can simulate a warm session that turns
// out dead (first) and recovers after a fresh login (second). It also satisfies
// IdentitySessionProvider (Open) so it can be passed to Identity.
type fakeWarmProvider struct {
	sessions []cgp.IdentitySession
	instance string
	getCalls int
	closed   int
}

func (p *fakeWarmProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return p.next(), func() {}, nil
}

func (p *fakeWarmProvider) GetOrOpen(context.Context, string, string) (cgp.IdentitySession, string, func(), error) {
	return p.next(), p.instance, func() {}, nil
}

func (p *fakeWarmProvider) CloseWindow(string) { p.closed++ }

func (p *fakeWarmProvider) next() cgp.IdentitySession {
	i := p.getCalls
	p.getCalls++
	if i < len(p.sessions) {
		return p.sessions[i]
	}
	return p.sessions[len(p.sessions)-1]
}

func idJobIn(t *testing.T, st store.Store, payload string) store.Job {
	t.Helper()
	j, err := st.EnqueueJob(context.Background(), store.Job{
		Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestIdentity_WarmRecoversOnDeadSession(t *testing.T) {
	st := newIDStore(t)
	dead := &fakeIDSession{submitErr: &cgp.SessionExpiredError{}} // warm session expired
	live := &fakeIDSession{}                                      // fresh login after recovery
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{dead, live}, instance: "INST"}
	h := Identity(prov, st)
	if err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`)); err != nil {
		t.Fatalf("warm recovery should succeed, got %v", err)
	}
	if prov.getCalls != 2 {
		t.Fatalf("expected a re-login (2 GetOrOpen), got %d", prov.getCalls)
	}
	if prov.closed != 1 {
		t.Fatalf("dead warm window must be closed once, got %d", prov.closed)
	}
	if len(live.submits) != 1 {
		t.Fatalf("the fresh session must carry the retried submit, got %+v", live.submits)
	}
}

func TestIdentity_WarmDoesNotRecoverOnValidationError(t *testing.T) {
	st := newIDStore(t)
	// A CGP validation rejection is the user's input problem — never a session
	// re-login (that would loop). It must stay terminal with no re-open.
	bad := &fakeIDSession{submitErr: cgp.NewValidationError("50", "EMAIL_OTP", []string{"invalid email"})}
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{bad}, instance: "INST"}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("validation error must be terminal, got %v", err)
	}
	if prov.getCalls != 1 || prov.closed != 0 {
		t.Fatalf("no recovery expected on validation error: getCalls=%d closed=%d", prov.getCalls, prov.closed)
	}
}

func TestIdentity_EmailSend_RecordsResult(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{&fakeIDSession{}}, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"email_send","email":"applicant@example.com"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatalf("email_send: %v", err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, "OTP sent") {
		t.Fatalf("result should record the send: %q", got.Result)
	}
	// PII must be masked in the persisted result (no full email address).
	if strings.Contains(got.Result, "applicant@example.com") {
		t.Fatalf("result leaked the full email: %q", got.Result)
	}
	if !strings.Contains(got.Result, "@example.com") {
		t.Fatalf("result should keep the domain for recognition: %q", got.Result)
	}
}

func TestIdentity_ReadState_RecordsMaskedSnapshot(t *testing.T) {
	st := newIDStore(t)
	c := cgp.IdentityContext{CNIC: "4210100000011", Instance: "INST", CurrentStep: "1"}
	// Y/N flags live on every page-50 render (Python IdentityFlow.read_state); a
	// single GET is enough for the Identity-card warm path.
	page := `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_EMAIL_ADDRESS" value="applicant@example.com">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_MOBILE_NUMBER" value="03001234567">`
	pages := map[string]string{c.URL(): page}
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{&fakeIDSession{pages: pages}}, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"read_state","instance":"INST"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatalf("read_state: %v", err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, `"next_step":"4"`) {
		t.Fatalf("snapshot should report IBAN as next step: %q", got.Result)
	}
	if !strings.Contains(got.Result, `"email":"verified"`) || !strings.Contains(got.Result, `"cnic_editable":false`) {
		t.Fatalf("snapshot missing verification flags: %q", got.Result)
	}
	if strings.Contains(got.Result, "03001234567") || strings.Contains(got.Result, "applicant@example.com") {
		t.Fatalf("snapshot leaked unmasked PII: %q", got.Result)
	}
}

func TestIdentity_IbanVerify_ClosesWarmWindowAndCompletes(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{&fakeIDSession{}}, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatalf("iban_verify: %v", err)
	}
	if prov.closed != 1 {
		t.Fatalf("warm window must be closed on identity completion, got %d", prov.closed)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "identity:complete" {
		t.Fatalf("progress = %q, want identity:complete", app.CurrentPage)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, "identity complete") {
		t.Fatalf("result should mark completion: %q", got.Result)
	}
	// Owner, 2026-10-28: NADRA's details and every form page are read right after,
	// in one visit, then the session goes offline.
	jobs, _ := st.ListJobs(context.Background(), "t1", "app1")
	queued := false
	for _, j := range jobs {
		queued = queued || (j.Step == "schema" && strings.Contains(string(j.Payload), `"sub_step":"form_pages"`) && strings.Contains(string(j.Payload), `"offline_after":true`))
	}
	if !queued {
		t.Fatal("IBAN success must queue the whole-form read that then goes offline")
	}
}

func TestIdentity_SubStepsTargetTheirOwnPage(t *testing.T) {
	// Each mutating sub-step must submit on its OWN page-50 sub-step page when the
	// client doesn't pin current_step — otherwise EMAIL_OTP fires on the biometric
	// page (no email field) and CDC never sends (the live demo bug).
	cases := []struct {
		payload string
		wantURL string
	}{
		{`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`, "p50_current_step=2"},
		{`{"password":"pw","sub_step":"email_verify","otp":"123456"}`, "p50_current_step=2"},
		{`{"password":"pw","sub_step":"sms_send","mobile":"03001234567"}`, "p50_current_step=3"},
		{`{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`, "p50_current_step=4"},
	}
	for _, tc := range cases {
		st := newIDStore(t)
		// After the number is submitted CDC draws "Generate OTP" (live 2026-11-13).
		fs := &fakeIDSession{numberAfter: page50Verified + `<button onclick="apex.submit({request:'SMS_OTP'});">Generate OTP</button>`}
		prov := &fakeProvider{sess: fs}
		if err := Identity(prov, st)(context.Background(), idJob(tc.payload)); err != nil {
			t.Fatalf("%s: %v", tc.payload, err)
		}
		if len(fs.submits) == 0 {
			t.Fatalf("%s: no submit recorded", tc.payload)
		}
		if !strings.Contains(fs.submits[0].URL, tc.wantURL) {
			t.Fatalf("%s: submit URL %q must contain %q", tc.payload, fs.submits[0].URL, tc.wantURL)
		}
	}
}

func TestIdentity_Release_ClosesWarmWindow(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{&fakeIDSession{}}, instance: "INST"}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"release"}`)
	if err := Identity(prov, st)(context.Background(), job); err != nil {
		t.Fatalf("release: %v", err)
	}
	if prov.closed != 1 {
		t.Fatalf("release must close the warm window once, got %d", prov.closed)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, "released") {
		t.Fatalf("release result: %q", got.Result)
	}
}

func TestIdentity_SmsSend_FamilyGuardIsTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"sms_send","mobile":"0300","belongs_to":"Spouse"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("family without declaration must be terminal, got %v", err)
	}
	if prov.released != 1 {
		t.Errorf("session must be released, got %d", prov.released)
	}
}

func TestIdentity_EmailSend_DeferredSubmitIsTerminal(t *testing.T) {
	st := newIDStore(t)
	// A session whose Submit returns the deferred-live sentinel.
	prov := &fakeProvider{sess: &fakeIDSession{submitErr: ErrLiveSubmitDeferred}}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"email_send","email":"a@b.com"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("deferred live submit should be terminal, got %v", err)
	}
}

func TestIdentity_BadCredentialsTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{openErr: ErrBadCredentials}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"bio_ack"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("bad credentials must be terminal, got %v", err)
	}
}

func TestIdentity_ReadStateRecordsProgress(t *testing.T) {
	st := newIDStore(t)
	c := cgp.IdentityContext{CNIC: "4210100000011", Instance: "", CurrentStep: "1"}
	// Single GET of step 1 — Y/N flags are on every render.
	pages := map[string]string{
		c.URL(): `<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
			`<input type="hidden" id="P50_PMD_VERIFIED" value="Y">`,
	}
	prov := &fakeProvider{sess: &fakeIDSession{pages: pages}}
	h := Identity(prov, st)
	if err := h(context.Background(), idJob(`{"password":"pw","sub_step":"read_state"}`)); err != nil {
		t.Fatalf("read_state: %v", err)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "identity:4" { // email+mobile verified => next is IBAN (step 4)
		t.Errorf("progress = %q, want identity:4", app.CurrentPage)
	}
}

func TestIdentity_UnknownSubStepTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Identity(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"frobnicate"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("unknown sub_step must be terminal, got %v", err)
	}
}

// --- personal handler ------------------------------------------------------

func TestPersonal_DetailsSubmits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Personal(prov, st, cgp.NewProvinceCache())
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"details","details":{"FullName":"Ada","Gender":"F"}}`))
	if err != nil {
		t.Fatalf("details: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_Personal" {
		t.Fatalf("want Next_Personal submit, got %+v", fs.submits)
	}
	if fs.submits[0].Items["P52_FULL_NAME"] != "Ada" {
		t.Errorf("full name not sent: %v", fs.submits[0].Items)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "personal:address" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestPersonal_MissingDetailsTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Personal(prov, st, nil)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"details"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing details must be terminal, got %v", err)
	}
}

func TestPersonal_AddressDeferredSubmitTerminal(t *testing.T) {
	st := newIDStore(t)
	// address submit returns the deferred-live sentinel via the fake session.
	prov := &fakeProvider{sess: &fakeIDSession{submitErr: ErrLiveSubmitDeferred}}
	h := Personal(prov, st, cgp.NewProvinceCache())
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"address","address":{"PermanentAddress":"1 Main St","PermanentCity":"0332","PermanentProvince":"02"}}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("deferred live submit should be terminal, got %v", err)
	}
}

// --- profession handler ----------------------------------------------------

func TestProfession_Submits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Profession(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","answers":{"SourceOfIncome":"P014","GrossAnnualIncome":"J09","EmployerOrBusinessName":"Acme","JobTitle":"Eng","Department":"R&D"}}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_profession" {
		t.Fatalf("want Next_profession, got %+v", fs.submits)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "profession:complete" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestProfession_EitherOrGuardTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Profession(prov, st)
	// fund-provider occupation with both other-source and fund-provider blank.
	err := h(context.Background(), idJob(`{"password":"pw","answers":{"SourceOfIncome":"P015"}}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("either/or guard must be terminal, got %v", err)
	}
}

func TestProfession_MissingAnswersTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Profession(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing answers must be terminal, got %v", err)
	}
}

// --- documents handler -----------------------------------------------------

func TestDocuments_Upload(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Documents(prov, st)
	// file_base64 = base64("img")
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"upload","dialog_url":"https://x/d?dialogCs=abc","kind":"cnic_front","file_base64":"aW1n","filename":"my cnic!.JPG"}`))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if len(fs.uploads) != 1 || fs.uploads[0].PageID != "67" {
		t.Fatalf("want cnic_front(67) upload, got %+v", fs.uploads)
	}
	if fs.uploads[0].Filename != "my cnic.jpg" {
		t.Errorf("filename not sanitised: %q", fs.uploads[0].Filename)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "documents:cnic_front:uploaded" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestDocuments_MissingDialogURLTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Documents(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"upload","kind":"cnic_front","file_base64":"aW1n"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing dialog_url must be terminal, got %v", err)
	}
}

func TestDocuments_Delete(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{buttons: []cgp.Button{
		{Label: "Back", OnClick: "apex.submit({request:'Cancel'})"},
		{Label: "Delete File", OnClick: "apex.submit({request:'Delete'})"},
	}}
	prov := &fakeProvider{sess: fs}
	h := Documents(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"delete","dialog_url":"https://x/d","page_id":"67"}`))
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].ClickLabel != "Delete File" {
		t.Fatalf("delete should click confirm, got %+v", fs.submits)
	}
}

// --- fatca handler ---------------------------------------------------------

func TestFatca_Submits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Fatca(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","answers":{"TIN":"N/A","TaxResidenceCountry":"PAK"}}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_FATCA" || fs.submits[0].PageID != "55" {
		t.Fatalf("want Next_FATCA on page 55, got %+v", fs.submits)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "fatca:complete" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestFatca_MissingAnswersTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Fatca(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing answers must be terminal, got %v", err)
	}
}

// --- sdd handler -----------------------------------------------------------

func TestSdd_Submits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Sdd(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","answers":{"IsPEP":false,"IsDualNational":false}}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Proceed_mobile" || fs.submits[0].PageID != "55" {
		t.Fatalf("want Proceed_mobile on page 55, got %+v", fs.submits)
	}
	if fs.submits[0].Items["P55_CURRENT_STEP"] != "2" {
		t.Errorf("P55_CURRENT_STEP must be 2: %v", fs.submits[0].Items)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "sdd:complete" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestSdd_MissingAnswersTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Sdd(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing answers must be terminal, got %v", err)
	}
}

// --- nominee handler -------------------------------------------------------

func TestNominee_OptedOutSubmits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Nominee(prov, st)
	// no "answers" => opted out; the sub-step is still entered and advanced past.
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit"}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Next_nominee" || fs.submits[0].PageID != "54" {
		t.Fatalf("want Next_nominee on page 54, got %+v", fs.submits)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "nominee:complete" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

// --- zakat handler ---------------------------------------------------------

func TestZakat_Submits(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Zakat(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","answers":{"Status":"5"}}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Proceed_mobile" || fs.submits[0].PageID != "54" {
		t.Fatalf("want Proceed_mobile on page 54, got %+v", fs.submits)
	}
	if fs.submits[0].Items["P54_CURRENT_STEP"] != "4" {
		t.Errorf("P54_CURRENT_STEP must be 4: %v", fs.submits[0].Items)
	}
}

func TestZakat_MissingAnswersTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Zakat(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing answers must be terminal, got %v", err)
	}
}

// --- review handler --------------------------------------------------------

func TestReview_Closes(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	prov := &fakeProvider{sess: fs}
	h := Review(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"close","dialog_url":"https://x/p90?dialogCs=abc"}`))
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "close" || fs.submits[0].PageID != "90" {
		t.Fatalf("want close on page 90, got %+v", fs.submits)
	}
}

func TestReview_MissingDialogURLTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Review(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"close"}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing dialog_url must be terminal, got %v", err)
	}
}

// --- declaration handler ---------------------------------------------------

func TestDeclaration_SubmitsOnCongratulation(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{redirect: "javascript:apex.navigation.dialog('.../congratulation?p87_check=N')"}
	prov := &fakeProvider{sess: fs}
	h := Declaration(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","dialog_url":"https://x/p86","applicant_name":"Ali","documents_confirmed":true,"declaration_accepted":true}`))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(fs.submits) != 1 || fs.submits[0].Request != "Submit" || fs.submits[0].PageID != "86" {
		t.Fatalf("want Submit on page 86, got %+v", fs.submits)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "declaration:complete" {
		t.Errorf("progress = %q", app.CurrentPage)
	}
}

func TestDeclaration_NoCongratulationRetries(t *testing.T) {
	// A submit that does not land on the congratulation page is a StepError, which
	// classify() maps to terminal — never a false success.
	st := newIDStore(t)
	fs := &fakeIDSession{redirect: "/some/other/page"}
	prov := &fakeProvider{sess: fs}
	h := Declaration(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","dialog_url":"https://x/p86","applicant_name":"Ali","documents_confirmed":true,"declaration_accepted":true}`))
	if err == nil {
		t.Fatal("a non-congratulation redirect must not be reported as success")
	}
}

func TestDeclaration_MissingDialogURLTerminal(t *testing.T) {
	st := newIDStore(t)
	prov := &fakeProvider{sess: &fakeIDSession{}}
	h := Declaration(prov, st)
	err := h(context.Background(), idJob(`{"password":"pw","sub_step":"submit","applicant_name":"Ali","documents_confirmed":true,"declaration_accepted":true}`))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("missing dialog_url must be terminal, got %v", err)
	}
}

// --- classify() taxonomy (Python errors.py parity) --------------------------

func TestClassify_ValidationIsTerminal(t *testing.T) {
	err := classify(cgp.NewValidationError("52", "Next_Personal", []string{"Full Name is required"}))
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("a CGP validation rejection must be terminal, got %v", err)
	}
}

func TestClassify_ProtectedItemIsTerminal(t *testing.T) {
	err := classify(&cgp.ProtectedItemError{Item: "P50_BELONG_TO"})
	var te *worker.TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("a protected-item rejection must be terminal, got %v", err)
	}
}

func TestClassify_TransientCgpConditionsRetry(t *testing.T) {
	for _, e := range []error{
		&cgp.ChallengeError{Msg: "cf"},
		&cgp.UnavailableError{},
		&cgp.SessionExpiredError{},
	} {
		out := classify(e)
		var te *worker.TerminalError
		if errors.As(out, &te) {
			t.Errorf("%T must be retryable, got terminal", e)
		}
		if out == nil {
			t.Errorf("%T must remain a (retryable) error, got nil", e)
		}
	}
}
