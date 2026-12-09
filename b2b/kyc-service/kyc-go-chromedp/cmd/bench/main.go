// Command bench measures live CGP identity timings two ways:
//
//	MODE=portal  drive the CGP portal DIRECTLY (login once, then time each flow call)
//	MODE=api     drive through OUR API (HTTP -> durable queue -> worker -> warm browser),
//	             in one process over a shared in-memory store, timing POST -> checker-done
//
// ACTION selects what to run: safe | email_otp | sms_otp | iban_lookup | iban_verify | all_safe.
// "safe"/"all_safe" and iban_lookup have NO side effects; email_otp/sms_otp dispatch a REAL OTP
// (the wall-clock fire time is printed so delivery latency can be correlated); iban_verify mutates.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// stamp is a millisecond wall-clock timestamp for correlating OTP deliveries.
func stamp() string { return time.Now().Format("15:04:05.000") }

func sinceMs(t time.Time) string { return fmt.Sprintf("%.2fs", time.Since(t).Seconds()) }

type timing struct {
	label, fired, note string
	dur                time.Duration
}

var rows []timing

func rec(label string, d time.Duration, fired, note string) {
	rows = append(rows, timing{label: label, fired: fired, dur: d, note: note})
}

func printTable(mode string) {
	fmt.Printf("\n===== TIMINGS (%s) =====\n", mode)
	fmt.Printf("%-26s %10s   %-12s  %s\n", "step", "duration", "fired@", "note")
	fmt.Println(strings.Repeat("-", 90))
	for _, r := range rows {
		fmt.Printf("%-26s %10.2fs   %-12s  %s\n", r.label, r.dur.Seconds(), r.fired, r.note)
	}
	fmt.Println(strings.Repeat("-", 90))
}

func main() {
	mode := env("MODE", "portal")
	action := env("ACTION", "all_safe")
	cnic := cgp.Digits(env("TEST_CNIC", env("CGP_USER", "4210100000011")))
	pass := env("TEST_PASSWORD", env("CGP_PASS", "TestPass@CDC12"))
	email := env("EMAIL", "applicant2@example.com")
	mobile := env("MOBILE", "03001234567")
	ibans := strings.Split(env("IBANS", "PK28ALFH0006001008053003,PK87ALFH5529005002545415,PK36SCBL0000001123456702"), ",")
	iban := env("IBAN", ibans[0])

	headless := env("HEADLESS", "true") == "true"
	log.Printf("[bench] MODE=%s ACTION=%s CNIC=%s headless=%v", mode, action, cnic, headless)

	pool := browser.NewPool(2, browser.Config{Headless: headless})
	prov := &steps.BrowserIdentitySessionProvider{
		Pool:      pool,
		Endpoints: cgp.DefaultEndpoints(),
		WarmTTL:   15 * time.Minute,
	}
	ctx := context.Background()

	if mode == "api" {
		runAPI(ctx, prov, action, cnic, pass, email, mobile, iban, ibans)
		printTable("api")
		return
	}
	runPortal(ctx, prov, action, cnic, pass, email, mobile, iban, ibans)
	printTable("portal-direct")
}

