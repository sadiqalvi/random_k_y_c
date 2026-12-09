package steps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

type fixtureCDCObserver struct {
	evidence []cdcmap.Observation
	blocked  bool
}

func TestCDCObserverAPEXRequiredAndRadioGroups(t *testing.T) {
	if !haveChrome() {
		t.Skip("Chrome unavailable")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><body><div class="t-Form-fieldContainer is-required"><input id="P52_FULL_NAME" value="private-name"></div><div class="t-Form-fieldContainer"><span class="a-Form-requiredIndicator"></span><input type="radio" id="P52_GENDER_0" name="P52_GENDER" value="M"><input type="radio" id="P52_GENDER_1" name="P52_GENDER" value="F"></div></body></html>`))
	}))
	defer srv.Close()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tab, err := pool.Acquire(ctx, "cdc-structure", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s := newLiveSession(tab.Ctx, srv.URL)
	if _, err = s.Get(ctx, "/personal-info"); err != nil {
		t.Fatal(err)
	}
	o := &fixtureCDCObserver{}
	if err = s.captureCDCPage(cdcmap.WithObserver(ctx, o), tab.Ctx, cgp.SubmitSpec{PageID: "52"}, false); err != nil {
		t.Fatal(err)
	}
	if len(o.evidence) != 1 || len(o.evidence[0].Controls) != 2 {
		t.Fatal("radio group was split or evidence missing")
	}
	for _, control := range o.evidence[0].Controls {
		if !control.Required {
			t.Fatal("APEX required marker missed")
		}
		if control.ID == "P52_GENDER" && (control.Kind != "radio" || control.OptionsDigest == "") {
			t.Fatal("radio options not digested")
		}
	}
	raw, _ := json.Marshal(o.evidence)
	if strings.Contains(string(raw), "private-name") {
		t.Fatal("applicant value entered evidence")
	}
}

func (o *fixtureCDCObserver) Observe(_ context.Context, e cdcmap.Observation) error {
	changes, err := cdcmap.Detect(cdcmap.Baseline(), e)
	if err != nil {
		return err
	}
	o.evidence = append(o.evidence, e)
	o.blocked = len(changes) > 0
	return nil
}
func (o *fixtureCDCObserver) BeforeWrite(_ context.Context, page string) error {
	if o.blocked {
		return &cdcmap.HoldError{Page: page}
	}
	return nil
}

func TestCDCObserverStopsBeforeFillOrSubmit(t *testing.T) {
	if !haveChrome() {
		t.Skip("Chrome unavailable")
	}
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			posts.Add(1)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><input id="P52_FULL_NAME" value="private-applicant-name"><label>private@example.test</label><input id="P52_NEW_REQUIRED" required><script>window.apex={submit:()=>fetch('/wwv_flow.accept',{method:'POST'})}</script></body></html>`))
	}))
	defer srv.Close()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tab, err := pool.Acquire(ctx, "cdc-observer-fixture", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s := newLiveSession(tab.Ctx, srv.URL)
	observer := &fixtureCDCObserver{}
	caller := cdcmap.WithObserver(ctx, observer)
	_, err = s.Submit(caller, cgp.SubmitSpec{URL: "/personal-info", PageID: "52", Request: "Next_Personal", Items: map[string]string{"P52_FULL_NAME": "replacement-value"}, ExpectRedirect: true})
	var hold *cdcmap.HoldError
	if !errors.As(err, &hold) {
		t.Fatalf("expected hold, got %v", err)
	}
	if posts.Load() != 0 || len(observer.evidence) != 1 {
		t.Fatal("CDC write occurred or evidence missing")
	}
	raw, _ := json.Marshal(observer.evidence)
	for _, value := range []string{"private-applicant-name", "private@example.test", "replacement-value"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("personal value entered observation")
		}
	}
}

func TestCDCReadOnlyTransportBlocksPageAutoSubmit(t *testing.T) {
	if !haveChrome() {
		t.Skip("Chrome unavailable")
	}
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			posts.Add(1)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><input id="P52_FULL_NAME"><script>window.apex={item:()=>({})};window.attempts=Promise.allSettled([fetch('/wwv_flow.accept',{method:'POST'}),fetch('/wwv_flow.ajax',{method:'POST'}),fetch('/another-endpoint',{method:'PUT'})]).then(()=>window.finished=true);</script></body></html>`))
	}))
	defer srv.Close()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	tab, err := pool.Acquire(ctx, "cdc-readonly", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s := newLiveSession(tab.Ctx, srv.URL)
	if err := s.enableReadOnly(tab.Ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "/personal-info"); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(tab.Ctx, chromedp.Poll(`window.finished===true`, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, cgp.SubmitSpec{PageID: "52"}); err == nil {
		t.Fatal("read-only session accepted Submit")
	}
	if posts.Load() != 0 {
		t.Fatal("page auto-submit escaped read-only transport")
	}
}
