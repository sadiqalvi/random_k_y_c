package steps

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// OpenAffidavit does on 54.4 what a person does: types the religion, clicks CDC's affidavit
// link and waits for the request the click sends (P54_ZAKAT_RELIGION, class "run-da-link",
// read live on 9899, 2026-12-03). Then the affidavit is read by its own signed address. It
// presses no button: an APEX page submit from here is aborted like any other unarmed one.
// Why (known-issues #519): opened without the click, the affidavit's religion is blank.
func (s *liveBrowserSession) OpenAffidavit(caller context.Context, pageURL, religion string) (dialogURL, html string, err error) {
	dialogURL, err = s.clickAffidavitLink(caller, pageURL, religion)
	if err != nil || dialogURL == "" {
		return "", "", err
	}
	html, err = s.Get(caller, dialogURL)
	if err != nil {
		return "", "", fmt.Errorf("affidavit: %w", err)
	}
	return dialogURL, html, nil
}

func (s *liveBrowserSession) clickAffidavitLink(caller context.Context, pageURL, religion string) (string, error) {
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
		return "", errors.New("CDC walk is read-only")
	}
	if err := s.navigate(ctx, pageURL); err != nil {
		return "", fmt.Errorf("render page 54: %w", err)
	}
	s.settle(ctx)
	var missing []string
	if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, [][2]string{{"P54_ZAKAT_RELIGION", religion}}), &missing)); err != nil {
		return "", fmt.Errorf("fill page 54: %w", err)
	}
	if len(missing) > 0 {
		return "", &cgp.StepError{Page: "54", Request: "Proceed_mobile", Message: "page 54.4 shows no religion box"}
	}
	s.settle(ctx)
	if err := s.pace.wait(ctx); err != nil { // the click sends a CGP request too
		return "", err
	}
	// The address is read before the click; the click is the link's own.
	var page string
	if err := chromedp.Run(ctx, chromex.Evaluate(`document.documentElement.outerHTML`, &page)); err != nil {
		return "", err
	}
	dialog := cgp.AffidavitDialogURL(page)
	if dialog == "" {
		return "", nil
	}
	var clicked int
	if err := chromedp.Run(ctx, chromex.Evaluate(`(function(){var l=[].slice.call(document.querySelectorAll('a.run-da-link')).filter(function(a){return a.href.indexOf('`+cgp.AffidavitSlug+`')>=0});if(l.length===1)l[0].click();return l.length})()`, &clicked)); err != nil {
		return "", err
	}
	if clicked != 1 {
		return "", &cgp.StepError{Page: "54", Request: "Proceed_mobile", Message: "CDC's affidavit link is not the one known on page 54.4"}
	}
	cgp.SleepCtx(ctx, time.Second)
	s.settle(ctx)
	return dialog, nil
}

// settle waits (up to 15 s) until the page has no request in flight.
func (s *liveBrowserSession) settle(ctx context.Context) {
	quiet := 0
	for i := 0; i < 40 && quiet < 3 && ctx.Err() == nil; i++ {
		active := -1
		_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){var jq=(window.apex&&apex.jQuery)||window.jQuery;return jq?jq.active:0})()`, &active))
		if active == 0 {
			quiet++
		} else {
			quiet = 0
		}
		cgp.SleepCtx(ctx, 350*time.Millisecond)
	}
}
