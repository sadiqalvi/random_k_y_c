package cgp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// Endpoints holds the CGP login coordinates (confirmed from the Python worker:
// service/config.py + flow/login.py). Overridable so a different intermediary /
// environment can be pointed at without code changes.
type Endpoints struct {
	BaseURL      string
	Intermediary string
	LoginPath    string
	HomeMarker   string // success = post-login URL contains this
	ItemUser     string // APEX item name for the username (CNIC)
	ItemPass     string // APEX item name for the password
}

// DefaultEndpoints are the confirmed live values for the sandbox portal.
func DefaultEndpoints() Endpoints {
	return Endpoints{
		BaseURL:      DefaultBaseURL,
		Intermediary: "A5YQC6H0LH1IW",
		LoginPath:    "/cdc/cgp/r/centralized-gateway-portal/login",
		HomeMarker:   "/home",
		ItemUser:     "P9999_USERNAME",
		ItemPass:     "P9999_PASSWORD",
	}
}

// LoginURL is page 9999's bare GET.
func (e Endpoints) LoginURL() string {
	u := strings.TrimRight(e.BaseURL, "/") + e.LoginPath
	if e.Intermediary != "" {
		u += "?intermediary=" + e.Intermediary
	}
	return u
}

// LoginResult reports how a login attempt went. OK is the content-verified success
// (reached home AND the login field is gone), never just the URL.
type LoginResult struct {
	OK           bool
	FinalURL     string
	TokenLen     int
	AcceptStatus int64
	AcceptURL    string
	Detail       string // JSON blob from the home content check (no PII)
	// Refusal: CDC's own message on a sign-in that did not reach home, digits
	// masked, and the page it stayed on (known-issues #369: on 2026-11-13 an
	// expired password was logged only as "bad credentials?", so CDC's wording
	// for it is not known).
	Refusal string
}

// reDigitRun masks numbers in a logged CDC message: a CNIC, mobile or account
// number may be quoted back.
var reDigitRun = regexp.MustCompile(`\d{3,}`)

