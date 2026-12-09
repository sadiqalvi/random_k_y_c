package api

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The hosted page's own script and style (Step 1b, HOSTED_ROADMAP.md; owner 2026-12-04,
// Stage 2): kept out of hosted.html in formatted files, served from kyc-api under
// /kyc/hosted/assets/ (nginx's /kyc/ block reaches it; tools/dev/kyc_parity.py checks it).
// The script and the style carry their content hash in the name, so a new build is never
// read from an old cache, and the page's CSP allows only these files: no inline script
// and no inline style (they needed 'unsafe-inline' while they were in the page).
//
// registration.js runs the CDC sign-up from the intake (PyPSXKycRegistration). It was served
// from the secure fields' /v1/kyc-elements/1.0.0/ until HOSTED_ROADMAP Step 2a (2026-12-08);
// it is the hosted page's own hashed file now, so the page needs nothing of Elements.
//
// pypsx-embed.js is the partner's loader for the no-redirect mode (PyPSXKyc.open,
// PyPSXKyc.mount). Partners include it by a fixed address, so its name has no hash and
// it is cached for five minutes only.

//go:embed hosted/hosted.js hosted/hosted.css hosted/registration.js hosted/pypsx-embed.js
var hostedFiles embed.FS

// hostedAssetPrefix: every file of the hosted page is served under it.
const hostedAssetPrefix = "/kyc/hosted/assets/"

// embedLoaderName is the loader's fixed file name.
const embedLoaderName = "pypsx-embed.js"

type hostedAsset struct {
	body   []byte
	ctype  string
	hashed bool
}

var (
	// hostedJS and hostedCSS are the page's script and style as served (tests read them).
	hostedJS, hostedCSS, registrationJS, embedLoaderJS []byte
	// hostedAssets: served file name -> file.
	hostedAssets = map[string]hostedAsset{}
	// hostedPage is hosted.html with the two hashed addresses filled in.
	hostedPage []byte
	// hostedJSPath, hostedCSSPath, registrationJSPath: the hashed addresses.
	hostedJSPath, hostedCSSPath, registrationJSPath string
)

func init() {
	read := func(name string) []byte {
		b, err := hostedFiles.ReadFile("hosted/" + name)
		if err != nil {
			panic("hosted asset missing: " + name)
		}
		return b
	}
	hostedJS, hostedCSS, registrationJS, embedLoaderJS = read("hosted.js"), read("hosted.css"), read("registration.js"), read(embedLoaderName)
	hashed := func(base, ext string, body []byte, ctype string) string {
		sum := sha256.Sum256(body)
		name := base + "." + hex.EncodeToString(sum[:])[:12] + ext
		hostedAssets[name] = hostedAsset{body: body, ctype: ctype, hashed: true}
		return hostedAssetPrefix + name
	}
	hostedJSPath = hashed("hosted", ".js", hostedJS, "text/javascript; charset=utf-8")
	hostedCSSPath = hashed("hosted", ".css", hostedCSS, "text/css; charset=utf-8")
	registrationJSPath = hashed("registration", ".js", registrationJS, "text/javascript; charset=utf-8")
	hostedAssets[embedLoaderName] = hostedAsset{body: embedLoaderJS, ctype: "text/javascript; charset=utf-8"}
	page := strings.Replace(string(hostedHTML), "{{CSS}}", hostedCSSPath, 1)
	page = strings.Replace(page, "{{REGISTRATION_JS}}", registrationJSPath, 1)
	hostedPage = []byte(strings.Replace(page, "{{JS}}", hostedJSPath, 1))
	if strings.Contains(string(hostedPage), "{{") {
		panic("hosted.html has an unfilled asset address")
	}
}

// hostedAsset serves one file of hostedAssets. Unknown names are a 404 (an old hash, a
// guessed name): the page that asked for them is older than this build.
func (s *Server) hostedAsset(w http.ResponseWriter, r *http.Request) {
	a, ok := hostedAssets[chi.URLParam(r, "file")]
	if !ok || s.managed == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", a.ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if a.hashed {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	} else {
		// The loader runs on the partner's page, which may ask for cross-origin isolation.
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	}
	w.Write(a.body)
}

