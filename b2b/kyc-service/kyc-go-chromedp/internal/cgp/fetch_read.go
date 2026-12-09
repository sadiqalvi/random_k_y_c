package cgp

import (
	"context"
	"fmt"
	"strings"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// FetchHTML reads url with an HTTP GET issued by the tab itself — fetch() from the
// current page — so it goes out on the browser's own connection, cookies
// (cf_clearance, the APEX session) and TLS identity, like Python's
// context.request.get. Nothing is rendered: no scripts, images or stylesheets
// load, and the tab stays where it was.
//
// ok=false means a fetch cannot stand in for a render here, and reason says why:
// the tab is not on the portal's origin yet (a fresh tab), the reply is a
// Cloudflare challenge (only a real render clears one), an error status, or not
// HTML. The caller should render instead. err is only ever ctx ending.
func FetchHTML(ctx context.Context, url string) (html string, ok bool, reason string, err error) {
	js := fmt.Sprintf(`(async function(u){
		try {
			var t = new URL(u, location.href);
			if (location.origin === 'null' || t.origin !== location.origin) {
				return {skip: 'tab is on ' + location.origin};
			}
			var r = await fetch(t.href, {credentials: 'same-origin', redirect: 'follow', cache: 'no-store'});
			var body = await r.text();
			return {status: r.status, ct: r.headers.get('content-type') || '',
				cf: r.headers.get('cf-mitigated') || '', body: body};
		} catch (e) {
			return {skip: String(e)};
		}
	})(%q)`, url)
	var res struct {
		Skip   string `json:"skip"`
		Status int    `json:"status"`
		CT     string `json:"ct"`
		CF     string `json:"cf"`
		Body   string `json:"body"`
	}
	runErr := chromedp.Run(ctx, chromex.Evaluate(js, &res, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	}))
	switch {
	case ctx.Err() != nil:
		return "", false, "", ctx.Err()
	case runErr != nil:
		return "", false, "fetch unavailable: " + runErr.Error(), nil
	case res.Skip != "":
		return "", false, res.Skip, nil
	case res.CF != "" || LooksLikeChallenge(res.Body):
		return "", false, "Cloudflare challenge", nil
	case res.Status >= 400:
		return "", false, fmt.Sprintf("HTTP %d", res.Status), nil
	case res.CT != "" && !strings.Contains(strings.ToLower(res.CT), "html"):
		return "", false, fmt.Sprintf("content-type %q", res.CT), nil
	}
	return res.Body, true, "", nil
}

// LooksLikeChallenge spots a Cloudflare interstitial served with a 2xx status.
func LooksLikeChallenge(body string) bool {
	head := body
	if len(head) > 4096 {
		head = head[:4096]
	}
	return strings.Contains(head, "challenge-platform") || strings.Contains(head, "<title>Just a moment")
}
