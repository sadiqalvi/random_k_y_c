package api

// Partner settings (Stage 3, 2026-12-04; HOSTED_ROADMAP.md Step 3a, owner H2, H10, H11):
// the branding studio, the domain and integration settings and the webhooks of the partner
// dashboard's KYC tab, and what the hosted page serves from them.
//
// Public, on the hosted page's host (nginx's /kyc/ block):
//
//	GET /kyc/hosted/theme.css?t=<theme id>&v=<hash>   a partner's published theme (text/css)
//	GET /kyc/hosted/assets/logo/<sha256>.png          a partner's logo (image/png, rewritten)
//	GET /kyc/hosted/assets/fonts/<file>.woff2         the allowlisted self-hosted fonts
//	GET /kyc/hosted/preview                           the studio's sneak peek: fake data only
//
// Internal (the Broker API, for the logged-in partner; PYPSX-KYC-INTERNAL-TOKEN):
//
//	GET    /v1/internal/kyc/partner-settings?partner_id=
//	PUT    /v1/internal/kyc/partner-settings/theme?partner_id=&key_scope=      save a draft
//	POST   /v1/internal/kyc/partner-settings/theme/publish?partner_id=&key_scope=
//	POST   /v1/internal/kyc/partner-settings/logo?partner_id=                 {png_base64}
//	PUT    /v1/internal/kyc/partner-settings/domain?partner_id=               {slug}
//	PUT    /v1/internal/kyc/partner-settings/return-urls?partner_id=          {urls}
//	PUT    /v1/internal/kyc/partner-settings/embed-origins?partner_id=        {origins}
//	GET    /v1/internal/kyc/webhook?partner_id=                               endpoint + delivery log
//	PUT    /v1/internal/kyc/webhook?partner_id=                               {url, active}
//	POST   /v1/internal/kyc/webhook/rotate?partner_id=
//	POST   /v1/internal/kyc/webhook/test?partner_id=

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/branding"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

//go:embed hosted/fonts/*.woff2 hosted/preview.html hosted/preview.js
var studioFiles embed.FS

var (
	fontFiles   = map[string][]byte{}
	previewPage []byte
	previewJS   []byte
)

func init() {
	entries, _ := fs.ReadDir(studioFiles, "hosted/fonts")
	for _, e := range entries {
		b, err := studioFiles.ReadFile("hosted/fonts/" + e.Name())
		if err != nil {
			panic("font missing: " + e.Name())
		}
		fontFiles[e.Name()] = b
		branding.InstalledFonts[e.Name()] = true
	}
	var err error
	if previewJS, err = studioFiles.ReadFile("hosted/preview.js"); err != nil {
		panic("preview.js missing")
	}
	if previewPage, err = studioFiles.ReadFile("hosted/preview.html"); err != nil {
		panic("preview.html missing")
	}
	sum := sha256.Sum256(previewJS)
	name := "preview." + hex.EncodeToString(sum[:])[:12] + ".js"
	hostedAssets[name] = hostedAsset{body: previewJS, ctype: "text/javascript; charset=utf-8", hashed: true}
	previewPage = []byte(strings.NewReplacer("{{CSS}}", hostedCSSPath, "{{JS}}", hostedAssetPrefix+name).Replace(string(previewPage)))
}

// brandCache keeps what every hosted request would otherwise read from Postgres for 30
// seconds; a dashboard change empties it at once (one kyc-api).
type brandCache struct {
	mu      sync.Mutex
	at      time.Time
	themes  map[string]store.ThemeRow // theme id -> published row
	embeds  map[string]cached
	returns map[string]cached
}

// cached is the dashboard's list of a tenant as last read; managed false means it has none,
// and then the environment variable is read on each call (it is the operators', and cheap).
type cached struct {
	values  []string
	managed bool
	at      time.Time
}

const brandTTL = 30 * time.Second

func (s *Server) brandState() *brandCache {
	s.brandOnce.Do(func() { s.brand = &brandCache{embeds: map[string]cached{}, returns: map[string]cached{}} })
	return s.brand
}

func (s *Server) settingsStore() (store.PartnerSettings, bool) {
	ps, ok := s.st.(store.PartnerSettings)
	return ps, ok
}

func (s *Server) forgetBrand() {
	c := s.brandState()
	c.mu.Lock()
	c.themes, c.embeds, c.returns = nil, map[string]cached{}, map[string]cached{}
	c.mu.Unlock()
}

