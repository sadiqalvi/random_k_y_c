//go:build rehearsal

package rehearsal

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	imgpng "image/png"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// ---- 14. Stage 3 hardening: branding, preview and webhooks, fast (2026-12-05) ----
//
// The owner's Stage 3 hardening, in Chromium, through nginx, in about 20 seconds:
//
//   (a) REHEARSAL_PARTNER publishes a theme (a bundled font, a PNG logo). The handoff's
//       embed_url names it (?t=), and the partner's page on https://partner.test:8443 opens it
//       with PyPSXKyc.open() while Chromium restricts third-party cookies
//       (Network.setCookieControls; a probe cookie proves it). The framed page's first HTML,
//       fetched with no cookie, already links theme.css; in the frame the partner's colour,
//       font and logo are on the page; theme.css, the logo and the font answer with no
//       cookie; the hosted CSP has no 'unsafe-inline' and Chromium logs no CSP refusal.
//   (b) The Branding Studio's preview, framed by the partner's page (KYC_DASHBOARD_ORIGINS in
//       the rehearsal), takes a theme by postMessage and shows it on sample data only; a
//       message of another type changes nothing; it calls no API.
//   (c) kyc-worker delivers kyc.application.created for the new application to this
//       process, signed (X-PyPSX-Signature, checked here as a partner would), six fields,
//       no personal data. The address is refused by kyc-api (production rules: private) and
//       saved through kyc-api-direct, which serves no hosted page and, in the rehearsal only,
//       has a local hosted origin and the dev toggle (as kyc-worker has; ERRATA §4n N16).
//       Then kyc_webhook_seen is wiped, as a lost write would: the emitter runs again and
//       Postgres' dedup key queues nothing twice.

const j14Receiver = ":9099"

