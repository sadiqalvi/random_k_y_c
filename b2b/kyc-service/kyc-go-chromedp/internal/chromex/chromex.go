// Package chromex adapts chromedp for two behaviour changes that came with the
// chromedp v0.16 / cdproto 2026 upgrade.
//
// cdproto now serialises every boolean protocol parameter, including false ones
// it used to omit. For most parameters false is Chrome's default anyway, but for
// two that this service relies on it is not:
//
//   - Runtime.evaluate allowUnsafeEvalBlockedByCSP defaults to TRUE in Chrome; the
//     upgrade started sending false. Chrome 153 still evaluated under a strict
//     script-src CSP in our test (chromex_test.go), but the protocol documents
//     false as "subject to the page's CSP", so Evaluate below sends true — exactly
//     what the pre-upgrade code did by omitting it — rather than depend on that.
//   - Target.createTarget newWindow: sent as false, Chrome refuses to open a tab in
//     a fresh BrowserContext ("Failed to open new tab - no browser is open"), which
//     breaks chromedp.WithNewBrowserContext. NewIsolatedTab creates the context and
//     tab itself with newWindow=true.
package chromex

import (
	"context"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Evaluate is chromedp.Evaluate with allowUnsafeEvalBlockedByCSP=true (Chrome's
// own default). Use it for every page evaluation in this module.
func Evaluate(expression string, res any, opts ...chromedp.EvaluateOption) chromedp.EvaluateAction {
	return chromedp.Evaluate(expression, res, append([]chromedp.EvaluateOption{AllowCSPEval}, opts...)...)
}

// AllowCSPEval is the EvaluateOption Evaluate adds.
func AllowCSPEval(p *runtime.EvaluateParams) *runtime.EvaluateParams {
	return p.WithAllowUnsafeEvalBlockedByCSP(true)
}

// NewIsolatedTab creates a new BrowserContext (its own cookie jar, storage and
// network context; routed through proxyServer when non-empty) and one tab in it,
// inside the running browser behind root (a chromedp context whose browser is
// already allocated). It returns a chromedp context attached to that tab — its
// first chromedp.Run attaches — and a teardown that closes the tab and disposes
// the BrowserContext. ctx bounds only the two creation calls.
func NewIsolatedTab(ctx, root context.Context, proxyServer string) (context.Context, func(), error) {
	c := chromedp.FromContext(root)
	if c == nil || c.Browser == nil {
		return nil, nil, chromedp.ErrInvalidContext
	}
	bexec := cdp.WithExecutor(ctx, c.Browser)
	create := target.CreateBrowserContext().WithDisposeOnDetach(true)
	if proxyServer != "" {
		create = create.WithProxyServer(proxyServer)
	}
	bcID, err := create.Do(bexec)
	if err != nil {
		return nil, nil, err
	}
	dispose := func() {
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = target.DisposeBrowserContext(bcID).Do(cdp.WithExecutor(dctx, c.Browser))
	}
	tid, err := target.CreateTarget("about:blank").
		WithBrowserContextID(bcID).
		WithNewWindow(true).
		Do(bexec)
	if err != nil {
		dispose()
		return nil, nil, err
	}
	tab, cancelTab := chromedp.NewContext(root, chromedp.WithTargetID(tid))
	teardown := func() {
		cancelTab() // detaches and closes the tab
		dispose()
	}
	return tab, teardown, nil
}