// themeID is a published theme's public name: opaque, stable, and naming no partner.
func themeID(tenant, scope string) string {
	sum := sha256.Sum256([]byte("kyc-theme\x00" + tenant + "\x00" + scope))
	return hex.EncodeToString(sum[:])[:20]
}

func (s *Server) publishedThemes(ctx context.Context) map[string]store.ThemeRow {
	c := s.brandState()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.themes != nil && time.Since(c.at) < brandTTL {
		return c.themes
	}
	out := map[string]store.ThemeRow{}
	if ps, ok := s.settingsStore(); ok {
		if rows, err := ps.PublishedThemes(ctx); err == nil {
			for _, r := range rows {
				out[themeID(r.Tenant, r.KeyScope)] = r
			}
		}
	}
	c.themes, c.at = out, time.Now()
	return out
}

// publishedTheme decodes and checks a published row again (a row written by hand, or by an
// older rule, never reaches the page unchecked).
func publishedTheme(r store.ThemeRow) (branding.Theme, bool) {
	if r.Published == nil {
		return branding.Theme{}, false
	}
	th, err := branding.Decode(r.Published)
	if err != nil {
		return branding.Theme{}, false
	}
	th.Normalize()
	if len(th.Validate()) > 0 {
		return branding.Theme{}, false
	}
	return th, true
}

// themeFor is the theme id an application's pages use: its key's own theme, else the
// partner's, else none.
func (s *Server) themeFor(ctx context.Context, tenant, tradingKey string) string {
	themes := s.publishedThemes(ctx)
	if tradingKey != "" {
		if _, ok := themes[themeID(tenant, tradingKey)]; ok {
			return themeID(tenant, tradingKey)
		}
	}
	if _, ok := themes[themeID(tenant, "")]; ok {
		return themeID(tenant, "")
	}
	return ""
}

// hostedLink is the hosted page's address for a handoff token, with the application's
// theme named in the query so the first paint is already the partner's (no flash).
func (s *Server) hostedLink(ctx context.Context, a store.Application, token string) string {
	if tid := s.themeFor(ctx, a.Tenant, a.TradingKeyID); tid != "" {
		return s.hostedOrigin + "/kyc/hosted/?t=" + tid + "#" + token
	}
	return s.hostedOrigin + "/kyc/hosted/#" + token
}

// requestTheme is the theme a GET of the hosted page shows: the partner's host
// (<slug>kyc.pypsx.com, Step 3b), else ?t=, else the embed tenant's.
func (s *Server) requestTheme(r *http.Request) (string, branding.Theme, bool) {
	ctx := r.Context()
	themes := s.publishedThemes(ctx)
	tenant := ""
	if ps, ok := s.settingsStore(); ok {
		if slug := branding.SlugFromHost(r.Host); slug != "" {
			tenant, _ = ps.TenantBySlug(ctx, slug)
		}
	}
	tid := r.URL.Query().Get("t")
	if row, ok := themes[tid]; ok && (tenant == "" || row.Tenant == tenant) {
		th, ok := publishedTheme(row)
		return tid, th, ok
	}
	if tenant == "" {
		if t, parent := s.embedAncestor(r); parent != "" {
			tenant = t
		}
	}
	if tenant != "" {
		if row, ok := themes[themeID(tenant, "")]; ok {
			th, ok := publishedTheme(row)
			return themeID(tenant, ""), th, ok
		}
	}
	return "", branding.Theme{}, false
}

// brandPage is the hosted page with a theme: its stylesheet after pyPSX's (same
// specificity, later wins), its logo as the favicon and above the title, and its title. Every
// value written is from the checked theme and escaped; the CSP is unchanged.
func brandPage(page []byte, tid string, th branding.Theme) []byte {
	p := string(page)
	link := `<link rel="stylesheet" href="` + hostedCSSPath + `">`
	head := link + "\n" + `<link rel="stylesheet" href="/kyc/hosted/theme.css?t=` + tid + `&amp;v=` + th.Hash() + `">`
	if th.Logo != "" {
		head += "\n" + `<link rel="icon" type="image/png" href="/kyc/hosted/assets/logo/` + th.Logo + `.png">`
	}
	p = strings.Replace(p, link, head, 1)
	if th.PageTitle != "" {
		p = strings.Replace(p, "<title>pyPSX · Verify and continue</title>", "<title>"+html.EscapeString(th.PageTitle)+"</title>", 1)
	}
	if th.Logo != "" {
		alt := th.DisplayName
		if alt == "" {
			alt = "Logo"
		}
		p = strings.Replace(p, `<h1 id="pageTitle">`, `<img id="brandLogo" src="/kyc/hosted/assets/logo/`+th.Logo+`.png" alt="`+html.EscapeString(alt)+`">`+"\n"+`<h1 id="pageTitle">`, 1)
	}
	return []byte(p)
}

