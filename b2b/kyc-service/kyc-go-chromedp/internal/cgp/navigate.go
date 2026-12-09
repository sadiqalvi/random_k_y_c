package cgp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// DefaultNavTimeout caps one page render. Python: BrowserConfig.nav_timeout_ms=45s
// and transport._goto's 40s — past that a render is treated as a failed (retryable)
// navigation instead of an open-ended wait.
const DefaultNavTimeout = 45 * time.Second

// NavigateReady renders url in the tab and returns once the NEW document has been
// parsed (DOMContentLoaded) — the Go equivalent of Python's
// page.goto(url, wait_until="domcontentloaded", timeout=...).
//
// It deliberately does NOT use chromedp.Navigate, which waits for the page's full
// `load` event: every image, web font and the reCAPTCHA iframe. On a flaky network
// (net::ERR_NAME_NOT_RESOLVED shows up in this machine's runs) one stalled subresource
// could hold a render — and with it the worker job, the applicant's browser and the
// per-application claim lock — for minutes. Nothing we read or submit depends on
// those subresources: APEX's items and apex.submit are defined by the document's
// own synchronous scripts, which have run by DOMContentLoaded.
//
// Transient network errors (DNS/connection resets) are retried twice with a short
// backoff inside the same timeout budget; the whole call never outlives ctx.
func NavigateReady(ctx context.Context, url string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = DefaultNavTimeout
	}
	nctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = navigateOnce(nctx, url); err == nil {
			return nil
		}
		if !IsTransientNavError(err) || nctx.Err() != nil {
			break
		}
		select {
		case <-nctx.Done():
		case <-time.After(time.Duration(attempt+1) * 700 * time.Millisecond):
		}
	}
	if nctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("navigate %s: page not ready within %s: %w", shortURL(url), timeout, context.DeadlineExceeded)
	}
	return err
}

func navigateOnce(ctx context.Context, url string) error {
	// Tag the outgoing document so the wait below can tell when the NEW one has
	// replaced it (readyState alone would read the old page's "complete").
	marker := strconv.FormatInt(time.Now().UnixNano(), 36)
	_ = chromedp.Run(ctx, chromex.Evaluate(`window.__kycNav=`+strconv.Quote(marker), nil))

	var errText string
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
		_, _, et, _, err := page.Navigate(url).Do(c)
		errText = et
		return err
	})); err != nil {
		return fmt.Errorf("navigate: %w", err)
	}
	if errText != "" {
		return fmt.Errorf("navigate: page load error %s", errText)
	}
	check := `(function(){try{return window.__kycNav!==` + strconv.Quote(marker) +
		` && document.readyState!=='loading' && !!document.body}catch(e){return false}})()`
	for {
		var ok bool
		if err := chromedp.Run(ctx, chromex.Evaluate(check, &ok)); err == nil && ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// IsTransientNavError reports a network-level failure worth one more try (DNS
// blips, resets, aborted-by-a-newer-navigation) — never an APEX/CDC verdict.
func IsTransientNavError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	s := err.Error()
	for _, needle := range []string{
		"ERR_NAME_NOT_RESOLVED", "ERR_CONNECTION", "ERR_TIMED_OUT", "ERR_NETWORK_CHANGED",
		"ERR_INTERNET_DISCONNECTED", "ERR_ABORTED", "ERR_EMPTY_RESPONSE", "ERR_HTTP2",
		"ERR_SSL_PROTOCOL_ERROR", "ERR_ADDRESS_UNREACHABLE",
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// WaitAPEXReady polls until APEX's client API (apex.item / apex.submit) exists on
// the current document, bounded by timeout and ctx. Best-effort: returns nil on
// timeout so a real submit/read surfaces the actual error.
func WaitAPEXReady(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var ok bool
		_ = chromedp.Run(ctx, chromex.Evaluate(`!!(window.apex && apex.item && apex.submit)`, &ok))
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}

// SleepCtx sleeps d or until ctx is done.
func SleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// shortURL trims a URL's query for log/error text (it can carry the CNIC).
func shortURL(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}
