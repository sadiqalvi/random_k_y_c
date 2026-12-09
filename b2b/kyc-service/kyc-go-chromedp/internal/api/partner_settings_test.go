package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/branding"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// studioServer is a kyc-api with managed onboarding, the internal routes and a vault
// sealer, on store.Memory.
func studioServer(t *testing.T) (*Server, http.Handler, store.Store) {
	t.Helper()
	srv, _, _, _, st := embedServer(t)
	kms, err := vault.NewLocalKMS("studio-test")
	if err != nil {
		t.Fatal(err)
	}
	srv.WithKeyMinting("s3rv1ce", &fakeMinter{}).WithTestAccountSealer(vault.NewBlobSealer(kms))
	return srv, srv.Router(), st
}

func internalCall(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const studioTheme = `{"preset":"light","button_fill":"#0a5cff","button_text":"#ffffff","button_hover":"#0047d6","card_frame":"shadow","card_radius":12,"button_radius":8,"font":"inter","page_title":"Acme · Open your account","display_name":"Acme Securities"}`

func publish(t *testing.T, h http.Handler, partner, theme string) string {
	t.Helper()
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id="+partner, theme); w.Code != 200 {
		t.Fatalf("draft: %d %s", w.Code, w.Body)
	}
	w := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/theme/publish?partner_id="+partner, "")
	if w.Code != 200 {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	var out struct {
		ThemeID string `json:"theme_id"`
		Hash    string `json:"published_hash"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out.ThemeID
}

// Stage 3, Step 3a: only the allowlist is accepted; anything that could carry CSS, markup or
// a script is refused by field, never stored, never echoed.
func TestStudioThemeRefusesInjection(t *testing.T) {
	_, h, _ := studioServer(t)
	// Every allowlisted font is shipped since the hardening pass; a build missing one face
	// (here Poppins' 600) must still refuse the font.
	installed := branding.InstalledFonts
	branding.InstalledFonts = map[string]bool{}
	for k, v := range installed {
		branding.InstalledFonts[k] = v
	}
	delete(branding.InstalledFonts, "poppins-latin-600.woff2")
	t.Cleanup(func() { branding.InstalledFonts = installed })
	for name, body := range map[string]string{
		"unknown field":        `{"custom_css":"body{}"}`,
		"style breakout":       `{"page_title":"</style><script>alert(1)</script>"}`,
		"javascript url":       `{"button_fill":"url(javascript:alert(1))"}`,
		"import":               `{"text_color":"@import 'x'"}`,
		"short hex":            `{"button_fill":"#fff"}`,
		"named colour":         `{"button_fill":"red"}`,
		"font not offered":     `{"font":"Comic Sans"}`,
		"font not installed":   `{"font":"poppins"}`, // one face missing, above
		"radius out of range":  `{"card_radius":99}`,
		"frame":                `{"card_frame":"dashed"}`,
		"lookalike name":       `{"display_name":"pyPSX Support"}`,
		"multi-line name":      `{"display_name":"Acme\nBcc: x@y.z"}`,
		"logo never uploaded":  `{"logo":"` + strings.Repeat("a", 64) + `"}`,
		"two values":           `{} {}`,
		"preset":               `{"preset":"neon"}`,
		"semicolon in a value": `{"card_border":"#000000; background:url(x)"}`,
	} {
		w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P1", body)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "theme_invalid") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "javascript") || strings.Contains(w.Body.String(), "<script") {
			t.Errorf("%s: the refused value is echoed: %s", name, w.Body)
		}
	}
	if w := internalCall(h, "GET", "/v1/internal/kyc/partner-settings?partner_id=P1", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"themes":[]`) {
		t.Fatalf("a refused theme was stored: %s", w.Body)
	}
	if w := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/theme/publish?partner_id=P1", ""); w.Code != 409 {
		t.Fatalf("publish with no draft: %d", w.Code)
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P1&key_scope=TK_not_mine", `{}`); w.Code != 422 || !strings.Contains(w.Body.String(), "key_scope_unknown") {
		t.Fatalf("another partner's key: %d %s", w.Code, w.Body)
	}
}