// partnerDisplayName is the published display name for the OTP emails ("" for none).
func (s *Server) partnerDisplayName(ctx context.Context, tenant string) string {
	if row, ok := s.publishedThemes(ctx)[themeID(tenant, "")]; ok {
		if th, ok := publishedTheme(row); ok {
			return th.DisplayName
		}
	}
	return ""
}

// tenantEmbedOrigins: the dashboard's embed origins, else KYC_PARTNER_EMBED_ORIGINS.
func (s *Server) tenantEmbedOrigins(ctx context.Context, tenant string) []string {
	if tenant == "" {
		return nil
	}
	return s.cachedList(ctx, tenant, true)
}

// returnRegistered: raw is one of the tenant's return addresses (the dashboard's, else
// KYC_PARTNER_RETURN_URLS), byte for byte.
func (s *Server) returnRegistered(ctx context.Context, tenant, raw string) bool {
	for _, v := range s.cachedList(ctx, tenant, false) {
		if v == raw {
			return true
		}
	}
	return false
}

func (s *Server) cachedList(ctx context.Context, tenant string, embeds bool) []string {
	c := s.brandState()
	c.mu.Lock()
	m := c.returns
	if embeds {
		m = c.embeds
	}
	v, ok := m[tenant]
	c.mu.Unlock()
	if !ok || time.Since(v.at) >= brandTTL {
		before := v
		v = cached{at: time.Now()}
		if ps, has := s.settingsStore(); has {
			var err error
			if embeds {
				v.values, v.managed, err = ps.EmbedOrigins(ctx, tenant)
			} else {
				v.values, v.managed, err = ps.ReturnURLs(ctx, tenant)
			}
			if err != nil {
				// A failed read is not "none registered" (2026-12-06: after a restart the first read
				// failed and every handoff for 30 s had no embed_url). The last good list stays;
				// with none, the read is tried again after 2 s, not on every request (a down
				// database is not asked on each call).
				log.Printf("[settings] tenant=%s embeds=%v read failed: %v", tenant, embeds, err)
				if ok && before.managed {
					v = cached{at: time.Now(), values: before.values, managed: true}
				} else {
					v = cached{at: time.Now().Add(2*time.Second - brandTTL)}
				}
			}
		}
		c.mu.Lock()
		m[tenant] = v
		c.mu.Unlock()
	}
	values := v.values
	if !v.managed {
		if embeds {
			values = embedOrigins(tenant)
		} else {
			values = envReturnURLs(tenant)
		}
	}
	if !embeds {
		return values
	}
	kept := []string{}
	for _, o := range values {
		if bareOrigin(o) {
			kept = append(kept, o)
		}
	}
	return kept
}

// ---- public routes ------------------------------------------------------------------------

func (s *Server) registerStudioPublic(r chi.Router) {
	r.Get("/kyc/hosted/theme.css", s.themeCSS)
	r.Get(hostedAssetPrefix+"logo/{file}", s.logoFile)
	r.Get(hostedAssetPrefix+"fonts/{file}", s.fontFile)
	r.Get("/kyc/hosted/preview", s.preview)
}

func (s *Server) themeCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	row, ok := s.publishedThemes(r.Context())[r.URL.Query().Get("t")]
	th, valid := publishedTheme(row)
	if !ok || !valid || s.managed == nil {
		// No such published theme (an id no longer published, or never): an empty stylesheet,
		// not a 404, so a page that named it keeps pyPSX's look with no error (owner, pre-deploy
		// check 2026-12-05). The page itself never names an unknown id (requestTheme).
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte("/* no theme: pyPSX's look */\n"))
		return
	}
	if r.URL.Query().Get("v") == th.Hash() {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Write(th.CSS())
}

func (s *Server) logoFile(w http.ResponseWriter, r *http.Request) {
	sha, ok := strings.CutSuffix(chi.URLParam(r, "file"), ".png")
	ps, has := s.settingsStore()
	if !ok || len(sha) != 64 || !has || s.managed == nil {
		http.NotFound(w, r)
		return
	}
	_, png, found, err := ps.Logo(r.Context(), sha)
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Write(png)
}