func TestJourney14BrandingPreviewWebhooks(t *testing.T) {
	if os.Getenv("REHEARSAL_BROWSER") != "1" {
		t.Skip("runs in the journeys-browser service (Chromium)")
	}
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443"))
	s := newStack(t)
	start := time.Now()

	// The partner's webhook receiver, in this container.
	hooks := &j14Hooks{}
	ln, err := net.Listen("tcp", j14Receiver)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: hooks}
	go srv.Serve(ln)
	defer srv.Close()
	hookURL := "http://" + j14OwnIP(t) + j14Receiver + "/hook"

	// The webhook: refused under production rules, saved where the rehearsal's dev toggle is.
	internal, direct := env("REHEARSAL_INTERNAL", "http://kyc-api:8088"), env("REHEARSAL_INTERNAL_DIRECT", "http://kyc-api-direct:8088")
	if r := j14Internal(t, internal, "PUT", "/v1/internal/kyc/webhook", map[string]any{"url": hookURL}); r.Code != 422 || !strings.Contains(string(r.Body), "webhook_url_refused") {
		t.Fatalf("kyc-api accepted a private webhook address: %d %.200s", r.Code, r.Body)
	}
	saved := j14Internal(t, direct, "PUT", "/v1/internal/kyc/webhook", map[string]any{"url": hookURL, "active": true})
	secret := str(saved.json(t), "secret")
	if saved.Code != 200 || !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("webhook: %d %.200s", saved.Code, saved.Body)
	}
	hooks.secret = secret

	// (a) The theme, with a logo and a bundled font.
	logo := j14Internal(t, internal, "POST", "/v1/internal/kyc/partner-settings/logo", map[string]any{"png_base64": base64.StdEncoding.EncodeToString(j14PNG(t))})
	sha := str(logo.json(t), "logo")
	if logo.Code != 201 || len(sha) != 64 {
		t.Fatalf("logo: %d %.200s", logo.Code, logo.Body)
	}
	theme := map[string]any{"preset": "light", "button_fill": "#0a5cff", "button_text": "#ffffff", "card_radius": 14, "card_frame": "shadow",
		"font": "plus-jakarta-sans", "page_title": "Rehearsal Partner · Open your account", "display_name": "Rehearsal Partner", "logo": sha}
	if r := j14Internal(t, internal, "PUT", "/v1/internal/kyc/partner-settings/theme", theme); r.Code != 200 {
		t.Fatalf("draft: %d %.200s", r.Code, r.Body)
	}
	pub := j14Internal(t, internal, "POST", "/v1/internal/kyc/partner-settings/theme/publish", nil)
	tid := str(pub.json(t), "theme_id")
	if pub.Code != 200 || tid == "" {
		t.Fatalf("publish: %d %.200s", pub.Code, pub.Body)
	}

	k := s.mint(t, false)
	own := s.withKey(k)
	a := newApplicant(171, "ASN")
	app := own.createApp(t, a.CNIC, "ASN")
	h := own.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	embed := str(h.json(t), "embed_url")
	if h.Code != 201 || !strings.HasPrefix(embed, "https://kyc.pypsx.com/kyc/hosted/?embed="+partnerTenant+"&t="+tid+"#") {
		t.Fatalf("embed_url does not name the theme: %d %q", h.Code, embed)
	}

	// The first HTML, as the frame's first GET (no cookie, no session yet).
	first := j14Get(t, s, "/kyc/hosted/?embed="+partnerTenant+"&parent=https://partner.test:8443&t="+tid)
	page := string(first.body)
	cssAt, mainAt := strings.Index(page, "/kyc/hosted/theme.css?t="+tid), strings.Index(page, "<main>")
	if first.code != 200 || cssAt < 0 || cssAt > mainAt || !strings.Contains(page, `id="brandLogo"`) {
		t.Fatalf("first paint not themed: %d %.400s", first.code, page)
	}
	if csp := first.header.Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "frame-ancestors https://partner.test:8443") {
		t.Fatalf("hosted CSP: %s", csp)
	}
	cssPath := strings.ReplaceAll(page[cssAt:cssAt+strings.Index(page[cssAt:], `"`)], "&amp;", "&")
	for _, p := range []string{cssPath, "/kyc/hosted/assets/logo/" + sha + ".png", "/kyc/hosted/assets/fonts/plus-jakarta-sans-latin-var.woff2"} {
		if r := j14Get(t, s, p); r.code != 200 || r.header.Get("Set-Cookie") != "" {
			t.Fatalf("%s without a cookie: %d set-cookie=%q", p, r.code, r.header.Get("Set-Cookie"))
		}
	}

	b := newBrowser11(t)
	defer b.close()
	var cmu sync.Mutex
	var cspLog []string
	chromedp.ListenTarget(b.ctx, func(ev any) {
		if e, ok := ev.(*cdplog.EventEntryAdded); ok && (strings.Contains(e.Entry.Text, "Content Security Policy") || strings.Contains(e.Entry.Text, "Refused to")) {
			cmu.Lock()
			cspLog = append(cspLog, e.Entry.Text)
			cmu.Unlock()
		}
	})
	if err := chromedp.Run(b.ctx, cdplog.Enable(), network.Enable(), network.SetCookieControls(true)); err != nil {
		t.Fatalf("third-party cookie restriction: %v", err)
	}
	b.setPage(`<!doctype html><title>Partner</title><p>The partner's app</p>
<script src="https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js"></script>
<script>window.events=[];window.k=PyPSXKyc.open({handoffUrl:` + mustJSON(embed) + `,onEvent:e=>events.push(JSON.stringify(e))});</script>`)
	b.navigate("about:blank", `true`)
	b.navigate("https://partner.test:8443/embed", `typeof PyPSXKyc==='object'&&!!document.querySelector('iframe')`)
	b.poll("the frame says ready", `window.events.includes('{"type":"ready"}')`, 30*time.Second)
	b.untilHosted("the partner's theme in the frame", `await document.fonts.ready;
		const css=getComputedStyle(document.documentElement), img=document.getElementById('brandLogo');
		return css.getPropertyValue('--brand').trim()==='#0a5cff'&&getComputedStyle(document.body).fontFamily.includes('Plus Jakarta Sans')&&document.fonts.check("16px 'Plus Jakarta Sans'")&&img&&img.complete&&img.naturalWidth===64&&document.title==='Rehearsal Partner · Open your account'?'ok':''`, 20*time.Second)
	if c := b.inHosted(`document.cookie='j14probe=1; SameSite=None; Secure; Path=/';return document.cookie.includes('j14probe')?'set':'blocked'`); c != "blocked" {
		t.Fatalf("third-party cookies are not blocked in the frame (%q): the check proves nothing", c)
	}

	// (b) The preview, framed by the partner's page, as the dashboard frames it.
	b.setPage(`<!doctype html><title>Dashboard</title><iframe sandbox="allow-scripts allow-same-origin" src="https://kyc.pypsx.com/kyc/hosted/preview" style="width:400px;height:700px"></iframe>
<script>window.ready=false;addEventListener('message',e=>{if(e.origin==='https://kyc.pypsx.com'&&e.data&&e.data.type==='pypsx-kyc-preview-ready')window.ready=true});
window.send=m=>document.querySelector('iframe').contentWindow.postMessage(m,'https://kyc.pypsx.com');</script>`)
	b.navigate("https://partner.test:8443/dashboard", `window.ready===true`)
	b.eval(`(()=>{send({type:'pypsx-kyc-preview',theme:{button_fill:'#7c3aed',font:'dm-sans',card_radius:20},screen:'review'});return 1})()`, nil)
	b.untilPath("/kyc/hosted/preview", "the preview shows the theme", `await document.fonts.ready;
		const css=getComputedStyle(document.documentElement), review=document.querySelector('[data-screen=review]');
		return css.getPropertyValue('--brand').trim()==='#7c3aed'&&css.getPropertyValue('--card-radius').trim()==='20px'&&document.fonts.check("16px 'DM Sans'")&&!review.hidden&&review.textContent.includes('Sample Applicant')?'ok':''`, 10*time.Second)
	b.eval(`(()=>{send({type:'not-the-preview',theme:{button_fill:'#ff0000'},screen:'intake'});return 1})()`, nil)
	time.Sleep(300 * time.Millisecond)
	if got := b.inPath("/kyc/hosted/preview", `const r=performance.getEntriesByType('resource').map(e=>new URL(e.name).pathname).filter(p=>!p.startsWith('/kyc/hosted/'));
		return getComputedStyle(document.documentElement).getPropertyValue('--brand').trim()+'|'+document.querySelector('[data-screen=review]').hidden+'|'+r.join(',')+'|'+document.body.textContent.includes(`+mustJSON(a.CNIC)+`)`); got != "#7c3aed|false||false" {
		t.Fatalf("the preview took another message, called something or shows real data: %q", got)
	}
	cmu.Lock()
	if len(cspLog) > 0 {
		t.Fatalf("Chromium refused something under the CSP: %v", cspLog)
	}
	cmu.Unlock()

	// (c) The webhook for the new application, signed, six fields, no personal data.
	created := hooks.wait(t, app, "kyc.application.created", 20*time.Second)
	if err := j14Verify(secret, created.sig, created.body, time.Now()); err != nil {
		t.Fatalf("signature: %v (%s)", err, created.sig)
	}
	var body map[string]any
	_ = json.Unmarshal(created.body, &body)
	keys := []string{}
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "application_id,event,event_id,stage,status,timestamp" {
		t.Fatalf("payload fields: %v", keys)
	}
	for _, pii := range []string{a.CNIC, a.Email, a.Mobile, a.IBAN} {
		if pii != "" && bytes.Contains(created.body, []byte(pii)) {
			t.Fatal("personal data in a webhook")
		}
	}
	// A lost kyc_webhook_seen write: the emitter sees the application as new again.
	if _, err := s.db.Exec(`DELETE FROM kyc_webhook_seen WHERE application_id=$1`, app); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(15 * time.Second)
	for {
		var seen int
		_ = s.db.QueryRow(`SELECT count(*) FROM kyc_webhook_seen WHERE application_id=$1`, app).Scan(&seen)
		if seen == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the emitter did not see the application again")
		}
		time.Sleep(250 * time.Millisecond)
	}
	time.Sleep(2 * time.Second) // a delivery tick after the emitter's
	var rows int
	_ = s.db.QueryRow(`SELECT count(*) FROM kyc_webhook_events WHERE application_id=$1 AND event='kyc.application.created'`, app).Scan(&rows)
	if n := hooks.count(app, "kyc.application.created"); n != 1 || rows != 1 {
		t.Fatalf("after a lost seen write: %d deliveries, %d rows of kyc.application.created (want 1 and 1)", n, rows)
	}
	t.Logf("theme %s on the first paint and in the frame with third-party cookies restricted; preview on sample data; webhook %s signed, six fields, deduplicated", tid, str(body, "event_id"))
	t.Logf("JOURNEY 14 PASS (%s)", fmtDur(time.Since(start)))
}

