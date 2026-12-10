package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// hubUpdateWait is how long the press waits for CDC's dialog. On 7009 (2026-12-10) it
// opened at once; 20 s as the walk's forward press (forwardWait).
const hubUpdateWait = 20 * time.Second

// clickVisibleJS presses the one visible, enabled button whose words are exactly the
// label: "absent", "disabled" or "clicked".
const clickVisibleJS = `(function(label){var b=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].filter(function(x){return (x.innerText||x.value||'').trim()===label&&!!(x.offsetParent||x.getClientRects().length)});if(!b.length)return 'absent';if(b[0].disabled||b[0].getAttribute('aria-disabled')==='true')return 'disabled';b[0].click();return 'clicked'})(%q)`

// dialogSrcJS is the address of the portal dialog the page has open ("" when none).
const dialogSrcJS = `([...document.querySelectorAll('iframe')].map(function(f){return f.getAttribute('src')||''}).filter(function(s){return s.indexOf('centralized-gateway-portal/')>=0})[0]||'')`

// OpenHubUpdate presses the document hub's "Submit Update" (cgp.HubUpdateLabel) and
// returns the address of the declaration dialog it opens, for the submission's
// declaration step (cgp.HubUpdateOpener). "" when the hub shows no such button. The
// press itself sends nothing to CDC (read live on 7009, 2026-12-10); if CDC's script ever
// sent a page submit from it, this session's guard aborts the unarmed accept.
func (s *liveBrowserSession) OpenHubUpdate(caller context.Context, hubURL string) (string, error) {
	ctx, done := s.op(caller, opSubmitTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	s.mu.Lock()
	readOnly := s.readOnly
	s.mu.Unlock()
	if readOnly {
		return "", errors.New("the hub's Submit Update is pressed by the walk's read-only press, not here")
	}
	if err := s.navigate(ctx, hubURL); err != nil {
		return "", fmt.Errorf("render the hub: %w", err)
	}
	s.settle(ctx)
	if err := s.pace.wait(ctx); err != nil {
		return "", err
	}
	var clicked string
	if err := chromedp.Run(ctx, chromex.Evaluate(fmt.Sprintf(clickVisibleJS, cgp.HubUpdateLabel), &clicked)); err != nil {
		return "", err
	}
	switch clicked {
	case "absent":
		return "", nil
	case "disabled":
		return "", &cgp.StepError{Page: "56", Request: cgp.HubUpdateLabel, Message: "CDC draws \"Submit Update\" disabled"}
	}
	deadline := time.Now().Add(hubUpdateWait)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		var src string
		_ = chromedp.Run(ctx, chromex.Evaluate(dialogSrcJS, &src))
		if src != "" {
			lvlog("hub %q opened %s", cgp.HubUpdateLabel, strings.SplitN(src, "?", 2)[0])
			if !cgp.IsDeclarationDialog(src) {
				return "", &cgp.StepError{Page: "56", Request: cgp.HubUpdateLabel, Message: "\"Submit Update\" opened a page that is not CDC's declaration"}
			}
			return src, nil
		}
		cgp.SleepCtx(ctx, 500*time.Millisecond)
	}
	return "", &cgp.StepError{Page: "56", Request: cgp.HubUpdateLabel, Message: "\"Submit Update\" opened no dialog"}
}