// runPortal drives the CGP portal directly through a single warm login.
func runPortal(ctx context.Context, prov *steps.BrowserIdentitySessionProvider, action, cnic, pass, email, mobile, iban string, ibans []string) {
	fmt.Printf("[portal] LOGIN start @ %s\n", stamp())
	t0 := time.Now()
	sess, instance, release, err := prov.GetOrOpen(ctx, cnic, pass)
	if err != nil {
		log.Fatalf("login failed: %v", err)
	}
	defer release()
	defer prov.CloseWindow(cnic)
	loginDur := time.Since(t0)
	fmt.Printf("[portal] LOGIN done  @ %s  (%s)  instance=%s\n", stamp(), sinceMs(t0), instance)
	rec("login (cold, warms session)", loginDur, "", "one-time cost; amortized across the stage")

	flow := cgp.IdentityFlow{S: sess}
	base := cgp.IdentityContext{CNIC: cnic, Instance: instance}

	doReadState := func() {
		t := time.Now()
		st := flow.ReadStateAcrossSubSteps(ctx, base)
		rec("read_state (info fetch)", time.Since(t), "", fmt.Sprintf("email=%s mobile=%s next=%s", vstate(st.Email), vstate(st.Mobile), st.NextStep()))
	}
	doPrefill := func() {
		t := time.Now()
		pflow := cgp.PersonalFlow{S: sess}
		pf, err := pflow.FetchPersonalPrefill(ctx, cnic, instance)
		note := "AKSA/NADRA prefill"
		if err != nil {
			note = "ERR: " + err.Error()
		} else {
			note = fmt.Sprintf("name=%q acct=%s", pf.Aksa.FullName, pf.AccountType)
		}
		rec("personal_prefill (info fetch)", time.Since(t), "", note)
	}
	doIbanLookups := func() {
		for _, ib := range ibans {
			ib = strings.TrimSpace(ib)
			if ib == "" {
				continue
			}
			t := time.Now()
			bank, err := flow.LookupBankName(ctx, base.WithStep(cgp.StepIBAN), ib)
			note := "bank=" + bank
			if err != nil {
				note = "ERR: " + err.Error()
			}
			rec("iban_lookup "+ib[:6]+"…", time.Since(t), "", note)
		}
	}

	switch action {
	case "all_safe", "safe":
		doReadState()
		doPrefill()
		doIbanLookups()
	case "read_state":
		doReadState()
	case "iban_lookup":
		doIbanLookups()
	case "email_otp":
		fired := stamp()
		fmt.Printf("[portal] >>> EMAIL OTP FIRED @ %s  to %s\n", fired, email)
		t := time.Now()
		_, err := flow.SendEmailOTP(ctx, base.WithStep(cgp.StepEmail), email)
		note := "portal accepted: OTP has been sent"
		if err != nil {
			note = "ERR: " + err.Error()
		}
		fmt.Printf("[portal] <<< EMAIL OTP ACCEPTED @ %s  (dispatch %s)\n", stamp(), sinceMs(t))
		rec("email_otp SEND ("+email+")", time.Since(t), fired, note)
	case "sms_otp":
		fired := stamp()
		fmt.Printf("[portal] >>> SMS OTP FIRED @ %s  to %s\n", fired, mobile)
		t := time.Now()
		_, err := flow.SendSMSOTP(ctx, base.WithStep(cgp.StepMobile), mobile, cgp.OwnerSelf, "", "", false)
		note := "portal accepted: OTP has been sent"
		if err != nil {
			note = "ERR: " + err.Error()
		}
		fmt.Printf("[portal] <<< SMS OTP ACCEPTED @ %s  (dispatch %s)\n", stamp(), sinceMs(t))
		rec("sms_otp SEND ("+mobile+")", time.Since(t), fired, note)
	case "iban_verify":
		t := time.Now()
		bank, _ := flow.LookupBankName(ctx, base.WithStep(cgp.StepIBAN), iban)
		res, err := flow.VerifyIBAN(ctx, base.WithStep(cgp.StepIBAN), iban, bank)
		note := "verified bank=" + bank + " redirect=" + res.Redirect
		if err != nil {
			note = "ERR: " + err.Error()
		}
		rec("iban_verify ("+iban[:6]+"…)", time.Since(t), stamp(), note)
	}
}