func (s *Server) fontFile(w http.ResponseWriter, r *http.Request) {
	b, ok := fontFiles[chi.URLParam(r, "file")]
	if !ok || s.managed == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Write(b)
}

// dashboardOrigins may frame the preview and post themes to it (KYC_DASHBOARD_ORIGINS,
// space or comma separated bare origins; broker.pypsx.com when unset).
func dashboardOrigins() []string {
	raw := os.Getenv("KYC_DASHBOARD_ORIGINS")
	if strings.TrimSpace(raw) == "" {
		raw = "https://broker.pypsx.com"
	}
	var out []string
	for _, o := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		if bareOrigin(o) {
			out = append(out, o)
		}
	}
	return out
}

// preview is the studio's sneak peek: the hosted page's stylesheet with fake screens, no
// session, no cookie read or set, framed only by the dashboard. Its script takes a theme
// from a postMessage of the dashboard's origin only and sets the same custom properties
// theme.css would, after the same checks.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	if s.managed == nil {
		http.NotFound(w, r)
		return
	}
	origins := dashboardOrigins()
	ancestors := "'none'"
	if len(origins) > 0 {
		ancestors = strings.Join(origins, " ")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'none'; frame-ancestors "+ancestors+"; base-uri 'none'; form-action 'none'")
	fonts := []map[string]any{}
	for _, f := range branding.Fonts {
		faces := []map[string]string{}
		for _, face := range f.Faces {
			faces = append(faces, map[string]string{"file": face.File, "weight": face.Weight})
		}
		fonts = append(fonts, map[string]any{"key": f.Key, "family": f.Family, "faces": faces, "installed": branding.FontAvailable(f.Key), "default": f.Key == branding.DefaultFont})
	}
	fj, _ := json.Marshal(fonts)
	page := strings.NewReplacer("{{PARENTS}}", html.EscapeString(strings.Join(origins, " ")), "{{FONTS}}", html.EscapeString(string(fj))).Replace(string(previewPage))
	w.Write([]byte(page))
}

// ---- internal routes (the dashboard's KYC tab) ---------------------------------------------

func (s *Server) registerPartnerSettings(r chi.Router) {
	r.Get("/v1/internal/kyc/partner-settings", s.getPartnerSettings)
	r.Put("/v1/internal/kyc/partner-settings/theme", s.saveThemeDraft)
	r.Post("/v1/internal/kyc/partner-settings/theme/publish", s.publishTheme)
	r.Post("/v1/internal/kyc/partner-settings/logo", s.uploadLogo)
	r.Put("/v1/internal/kyc/partner-settings/domain", s.saveDomain)
	r.Put("/v1/internal/kyc/partner-settings/return-urls", s.saveReturnURLs)
	r.Put("/v1/internal/kyc/partner-settings/embed-origins", s.saveEmbedOrigins)
	r.Get("/v1/internal/kyc/webhook", s.getWebhook)
	r.Put("/v1/internal/kyc/webhook", s.saveWebhook)
	r.Post("/v1/internal/kyc/webhook/rotate", s.rotateWebhook)
	r.Post("/v1/internal/kyc/webhook/test", s.testWebhook)
}

// settingsRequest checks partner_id and the store; it answers the refusal itself.
func (s *Server) settingsRequest(w http.ResponseWriter, r *http.Request) (string, store.PartnerSettings, bool) {
	partner := r.URL.Query().Get("partner_id")
	if partner == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "partner_id required")
		return "", nil, false
	}
	ps, ok := s.settingsStore()
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "partner settings are not available on this store")
		return "", nil, false
	}
	return partner, ps, true
}

// actor is who changed a setting, as the Broker API names them (for updated_by only).
func actor(r *http.Request) string {
	a := strings.TrimSpace(r.Header.Get("X-PyPSX-Actor"))
	if len(a) > 200 || strings.ContainsAny(a, "\r\n") {
		return ""
	}
	return a
}

// keyScope checks key_scope: "" (every key) or the trading key of one of the partner's KYC keys.
func (s *Server) keyScope(w http.ResponseWriter, r *http.Request, partner string) (string, bool) {
	scope := r.URL.Query().Get("key_scope")
	if scope == "" {
		return "", true
	}
	keys, err := s.st.ListAPIKeys(r.Context(), partner)
	if err == nil {
		for _, k := range keys {
			if k.TradingKeyID == scope && k.IsActive {
				return scope, true
			}
		}
	}
	refuse(w, http.StatusUnprocessableEntity, "PYPSX-2413", "key_scope_unknown", "key_scope must be the trading key of one of your active KYC keys.")
	return "", false
}

