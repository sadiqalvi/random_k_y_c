package main

import (
	"context"
	"errors"
	"sync"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// liveSession is a READ-ONLY cgp.Session over an authenticated browser context —
// enough for the disposable app's self-test to read page-50 state. Mutating paths
// return an error: the disposable app never writes to CDC (it is a reference +
// health check, not a submitter).
type liveSession struct {
	mu   sync.Mutex
	ctx  context.Context
	base string
}

var errReadOnly = errors.New("disposable app is read-only; it never submits to CDC")

func (s *liveSession) Get(_ context.Context, rawURL string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	url := rawURL
	if len(rawURL) > 0 && rawURL[0] == '/' && s.base != "" {
		url = s.base + rawURL
	}
	var html string
	err := chromedp.Run(s.ctx,
		chromedp.Navigate(url),
		chromedp.WaitReady("body"),
		chromedp.OuterHTML("html", &html),
	)
	return html, err
}

func (s *liveSession) Submit(context.Context, cgp.SubmitSpec) (cgp.SubmitResult, error) {
	return cgp.SubmitResult{}, errReadOnly
}

func (s *liveSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", errReadOnly
}

func (s *liveSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, errReadOnly
}

func (s *liveSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	return nil, errReadOnly
}

func (s *liveSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*cgp.PagePrompt, error) {
	return nil, errReadOnly
}

func (s *liveSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]cgp.DomDiagnostic, error) {
	return nil, errReadOnly
}

// asErr reports whether err (or anything it wraps) is of type T.
func asErr[T error](err error) bool {
	var t T
	return errors.As(err, &t)
}