// Login drives the single-identity CGP login (Phases B+C): navigate, wait for the
// reCAPTCHA token, set the CNIC/password items, submit in-page (so wwv_flow.accept
// goes out on the browser's own identity), and verify we reached an authenticated
// home. `cnic` is normalized to digits. The password is never logged by this func.
func Login(ctx context.Context, e Endpoints, cnic, password string) (LoginResult, error) {
	var res LoginResult
	var mu sync.Mutex

	// Scoped listener: removed when Login returns. It used to be registered on the
	// browser's own context, so it stayed attached for the window's whole lifetime
	// and kept writing into a LoginResult nobody held any more.
	lctx, stopListen := context.WithCancel(ctx)
	defer stopListen()
	chromedp.ListenTarget(lctx, func(ev interface{}) {
		if r, ok := ev.(*network.EventResponseReceived); ok {
			if strings.Contains(r.Response.URL, "wwv_flow.accept") {
				mu.Lock()
				res.AcceptStatus = r.Response.Status
				res.AcceptURL = r.Response.URL
				mu.Unlock()
			}
		}
	})

	if err := chromedp.Run(ctx, network.Enable()); err != nil {
		return res, fmt.Errorf("navigate: %w", err)
	}
	if err := NavigateReady(ctx, e.LoginURL(), DefaultNavTimeout); err != nil {
		return res, err
	}

	tokenLen, err := waitTokenPopulated(ctx, 45*time.Second)
	if err != nil {
		return res, fmt.Errorf("reCAPTCHA token never populated (Cloudflare/reCAPTCHA gate): %w", err)
	}
	res.TokenLen = tokenLen
	// Preserve the token/Cloudflare wait above. Only inspect the authenticated
	// portal form once that existing gate has settled; never treat CF as new fields.
	if pending, e2 := loginRequirements(ctx, e); e2 != nil {
		return res, e2
	} else if pending != nil {
		return res, pending
	}

	setUser := fmt.Sprintf(`apex.item(%q).setValue(%q)`, e.ItemUser, Digits(cnic))
	setPass := fmt.Sprintf(`apex.item(%q).setValue(%q)`, e.ItemPass, password)
	if err := chromedp.Run(ctx,
		chromex.Evaluate(setUser, nil),
		chromex.Evaluate(setPass, nil),
		chromex.Evaluate(`apex.submit({request:'LOGIN'})`, nil),
	); err != nil {
		return res, fmt.Errorf("submit dispatch: %w", err)
	}

	reachedHome := waitForMarker(ctx, e.HomeMarker, 30*time.Second)
	if err := ctx.Err(); err != nil {
		return res, fmt.Errorf("login: %w", err)
	}
	_ = chromedp.Run(ctx, chromedp.Location(&res.FinalURL))

	// Content-verified: authenticated home has no login password field.
	_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){
		try{
			var onHome = location.href.indexOf('/home') >= 0;
			var loginGone = !document.querySelector('#`+e.ItemPass+`');
			return JSON.stringify({onHome:onHome, loginGone:loginGone, title:document.title||''});
		}catch(e){return JSON.stringify({err:String(e)})}
	})()`, &res.Detail))
	mu.Lock()
	acceptURL := res.AcceptURL
	mu.Unlock()
	bounced := strings.Contains(strings.ToLower(acceptURL), "login") && !reachedHome
	res.OK = reachedHome && !bounced &&
		strings.Contains(res.Detail, `"onHome":true`) &&
		strings.Contains(res.Detail, `"loginGone":true`)
	if !res.OK {
		var msg string
		_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('.t-Alert-body,.a-Notification-list,.apex-page-error,.t-Form-error')).map(e=>(e.textContent||'').replace(/\s+/g,' ').trim()).filter(Boolean).join(' | ').slice(0,300)+' @ '+location.pathname.split('/').pop()`, &msg))
		res.Refusal = reDigitRun.ReplaceAllString(msg, "#")
		var rejected bool
		_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('.t-Alert-body,.a-Notification-list,.apex-page-error')).some(e=>/invalid (?:login )?(username or password|credentials)|incorrect (username or password|password)/i.test(e.textContent||''))`, &rejected))
		if rejected {
			return res, &CredentialRejectedError{}
		}

		if pending, e2 := loginRequirements(ctx, e); e2 == nil && pending != nil && len(pending.Fields) > 0 {
			return res, pending
		}
	}
	return res, nil
}

// waitTokenPopulated polls for the reCAPTCHA token at 100ms (Python
// transport._ITEM_POLL_S), bounded by timeout AND ctx — it used to time.Sleep
// 1.5s per tick regardless of cancellation.
func waitTokenPopulated(ctx context.Context, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var n int
		if err := chromedp.Run(ctx, chromex.Evaluate(
			`(function(){try{var v=apex.item('P9999_TOKEN').getValue();return v?v.length:0}catch(e){return -1}})()`, &n,
		)); err == nil && n > 1500 {
			return n, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		SleepCtx(ctx, 100*time.Millisecond)
	}
	return 0, fmt.Errorf("timeout")
}

func waitForMarker(ctx context.Context, marker string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var u string
		if err := chromedp.Run(ctx, chromedp.Location(&u)); err == nil && strings.Contains(u, marker) {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		SleepCtx(ctx, 500*time.Millisecond)
	}
	return false
}

// Digits normalizes a CNIC to bare digits (mirrors _digits in flow/login.py).
func Digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CredentialRejectedError requires an explicit CDC login error, never a timeout.
type CredentialRejectedError struct{}

func (*CredentialRejectedError) Error() string {
	return "CDC rejected the sign-in credential; reconnect required"
}
func (*CredentialRejectedError) RequiresUserAction() bool { return true }