type themeView struct {
	store.ThemeRow
	ThemeID  string             `json:"theme_id"`
	Warnings []branding.Warning `json:"warnings"`
}

func (s *Server) getPartnerSettings(w http.ResponseWriter, r *http.Request) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := ps.Themes(ctx, partner)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "settings unavailable")
		return
	}
	themes := []themeView{}
	for _, row := range rows {
		v := themeView{ThemeRow: row, ThemeID: themeID(partner, row.KeyScope), Warnings: []branding.Warning{}}
		if th, err := branding.Decode(row.Draft); err == nil {
			th.Normalize()
			if w := th.Warnings(); w != nil {
				v.Warnings = w
			}
		}
		themes = append(themes, v)
	}
	slug, _ := ps.TenantSlug(ctx, partner)
	host := ""
	if slug != "" {
		host, _ = branding.Slug(slug)
	}
	returns, rm, _ := ps.ReturnURLs(ctx, partner)
	embeds, em, _ := ps.EmbedOrigins(ctx, partner)
	source := func(managed bool, env []string) string {
		switch {
		case managed:
			return "dashboard"
		case len(env) > 0:
			return "environment"
		}
		return "none"
	}
	if !rm {
		returns = envReturnURLs(partner)
	}
	if !em {
		embeds = embedOrigins(partner)
	}
	fonts := []map[string]any{}
	for _, f := range branding.Fonts {
		fonts = append(fonts, map[string]any{"key": f.Key, "family": f.Family, "installed": branding.FontAvailable(f.Key), "default": f.Key == branding.DefaultFont})
	}
	writeJSON(w, 200, map[string]any{
		"themes": themes, "slug": slug, "host": host,
		"return_urls": nonNil(returns), "return_urls_source": source(rm, returns),
		"embed_origins": nonNil(embeds), "embed_origins_source": source(em, embeds),
		"fonts": fonts, "preview_url": s.hostedOrigin + "/kyc/hosted/preview", "hosted_origin": s.hostedOrigin,
		"min_contrast": branding.MinContrast,
	})
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// readTheme decodes and checks a theme body; it answers a refusal itself.
func (s *Server) readTheme(w http.ResponseWriter, r *http.Request, partner string, ps store.PartnerSettings) (branding.Theme, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		refuse(w, 422, "PYPSX-2413", "invalid_body", "The theme is not valid JSON or is too large.")
		return branding.Theme{}, false
	}
	th, err := branding.Decode(raw)
	if err != nil {
		refuse(w, 422, "PYPSX-2413", "theme_invalid", "The theme has a field that is not offered.")
		return branding.Theme{}, false
	}
	th.Normalize()
	errs := th.Validate()
	if th.Logo != "" && len(errs) == 0 {
		owner, _, found, err := ps.Logo(r.Context(), th.Logo)
		if err != nil || !found || owner != partner {
			errs = append(errs, branding.FieldError{Field: "logo", Reason: "upload a PNG first"})
		}
	}
	if len(errs) > 0 {
		writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "state": "theme_invalid", "detail": "Some values are not accepted.", "fields": errs})
		return branding.Theme{}, false
	}
	return th, true
}

func (s *Server) saveThemeDraft(w http.ResponseWriter, r *http.Request) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	scope, ok := s.keyScope(w, r, partner)
	if !ok {
		return
	}
	th, ok := s.readTheme(w, r, partner, ps)
	if !ok {
		return
	}
	raw, _ := json.Marshal(th)
	if err := ps.SaveThemeDraft(r.Context(), partner, scope, raw, actor(r)); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not save the draft")
		return
	}
	warnings := th.Warnings()
	if warnings == nil {
		warnings = []branding.Warning{}
	}
	writeJSON(w, 200, map[string]any{"draft": th, "warnings": warnings, "key_scope": scope})
}

func (s *Server) publishTheme(w http.ResponseWriter, r *http.Request) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	scope, ok := s.keyScope(w, r, partner)
	if !ok {
		return
	}
	row, found, err := ps.Theme(r.Context(), partner, scope)
	if err != nil || !found {
		refuse(w, 409, "PYPSX-2413", "no_draft", "Save a draft before publishing.")
		return
	}
	th, err := branding.Decode(row.Draft)
	if err == nil {
		th.Normalize()
	}
	if err != nil || len(th.Validate()) > 0 {
		refuse(w, 422, "PYPSX-2413", "theme_invalid", "The draft has values that are not accepted. Save it again.")
		return
	}
	raw, _ := json.Marshal(th)
	if err := ps.PublishTheme(r.Context(), partner, scope, raw, th.Hash(), actor(r)); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not publish")
		return
	}
	s.forgetBrand()
	writeJSON(w, 200, map[string]any{"published": th, "published_hash": th.Hash(), "theme_id": themeID(partner, scope), "key_scope": scope})
}