// A published theme reaches the page as a text/css file named in the first response (no
// flash, no inline style); a draft never does.
func TestStudioPublishedThemeIsAStylesheet(t *testing.T) {
	srv, h, _ := studioServer(t)
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P1", `{"button_fill":"#111111","button_text":"#121212"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"pair":"button_text/button_fill"`) {
		t.Fatalf("a low contrast is a warning, not a refusal: %d %s", w.Code, w.Body)
	}
	if tid := srv.themeFor(context.Background(), "P1", ""); tid != "" {
		t.Fatal("a draft reached the page")
	}
	tid := publish(t, h, "P1", studioTheme)
	if tid == "" || tid != themeID("P1", "") || strings.Contains(tid, "P1") {
		t.Fatalf("theme id: %q", tid)
	}
	page := get(h, "/kyc/hosted/?t="+tid)
	body := page.Body.String()
	if !strings.Contains(body, `<link rel="stylesheet" href="/kyc/hosted/theme.css?t=`+tid+`&amp;v=`) || !strings.Contains(body, "<title>Acme · Open your account</title>") {
		t.Fatalf("themed page: %.600s", body)
	}
	if strings.Index(body, hostedCSSPath) > strings.Index(body, "/kyc/hosted/theme.css") {
		t.Fatal("the theme must come after pyPSX's stylesheet")
	}
	csp := page.Header().Get("Content-Security-Policy")
	if strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "font-src 'self'") || strings.Contains(body, "<style") || strings.Contains(body, " style=") {
		t.Fatalf("CSP or inline style: %s", csp)
	}
	if plain := get(h, "/kyc/hosted/").Body.String(); strings.Contains(plain, "theme.css") {
		t.Fatal("a page with no theme named has a theme")
	}
	if other := get(h, "/kyc/hosted/?t=0123456789abcdef0123").Body.String(); strings.Contains(other, "theme.css") {
		t.Fatal("an unknown theme id is shown")
	}
	start := strings.Index(body, "theme.css?t=")
	href := strings.ReplaceAll(body[start:strings.Index(body[start:], `"`)+start], "&amp;", "&")
	css := get(h, "/kyc/hosted/"+href)
	if css.Code != 200 || css.Header().Get("Content-Type") != "text/css; charset=utf-8" || css.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(css.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("theme.css: %d %v", css.Code, css.Header())
	}
	for _, want := range []string{"--brand: #0a5cff", "--btn-radius: 8px", "--card-radius: 12px", "url('/kyc/hosted/assets/fonts/inter-latin-var.woff2')", "color-scheme: light"} {
		if !strings.Contains(css.Body.String(), want) {
			t.Errorf("theme.css lacks %q", want)
		}
	}
	if stale := get(h, "/kyc/hosted/theme.css?t="+tid+"&v=old"); stale.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("an old version is cached for good: %v", stale.Header())
	}
	// An unknown theme is an empty stylesheet, not a 404 (owner, pre-deploy check 2026-12-05;
	// it was 404): TestStaleThemeLinkShowsTheLatestTheme.
	if missing := get(h, "/kyc/hosted/theme.css?t=nope"); missing.Code != 200 || missing.Header().Get("Content-Type") != "text/css; charset=utf-8" ||
		missing.Header().Get("Cache-Control") != "no-store" || strings.Contains(missing.Body.String(), "{") {
		t.Fatalf("unknown theme: %d %v", missing.Code, missing.Header())
	}
	font := get(h, "/kyc/hosted/assets/fonts/inter-latin-var.woff2")
	if font.Code != 200 || font.Header().Get("Content-Type") != "font/woff2" || font.Body.Len() < 10000 {
		t.Fatalf("font: %d %v", font.Code, font.Header())
	}
	if w := get(h, "/kyc/hosted/assets/fonts/../hosted.css"); w.Code == 200 {
		t.Fatal("a path outside the fonts")
	}
	// The handoff link names the theme, so the first paint is the partner's.
	if u := srv.hostedLink(context.Background(), store.Application{Tenant: "P1"}, "TOK"); u != "https://kyc.example.test/kyc/hosted/?t="+tid+"#TOK" {
		t.Fatalf("handoff link: %s", u)
	}
	if u := srv.hostedLink(context.Background(), store.Application{Tenant: "P2"}, "TOK"); u != "https://kyc.example.test/kyc/hosted/#TOK" {
		t.Fatalf("another partner's link: %s", u)
	}
	// The OTP email names the partner (H11): the manager's Brand reads the published name.
	if n := srv.managed.Brand(context.Background(), "P1"); n != "Acme Securities" {
		t.Fatalf("brand name: %q", n)
	}
	if n := srv.managed.Brand(context.Background(), "P2"); n != "" {
		t.Fatalf("a partner with no theme: %q", n)
	}
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, x%h, color.RGBA{10, 92, 255, 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The logo is a PNG, re-encoded by pyPSX, served as image/png with a sandbox CSP; an SVG
// (which can carry a script) is refused.
func TestStudioLogoIsAPNGOnly(t *testing.T) {
	_, h, _ := studioServer(t)
	svg := `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="10" height="10"/></svg>`
	for name, raw := range map[string][]byte{"svg": []byte(svg), "tiny": testPNG(t, 4, 4), "not an image": []byte("hello")} {
		w := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/logo?partner_id=P1", `{"png_base64":"`+base64.StdEncoding.EncodeToString(raw)+`"}`)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "logo_invalid") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	w := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/logo?partner_id=P1", `{"png_base64":"`+base64.StdEncoding.EncodeToString(testPNG(t, 120, 40))+`"}`)
	if w.Code != 201 {
		t.Fatalf("png: %d %s", w.Code, w.Body)
	}
	var out struct{ Logo, URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	logo := get(h, out.URL)
	if logo.Code != 200 || logo.Header().Get("Content-Type") != "image/png" || !strings.Contains(logo.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("logo: %d %v", logo.Code, logo.Header())
	}
	// Another partner may not use P1's logo in its theme.
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P2", `{"logo":"`+out.Logo+`"}`); w.Code != 422 {
		t.Fatalf("another partner's logo: %d", w.Code)
	}
	// The same PNG uploaded by another partner is that partner's own logo (2026-12-05: the
	// image's hash was the row key, so P2 got P1's row and its theme was refused).
	w2 := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/logo?partner_id=P2", `{"png_base64":"`+base64.StdEncoding.EncodeToString(testPNG(t, 120, 40))+`"}`)
	var out2 struct{ Logo, URL string }
	_ = json.Unmarshal(w2.Body.Bytes(), &out2)
	if w2.Code != 201 || out2.Logo == out.Logo || len(out2.Logo) != 64 {
		t.Fatalf("the same PNG for P2: %d %s", w2.Code, w2.Body)
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P2", `{"logo":"`+out2.Logo+`"}`); w.Code != 200 {
		t.Fatalf("P2's theme with its own upload of the same PNG: %d %s", w.Code, w.Body)
	}
	tid := publish(t, h, "P1", `{"logo":"`+out.Logo+`","display_name":"Acme"}`)
	page := get(h, "/kyc/hosted/?t="+tid).Body.String()
	if !strings.Contains(page, `<img id="brandLogo" src="/kyc/hosted/assets/logo/`+out.Logo+`.png" alt="Acme">`) || !strings.Contains(page, `rel="icon" type="image/png"`) {
		t.Fatalf("logo on the page: %.700s", page)
	}
	if !strings.Contains(page, "PYPSX · SECURE ONBOARDING") {
		t.Fatal("pyPSX must stay named on a branded page (H11)")
	}
}

// S1: <slug>kyc.pypsx.com, never a reserved prefix, one partner per slug.
func TestStudioSlugReservedAndUnique(t *testing.T) {
	_, h, _ := studioServer(t)
	for _, slug := range []string{"broker", "admin1", "apix", "test", "pypsx-pay", "-acme", "a_b", "x.y"} {
		if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/domain?partner_id=P1", `{"slug":"`+slug+`"}`); w.Code != 422 {
			t.Errorf("%s: %d %s", slug, w.Code, w.Body)
		}
	}
	w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/domain?partner_id=P1", `{"slug":"acme"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"host":"acmekyc.pypsx.com"`) {
		t.Fatalf("acme: %d %s", w.Code, w.Body)
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/domain?partner_id=P2", `{"slug":"acme"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "slug_taken") {
		t.Fatalf("taken: %d %s", w.Code, w.Body)
	}
	// The partner's host shows its theme with no ?t= (Step 3b, once nginx sends it here).
	publish(t, h, "P1", studioTheme)
	r := httptest.NewRequest("GET", "/kyc/hosted/", nil)
	r.Host = "acmekyc.pypsx.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "/kyc/hosted/theme.css?t="+themeID("P1", "")) {
		t.Fatal("the partner's host has no theme")
	}
	// Another partner's theme id on this host is not shown.
	publish(t, h, "P2", `{"button_fill":"#222222"}`)
	r = httptest.NewRequest("GET", "/kyc/hosted/?t="+themeID("P2", ""), nil)
	r.Host = "acmekyc.pypsx.com"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if strings.Contains(rec.Body.String(), themeID("P2", "")) {
		t.Fatal("another partner's theme on this partner's host")
	}
}

