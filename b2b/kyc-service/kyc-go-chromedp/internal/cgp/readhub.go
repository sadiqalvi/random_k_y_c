package cgp

import (
	"context"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// ReadHubSections reads the post-login hub and returns its onboarding sections.
// It waits for the hub's async region to render (the section list loads after the
// page shell — reading too early snapshots an empty page), then parses the DOM.
func ReadHubSections(ctx context.Context, timeout time.Duration) ([]HubSection, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var present bool
		_ = chromedp.Run(ctx, chromex.Evaluate(
			`!!document.querySelector('a[href*="centralized-gateway-portal/profile-validation"], a.a-TreeView-label')`, &present))
		if present {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	var html string
	if err := chromedp.Run(ctx, chromedp.OuterHTML("html", &html)); err != nil {
		return nil, err
	}
	return ParseHubSections(html), nil
}

// ReadHomeHTML returns the raw post-login home DOM (after its async region has
// rendered), for callers that parse more than the hub links out of it — e.g. the
// resume/discrepancy reader. Same wait discipline as ReadHubSections, with one early
// end: a home that offers the account-type choice (Create Profile, no CDC profile yet,
// ReadAccountTypeChoices) never draws the section links, so waiting for them only cost
// the whole timeout. That was the 20 s between registration and the date of issue for
// every new person (local stack, 2026-12-06; the sign-in reads home right after login).
func ReadHomeHTML(ctx context.Context, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var present bool
		_ = chromedp.Run(ctx, chromex.Evaluate(
			`!!document.querySelector('a[href*="centralized-gateway-portal/profile-validation"], a.a-TreeView-label')`, &present))
		if present {
			break
		}
		var html string
		if err := chromedp.Run(ctx, chromedp.OuterHTML("html", &html)); err == nil && len(ReadAccountTypeChoices(html)) > 0 {
			return html, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	var html string
	if err := chromedp.Run(ctx, chromedp.OuterHTML("html", &html)); err != nil {
		return "", err
	}
	return html, nil
}