func (s *Server) uploadLogo(w http.ResponseWriter, r *http.Request) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	var b struct {
		PNGBase64 string `json:"png_base64"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, branding.MaxLogoBytes*2)).Decode(&b); err != nil {
		refuse(w, 422, "PYPSX-2413", "invalid_body", "Send the logo as png_base64.")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(b.PNGBase64)
	if err != nil {
		refuse(w, 422, "PYPSX-2413", "logo_invalid", "The logo is not valid base64.")
		return
	}
	png, sha, err := branding.CheckLogo(raw)
	if err != nil {
		refuse(w, 422, "PYPSX-2413", "logo_invalid", err.Error())
		return
	}
	id := logoID(partner, sha)
	if err := ps.PutLogo(r.Context(), partner, id, png); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not store the logo")
		return
	}
	writeJSON(w, 201, map[string]any{"logo": id, "url": "/kyc/hosted/assets/logo/" + id + ".png", "bytes": len(png)})
}

// logoID names a partner's logo: the SHA-256 of the partner and the image's own SHA-256.
// The image's hash alone was the row key, so a second partner uploading the same PNG got the
// first partner's row, and its theme was refused ("upload a PNG first"; found 2026-12-05 by a
// store test re-run). One partner's same image is still one row.
func logoID(partner, imageSHA string) string {
	sum := sha256.Sum256([]byte("kyc-logo\x00" + partner + "\x00" + imageSHA))
	return hex.EncodeToString(sum[:])
}

func (s *Server) saveDomain(w http.ResponseWriter, r *http.Request) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	var b struct {
		Slug string `json:"slug"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
		refuse(w, 422, "PYPSX-2413", "invalid_body", "Send {\"slug\": \"...\"}.")
		return
	}
	slug := strings.ToLower(strings.TrimSpace(b.Slug))
	host := ""
	if slug != "" {
		var why string
		if host, why = branding.Slug(slug); why != "" {
			writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "state": "slug_invalid", "detail": why, "field": "slug"})
			return
		}
	}
	if err := ps.SetTenantSlug(r.Context(), partner, slug); errors.Is(err, store.ErrSlugTaken) {
		writeJSON(w, 409, map[string]any{"code": "PYPSX-2413", "state": "slug_taken", "detail": "This subdomain is taken.", "field": "slug"})
		return
	} else if err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not save the subdomain")
		return
	}
	s.forgetBrand()
	writeJSON(w, 200, map[string]any{"slug": slug, "host": host, "live": false, "note": "The subdomain is reserved for you. It starts to answer when pyPSX connects it (Step 3b)."})
}

// returnURLRule: an absolute https address (http on this machine for local tests) or a
// partner app's own scheme (partnerapp://kyc/done, as KYC_PARTNER_RETURN_URLS has allowed
// since D8); no query, fragment or user name, at most 2048 characters. Schemes that run code or
// read local data in a browser are refused.
func returnURLRule(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.String() != raw {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	case "javascript", "data", "vbscript", "file", "blob", "about", "ftp", "ws", "wss", "intent", "chrome", "filesystem":
		return false
	}
	return appScheme.MatchString(u.Scheme)
}

// appScheme is a custom app scheme: lower-case letters, digits, '+', '-', '.', from 3 to 32.
var appScheme = regexp.MustCompile(`^[a-z][a-z0-9+.-]{2,31}$`)

func (s *Server) saveList(w http.ResponseWriter, r *http.Request, field string, rule func(string) bool, save func(context.Context, store.PartnerSettings, string, []string) error) {
	partner, ps, ok := s.settingsRequest(w, r)
	if !ok {
		return
	}
	var b map[string][]string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b); err != nil {
		refuse(w, 422, "PYPSX-2413", "invalid_body", "Send {\""+field+"\": [...]}.")
		return
	}
	values := b[field]
	if len(values) > 10 {
		writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "state": "too_many", "detail": "At most 10.", "field": field})
		return
	}
	for i, v := range values {
		values[i] = strings.TrimSpace(v)
		if !rule(values[i]) {
			writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "state": "not_accepted", "detail": "Not accepted: an absolute https address (or, for return addresses, your app's own scheme) with no query or fragment.", "field": field, "index": i})
			return
		}
	}
	if err := save(r.Context(), ps, partner, values); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not save")
		return
	}
	s.forgetBrand()
	writeJSON(w, 200, map[string]any{field: nonNil(values)})
}