type j14Hook struct {
	sig  string
	body []byte
}

type j14Hooks struct {
	mu     sync.Mutex
	secret string
	got    []j14Hook
}

func (h *j14Hooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	h.mu.Lock()
	h.got = append(h.got, j14Hook{r.Header.Get("X-PyPSX-Signature"), b})
	h.mu.Unlock()
	w.WriteHeader(204)
}

func (h *j14Hooks) count(app, event string) (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, g := range h.got {
		var m map[string]any
		if json.Unmarshal(g.body, &m) == nil && m["application_id"] == app && m["event"] == event {
			n++
		}
	}
	return n
}

func (h *j14Hooks) wait(t *testing.T, app, event string, d time.Duration) j14Hook {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		h.mu.Lock()
		for _, g := range h.got {
			var m map[string]any
			if json.Unmarshal(g.body, &m) == nil && m["application_id"] == app && m["event"] == event {
				h.mu.Unlock()
				return g
			}
		}
		h.mu.Unlock()
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no %s for %s in %s (%d deliveries)", event, app, d, len(h.got))
	return j14Hook{}
}

// j14Verify checks X-PyPSX-Signature as a partner's server should: t and v1, HMAC-SHA256 of
// "<t>.<body>", at most 5 minutes old, compared in constant time.
func j14Verify(secret, header string, body []byte, now time.Time) error {
	var ts, v1 string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			v1 = v
		}
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || v1 == "" || now.Sub(time.Unix(n, 0)).Abs() > 5*time.Minute {
		return fmt.Errorf("missing or stale t/v1")
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	want := hex.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(v1)) {
		return fmt.Errorf("v1 does not match")
	}
	return nil
}

