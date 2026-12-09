package steps

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// accountTypePressWait is how long CDC gets to open the dialog after the press.
// Read live 2026-11-06 on page 52: it was open 6 seconds after the press.
const accountTypePressWait = 10 * time.Second

// accountTypeDialogByPress presses the "Change Account Type" button of the page
// the tab is on and returns the address of the dialog it opens, "" when the page
// shows no such button.
//
// Why a press (read live 2026-11-06, test account 9899, pages 50, 52, 54, 55):
// the page's HTML has no cgp-account-type link, so cgp.AccountTypeDialogURL finds
// nothing (the 2026-11-02 walk never read page 113 because of this). The button's
// own script opens the dialog, and it sends nothing to CDC: in a read-only tab the
// only refused requests were CDC's analytics service.
func (s *liveBrowserSession) accountTypeDialogByPress(caller context.Context) (string, error) {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	if err := s.pace.wait(ctx); err != nil {
		return "", err
	}
	var pressed string
	js := `(function(){var b=[...document.querySelectorAll('button')].find(function(x){return /^(change )?account type$/i.test((x.innerText||'').trim())&&x.offsetParent!==null});if(!b)return '';b.click();return 'pressed'})()`
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &pressed)); err != nil {
		return "", err
	}
	if pressed == "" {
		return "", nil
	}
	deadline := time.Now().Add(accountTypePressWait)
	for time.Now().Before(deadline) {
		var src string
		if err := chromedp.Run(ctx, chromex.Evaluate(`(function(){var f=document.querySelector('iframe[src*="`+cgp.AccountTypeSlug+`"]');return f?f.src:''})()`, &src)); err != nil {
			return "", err
		}
		if strings.Contains(src, cgp.AccountTypeSlug) {
			return src, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", errors.New("the Account Type button opened no dialog")
}

// navigateForPress renders rawURL in the tab, because a press needs the rendered
// page and Get may answer from a plain fetch outside the read-only walk.
func (s *liveBrowserSession) navigateForPress(caller context.Context, rawURL string) (struct{}, error) {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return struct{}{}, err
	}
	defer s.unlock()
	return struct{}{}, s.navigate(ctx, rawURL)
}