func (s *Server) saveReturnURLs(w http.ResponseWriter, r *http.Request) {
	s.saveList(w, r, "urls", returnURLRule, func(ctx context.Context, ps store.PartnerSettings, p string, v []string) error {
		return ps.SetReturnURLs(ctx, p, v)
	})
}

func (s *Server) saveEmbedOrigins(w http.ResponseWriter, r *http.Request) {
	s.saveList(w, r, "origins", bareOrigin, func(ctx context.Context, ps store.PartnerSettings, p string, v []string) error {
		return ps.SetEmbedOrigins(ctx, p, v)
	})
}

// ---- webhooks -------------------------------------------------------------------------------

func (s *Server) webhookRequest(w http.ResponseWriter, r *http.Request) (string, store.Webhooks, bool) {
	partner := r.URL.Query().Get("partner_id")
	if partner == "" {
		writeErr(w, 422, "PYPSX-2413", "partner_id required")
		return "", nil, false
	}
	wh, ok := s.st.(store.Webhooks)
	if !ok || s.testSealer == nil {
		writeErr(w, 503, "PYPSX-2901", "webhooks need the vault key on this server")
		return "", nil, false
	}
	return partner, wh, true
}

func (s *Server) getWebhook(w http.ResponseWriter, r *http.Request) {
	partner, wh, ok := s.webhookRequest(w, r)
	if !ok {
		return
	}
	ep, found, err := wh.WebhookEndpoint(r.Context(), partner)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "webhook unavailable")
		return
	}
	evs, at, _ := wh.WebhookDeliveries(r.Context(), partner, 50)
	if evs == nil {
		evs = []store.WebhookEvent{}
	}
	if at == nil {
		at = []store.WebhookAttempt{}
	}
	out := map[string]any{"configured": found, "events": webhooks.Events, "deliveries": evs, "attempts": at,
		"signature_header": webhooks.SignatureHeader, "dev_private_addresses": webhooks.DevAllowPrivate()}
	if found {
		out["endpoint"] = ep
	}
	writeJSON(w, 200, out)
}

func (s *Server) newSealedSecret(ctx context.Context, partner string) (string, []byte, error) {
	secret := webhooks.NewSecret()
	sealed, err := s.testSealer.Seal(ctx, webhooks.SecretAAD(partner), []byte(secret))
	return secret, sealed, err
}

