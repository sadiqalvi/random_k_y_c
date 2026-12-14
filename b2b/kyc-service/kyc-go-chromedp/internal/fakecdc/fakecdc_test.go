package fakecdc

import (
	"bytes"
	"encoding/json"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// client is a browser without a browser: it renders a page, reads the fake's
// page context and posts the page as apex.js would.
type client struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
	ctx map[string]any
}

func newClient(t *testing.T, s *Server) *client {
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &client{t: t, srv: srv, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var reCtx = regexp.MustCompile(`window\.__fake=(\{.*?\});`)

func (c *client) get(path string) string {
	c.t.Helper()
	res, err := c.c.Get(c.srv.URL + path)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	if res.StatusCode == http.StatusFound {
		return "REDIRECT " + res.Header.Get("Location")
	}
	if m := reCtx.FindStringSubmatch(b.String()); m != nil {
		c.ctx = nil
		_ = json.Unmarshal([]byte(m[1]), &c.ctx)
	}
	return b.String()
}

func (c *client) submit(request string, items map[string]string) map[string]any {
	c.t.Helper()
	type it struct {
		N string `json:"n"`
		V string `json:"v"`
	}
	var list []it
	for k, v := range items {
		list = append(list, it{k, v})
	}
	pj, _ := json.Marshal(map[string]any{"pageItems": map[string]any{"itemsToSubmit": list, "protected": c.ctx["protected"]}})
	f := url.Values{"p_flow_id": {"101"}, "p_flow_step_id": {c.ctx["page"].(string)}, "p_instance": {c.ctx["instance"].(string)},
		"p_request": {request}, "p_page_submission_id": {c.ctx["psid"].(string)}, "p_json": {string(pj)}}
	res, err := c.c.PostForm(c.srv.URL+"/cdc/wwv_flow.accept", f)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func (c *client) upload(name string, data []byte) map[string]any {
	c.t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range map[string]string{"p_flow_id": "101", "p_flow_step_id": c.ctx["page"].(string), "p_instance": c.ctx["instance"].(string), "p_page_submission_id": c.ctx["psid"].(string)} {
		_ = w.WriteField(k, v)
	}
	fw, _ := w.CreateFormFile("p_files", name)
	_, _ = fw.Write(data)
	_ = w.Close()
	res, err := c.c.Post(c.srv.URL+"/cdc/wwv_flow.accept?p_upload=1", w.FormDataContentType(), &b)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func has(page, s string) bool { return strings.Contains(html.UnescapeString(page), s) }

func errText(m map[string]any) string {
	b, _ := json.Marshal(m["errors"])
	return string(b)
}

func redirectOf(m map[string]any) string { s, _ := m["redirectURL"].(string); return s }

func quiet(s *Server) *Server { s.SetLogf(func(string, ...any) {}); return s }

const cnic = "9999900000001"

func registered(t *testing.T, s *Server, typ string) *client {
	t.Helper()
	a := s.account(cnic)
	a.Email, a.Mobile, a.Password, a.Registered = "a@example.test", "03000000001", "Pw#12345ab", true
	c := newClient(t, s)
	c.get("/cdc/cgp/r/centralized-gateway-portal/login")
	if r := c.submit("LOGIN", map[string]string{"P9999_USERNAME": cnic, "P9999_PASSWORD": "Pw#12345ab"}); !strings.Contains(redirectOf(r), "/home?session=") {
		t.Fatalf("login: %v", r)
	}
	if typ != "" {
		s.mu.Lock()
		a.Type, a.ProfileID = typ, "2026-1"
		s.mu.Unlock()
	}
	return c
}

func TestFake_LoginTokenAndOneTimeSubmission(t *testing.T) {
	s := quiet(New(nil))
	s.account(cnic).Registered, s.account(cnic).Password = true, "Pw#12345ab"
	c := newClient(t, s)
	if got := c.get("/cdc/cgp/r/centralized-gateway-portal/home"); !strings.HasPrefix(got, "REDIRECT") || !strings.Contains(got, "/login") {
		t.Fatalf("signed out, home sends to the sign-in page: %.80s", got)
	}
	page := c.get("/cdc/cgp/r/centralized-gateway-portal/login")
	if !strings.Contains(page, strings.Repeat("t", 1600)) || !strings.Contains(page, `id="P9999_PASSWORD"`) {
		t.Fatal("the sign-in page must carry the reCAPTCHA token the worker waits for and the password item")
	}
	if r := c.submit("LOGIN", map[string]string{"P9999_USERNAME": cnic, "P9999_PASSWORD": "wrong"}); !strings.Contains(errText(r), "Invalid Login Credentials") {
		t.Fatalf("wrong password: %v", r)
	}
	// A refused submit leaves the render usable; a taken one spends it.
	if r := c.submit("LOGIN", map[string]string{"P9999_USERNAME": cnic, "P9999_PASSWORD": "Pw#12345ab"}); !strings.Contains(redirectOf(r), "/home") {
		t.Fatalf("the same render after a refusal: %v", r)
	}
	if r := c.submit("LOGIN", map[string]string{"P9999_USERNAME": cnic, "P9999_PASSWORD": "Pw#12345ab"}); !strings.Contains(errText(r), "already submitted") {
		t.Fatalf("a spent submission id must be refused: %v", r)
	}
}

func TestFake_RegistrationCodes(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	s := quiet(New(func() time.Time { return now }))
	c := newClient(t, s)
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-1?p63_code=X")
	r := c.submit("Next", map[string]string{"P63_USER": cnic, "P63_EMAIL": "a@example.test", "P63_MOBILE": "03000000001"})
	if !strings.Contains(redirectOf(r), "signup-2") {
		t.Fatalf("63: %v", r)
	}
	c.get(strings.TrimPrefix(redirectOf(r), ""))
	r = c.submit("Next", map[string]string{"P65_PWD": "Pw#12345ab", "P65_PWD_2": "Pw#12345ab"})
	if got := cgp.DecodeRedirectParam(redirectOf(r), "success_msg"); !strings.Contains(got, "been sent") {
		t.Fatalf("65 must say the codes were sent (P2): %q", got)
	}
	c.get(redirectOf(r))
	r = c.submit("Register", map[string]string{"P66_OTP": "000000", "P66_OTP_SMS": "135790", "P66_AGREEMENT": "Y"})
	if !strings.Contains(errText(r), "correct Email OTP") || strings.Contains(errText(r), "correct SMS OTP") {
		t.Fatalf("a wrong email code is refused on its own box (P8): %v", r)
	}
	now = now.Add(5 * time.Minute)
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=" + cnic)
	r = c.submit("Register", map[string]string{"P66_OTP": "246810", "P66_OTP_SMS": "135790", "P66_AGREEMENT": "Y"})
	if !strings.Contains(errText(r), "expired") {
		t.Fatalf("codes older than 4 minutes are expired: %v", r)
	}
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=" + cnic)
	c.submit("OTP", nil) // resend: only the latest codes match (P9)
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=" + cnic)
	r = c.submit("Register", map[string]string{"P66_OTP": "246811", "P66_OTP_SMS": "135791", "P66_AGREEMENT": "Y"})
	if !strings.Contains(redirectOf(r), "/home?session=") || !s.accounts[cnic].Registered {
		t.Fatalf("Register with the resent codes: %v", r)
	}
	// Page 63 again: the CNIC exists now.
	c2 := newClient(t, s)
	c2.get("/cdc/cgp/r/centralized-gateway-portal/signup-1?p63_code=X")
	r = c2.submit("Next", map[string]string{"P63_USER": cnic, "P63_EMAIL": "a@example.test", "P63_MOBILE": "03000000001"})
	if got := cgp.DecodeRedirectParam(redirectOf(r), "notification_msg"); got != "User Already Exist" {
		t.Fatalf("an existing CNIC on 63: %q", got)
	}
}

func TestFake_NormalLivenessAndIBANLater(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, NOR)
	s.account(cnic).Scenario = Scenario{CNIC: cnic, RaastAfter: 2, IBANImageOnly: false}
	p := c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1")
	if !has(p, "request:'Proceed_Biometric'") {
		t.Fatal("step 1 before the date offers Proceed_Biometric (I1)")
	}
	r := c.submit("Proceed_Biometric", map[string]string{"P50_UIN_DATE_OF_ISSUE": "01/01/2015"})
	if strings.Contains(redirectOf(r), "p50_current_step") || cgp.DecodeRedirectParam(redirectOf(r), "success_msg") != "CNIC Verified Successfully" {
		t.Fatalf("Normal without liveness: back to step 1, no sub-step named (I11): %v", r)
	}
	p = c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1")
	vs := cgp.ParseIdentityState(p)
	if !vs.IssueDateLocked || vs.Step1Done() || !vs.NoStep1Next || has(p, "request:'BIO_Next'") {
		t.Fatalf("the liveness wait: date locked, step 1 not done, no forward button: %+v", vs)
	}
	s.account(cnic).Liveness = true
	p = c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1")
	if !has(p, "request:'BIO_Next'") || !cgp.ParseIdentityState(p).Step1Done() {
		t.Fatal("after the liveness check: BIO_Next and P50_NADRA_VERIFIED_1 Y")
	}
	c.submit("BIO_Next", nil)
	c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=4")
	if r := c.submit("Proceed_RAAST_Verification", map[string]string{"P50_IBAN": "PK36MEZN0000001123456702"}); !strings.Contains(errText(r), "Bank name must be filled") {
		t.Fatalf("an IBAN without the bank's name (I15): %v", r)
	}
	c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=4")
	c.submit("Proceed_RAAST_Verification", map[string]string{"P50_IBAN": "PK36MEZN0000001123456702", "P50_BANK_NAME": bankFor("PK36MEZN")})
	flags := []string{}
	for i := 0; i < 3; i++ {
		vs := cgp.ParseIdentityState(c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=4"))
		flags = append(flags, vs.IBANSignals)
	}
	if !strings.HasPrefix(flags[0], "flag=N") || !strings.HasPrefix(flags[2], "flag=Y image=tick_green.png") {
		t.Fatalf("P50_RAAST_CHECK N, then Y on the second read after the press (#458): %v", flags)
	}
	s.account(cnic).Scenario.IBANImageOnly = true
	vs = cgp.ParseIdentityState(c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=4"))
	if vs.IBAN == nil || !*vs.IBAN || !strings.HasPrefix(vs.IBANSignals, "flag=- image=tick_green.png") {
		t.Fatalf("the image-only answer still reads verified: %s", vs.IBANSignals)
	}
}

func TestFake_UploadLimits(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, ASN)
	img := func(n int) []byte { b := make([]byte, n); copy(b, "\x89PNG\r\n\x1a\n"); return b }
	pdf := func(n int) []byte { b := make([]byte, n); copy(b, "%PDF-1.4"); return b }
	c.get("/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?p67_operation=U")
	if r := c.upload("f.png", img(2559<<10+1)); !strings.Contains(errText(r), "2559 KB") {
		t.Fatalf("over 2559 KB: %v", r)
	}
	if r := c.upload("f.pdf", pdf(10<<10)); !strings.Contains(errText(r), "image/png") {
		t.Fatalf("a PDF on 67: %v", r)
	}
	if r := c.upload("f.png", img(2300<<10)); r["staged"] == nil {
		t.Fatalf("2.3 MB PNG: %v", r)
	}
	if r := c.submit("Upload", nil); !strings.Contains(redirectOf(r), "dialog.close") || s.accounts[cnic].Docs["67"].Size != 2300<<10 {
		t.Fatalf("the commit: %v", r)
	}
	c.get("/cdc/cgp/r/centralized-gateway-portal/upload-zakat-declaration?p81_operation=U")
	if r := c.upload("z.pdf", pdf(600<<10+1)); !strings.Contains(errText(r), "600 KB") {
		t.Fatalf("over 600 KB on 81: %v", r)
	}
	if r := c.upload("z.pdf", pdf(600<<10)); r["staged"] == nil {
		t.Fatalf("600 KB PDF on 81: %v", r)
	}
}

func TestFake_TBRAndProtectedSubmitUpdate(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, ASN)
	a := s.account(cnic)
	a.App = &Application{TranID: "127953", Year: "2026", Status: "Approval Pending at Intermediary", Broker: "00208", Submitted: time.Now()}
	a.App.Status, a.App.Remarks = "TBR", "CNIC Back is blurry. Upload a clear copy."
	home := c.get("/cdc/cgp/r/centralized-gateway-portal/home")
	st, err := cgp.ParseHome(home, "")
	if err != nil || !st.HasDiscrepancy() || len(st.Applications) != 1 || !st.Applications[0].IsTBR() || st.Applications[0].ActionURL == "" {
		t.Fatalf("home must show the returned application, its remarks and its request view: %+v %v", st, err)
	}
	view := c.get(strings.TrimPrefix(st.Applications[0].ActionURL, ""))
	items := cgp.ReadItems(view, []string{"P62_STATUS", "P62_REJECT_REMARKS"})
	if items["P62_STATUS"] != "TBR" || !strings.Contains(items["P62_REJECT_REMARKS"], "blurry") || !has(view, "request:'Submit_Update'") {
		t.Fatalf("page 62's request view (D10, A6): %v", items)
	}
	if r := c.submit("Submit_Update", nil); !strings.Contains(errText(r), "protected") {
		t.Fatalf("Submit_Update stays protected (E5): %v", r)
	}
	if hub := c.get("/cdc/cgp/r/centralized-gateway-portal/investor-documents"); !strings.Contains(hub, ">Submit Update<") || strings.Contains(hub, ">Submit Asset Class<") {
		t.Fatal("a submitted account's hub draws Submit Update in place of Submit Asset Class (E5)")
	}
}

// Stage 1, read live on 9899, 2026-12-03 (ERRATA 4l): #498's Business SIM, NOR -> ASN on
// an existing account, and an occupation draft closing the hub's forward button.
func TestFake_Stage1LiveReadings(t *testing.T) {
	s := quiet(New(nil))
	mobile := func(owner, decl string) string {
		a := &Account{Step1Done: true, Type: NOR}
		_, out := s.p50Mobile(&submission{acct: a, ss: &session{}, Request: "Proceed_Mobile_Verification", Items: map[string]string{
			"P50_BELONG_TO": owner, "P50_RELATIVE_CNIC": "1234512345671", "P50_RELATIVE_NAME_COMPANY_NAME": "X", "P50_DECLARATION": decl}})
		return out
	}
	if out := mobile("Business", "N"); out != "owner_saved" {
		t.Errorf("Business with no declaration: %s", out)
	}
	if out := mobile("Father", "N"); out != "no_declaration" {
		t.Errorf("a family owner with no declaration: %s", out)
	}
	a := &Account{Step1Done: true, MobileVerified: true, Type: NOR, Done: map[string]bool{"54.4": true, "55.2": true},
		Items: map[string]string{"P52_PLACE_OF_BIRTH": "x", "P54_GROSS_ANNUAL_INCOME": "J06", "P54_ZAKAT_STATUS": "7"}}
	sw := func(to string) string {
		_, out := s.postAccountType(&submission{acct: a, ss: &session{}, Items: map[string]string{"P113_ACCOUNT_TYPE": to}})
		return out
	}
	if out := sw(ASN); out != "type_ASN" || a.Type != ASN || !a.MobileVerified || a.Items["P54_ZAKAT_STATUS"] != "7" || a.Items["P54_GROSS_ANNUAL_INCOME"] != "" || a.Items["P52_PLACE_OF_BIRTH"] != "" || a.Done["55.2"] {
		t.Errorf("NOR -> ASN: %s %+v", out, a)
	}
	a.DateLocked, a.EmailVerified, a.RaastFlag = true, true, "Y"
	if out := sw(NOR); out != "type_NOR" || a.DateLocked || a.Step1Done || a.Liveness || a.MobileVerified || !a.EmailVerified || a.RaastFlag != "Y" || a.Items["P54_ZAKAT_STATUS"] != "7" {
		t.Errorf("ASN -> NOR: %s %+v", out, a)
	}
	a.App = &Application{}
	if out := sw(ASN); out != "type_locked" {
		t.Errorf("a submitted application's type changed: %s", out)
	}
	// The liveness wait: the button opens page 85, and nothing is verified by it.
	n := &Account{Type: NOR, DateLocked: true}
	if r, out := s.postP50(&submission{acct: n, ss: &session{}, r: &render{}, Request: "Proceed_Liveness"}); out != "liveness_instructions" || !strings.Contains(redirectOf(r), "identity-verification") || n.Liveness {
		t.Errorf("Proceed_Liveness: %s %v", out, r)
	}
	// The affidavit shows only what the link's click sent (#519).
	z := &Account{Items: map[string]string{"P54_ZAKAT_RELIGION": "Saved"}}
	ss := &session{ID: "S"}
	if page, _ := s.getP146(ss, z, nil); strings.Contains(page, "Saved") {
		t.Error("a saved draft reached the affidavit")
	}
	if s.postP146(&submission{acct: z, ss: ss}); !z.AffidavitBlank {
		t.Error("a blank affidavit is not marked")
	}
}

// #312 as modelled (E17): the Change Account Type link is in page 50's HTML
// only until step 1 is done.
func TestFake_AccountTypeLink312(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, ASN)
	if cgp.AccountTypeDialogURL(c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1")) == "" {
		t.Fatal("a fresh profile's page 50 links page 113")
	}
	s.account(cnic).Step1Done = true
	if u := cgp.AccountTypeDialogURL(c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=2")); u != "" {
		t.Fatalf("an existing account's page has no link (#312): %s", u)
	}
	s.account(cnic).Scenario.TypeLinkOnExisting = true
	u := cgp.AccountTypeDialogURL(c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=2"))
	if u == "" {
		t.Fatal("with the scenario the link is drawn")
	}
	c.get(u)
	if r := c.submit("Save", map[string]string{"P113_ACCOUNT_TYPE": "NOR"}); !strings.Contains(redirectOf(r), "Account") && !strings.Contains(redirectOf(r), "dialog.close") {
		t.Fatalf("113 Save: %v", r)
	}
	if s.account(cnic).Type != NOR {
		t.Fatal("113 Save switched the type")
	}
}

// The rendered pages are the map's shapes: every item the map holds for a
// sub-step is on the page, with its id.
func TestFake_PagesCarryTheMapItems(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, ASN)
	a := s.account(cnic)
	a.DateLocked, a.Step1Done, a.EmailVerified, a.MobileVerified, a.IBANPressed = true, true, true, true, true
	for _, step := range []string{"1", "2", "3", "4"} {
		p := c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=" + step)
		mp, _ := s.snap.Page("50")
		for _, f := range mp.Fields {
			if _, ok := f.Variants["50."+step]; ok && !strings.Contains(p, `id="`+f.Name+`"`) {
				t.Errorf("50.%s lacks %s", step, f.Name)
			}
		}
	}
	for _, path := range []string{"personal-info?p52_current_step=1", "other-details?p54_current_step=1", "risk-profiling?p55_current_step=2"} {
		if p := c.get("/cdc/cgp/r/centralized-gateway-portal/" + path); !strings.Contains(p, `id="wwvFlowForm"`) {
			t.Errorf("%s did not render", path)
		}
	}
}

// The rehearsal's mail sink (Gate 6b, journey 9): a Resend-shaped POST is kept and
// the last six-digit code to an address is given back.
func TestMailSink(t *testing.T) {
	s := New(nil)
	s.SetLogf(func(string, ...any) {})
	srv := httptest.NewServer(s)
	defer srv.Close()
	res, err := http.Post(srv.URL+"/_admin/mail", "application/json", strings.NewReader(`{"to":["Journey9@Example.test"],"text":"Your pyPSX verification code is 482913. It expires in 10 minutes."}`))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("post: %v %v", err, res)
	}
	res.Body.Close()
	res, _ = http.Get(srv.URL + "/_admin/mail?to=journey9@example.test")
	var got struct {
		Count int
		Code  string
	}
	_ = json.NewDecoder(res.Body).Decode(&got)
	res.Body.Close()
	if got.Count != 1 || got.Code != "482913" {
		t.Fatalf("%+v", got)
	}
}

// Phase B1 (#510): home names each application's broker as live CDC does (the
// capture of 2026-11-30), so this broker's row is told apart from another's; a seed
// can give an account another broker's application, pending or opened.
func TestFake_HomeNamesTheBroker(t *testing.T) {
	s := quiet(New(nil))
	c := registered(t, s, ASN)
	a := s.account(cnic)
	a.App = &Application{TranID: "127954", Year: "2026", Status: "Account Opened", Broker: "00208", Submitted: time.Now()}
	st, err := cgp.ParseHome(c.get("/cdc/cgp/r/centralized-gateway-portal/home"), "")
	if err != nil || len(st.Applications) != 1 || st.Applications[0].ElementName != "ALPHA CAPITAL (PRIVATE) LIMITED" || !st.Applications[0].IsApproved() {
		t.Fatalf("home row: %+v %v", st.Applications, err)
	}
	s.seed(Seed{CNIC: "4210177777777", Email: "o@example.test", Mobile: "03001111111", Password: "x", Type: ASN, Verified: true, App: &SeedApp{Broker: "ZETA SECURITIES LIMITED", Status: "Approval Pending at Intermediary"}})
	if o := s.account("4210177777777"); o.App == nil || o.App.Broker != "ZETA SECURITIES LIMITED" || brokerName(o.App.Broker) != "ZETA SECURITIES LIMITED" {
		t.Fatalf("seeded application: %+v", o.App)
	}
}

// fake-cdc -accept-any-code (owner, 2026-12-05, laptop testing): any digits pass as CDC's
// registration codes once they were sent; without it, a wrong code is refused (as above).
func TestFake_AcceptAnyCode(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	s := quiet(New(func() time.Time { return now }))
	s.AcceptAnyCode = true
	c := newClient(t, s)
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-1?p63_code=X")
	r := c.submit("Next", map[string]string{"P63_USER": cnic, "P63_EMAIL": "a@example.test", "P63_MOBILE": "03000000001"})
	c.get(redirectOf(r))
	r = c.submit("Next", map[string]string{"P65_PWD": "Pw#12345ab", "P65_PWD_2": "Pw#12345ab"})
	c.get(redirectOf(r))
	r = c.submit("Register", map[string]string{"P66_OTP": "abc", "P66_OTP_SMS": "000000", "P66_AGREEMENT": "Y"})
	if !strings.Contains(errText(r), "correct Email OTP") {
		t.Fatalf("letters are not a code: %v", r)
	}
	c.get("/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=" + cnic)
	r = c.submit("Register", map[string]string{"P66_OTP": "000000", "P66_OTP_SMS": "999999", "P66_AGREEMENT": "Y"})
	if !strings.Contains(redirectOf(r), "/home?session=") || !s.accounts[cnic].Registered {
		t.Fatalf("any digits with -accept-any-code: %v", r)
	}
}

// -accept-any-date (owner, 2026-12-06): a tester's own date of issue passes; a date that is not
// one, or a scenario's NADRA date, is still checked.
func TestFake_AcceptAnyDate(t *testing.T) {
	step1 := func(any bool, sc Scenario, date string) string {
		s := quiet(New(nil))
		s.AcceptAnyDate = any
		c := registered(t, s, ASN)
		if sc.CNIC != "" {
			s.account(cnic).Scenario = sc
		}
		c.get("/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1")
		r := c.submit("Proceed_Biometric", map[string]string{"P50_UIN_DATE_OF_ISSUE": date})
		return errText(r) + cgp.DecodeRedirectParam(redirectOf(r), "success_msg")
	}
	for _, c := range []struct {
		any        bool
		sc         Scenario
		date, want string
	}{
		{false, Scenario{}, "12/03/2019", "Incorrect issue date"},
		{true, Scenario{}, "12/03/2019", "CNIC Verified Successfully"},
		{true, Scenario{}, "31/02/2019", "Incorrect issue date"},
		{true, Scenario{CNIC: cnic, IssueDate: "05/05/2016"}, "12/03/2019", "Incorrect issue date"},
	} {
		if got := step1(c.any, c.sc, c.date); !strings.Contains(got, c.want) {
			t.Fatalf("any=%v scenario=%q date %s: %q, want %q", c.any, c.sc.IssueDate, c.date, got, c.want)
		}
	}
}

// 52.2's province (known-issues #525, read live 2026-12-09): a mailing city with no
// province code is refused in CDC's words; the city's lookup fills the code, and then
// Next is taken. A 52.2 with no mailing city (only the permanent address, as the
// rehearsal journeys send) is taken as before: CDC's answer to it was never read.
func TestFake_MailingProvinceFollowsTheCity(t *testing.T) {
	s := quiet(New(nil))
	s.ProvinceDelay = 0
	c := registered(t, s, ASN)
	a := s.account(cnic)
	s.mu.Lock()
	a.Step1Done, a.EmailVerified, a.MobileVerified, a.IBANPressed = true, true, true, true
	s.mu.Unlock()
	const step2 = "/cdc/cgp/r/centralized-gateway-portal/personal-info?p52_current_step=2"

	p := c.get(step2)
	if !has(p, `id="P52_CURRENT_MAILING_PROVINCE_CODE"`) || !has(p, `"process":"GET_PROVINCE"`) {
		t.Fatal("Sahulat's 52.2 draws the hidden code and the city's lookup")
	}
	if r := c.submit("Proceed_mobile", map[string]string{"P52_CURRENT_MAILING_CITY": "0332", "P52_CURRENT_MAILING_PROVINCE_CODE": ""}); !strings.Contains(errText(r), "Mailing Address Province must be filled") {
		t.Fatalf("a city with no province: %v", r)
	}
	res, err := c.c.PostForm(c.srv.URL+"/cdc/wwv_flow.ajax", url.Values{"p_request": {"APPLICATION_PROCESS=GET_PROVINCE"}, "p_instance": {c.ctx["instance"].(string)},
		"p_arg_names": {"P52_CURRENT_MAILING_CITY"}, "p_arg_values": {"0332"}})
	if err != nil {
		t.Fatal(err)
	}
	var lookup struct {
		Item []struct{ ID, Value string } `json:"item"`
	}
	_ = json.NewDecoder(res.Body).Decode(&lookup)
	res.Body.Close()
	code := ""
	for _, it := range lookup.Item {
		if it.ID == "P52_CURRENT_MAILING_PROVINCE_CODE" {
			code = it.Value
		}
	}
	if code == "" {
		t.Fatalf("the lookup fills the hidden code: %+v", lookup)
	}
	c.get(step2)
	if r := c.submit("Proceed_mobile", map[string]string{"P52_CURRENT_MAILING_CITY": "0332", "P52_CURRENT_MAILING_PROVINCE_CODE": code}); redirectOf(r) == "" {
		t.Fatalf("with the code: %v", r)
	}

	s.mu.Lock()
	delete(a.Items, "P52_CURRENT_MAILING_CITY")
	delete(a.Items, "P52_CURRENT_MAILING_PROVINCE_CODE")
	s.mu.Unlock()
	c.get(step2)
	if r := c.submit("Proceed_mobile", map[string]string{"P52_PERMANENT_ADDRESS": "F-79 Block B", "P52_PERMANENT_CITY": "0332"}); redirectOf(r) == "" {
		t.Fatalf("no mailing city: taken as before: %v", r)
	}
}

// Journey 16's switch (the ops hold, owner 2026-12-14): with NoProvinceAnswer the city's
// lookup answers nothing for that CNIC, so 52.2 stays refused; turned off, it answers again.
func TestFake_NoProvinceAnswer(t *testing.T) {
	s := quiet(New(nil))
	s.ProvinceDelay = 0
	c := registered(t, s, ASN)
	lookup := func() string {
		t.Helper()
		res, err := c.c.PostForm(c.srv.URL+"/cdc/wwv_flow.ajax", url.Values{"p_request": {"APPLICATION_PROCESS=GET_PROVINCE"}, "p_instance": {c.ctx["instance"].(string)},
			"p_arg_names": {"P52_CURRENT_MAILING_CITY"}, "p_arg_values": {"0133"}})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			Item []struct{ ID, Value string } `json:"item"`
		}
		_ = json.NewDecoder(res.Body).Decode(&out)
		for _, it := range out.Item {
			if it.ID == "P52_CURRENT_MAILING_PROVINCE_CODE" {
				return it.Value
			}
		}
		return ""
	}
	s.mu.Lock()
	s.account(cnic).Scenario.NoProvinceAnswer = true
	s.mu.Unlock()
	if got := lookup(); got != "" {
		t.Fatalf("the lookup answered %q with the switch on", got)
	}
	s.mu.Lock()
	s.account(cnic).Scenario.NoProvinceAnswer = false
	s.mu.Unlock()
	if got := lookup(); got == "" {
		t.Fatal("the lookup answers nothing with the switch off")
	}
}