// Return addresses and embed origins: the dashboard's list wins; the environment variable
// applies only to a partner that never saved the list (migration 0030), and a saved empty
// list means none allowed (owner, Stage 3 hardening, 2026-12-05, ERRATA §4n N18).
func TestStudioListsWinOverTheEnvironment(t *testing.T) {
	embedEnv(t)
	t.Setenv("KYC_PARTNER_RETURN_URLS", `{"t1":["https://env.partner.test/done"]}`)
	srv, h, _ := studioServer(t)
	ctx := context.Background()
	if !srv.returnRegistered(ctx, "t1", "https://env.partner.test/done") || len(srv.tenantEmbedOrigins(ctx, "t1")) != 1 {
		t.Fatal("the environment fallback")
	}
	for _, bad := range []string{`{"urls":["javascript:alert(1)"]}`, `{"urls":["http://evil.test/x"]}`, `{"urls":["https://a.test/#frag"]}`, `{"urls":["https://user@a.test/"]}`, `{"urls":["data://x/y"]}`, `{"urls":["intent://x/y"]}`, `{"urls":["https://a.test/done?x=1"]}`} {
		if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/return-urls?partner_id=t1", bad); w.Code != 422 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/embed-origins?partner_id=t1", `{"origins":["https://app.partner.test/path"]}`); w.Code != 422 {
		t.Fatalf("an origin with a path: %d", w.Code)
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/return-urls?partner_id=t1", `{"urls":["https://db.partner.test/done","partnerapp://kyc/done"]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/embed-origins?partner_id=t1", `{"origins":["https://db.partner.test"]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if srv.returnRegistered(ctx, "t1", "https://env.partner.test/done") || !srv.returnRegistered(ctx, "t1", "https://db.partner.test/done") || !srv.returnRegistered(ctx, "t1", "partnerapp://kyc/done") {
		t.Fatal("the dashboard's return list must replace the environment's")
	}
	if csp := get(h, "/kyc/hosted/?embed=t1&parent=https://db.partner.test").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors https://db.partner.test;") {
		t.Fatalf("framing: %s", csp)
	}
	if csp := get(h, "/kyc/hosted/?embed=t1&parent="+embedParent).Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none';") {
		t.Fatalf("the environment's origin still frames: %s", csp)
	}
	w := internalCall(h, "GET", "/v1/internal/kyc/partner-settings?partner_id=t1", "")
	if !strings.Contains(w.Body.String(), `"return_urls_source":"dashboard"`) || !strings.Contains(w.Body.String(), `"embed_origins_source":"dashboard"`) {
		t.Fatalf("sources: %s", w.Body)
	}
	if w := internalCall(h, "GET", "/v1/internal/kyc/partner-settings?partner_id=t2", ""); !strings.Contains(w.Body.String(), `"embed_origins_source":"environment"`) {
		t.Fatalf("t2 source: %s", w.Body)
	}
	// Emptying the dashboard's list means none allowed: the environment's origin, which still
	// lists t1, never comes back.
	internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/embed-origins?partner_id=t1", `{"origins":[]}`)
	internalCall(h, "PUT", "/v1/internal/kyc/partner-settings/return-urls?partner_id=t1", `{"urls":[]}`)
	if got := srv.tenantEmbedOrigins(ctx, "t1"); len(got) != 0 {
		t.Fatalf("an emptied dashboard list fell back to the environment: %v", got)
	}
	if srv.returnRegistered(ctx, "t1", "https://env.partner.test/done") || srv.returnRegistered(ctx, "t1", "https://db.partner.test/done") {
		t.Fatal("an emptied return list still allows an address")
	}
	if csp := get(h, "/kyc/hosted/?embed=t1&parent="+embedParent).Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none';") {
		t.Fatalf("an emptied list still lets the environment's origin frame: %s", csp)
	}
	if w := internalCall(h, "GET", "/v1/internal/kyc/partner-settings?partner_id=t1", ""); !strings.Contains(w.Body.String(), `"embed_origins_source":"dashboard"`) {
		t.Fatalf("source after emptying: %s", w.Body)
	}
	// A new partner, in no environment list and with nothing saved: none allowed.
	if got := srv.tenantEmbedOrigins(ctx, "new-partner"); len(got) != 0 || srv.returnRegistered(ctx, "new-partner", "https://env.partner.test/done") {
		t.Fatal("a new partner borrowed another partner's list")
	}
}