func j14OwnIP(t *testing.T) string {
	t.Helper()
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return n.IP.String()
		}
	}
	t.Fatal("no address of this container")
	return ""
}

func j14Internal(t *testing.T, base, method, path string, body any) resp {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, base+path+"?partner_id="+partnerTenant, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", os.Getenv("REHEARSAL_INTERNAL_TOKEN"))
	req.Header.Set("X-PyPSX-Actor", "journey14@rehearsal.test")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, b}
}

type j14Resp struct {
	code   int
	header http.Header
	body   []byte
}

// j14Get fetches https://kyc.pypsx.com<path> through nginx with no cookie.
func j14Get(t *testing.T, s *stack, path string) j14Resp {
	t.Helper()
	res, err := s.http.Get("https://kyc.pypsx.com" + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return j14Resp{res.StatusCode, res.Header, b}
}

func j14PNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 24))
	for x := 0; x < 64; x++ {
		for y := 0; y < 24; y++ {
			img.Set(x, y, color.RGBA{10, 92, 255, 255})
		}
	}
	var b bytes.Buffer
	if err := imgpng.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// inPath runs expr in the frame whose location.pathname is path; "" when none answers.
func (b *browser11) inPath(path, expr string) string {
	b.cmu.Lock()
	ids := []runtime.ExecutionContextID{}
	for id := range b.contexts {
		ids = append(ids, id)
	}
	b.cmu.Unlock()
	for _, id := range ids {
		var out string
		_ = chromedp.Run(b.ctx, chromedp.ActionFunc(func(c context.Context) error {
			v, ex, e := runtime.Evaluate(`(async()=>{if(location.pathname!==` + mustJSON(path) + `||window===window.top)return '';` + expr + `})()`).
				WithContextID(id).WithReturnByValue(true).WithAwaitPromise(true).Do(c)
			if e == nil && ex == nil {
				_ = json.Unmarshal(v.Value, &out)
			}
			return nil
		}))
		if out != "" {
			return out
		}
	}
	return ""
}

func (b *browser11) untilPath(path, what, expr string, wait time.Duration) {
	b.t.Helper()
	end := time.Now().Add(wait)
	for b.inPath(path, expr) != "ok" {
		if time.Now().After(end) {
			b.t.Fatalf("%s: not seen in %s (script errors %v)", what, wait, b.errs)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
