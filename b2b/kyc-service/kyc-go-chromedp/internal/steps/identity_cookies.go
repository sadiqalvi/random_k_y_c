package steps

import (
	"context"
	"net/url"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// apexSessionCookie is the APEX application cookie CGP binds the portal session to.
// Python's CgpTransport parks/restores this as ORA_WWV_APP_101 (kyc_replay._park_kyc_session).
const apexSessionCookie = "ORA_WWV_APP_101"

// readApexSessionCookie reads ORA_WWV_APP_101 from the live chromedp context.
// Empty string means the cookie is not present (caller falls through to a fresh login).
func readApexSessionCookie(ctx context.Context) (string, error) {
	var cookies []*network.Cookie
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		cookies, err = network.GetCookies().Do(ctx)
		return err
	}))
	if err != nil {
		return "", err
	}
	for _, c := range cookies {
		if c != nil && c.Name == apexSessionCookie && c.Value != "" {
			return c.Value, nil
		}
	}
	return "", nil
}

// setApexSessionCookie injects a parked ORA_WWV_APP_101 into the browser context
// before the first navigation — the Go equivalent of transport.restore_session(ora).
// A failed set must not be reported as a successful restore.
func setApexSessionCookie(ctx context.Context, baseURL, ora string) error {
	if ora == "" {
		return nil
	}
	host := cookieHost(baseURL)
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		expr := network.SetCookie(apexSessionCookie, ora).WithPath("/")
		if host != "" {
			expr = expr.WithDomain(host)
		}
		return expr.Do(ctx)
	}))
}

func cookieHost(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return cgp.DefaultHost
	}
	return u.Hostname()
}