// The studio's preview: fake data, no session, framed only by the dashboard, and its script
// takes a theme only from the dashboard's origin.
func TestStudioPreviewIsFakeAndFramedByTheDashboard(t *testing.T) {
	t.Setenv("KYC_DASHBOARD_ORIGINS", "https://broker.example.test, javascript:x")
	_, h, _ := studioServer(t)
	w := get(h, "/kyc/hosted/preview")
	csp := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || !strings.Contains(csp, "frame-ancestors https://broker.example.test;") || strings.Contains(csp, "unsafe-inline") || !strings.Contains(csp, "connect-src 'none'") {
		t.Fatalf("preview: %d %s", w.Code, csp)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-parents="https://broker.example.test"`) || strings.Contains(body, "{{") || strings.Contains(body, "<style") || strings.Contains(body, " style=") {
		t.Fatalf("preview page: %.400s", body)
	}
	for _, screen := range []string{"intake", "form", "verify", "documents", "review"} {
		if !strings.Contains(body, `data-screen="`+screen+`"`) {
			t.Errorf("screen %s missing", screen)
		}
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("the preview sets a cookie")
	}
	js := string(previewJS)
	for _, want := range []string{"ev.source !== window.parent", "parents.indexOf(ev.origin) < 0", "style.setProperty", "new FontFace"} {
		if !strings.Contains(js, want) {
			t.Errorf("preview.js lacks %q", want)
		}
	}
	if strings.Contains(js, "innerHTML") || strings.Contains(js, "eval(") || strings.Contains(js, "querySelector('#") || strings.Contains(js, "querySelector(\"#") {
		t.Fatal("preview.js writes markup, evaluates code or uses an id selector")
	}
}

// Webhook settings: https only (the dev toggle allows localhost only off production), the
// secret shown once and stored sealed, rotate, and a test event in the delivery log.
func TestWebhookSettingsSecretOnceAndSSRF(t *testing.T) {
	_, h, st := studioServer(t)
	for _, u := range []string{"http://hooks.partner.test/kyc", "https://127.0.0.1/kyc", "https://localhost/kyc", "https://169.254.169.254/latest", "https://[::1]/x", "https://metadata.internal/x", "https://user:pw@hooks.partner.test/"} {
		if w := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id=P1", `{"url":"`+u+`"}`); w.Code != 422 || !strings.Contains(w.Body.String(), "webhook_url_refused") {
			t.Errorf("%s: %d %s", u, w.Code, w.Body)
		}
	}
	if w := internalCall(h, "POST", "/v1/internal/kyc/webhook/test?partner_id=P1", ""); w.Code != 409 {
		t.Fatalf("test with no webhook: %d", w.Code)
	}
	w := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id=P1", `{"url":"https://hooks.partner.test/kyc"}`)
	var saved struct {
		Secret   string                `json:"secret"`
		Endpoint store.WebhookEndpoint `json:"endpoint"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &saved)
	if w.Code != 200 || !strings.HasPrefix(saved.Secret, "whsec_") || saved.Endpoint.SecretHint != saved.Secret[len(saved.Secret)-4:] {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	ep, _, _ := st.(store.Webhooks).WebhookEndpoint(context.Background(), "P1")
	if bytes.Contains(ep.SecretSealed, []byte(saved.Secret)) {
		t.Fatal("the secret is stored in the clear")
	}
	again := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id=P1", `{"url":"https://hooks.partner.test/v2"}`)
	if strings.Contains(again.Body.String(), "whsec_") {
		t.Fatal("the secret is shown again on an address change")
	}
	got := internalCall(h, "GET", "/v1/internal/kyc/webhook?partner_id=P1", "")
	if strings.Contains(got.Body.String(), "whsec_") || !strings.Contains(got.Body.String(), `"url":"https://hooks.partner.test/v2"`) {
		t.Fatalf("get: %s", got.Body)
	}
	rot := internalCall(h, "POST", "/v1/internal/kyc/webhook/rotate?partner_id=P1", "")
	var rotated struct{ Secret string }
	_ = json.Unmarshal(rot.Body.Bytes(), &rotated)
	if rot.Code != 200 || !strings.HasPrefix(rotated.Secret, "whsec_") || rotated.Secret == saved.Secret {
		t.Fatalf("rotate: %d %s", rot.Code, rot.Body)
	}
	if w := internalCall(h, "POST", "/v1/internal/kyc/webhook/test?partner_id=P1", ""); w.Code != 202 {
		t.Fatalf("test event: %d %s", w.Code, w.Body)
	}
	log := internalCall(h, "GET", "/v1/internal/kyc/webhook?partner_id=P1", "").Body.String()
	if !strings.Contains(log, `"event":"kyc.test"`) {
		t.Fatalf("delivery log: %s", log)
	}
	evs, _, _ := st.(store.Webhooks).WebhookDeliveries(context.Background(), "P1", 5)
	var p map[string]any
	_ = json.Unmarshal(evs[0].Payload, &p)
	if len(p) != 6 {
		t.Fatalf("the test payload has %d fields: %v", len(p), p)
	}
}

func TestWebhookDevToggleIsLocalOnly(t *testing.T) {
	t.Setenv("KYC_WEBHOOK_DEV_ALLOW_PRIVATE", "on")
	t.Setenv("KYC_HOSTED_ORIGIN", "https://kyc.pypsx.com")
	_, h, _ := studioServer(t)
	if w := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id=P1", `{"url":"http://localhost:3002/api/kyc/webhook"}`); w.Code != 422 {
		t.Fatalf("the toggle worked on a production origin: %d", w.Code)
	}
	t.Setenv("KYC_HOSTED_ORIGIN", "http://localhost:8088")
	if w := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id=P1", `{"url":"http://localhost:3002/api/kyc/webhook"}`); w.Code != 200 {
		t.Fatalf("the toggle on a local origin: %d %s", w.Code, w.Body)
	}
	if !webhooks.DevAllowPrivate() {
		t.Fatal("DevAllowPrivate")
	}
}

