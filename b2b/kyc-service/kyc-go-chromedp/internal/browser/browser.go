// Package browser centralizes chromedp launch with the stealth configuration that
// clears CGP's Cloudflare gate headless (validated in the Phase C spike). The
// worker pool (Phase H) will build on this to manage many contexts.
package browser

import (
	"context"
	"os"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// Config controls a browser launch.
type Config struct {
	Headless    bool
	UserAgent   string
	ChromePath  string // optional explicit Chrome/Chromium path
	ProxyServer string // optional egress proxy, e.g. "http://user:pass@host:port" (SOP-12 §8.2)
	// Isolation is the Pool's session model: IsolationContext (default — one
	// shared Chrome, a BrowserContext per session) or IsolationProcess (a Chrome
	// per session). Empty => KYC_BROWSER_ISOLATION, else IsolationContext.
	Isolation string
}

// DefaultUA is the production Python worker default (browser.py). Match your
// installed Chrome major if it differs — headless clearance is version-sensitive.
const DefaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// stealthJS runs before any page script on every document — port of Python
// browser.py _STEALTH_JS (added via context.add_init_script there). Setting
// navigator.webdriver AFTER the page loaded (what cgp.Login used to do) is too late
// for Cloudflare's own checks on that page.
const stealthJS = `
Object.defineProperty(navigator, 'webdriver', {get: () => undefined});
window.chrome = window.chrome || { runtime: {} };
Object.defineProperty(navigator, 'languages', {get: () => ['en-PK', 'en']});
Object.defineProperty(navigator, 'plugins', {get: () => [1, 2, 3, 4, 5]});
`

// blockedExtensions are pure render weight nothing in this driver reads (port of
// Python browser.py _BLOCKED_RESOURCE_TYPES, narrowed to fonts + media). Images are
// deliberately NOT blocked: Network.setBlockedURLs matches by URL, not resource
// type, so an image pattern would also block the document "View" fetch of a stored
// JPEG — Python could block by type; URL patterns cannot tell the two apart.
var blockedExtensions = []string{"woff", "woff2", "ttf", "otf", "eot", "mp4", "webm", "mp3", "ogg"}

// blockedURLPatterns turns blockedExtensions into Network.setBlockedURLs patterns.
// Since Chrome ~140 they use URLPattern syntax (absolute, one pattern per
// component); a pattern with no search part matches any query string.
func blockedURLPatterns() []*network.BlockPattern {
	out := make([]*network.BlockPattern, 0, len(blockedExtensions))
	for _, ext := range blockedExtensions {
		out = append(out, &network.BlockPattern{URLPattern: "*://*:*/*." + ext, Block: true})
	}
	return out
}

// Launch starts a stealth-configured headless Chrome and returns a chromedp
// context plus a single cancel that tears down both the context and the
// allocator. The `--disable-blink-features=AutomationControlled` flag is the one
// that made the GET clear Cloudflare headless in the Python investigation.
//
// The browser process is not started until the first chromedp.Run on the returned
// context; see Pool.Acquire, which does that first Run on the long-lived context so
// that later per-operation deadlines can never kill Chrome (chromedp ties the
// process to whichever context the FIRST Run used).
func Launch(parent context.Context, cfg Config) (context.Context, context.CancelFunc, error) {
	ua := cfg.UserAgent
	if ua == "" {
		ua = DefaultUA
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", cfg.Headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("disable-features", "site-per-process,Translate,IsolateOrigins"),
		// Python browser.py _LAUNCH_ARGS: headless-Docker stability flags that do
		// not touch the fingerprint.
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.WindowSize(1920, 1080),
		chromedp.UserAgent(ua),
		// chromedp gives Chrome 20 s to print its DevTools URL, which undercut the
		// pool's own startTimeout: a cold first start (fresh CI runner, a busy arm64
		// VM) failed with "websocket url timeout reached" at 20 s.
		chromedp.WSURLReadTimeout(startTimeout),
	)
	chromePath := cfg.ChromePath
	if chromePath == "" {
		chromePath = os.Getenv("CHROME_PATH")
	}
	if chromePath != "" {
		opts = append(opts, chromedp.ExecPath(chromePath))
	}
	// Chrome refuses to start as root without --no-sandbox (the container runs as
	// root; the container itself is the isolation boundary).
	if os.Getenv("KYC_CHROME_NO_SANDBOX") == "true" || os.Geteuid() == 0 {
		opts = append(opts, chromedp.NoSandbox)
	}
	if cfg.ProxyServer != "" {
		// One egress per driving session (never mid-flow) — see internal/proxy.
		opts = append(opts, chromedp.ProxyServer(cfg.ProxyServer))
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(parent, opts...)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	cancel := func() { cancelCtx(); cancelAlloc() }
	return ctx, cancel, nil
}

// prepareTab is the first Run on a new browser: it allocates Chrome + the tab on
// ctx (which therefore owns the process lifetime) and applies the per-context setup
// Python did in launch(): stealth init script, heavy-resource blocking, timezone.
// Everything except the allocation itself is best-effort.
func prepareTab(ctx context.Context) error {
	if err := chromedp.Run(ctx); err != nil { // allocate browser + tab
		return err
	}
	_ = chromedp.Run(ctx,
		chromedp.ActionFunc(func(c context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(stealthJS).Do(c)
			return err
		}),
	)
	_ = chromedp.Run(ctx, network.Enable(), network.SetBlockedURLs().WithURLPatterns(blockedURLPatterns()))
	_ = chromedp.Run(ctx, emulation.SetTimezoneOverride("Asia/Karachi"))
	return nil
}