// hostedCSP is the hosted page's policy. frameAncestors is "'none'" unless the page is
// opened embedded by an origin the tenant registered (embedAncestor).
func hostedCSP(frameAncestors string) string {
	return "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; frame-ancestors " +
		frameAncestors + "; base-uri 'none'; form-action 'self'"
}

// ---- The no-redirect embedded mode (owner, 2026-12-04, Stage 2) ----------------------
//
// A partner may show the hosted page inside its own web page (pypsx-embed.js) instead of
// sending the person away. Off for every tenant unless its origins are registered in
// KYC_PARTNER_EMBED_ORIGINS ({"tenant": ["https://app.partner.com"]}), as return
// addresses are (KYC_PARTNER_RETURN_URLS). The page is then framed only by that origin
// (CSP frame-ancestors, one origin per load), and only for that tenant's applications
// (the handoff token's tenant must equal the embed tenant at exchange). Native app
// WebViews stay banned (H14): this is for a partner's web page in a browser.

// embedTenantHeader carries the embed tenant on every call the framed page makes; its
// presence also marks the request as embedded (the device cookie's attributes follow).
const embedTenantHeader = "X-PyPSX-Embed"

// sessionHeader carries the in-frame session token: held in the framed page's memory
// only, so the page works where third-party cookies are blocked. A custom header cannot
// be sent cross-site without CORS, which kyc-api never grants, so it is no CSRF hole.
const sessionHeader = "X-PyPSX-Session"

// embedDeviceCookie: the remembered device inside a partner's frame. __Host- (host-only,
// Path=/, Secure), SameSite=None so the frame may send it, Partitioned (CHIPS) so it is
// kept per partner site and never shared with kyc.pypsx.com opened on its own.
const embedDeviceCookie = "__Host-kyc_device"

// embedOrigins is the tenant's embed origins in KYC_PARTNER_EMBED_ORIGINS, each a bare
// origin. Since Stage 3 the dashboard's list wins (s.tenantEmbedOrigins); this is the fallback.
func embedOrigins(tenant string) []string {
	var registered map[string][]string
	if !envTenant(tenant) || json.Unmarshal([]byte(os.Getenv("KYC_PARTNER_EMBED_ORIGINS")), &registered) != nil {
		return nil
	}
	out := []string{}
	for _, o := range registered[tenant] {
		if bareOrigin(o) {
			out = append(out, o)
		}
	}
	return out
}

// bareOrigin: scheme and host only, https (http for a machine's own address, for tests).
func bareOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Scheme+"://"+u.Host != raw {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))
}

// embedAncestor is the origin that may frame this load of the page: the page's own
// ?embed=<tenant>&parent=<origin>, when parent is one the tenant registered. "" when the
// page is not embedded or the pair is not registered (then frame-ancestors stays 'none').
func (s *Server) embedAncestor(r *http.Request) (tenant, parent string) {
	q := r.URL.Query()
	tenant, parent = q.Get("embed"), q.Get("parent")
	if tenant == "" || parent == "" {
		return "", ""
	}
	for _, o := range s.tenantEmbedOrigins(r.Context(), tenant) {
		if o == parent {
			return tenant, parent
		}
	}
	return "", ""
}

// embedRequest: the call came from the framed page (its tenant header names a tenant
// with registered embed origins).
func (s *Server) embedRequest(r *http.Request) (string, bool) {
	t := r.Header.Get(embedTenantHeader)
	return t, t != "" && len(s.tenantEmbedOrigins(r.Context(), t)) > 0
}

// embedURL is the handoff's address for the embedded mode, "" when the tenant has no
// registered embed origin. The token stays in the fragment, as in url.
func (s *Server) embedURL(tenant, token string) string {
	return s.embedLink(context.Background(), store.Application{Tenant: tenant}, token)
}

// embedLink is embedURL for an application: with its theme (?t=) when one is published.
func (s *Server) embedLink(ctx context.Context, a store.Application, token string) string {
	if len(s.tenantEmbedOrigins(ctx, a.Tenant)) == 0 {
		return ""
	}
	theme := ""
	if tid := s.themeFor(ctx, a.Tenant, a.TradingKeyID); tid != "" {
		theme = "&t=" + tid
	}
	return s.hostedOrigin + "/kyc/hosted/?embed=" + url.QueryEscape(a.Tenant) + theme + "#" + token
}