// Internal routes need the internal token (they are the Broker API's, never a partner's).
func TestStudioRoutesNeedTheInternalToken(t *testing.T) {
	_, h, _ := studioServer(t)
	for _, c := range [][2]string{{"GET", "/v1/internal/kyc/partner-settings?partner_id=P1"}, {"PUT", "/v1/internal/kyc/partner-settings/theme?partner_id=P1"}, {"GET", "/v1/internal/kyc/webhook?partner_id=P1"}, {"POST", "/v1/internal/kyc/webhook/rotate?partner_id=P1"}} {
		r := httptest.NewRequest(c[0], c[1], strings.NewReader(`{}`))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%s %s: %d", c[0], c[1], w.Code)
		}
	}
	if w := internalCall(h, "GET", "/v1/internal/kyc/partner-settings", ""); w.Code != 422 {
		t.Fatalf("no partner_id: %d", w.Code)
	}
}

// "Send test event" is limited to 5 a minute per partner (Stage 3 hardening, 2026-12-05):
// each is a real POST to the partner's server. Another partner has its own count.
func TestWebhookTestEventIsLimited(t *testing.T) {
	_, h, _ := studioServer(t)
	for _, p := range []string{"P1", "P2"} {
		if w := internalCall(h, "PUT", "/v1/internal/kyc/webhook?partner_id="+p, `{"url":"https://hooks.partner.test/kyc"}`); w.Code != 200 {
			t.Fatalf("save %s: %d %s", p, w.Code, w.Body)
		}
	}
	for i := 0; i < testEventsPerMinute; i++ {
		if w := internalCall(h, "POST", "/v1/internal/kyc/webhook/test?partner_id=P1", ""); w.Code != 202 {
			t.Fatalf("test event %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w := internalCall(h, "POST", "/v1/internal/kyc/webhook/test?partner_id=P1", "")
	var got struct {
		Code       string `json:"code"`
		RetryAfter int    `json:"retry_after_seconds"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 429 || got.Code != "PYPSX-2904" || got.RetryAfter < 1 || got.RetryAfter > 60 {
		t.Fatalf("the sixth test event in a minute: %d %s", w.Code, w.Body)
	}
	if w := internalCall(h, "POST", "/v1/internal/kyc/webhook/test?partner_id=P2", ""); w.Code != 202 {
		t.Fatalf("another partner's test event: %d %s", w.Code, w.Body)
	}
}

// Every font in the Branding Studio is shipped (owner, Stage 3 hardening, 2026-12-05): each
// face is served from /kyc/hosted/assets/fonts/ as font/woff2 with no cookie, its SIL OFL
// licence is beside it, and the default is pypsx.com's own Schibsted Grotesk, which
// hosted.css declares.
func TestEveryStudioFontIsBundled(t *testing.T) {
	_, h, _ := studioServer(t)
	for _, f := range branding.Fonts {
		if !branding.FontAvailable(f.Key) {
			t.Errorf("%s is offered but not installed", f.Family)
		}
		for _, face := range f.Faces {
			w := get(h, hostedAssetPrefix+"fonts/"+face.File)
			if w.Code != 200 || w.Header().Get("Content-Type") != "font/woff2" || !bytes.HasPrefix(w.Body.Bytes(), []byte("wOF2")) {
				t.Errorf("%s: %d %s", face.File, w.Code, w.Header().Get("Content-Type"))
			}
		}
	}
	for _, lic := range []string{"OFL-inter.txt", "OFL-plus-jakarta-sans.txt", "OFL-dm-sans.txt", "OFL-poppins.txt", "OFL-roboto.txt", "OFL-schibsted-grotesk.txt"} {
		b, err := os.ReadFile("hosted/fonts/" + lic)
		if err != nil || !bytes.Contains(b, []byte("SIL Open Font License")) {
			t.Errorf("licence %s: %v", lic, err)
		}
	}
	if branding.DefaultFont != "schibsted-grotesk" {
		t.Fatalf("default font %q", branding.DefaultFont)
	}
	if !strings.Contains(string(hostedCSS), "font-family: 'Schibsted Grotesk'") || !strings.Contains(string(hostedCSS), "var(--font, 'Schibsted Grotesk'") {
		t.Fatal("hosted.css does not make Schibsted Grotesk the default")
	}
	for _, x := range []string{"../hosted.css", "inter-latin-var.woff3", "OFL-inter.txt"} {
		if w := get(h, hostedAssetPrefix+"fonts/"+x); w.Code == 200 {
			t.Errorf("%s served as a font", x)
		}
	}
}

// The embedded page's first paint is the partner's (Stage 3 hardening, 2026-12-05): the
// embed link names the theme (?t=, a non-secret hash, as a ?b=<slug> would), so the first
// GET, before any session exists, already links theme.css and shows the logo. theme.css, the
// logo and the fonts are public by hash: no cookie is needed or set, so a browser that blocks
// third-party cookies in the partner's frame loads them all.
func TestEmbeddedFirstPaintNeedsNoCookie(t *testing.T) {
	embedEnv(t)
	srv, h, _ := studioServer(t)
	w := internalCall(h, "POST", "/v1/internal/kyc/partner-settings/logo?partner_id=t1", `{"png_base64":"`+base64.StdEncoding.EncodeToString(testPNG(t, 120, 40))+`"}`)
	var logo struct{ Logo, URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &logo)
	if w.Code != 201 || logo.Logo == "" {
		t.Fatalf("logo: %d %s", w.Code, w.Body)
	}
	tid := publish(t, h, "t1", strings.Replace(studioTheme, `"preset":"light"`, `"preset":"light","logo":"`+logo.Logo+`"`, 1))
	link := srv.embedLink(context.Background(), store.Application{Tenant: "t1"}, "TOK")
	if !strings.Contains(link, "?embed=t1&t="+tid+"#TOK") {
		t.Fatalf("the embed link does not name the theme: %s", link)
	}
	first := get(h, "/kyc/hosted/?embed=t1&parent="+embedParent+"&t="+tid)
	body := first.Body.String()
	head := body[:strings.Index(body, "<main>")+1] // before any content: the page has no <body> tag
	if !strings.Contains(head, `/kyc/hosted/theme.css?t=`+tid) || !strings.Contains(body, `<img id="brandLogo" src="/kyc/hosted/assets/logo/`+logo.Logo+`.png"`) {
		t.Fatalf("the first paint is not themed: %.500s", body)
	}
	if !strings.Contains(first.Header().Get("Content-Security-Policy"), "frame-ancestors "+embedParent+";") {
		t.Fatalf("framing: %s", first.Header().Get("Content-Security-Policy"))
	}
	start := strings.Index(body, "/kyc/hosted/theme.css?t=")
	css := strings.ReplaceAll(body[start:start+strings.Index(body[start:], `"`)], "&amp;", "&")
	for _, path := range []string{css, "/kyc/hosted/assets/logo/" + logo.Logo + ".png", hostedAssetPrefix + "fonts/inter-latin-var.woff2", hostedCSSPath} {
		r := get(h, path) // httptest sends no cookie
		if r.Code != 200 || r.Header().Get("Set-Cookie") != "" || strings.Contains(strings.ToLower(r.Header().Get("Vary")), "cookie") {
			t.Errorf("%s without a cookie: %d set-cookie=%q vary=%q", path, r.Code, r.Header().Get("Set-Cookie"), r.Header().Get("Vary"))
		}
	}
	if first.Header().Get("Set-Cookie") != "" {
		t.Fatal("the first GET of the embedded page set a cookie")
	}
}

// themeHref is the theme stylesheet a page names, "" for none.
func themeHref(page string) string {
	start := strings.Index(page, "/kyc/hosted/theme.css?t=")
	if start < 0 {
		return ""
	}
	return strings.ReplaceAll(page[start:strings.Index(page[start:], `"`)+start], "&amp;", "&")
}

// A link made before the partner published again (pre-deploy check, owner 2026-12-05): ?t= is
// the theme's place (partner and key scope), not its version, so it names the latest published
// theme; the version is v=, and an old v= gets the latest stylesheet, never cached for good. An
// id no longer published shows pyPSX's look (embedded: the partner's own theme), and its
// stylesheet is empty, never a 404. The page answers 200 in every case.
func TestStaleThemeLinkShowsTheLatestTheme(t *testing.T) {
	t.Setenv("KYC_PARTNER_EMBED_ORIGINS", `{"P1":["`+embedParent+`"]}`)
	_, h, _ := studioServer(t)
	tid := publish(t, h, "P1", studioTheme)
	first := themeHref(get(h, "/kyc/hosted/?t="+tid).Body.String())
	if first == "" {
		t.Fatal("the first theme is not named")
	}
	if again := publish(t, h, "P1", strings.Replace(studioTheme, "#0a5cff", "#7c3aed", 1)); again != tid {
		t.Fatalf("publishing again changed the link's theme id: %s, %s", tid, again)
	}
	page := get(h, "/kyc/hosted/?t="+tid)
	now := themeHref(page.Body.String())
	if page.Code != 200 || now == "" || now == first {
		t.Fatalf("the old link after the new publish: %d %q (was %q)", page.Code, now, first)
	}
	old := get(h, first)
	if old.Code != 200 || !strings.Contains(old.Body.String(), "#7c3aed") || old.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("the old version's stylesheet: %d %v", old.Code, old.Header())
	}
	gone := "0123456789abcdef0123"
	plain := get(h, "/kyc/hosted/?t="+gone)
	if plain.Code != 200 || themeHref(plain.Body.String()) != "" || !strings.Contains(plain.Body.String(), hostedCSSPath) {
		t.Fatalf("an id no longer published: %d", plain.Code)
	}
	if emb := get(h, "/kyc/hosted/?t="+gone+"&embed=P1&parent="+embedParent); emb.Code != 200 || !strings.Contains(themeHref(emb.Body.String()), "t="+tid) {
		t.Fatalf("embedded with an id no longer published: %d %q", emb.Code, themeHref(emb.Body.String()))
	}
	if css := get(h, "/kyc/hosted/theme.css?t="+gone+"&v=old"); css.Code != 200 || css.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("its stylesheet: %d", css.Code)
	}
}
