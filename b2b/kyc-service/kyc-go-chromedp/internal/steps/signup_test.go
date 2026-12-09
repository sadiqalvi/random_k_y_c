package steps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type fakeSignupSession struct {
	submits      []cgp.SubmitSpec
	results      []cgp.SubmitResult
	errs         []error
	idx          int
	prepared     int
	beforeSubmit func(int)
}

func (f *fakeSignupSession) PrepareSignupIdentity(context.Context, cgp.SignupContext) error {
	f.prepared++
	return nil
}

func (f *fakeSignupSession) Get(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (f *fakeSignupSession) Submit(_ context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	if f.beforeSubmit != nil {
		f.beforeSubmit(len(f.submits))
	}
	f.submits = append(f.submits, spec)
	if f.idx < len(f.errs) && f.errs[f.idx] != nil {
		err := f.errs[f.idx]
		f.idx++
		return cgp.SubmitResult{}, err
	}
	var res cgp.SubmitResult
	if f.idx < len(f.results) {
		res = f.results[f.idx]
	}
	f.idx++
	return res, nil
}

func (f *fakeSignupSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}

func (f *fakeSignupSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeSignupSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	return nil, nil
}
func (f *fakeSignupSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*cgp.PagePrompt, error) {
	return nil, nil
}
func (f *fakeSignupSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]cgp.DomDiagnostic, error) {
	return nil, nil
}

type fakeSignupProvider struct {
	windows map[string]*SignupWindow
	closed  []string
	sess    *fakeSignupSession
}

func newFakeSignupProvider(sess *fakeSignupSession) *fakeSignupProvider {
	return &fakeSignupProvider{
		windows: make(map[string]*SignupWindow),
		sess:    sess,
	}
}

func (p *fakeSignupProvider) Begin(_ context.Context, cnic, intermediary string) (*SignupWindow, error) {
	ctx, cancel := context.WithCancel(context.Background())
	win := &SignupWindow{
		Session:  p.sess,
		Release:  cancel,
		CNIC:     cnic,
		ctx:      ctx,
		lastUsed: time.Now(),
	}
	p.windows[cnic] = win
	return win, nil
}

func (p *fakeSignupProvider) Current(cnic string) (*SignupWindow, bool) {
	w, ok := p.windows[cnic]
	return w, ok
}

func (p *fakeSignupProvider) Close(cnic string) {
	p.closed = append(p.closed, cnic)
	if w, ok := p.windows[cnic]; ok {
		delete(p.windows, cnic)
		w.Close()
	}
}

func TestSignup_MissingSubStepIsTerminal(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	job.Payload = []byte(`{}`)

	prov := newFakeSignupProvider(&fakeSignupSession{})
	err := Signup(prov, m, "A5YQC6H0LH1IW")(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("expected terminal error for missing sub_step, got %v", err)
	}
}

func TestSignup_Start_InvalidPasswordIsTerminalBeforeBrowser(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	job.Payload = []byte(`{"sub_step":"start","email":"test@example.com","mobile":"03001234567","password":"weak"}`)

	prov := newFakeSignupProvider(&fakeSignupSession{})
	err := Signup(prov, m, "A5YQC6H0LH1IW")(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("expected terminal error for weak password, got %v", err)
	}
	if len(prov.windows) != 0 {
		t.Error("browser must NOT be opened when password validation fails")
	}
}

func TestSignup_Start_UserAlreadyExistSurfacesAsTerminal(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	job.Payload = []byte(`{"sub_step":"start","email":"test@example.com","mobile":"03001234567","password":"TestPass@CDC12"}`)

	sess := &fakeSignupSession{
		results: []cgp.SubmitResult{
			{
				OK:       true,
				Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-1?notification_msg=User%20Already%20Exist",
				NextQuery: map[string]string{
					"notification_msg": "User Already Exist",
				},
			},
		},
	}
	prov := newFakeSignupProvider(sess)
	err := Signup(prov, m, "A5YQC6H0LH1IW")(context.Background(), job)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !isTerminal(err) {
		t.Fatalf("expected terminal error for User Already Exist, got %v", err)
	}
	if !strings.Contains(err.Error(), "User Already Exist") {
		t.Errorf("expected 'User Already Exist' in error, got: %q", err.Error())
	}
	// Session must be closed on rejection
	if len(prov.closed) != 1 || prov.closed[0] != SessionKey("t1", "4210100000011") {
		t.Errorf("expected session closed for CNIC, got %v", prov.closed)
	}
}

func TestSignup_Start_And_Register_HappyPath(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	job.Payload = []byte(`{"sub_step":"start","email":"new@example.com","mobile":"03001234567","password":"TestPass@CDC12"}`)

	sess := &fakeSignupSession{
		results: []cgp.SubmitResult{
			// Page 63 (CNIC) -> redirect to signup-2
			{
				OK:       true,
				Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-2?p65_user=4210100000011",
				NextQuery: map[string]string{
					"p65_user": "4210100000011",
					"session":  "SESS42",
				},
			},
			// Page 65 (Password) -> redirect to signup-3
			{
				OK:             true,
				Redirect:       "/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=4210100000011",
				SuccessMessage: "OTP has been sent to your registered Email and Mobile number",
				NextQuery: map[string]string{
					"p66_user": "4210100000011",
					"session":  "SESS42",
					"66pxid":   "PXID66",
				},
			},
			// Page 66 (Register) -> redirect to login
			{
				OK:       true,
				Redirect: "/cdc/cgp/r/centralized-gateway-portal/login",
			},
		},
	}
	prov := newFakeSignupProvider(sess)

	// Step 1: Start
	handler := Signup(prov, m, "A5YQC6H0LH1IW")
	if err := handler(context.Background(), job); err != nil {
		t.Fatalf("start failed: %v", err)
	}

	// Active session held warm
	win, ok := prov.Current(SessionKey("t1", "4210100000011"))
	if !ok {
		t.Fatal("expected active signup window held")
	}
	sc, ok := win.Context()
	if !ok || sc.PXID != "PXID66" {
		t.Fatalf("expected context with PXID66, got %+v", sc)
	}

	// Step 2: Register with OTP
	jobRegister := job
	jobRegister.Payload = []byte(`{"sub_step":"register","email_otp":"847291","sms_otp":"112233"}`)
	if err := handler(context.Background(), jobRegister); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Application progress recorded
	app, _ := m.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != "signup:complete" {
		t.Errorf("CurrentPage = %q, want signup:complete", app.CurrentPage)
	}

	// Window closed after completion
	if _, ok := prov.Current(SessionKey("t1", "4210100000011")); ok {
		t.Error("signup window should be closed after register")
	}
}

func TestSignup_Register_WithoutStartIsTerminal(t *testing.T) {
	m := store.NewMemory()
	job := seedApp(t, m)
	job.Step = "signup"
	job.Payload = []byte(`{"sub_step":"register","email_otp":"123456","sms_otp":"654321"}`)

	prov := newFakeSignupProvider(&fakeSignupSession{})
	err := Signup(prov, m, "A5YQC6H0LH1IW")(context.Background(), job)
	if !isTerminal(err) {
		t.Fatalf("expected terminal error when registering without prior session, got %v", err)
	}
}