// runAPI drives the same work through our HTTP API + durable queue + worker, in one
// process over a shared in-memory store — measuring POST -> checker(done) latency.
func runAPI(ctx context.Context, prov *steps.BrowserIdentitySessionProvider, action, cnic, pass, email, mobile, iban string, ibans []string) {
	st := store.NewMemory()
	reg := worker.NewRegistry()
	reg.Register("identity", steps.Identity(prov, st))
	cfg := worker.DefaultConfig()
	cfg.PollInterval = 50 * time.Millisecond
	pool := worker.New(st, reg, cfg, nil)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go pool.Run(wctx)

	srv := httptest.NewServer(api.New(st, devAuth{}).Router())
	defer srv.Close()
	cl := &apiClient{base: srv.URL, keyID: "BENCH", secret: "bench"}

	appID := cl.createApp(cnic)
	fmt.Printf("[api] application=%s\n", appID)

	// step fires a sub-step and times POST -> checker(done).
	step := func(label string, payload map[string]any, sideEffect bool) {
		fired := ""
		if sideEffect {
			fired = stamp()
			fmt.Printf("[api] >>> %s FIRED @ %s\n", label, fired)
		}
		t := time.Now()
		jobID := cl.postStep(appID, payload)
		js := cl.pollDone(appID, jobID, 90*time.Second)
		if sideEffect {
			fmt.Printf("[api] <<< %s ACCEPTED @ %s  (dispatch %s)\n", label, stamp(), sinceMs(t))
		}
		note := js.detail()
		rec(label, time.Since(t), fired, note)
	}

	base := map[string]any{"password": pass}
	with := func(kv ...any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}

	switch action {
	case "all_safe", "safe":
		step("read_state #1 (cold+login)", with("sub_step", "read_state"), false)
		step("read_state #2 (warm reuse)", with("sub_step", "read_state"), false)
		_ = iban
		_ = ibans
	case "lifecycle":
		step("read_state #1 (cold+login)", with("sub_step", "read_state"), false)
		step("read_state #2 (warm reuse)", with("sub_step", "read_state"), false)
		step("release (go offline)", with("sub_step", "release"), false)
		step("read_state #3 (cold again)", with("sub_step", "read_state"), false)
	case "read_state":
		step("read_state (info fetch)", with("sub_step", "read_state"), false)
	case "email_otp":
		step("read_state (warmup)", with("sub_step", "read_state"), false)
		step("email_otp SEND ("+email+")", with("sub_step", "email_send", "email", email), true)
	case "sms_otp":
		step("read_state (warmup)", with("sub_step", "read_state"), false)
		step("sms_otp SEND ("+mobile+")", with("sub_step", "sms_send", "mobile", mobile, "belongs_to", "Self"), true)
	case "iban_verify":
		step("read_state (warmup)", with("sub_step", "read_state"), false)
		step("iban_verify ("+iban[:6]+"…)", with("sub_step", "iban_verify", "iban", iban), true)
	}
}

func vstate(b *bool) string {
	if b == nil {
		return "unknown"
	}
	if *b {
		return "yes"
	}
	return "no"
}

// --- tiny API client + auth -------------------------------------------------

type devAuth struct{}

func (devAuth) Authenticate(keyID, secret string) (api.Principal, error) {
	if keyID == "BENCH" && secret == "bench" {
		return api.Principal{Tenant: "bench", Scopes: []string{"kyc:read", "kyc:write", "kyc:admin"}}, nil
	}
	return api.Principal{}, api.ErrUnauthorized
}

type apiClient struct{ base, keyID, secret string }

func (c *apiClient) req(method, path string, body any) ([]byte, int) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-ORG-API-KEY-ID", c.keyID)
	req.Header.Set("PYPSX-ORG-API-SECRET-KEY", c.secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatalf("http %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode
}

func (c *apiClient) createApp(cnic string) string {
	b, code := c.req("POST", "/v1/kyc/applications", map[string]any{"cnic": cnic})
	if code != http.StatusCreated {
		log.Fatalf("create app %d: %s", code, b)
	}
	var a struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(b, &a)
	return a.ID
}

func (c *apiClient) postStep(appID string, payload map[string]any) string {
	b, code := c.req("POST", "/v1/kyc/applications/"+appID+"/steps/identity", payload)
	if code != http.StatusAccepted {
		log.Fatalf("enqueue %d: %s", code, b)
	}
	var er struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(b, &er)
	return er.JobID
}

type jobView struct {
	Status    string          `json:"status"`
	Done      bool            `json:"done"`
	Succeeded bool            `json:"succeeded"`
	Result    json.RawMessage `json:"result"`
	Error     string          `json:"error"`
}

func (j jobView) detail() string {
	if j.Succeeded {
		var r struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(j.Result, &r)
		if r.Detail != "" {
			return "OK: " + r.Detail
		}
		return "OK: " + string(j.Result)
	}
	if j.Error != "" {
		return j.Status + ": " + j.Error
	}
	return j.Status
}

func (c *apiClient) pollDone(appID, jobID string, timeout time.Duration) jobView {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b, code := c.req("GET", "/v1/kyc/applications/"+appID+"/jobs/"+jobID, nil)
		if code == http.StatusOK {
			var j jobView
			_ = json.Unmarshal(b, &j)
			if j.Done {
				return j
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return jobView{Status: "TIMEOUT"}
}