func (s *Server) saveWebhook(w http.ResponseWriter, r *http.Request) {
	partner, wh, ok := s.webhookRequest(w, r)
	if !ok {
		return
	}
	var b struct {
		URL    string `json:"url"`
		Active *bool  `json:"active"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b); err != nil {
		refuse(w, 422, "PYPSX-2413", "invalid_body", "Send {\"url\": \"https://...\", \"active\": true}.")
		return
	}
	b.URL = strings.TrimSpace(b.URL)
	if err := webhooks.CheckURL(b.URL, webhooks.DevAllowPrivate()); err != nil {
		writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "state": "webhook_url_refused", "detail": "The webhook address is not accepted: " + err.Error() + ".", "field": "url"})
		return
	}
	ctx := r.Context()
	ep, found, err := wh.WebhookEndpoint(ctx, partner)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "webhook unavailable")
		return
	}
	secret := ""
	if !found {
		var sealed []byte
		if secret, sealed, err = s.newSealedSecret(ctx, partner); err != nil {
			writeErr(w, 500, "PYPSX-2901", "could not make a signing secret")
			return
		}
		ep = store.WebhookEndpoint{Tenant: partner, SecretSealed: sealed, SecretHint: webhooks.Hint(secret), Active: true}
	}
	ep.URL = b.URL
	if b.Active != nil {
		ep.Active = *b.Active
	}
	if err := wh.SaveWebhookEndpoint(ctx, ep); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not save the webhook")
		return
	}
	saved, _, _ := wh.WebhookEndpoint(ctx, partner)
	out := map[string]any{"endpoint": saved}
	if secret != "" {
		out["secret"] = secret // shown once: pyPSX keeps it sealed and never shows it again
	}
	writeJSON(w, 200, out)
}

func (s *Server) rotateWebhook(w http.ResponseWriter, r *http.Request) {
	partner, wh, ok := s.webhookRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	ep, found, err := wh.WebhookEndpoint(ctx, partner)
	if err != nil || !found {
		refuse(w, 409, "PYPSX-2413", "no_webhook", "Save a webhook address first.")
		return
	}
	secret, sealed, err := s.newSealedSecret(ctx, partner)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not make a signing secret")
		return
	}
	ep.SecretSealed, ep.SecretHint = sealed, webhooks.Hint(secret)
	if err := wh.SaveWebhookEndpoint(ctx, ep); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not save the webhook")
		return
	}
	writeJSON(w, 200, map[string]any{"secret": secret, "secret_hint": ep.SecretHint})
}

func (s *Server) testWebhook(w http.ResponseWriter, r *http.Request) {
	partner, wh, ok := s.webhookRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, found, err := wh.WebhookEndpoint(ctx, partner); err != nil || !found {
		refuse(w, 409, "PYPSX-2413", "no_webhook", "Save a webhook address first.")
		return
	}
	// At most testEventsPerMinute test events a minute per partner (Stage 3 hardening,
	// 2026-12-05): each is a real POST from kyc-worker to the partner's server. Counted from
	// the stored events, so it holds across kyc-api restarts and replicas.
	if wait, err := testEventWait(ctx, wh, partner, time.Now()); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not read the delivery log")
		return
	} else if wait > 0 {
		writeJSON(w, 429, map[string]any{"code": "PYPSX-2904", "state": "try_later", "retry_after_seconds": ceilSeconds(wait),
			"detail": fmt.Sprintf("At most %d test events a minute. Try again in %d seconds.", testEventsPerMinute, ceilSeconds(wait))})
		return
	}
	id := webhooks.NewEventID()
	p := webhooks.Payload{EventID: id, Event: webhooks.EventTest, ApplicationID: "app_test_0000", Status: "test", Stage: "test", Timestamp: time.Now().UTC().Format(time.RFC3339)}
	if err := wh.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: id, Tenant: partner, Event: webhooks.EventTest, ApplicationID: p.ApplicationID, Payload: webhooks.Body(p)}); err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not queue the test event")
		return
	}
	writeJSON(w, 202, map[string]any{"event_id": id, "detail": "Queued. kyc-worker sends it within a few seconds; see the delivery log."})
}

// testEventsPerMinute bounds the dashboard's "Send test event".
const testEventsPerMinute = 5

// testEventWait is how long until the partner may queue another test event; 0 for now.
func testEventWait(ctx context.Context, wh store.Webhooks, partner string, now time.Time) (time.Duration, error) {
	evs, _, err := wh.WebhookDeliveries(ctx, partner, 200)
	if err != nil {
		return 0, err
	}
	var recent []time.Time
	for _, e := range evs {
		if e.Event == webhooks.EventTest && now.Sub(e.CreatedAt) < time.Minute {
			recent = append(recent, e.CreatedAt)
		}
	}
	if len(recent) < testEventsPerMinute {
		return 0, nil
	}
	oldest := recent[0]
	for _, t := range recent {
		if t.Before(oldest) {
			oldest = t
		}
	}
	return oldest.Add(time.Minute).Sub(now), nil
}

// envReturnURLs and envTenant were in review_handoff.go, removed with the secure fields in
// Step 2b (2026-12-08); the hosted page's return addresses use them.

// envReturnURLs is the tenant's return addresses in KYC_PARTNER_RETURN_URLS ({"tenant":
// ["https://..."]}). Since Stage 3 the dashboard's list wins (s.returnRegistered); this is
// the fallback for a tenant that has none.
//
// No wildcard (pre-deploy check, owner 2026-12-05): a key is one tenant, looked up as it is,
// so a "*" key is nobody's, and a value is kept only if it passes the dashboard's rule
// (returnURLRule), so a "*" value matches nothing.
func envReturnURLs(tenant string) []string {
	var registered map[string][]string
	if !envTenant(tenant) || json.Unmarshal([]byte(os.Getenv("KYC_PARTNER_RETURN_URLS")), &registered) != nil {
		return nil
	}
	out := []string{}
	for _, u := range registered[tenant] {
		if returnURLRule(u) {
			out = append(out, u)
		}
	}
	return out
}

// envTenant: a tenant the environment maps may name; never "" or one with a wildcard.
func envTenant(tenant string) bool {
	return tenant != "" && !strings.ContainsAny(tenant, "*?")
}
