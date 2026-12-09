package steps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Per-operation deadlines. Every browser operation runs on a context that is a
// child of the browser's own context (so the tab/process is never closed by a
// timeout) AND is cancelled when the calling job's context ends — see op().
//
// Before this, every chromedp call ran on the browser context, whose lifetime is
// the warm-window TTL (~20 minutes). A render that never reached its `load` event,
// or a submit CDC never answered, therefore held the job, the applicant's browser
// and the per-application claim lock for up to 20 minutes, while the job's own
// 3-minute timeout was silently ignored. Those are the multi-minute "CLAIMED"
// hangs in the demo logs.
const (
	opGetTimeout      = 60 * time.Second
	opSubmitTimeout   = 100 * time.Second
	opReadTimeout     = 75 * time.Second
	opUploadTimeout   = 150 * time.Second
	opBytesTimeout    = 60 * time.Second
	acceptWaitTimeout = 30 * time.Second // CDC's reply to one wwv_flow.accept POST
	continueTimeout   = 15 * time.Second // one Fetch.continue/fail round-trip
)

// confirmedRedirect reports whether a captured redirect URL already carries CDC's
// success_msg — i.e. a confirmed accept we must not overwrite with a bare duplicate.
func confirmedRedirect(rawURL string) bool {
	return rawURL != "" && strings.Contains(rawURL, "success_msg")
}

// extractPostData extracts and decodes POST data from a CDP network.Request.
func extractPostData(req *network.Request) string {
	if req == nil || len(req.PostDataEntries) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, entry := range req.PostDataEntries {
		if entry.Bytes != "" {
			if decoded, err := base64.StdEncoding.DecodeString(entry.Bytes); err == nil {
				sb.Write(decoded)
			} else {
				sb.WriteString(entry.Bytes)
			}
		}
	}
	return sb.String()
}

// liveDebug turns on step-by-step logging of the live submit (render, fill,
// dispatch, captured body/redirect, classification). Always on for now — the
// live panel is a diagnostic tool and these lines are how we see what CDC
// actually did. Secrets (OTP codes) are never in a SubmitSpec's logged fields.
func lvlog(format string, a ...any) { log.Printf("[live] "+format, a...) }

// itemKeys lists the item names in a spec (values are never logged — some are
// OTP codes / addresses; the names alone are enough to see what was sent).
func itemKeys(items map[string]string) []string {
	out := make([]string, 0, len(items))
	for k := range items {
		out = append(out, k)
	}
	return out
}

// keysOf lists the item names in a [][2]string fill batch (values not logged).
func keysOf(pairs [][2]string) []string {
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p[0])
	}
	return out
}

// liveBrowserSession is the LIVE implementation of cgp.Session: it drives a real
// mutating CGP submit in-page, captures the wwv_flow.accept response / 302 redirect,
// and classifies it with R1 (cgp.ParseResponse). It uses CDP Fetch-domain interception
// to kill stray Dynamic-Action submits and only allow our intended request.
//
// One liveBrowserSession drives ONE tab. Operations on it are serialized by opLock
// (a single tab cannot render two pages at once); the whole-JOB exclusivity — one
// job at a time per applicant — is the session lease in identity_browser.go.
type liveBrowserSession struct {
	preparedSignup *preparedSignup // guarded by opLock; one untouched page-63 submit only
	ctx            context.Context // the browser's own context (lifetime = the window's)
	base           string
	pace           Pacer // shared CGP request budget (nil = unpaced)

	opLock chan struct{} // serializes in-browser page operations; ctx-cancellable

	mu             sync.Mutex        // guards CDP event interceptor state
	readOnly       bool              // daily walker: refuse non-read requests after login
	blocked        []string          // read-only: each refused request, as "page submit" or "METHOD path"
	acceptID       network.RequestID // last wwv_flow.accept request seen
	body           string            // captured response body for the current submit
	redirectURL    string            // captured 302 location header
	statusCode     int
	gen            int // bumped each submit so a stale capture is ignored
	haveBody       bool
	acceptCount    int                 // distinct wwv_flow.accept responses this op (upload needs 2)
	acceptSeen     map[string]struct{} // dedupe fetch+network double-fire on same request
	targetRequest  string              // expected p_request e.g. "EMAIL_OTP"
	interceptArmed bool
	// cdcOwnSubmit: a change-only step is waiting for the page submit CDC's own
	// change handler makes (changeOnly); only that one, with no request, goes.
	cdcOwnSubmit bool
	// guard, when set, is the only list of page submits this tab may send
	// (draft_probe.go): everything else dies in the browser. guardPass is true only
	// while replay sends one submit the guard has read and allowed.
	guard     submitGuard
	guardPass bool
	// guardOnce: the presses of probeReopen still left, "page/request" (one each).
	guardOnce map[string]bool
	// guardPages: pages whose own background requests may go (probeReligion); none
	// otherwise.
	guardPages map[string]bool

	// Replay mode (Python transport.send): our submit is caught at the request
	// stage, aborted in the browser, and re-sent by the page itself with fetch(),
	// so CDC's reply comes back as that fetch's response instead of being sniffed
	// from navigation events. See Submit.
	replayMode  bool          // the current submit uses the replay transport
	replayArmed bool          // capture (not continue) the matching submit
	replaying   bool          // our own replay fetch is in flight — let it through
	captured    chan captured // the caught submit, delivered once per arm
	landedText  string        // body of the page CDC redirected to (replay mode)
}

// captured is one intercepted wwv_flow.accept submit, as the page built it.
type captured struct {
	URL         string
	ContentType string
	Body        string
}

// newLiveSession wires the CDP Fetch interceptor and network listener.
func newLiveSession(ctx context.Context, base string, pace ...Pacer) *liveBrowserSession {
	s := &liveBrowserSession{ctx: ctx, base: base, opLock: make(chan struct{}, 1)}
	if len(pace) > 0 {
		s.pace = pace[0]
	}

	setup, cancel := context.WithTimeout(ctx, continueTimeout)
	// Enable CDP Network and Fetch interception for wwv_flow.accept (both request and response stages)
	_ = chromedp.Run(setup,
		network.Enable(),
		fetch.Enable().WithPatterns([]*fetch.RequestPattern{
			{URLPattern: "*wwv_flow.accept*", RequestStage: fetch.RequestStageRequest},
			{URLPattern: "*wwv_flow.accept*", RequestStage: fetch.RequestStageResponse},
		}),
	)
	cancel()

	// resume runs one Fetch continuation off the event goroutine (a blocking CDP call
	// inside a listener deadlocks chromedp), bounded so a dead tab cannot leak it.
	resume := func(a chromedp.Action) {
		go func() {
			cctx, cancel := context.WithTimeout(ctx, continueTimeout)
			defer cancel()
			_ = chromedp.Run(cctx, a)
		}()
	}

	chromedp.ListenTarget(ctx, func(ev interface{}) {
		switch e := ev.(type) {
		case *fetch.EventRequestPaused:
			s.mu.Lock()
			readOnly := s.readOnly
			s.mu.Unlock()
			if readOnly && e.ResponseStatusCode == 0 && (strings.Contains(e.Request.URL, "wwv_flow.accept") || (e.Request.Method != "GET" && e.Request.Method != "HEAD" && e.Request.Method != "OPTIONS")) {
				// Kept (path only, never the query) so the walk can tell that a
				// button it pressed tried to send something (hub_forward_walk.go).
				s.mu.Lock()
				s.blocked = append(s.blocked, blockedRequest(e.Request, s.base))
				s.mu.Unlock()
				resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
				return
			}
			if e.ResponseStatusCode == 0 && s.guardRefusesBackground(e) {
				s.mu.Lock()
				s.blocked = append(s.blocked, blockedRequest(e.Request, s.base))
				s.mu.Unlock()
				resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
				return
			}
			if !strings.Contains(e.Request.URL, "wwv_flow.accept") {
				resume(fetch.ContinueRequest(e.RequestID))
				return
			}
			if e.ResponseStatusCode == 0 && s.guardRefuses(e) {
				s.mu.Lock()
				s.blocked = append(s.blocked, blockedRequest(e.Request, s.base))
				s.mu.Unlock()
				lvlog("guard: refused a page submit")
				resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
				return
			}
			// Response stage check
			if e.ResponseStatusCode != 0 && s.inReplayMode() {
				resume(fetch.ContinueRequest(e.RequestID))
				return
			}
			if e.ResponseStatusCode != 0 {
				status := int(e.ResponseStatusCode)
				s.mu.Lock()
				s.statusCode = status
				loc := ""
				for _, h := range e.ResponseHeaders {
					if strings.EqualFold(h.Name, "Location") {
						loc = h.Value
						break
					}
				}
				if (status >= 300 && status < 400) || loc != "" {
					// Some sub-steps (SMS_OTP) fire the accept more than once via the
					// field's change Dynamic Action; CDC confirms the FIRST with a
					// success_msg and answers the duplicates with a bare redirect.
					// Don't let a later empty redirect clobber a captured confirmation.
					if !confirmedRedirect(s.redirectURL) || strings.Contains(loc, "success_msg") {
						s.redirectURL = loc
						s.body = fmt.Sprintf(`{"redirectURL":%q}`, loc)
						s.noteAccept(string(e.RequestID))
						lvlog("fetch: captured 3xx redirect status=%d loc=%s", status, loc)
					} else {
						lvlog("fetch: kept earlier confirmed redirect, ignoring duplicate loc=%s", loc)
					}
				}
				s.mu.Unlock()

				if status == 200 {
					reqID := e.RequestID
					go func() {
						cctx, cancel := context.WithTimeout(ctx, continueTimeout)
						defer cancel()
						var b []byte
						if err := chromedp.Run(cctx, chromedp.ActionFunc(func(c context.Context) error {
							var err error
							b, err = fetch.GetResponseBody(reqID).Do(c)
							return err
						})); err == nil {
							s.mu.Lock()
							s.body = string(b)
							s.noteAccept(string(reqID))
							s.mu.Unlock()
							lvlog("fetch: captured 200 response body len=%d", len(b))
						}
						_ = chromedp.Run(cctx, fetch.ContinueRequest(reqID))
					}()
					return
				}
				resume(fetch.ContinueRequest(e.RequestID))
				return
			}

			// Request stage check
			s.mu.Lock()
			armed := s.interceptArmed
			targetReq := s.targetRequest
			replayArmed := s.replayArmed
			replayMode := s.replayMode
			replaying := s.replaying
			postData := extractPostData(e.Request)
			s.mu.Unlock()

			// Our own replay (a fetch() issued by Submit, marked with replayHeader):
			// send it on without the marker. Chrome reports a page fetch() as "XHR"
			// or "Fetch" depending on version, so the resource type cannot tell ours
			// from the page's own AJAX.
			if headerValue(e.Request.Headers, replayHeader) != "" {
				if !replaying {
					resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
					return
				}
				resume(fetch.ContinueRequest(e.RequestID).WithHeaders(withoutHeader(e.Request.Headers, replayHeader)))
				return
			}
			if armed && replayArmed {
				s.captureForReplay(e, targetReq, postData, resume)
				return
			}
			// Replay mode, ours already captured: every further page submit dies in
			// the browser. Live 2026-09-25, page 50.3: after our SMS_OTP was caught,
			// the page fired two more accepts; let through, they reached CDC (extra
			// SMS codes, each voiding the previous one) and navigated the tab
			// mid-replay ("Inspected target navigated or closed").
			if armed && replayMode {
				lvlog("replay: aborting further page submit while ours is replayed (%s, want p_request=%s, body=%.120s)", e.ResourceType, targetReq, redactBody(postData))
				resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
				return
			}

			// CDC's own page submit from a change handler (cgp.SubmitSpec.ChangeOnly):
			// no request name, while a change-only step waits for it. Every other
			// submit is still aborted (2026-09-25: stray accepts sent extra codes).
			s.mu.Lock()
			cdcOwn := s.cdcOwnSubmit
			s.mu.Unlock()
			if !armed && cdcOwn && emptyRequest(postData) {
				lvlog("fetch: letting CDC's own page submit through (its change handler)")
				resume(fetch.ContinueRequest(e.RequestID))
				return
			}

			shouldAbort := false
			if !armed {
				shouldAbort = true
				lvlog("fetch: aborting unarmed submit on %s", cgpShortURL(e.Request.URL))
			} else if targetReq != "" && postData != "" && !strings.Contains(postData, "p_request="+targetReq) && !strings.Contains(postData, targetReq) {
				shouldAbort = true
				lvlog("fetch: aborting stray submit (want p_request=%s, body=%.120s)", targetReq, redactBody(postData))
			}
			if shouldAbort {
				resume(fetch.FailRequest(e.RequestID, network.ErrorReasonAborted))
				return
			}
			lvlog("fetch: allowing matching submit (p_request=%s)", targetReq)
			s.mu.Lock()
			s.acceptID = network.RequestID(e.RequestID)
			s.mu.Unlock()
			resume(fetch.ContinueRequest(e.RequestID))

		case *network.EventRequestWillBeSent:
			// CDC answers a form-post submit with a 302. Chrome reports a redirect
			// neither as a Fetch response-stage pause nor as responseReceived: it
			// arrives here, as the redirectResponse of the follow-up request. Missing
			// it made every submit wait out the full acceptWaitTimeout (30 s) before
			// the landed page was read — the "OTP arrived but the API took another
			// 30 s to notice" delay — and a redirect back to the same URL was even
			// misread as "CDC did not answer" and retried (a second OTP verify).
			r := e.RedirectResponse
			if r == nil || !strings.Contains(r.URL, "wwv_flow.accept") || s.inReplayMode() {
				return
			}
			loc := headerValue(r.Headers, "Location")
			if loc == "" && e.Request != nil {
				loc = e.Request.URL // the redirect's target is the follow-up request
			}
			s.mu.Lock()
			if s.interceptArmed {
				s.statusCode = int(r.Status)
				if !confirmedRedirect(s.redirectURL) || strings.Contains(loc, "success_msg") {
					s.redirectURL = loc
					s.body = fmt.Sprintf(`{"redirectURL":%q}`, loc)
					s.noteAccept(string(e.RequestID))
					lvlog("captured %d redirect on wwv_flow.accept loc=%s", r.Status, loc)
				}
			}
			s.mu.Unlock()

		case *network.EventResponseReceived:
			if strings.Contains(e.Response.URL, "wwv_flow.accept") && !s.inReplayMode() {
				s.mu.Lock()
				s.acceptID = e.RequestID
				status := int(e.Response.Status)
				s.statusCode = status
				loc := headerValue(e.Response.Headers, "Location")
				if (status >= 300 && status < 400) || loc != "" {
					if !confirmedRedirect(s.redirectURL) || strings.Contains(loc, "success_msg") {
						s.redirectURL = loc
						s.body = fmt.Sprintf(`{"redirectURL":%q}`, loc)
						s.noteAccept(string(e.RequestID))
						lvlog("captured 3xx redirect on wwv_flow.accept status=%d loc=%s", status, loc)
					}
				}
				s.mu.Unlock()
			}

		case *network.EventLoadingFinished:
			if s.inReplayMode() {
				return
			}
			s.mu.Lock()
			want := s.acceptID
			have := s.haveBody
			s.mu.Unlock()
			if want == "" || e.RequestID != want || have {
				return
			}
			go func(id network.RequestID) {
				cctx, cancel := context.WithTimeout(ctx, continueTimeout)
				defer cancel()
				var b []byte
				if err := chromedp.Run(cctx, chromedp.ActionFunc(func(c context.Context) error {
					var err error
					b, err = network.GetResponseBody(id).Do(c)
					return err
				})); err == nil {
					s.mu.Lock()
					s.body = string(b)
					s.noteAccept(string(id))
					s.mu.Unlock()
					lvlog("captured 200 response body on wwv_flow.accept len=%d", len(b))
				}
			}(want)
		}
	})
	return s
}

// inReplayMode reports whether the current submit uses the replay transport (its
// reply is read by replay itself, never from navigation events).
func (s *liveBrowserSession) inReplayMode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replayMode
}

func (s *liveBrowserSession) isReplaying() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaying
}

// captureForReplay handles an armed replay-mode submit at the request stage: ours
// (it carries our p_request) is captured and aborted so the page never navigates;
// anything else — CGP's own stray apex.submit, fired by a field's change Dynamic
// Action with a blank p_request (Python transport.py, check.saz frame 213) — is
// aborted outright. Runs on the event goroutine; CDP calls go through resume or
// their own goroutine.
func (s *liveBrowserSession) captureForReplay(e *fetch.EventRequestPaused, targetReq, postData string, resume func(chromedp.Action)) {
	ct := headerValue(e.Request.Headers, "Content-Type")
	deliver := func(body string) {
		if targetReq != "" && !strings.Contains(body, "p_request="+targetReq) && !strings.Contains(body, targetReq) {
			lvlog("replay: aborting stray submit (want p_request=%s, body=%.120s)", targetReq, redactBody(body))
			return
		}
		s.mu.Lock()
		ch := s.captured
		s.replayArmed = false // one capture per arm
		s.mu.Unlock()
		select {
		case ch <- captured{URL: e.Request.URL, ContentType: ct, Body: body}:
			lvlog("replay: captured our %s submit (%d bytes)", targetReq, len(body))
		default:
		}
	}
	id, netID := e.RequestID, e.NetworkID
	go func() {
		body := postData
		if body == "" && e.Request.HasPostData {
			// Large bodies are not inlined in the pause event; fetch them.
			cctx, cancel := context.WithTimeout(s.ctx, continueTimeout)
			_ = chromedp.Run(cctx, chromedp.ActionFunc(func(c context.Context) error {
				b, err := network.GetRequestPostData(network.RequestID(netID)).Do(c)
				body = string(b)
				return err
			}))
			cancel()
		}
		// Abort it in the browser either way: ours is re-sent by Submit, strays die.
		cctx, cancel := context.WithTimeout(s.ctx, continueTimeout)
		_ = chromedp.Run(cctx, fetch.FailRequest(id, network.ErrorReasonAborted))
		cancel()
		deliver(body)
	}()
}

// redactBody masks OTP/password values before a captured body is logged.
func redactBody(b string) string {
	// Non-OTP requests also contain CNICs and APEX session identifiers. Keep only
	// size in diagnostics; response bodies and URL queries must stay out of logs.
	return fmt.Sprintf("(redacted request: %d bytes)", len(b))
}

// replayHeader marks our replay fetch at the request stage; it is stripped before
// the request leaves the browser, so CDC never sees it.
const replayHeader = "X-Kyc-Replay"

// withoutHeader returns h as Fetch header entries, minus the named header.
func withoutHeader(h network.Headers, name string) []*fetch.HeaderEntry {
	out := make([]*fetch.HeaderEntry, 0, len(h))
	for k, v := range h {
		if strings.EqualFold(k, name) {
			continue
		}
		out = append(out, &fetch.HeaderEntry{Name: k, Value: fmt.Sprint(v)})
	}
	return out
}

// headerValue reads a header case-insensitively from CDP's header map.
func headerValue(h network.Headers, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			if sv, ok := v.(string); ok {
				return sv
			}
		}
	}
	return ""
}

// noteAccept records one distinct wwv_flow.accept response. Caller holds s.mu.
func (s *liveBrowserSession) noteAccept(id string) {
	if s.acceptSeen == nil {
		s.acceptSeen = map[string]struct{}{}
	}
	if id == "" {
		id = fmt.Sprintf("_anon_%d", len(s.acceptSeen))
	}
	if _, ok := s.acceptSeen[id]; ok {
		return
	}
	s.acceptSeen[id] = struct{}{}
	s.acceptCount++
	s.haveBody = true
}

// Alive reports whether the underlying browser is still usable.
func (s *liveBrowserSession) Alive() bool { return s.ctx.Err() == nil }

// op returns a context for ONE browser operation: a child of the browser context
// (so a timeout never closes the tab or kills Chrome — chromedp allocated the
// process on the browser context's first Run) that ALSO ends when the caller's
// context ends. That second link is what finally makes the job's JobTimeout, a
// fenced lease loss, or worker shutdown actually stop the browser work.
func (s *liveBrowserSession) op(caller context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(s.ctx, d)
	if caller == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(caller, cancel)
	return ctx, func() { stop(); cancel() }
}

// lock takes the tab for one operation, giving up when ctx ends (a waiter used to
// block on a sync.Mutex for as long as a hung operation held it).
func (s *liveBrowserSession) lock(ctx context.Context) error {
	select {
	case s.opLock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("browser busy: %w", ctx.Err())
	case <-s.ctx.Done():
		return fmt.Errorf("browser closed: %w", s.ctx.Err())
	}
}

func (s *liveBrowserSession) unlock() { <-s.opLock }

func (s *liveBrowserSession) abs(rawURL string) string {
	if len(rawURL) > 0 && rawURL[0] == '/' && s.base != "" {
		return s.base + rawURL
	}
	return rawURL
}

// navigate renders a page (DOMContentLoaded, bounded — see cgp.NavigateReady) and
// waits for APEX's client API. ctx is an op() context.
func (s *liveBrowserSession) navigate(ctx context.Context, targetURL string) error {
	if err := s.pace.wait(ctx); err != nil {
		return err
	}
	start := time.Now()
	if err := cgp.NavigateReady(ctx, s.abs(targetURL), cgp.DefaultNavTimeout); err != nil {
		lvlog("render %s failed after %s: %v", cgpShortURL(targetURL), time.Since(start).Round(time.Millisecond), err)
		return err
	}
	loaded := time.Since(start)
	err := cgp.WaitAPEXReady(ctx, 15*time.Second)
	lvlog("render %s: page %s, apex ready %s", cgpShortURL(targetURL), loaded.Round(time.Millisecond), (time.Since(start) - loaded).Round(time.Millisecond))
	return err
}

// readByFetch selects how Get reads a page: an in-page fetch() (default) or a full
// render. KYC_READ_MODE=render restores the render for every read.
var readByFetch = strings.ToLower(os.Getenv("KYC_READ_MODE")) != "render"

// Get reads a page's HTML (read-only).
//
// By default it is an HTTP GET issued by the page itself — fetch() from the tab,
// so it goes out on the browser's own connection, cookies (cf_clearance, the APEX
// session) and TLS identity, exactly like Python's context.request.get. It does
// not render: no scripts, images or stylesheets are loaded, and the tab stays on
// the page it was on. That is about 3x faster than a render and one CDC request
// instead of a dozen.
//
// It falls back to a render whenever a fetch can't stand in for one: the tab is
// not on the portal's origin yet (a fresh tab), the answer is an error status or
// a Cloudflare challenge (which only a real render can clear), or it is not HTML.
// enableReadOnly broadens interception only for the inspection session. APEX
// dynamic actions can POST outside accept; blocking accept alone cannot prove
// that a page-generated AJAX action made no write during the walk.
func (s *liveBrowserSession) enableReadOnly(ctx context.Context) error {
	s.mu.Lock()
	s.readOnly = true
	s.mu.Unlock()
	return chromedp.Run(ctx, fetch.Enable().WithPatterns([]*fetch.RequestPattern{
		{URLPattern: "*", RequestStage: fetch.RequestStageRequest},
		{URLPattern: "*wwv_flow.accept*", RequestStage: fetch.RequestStageResponse},
	}))
}

func (s *liveBrowserSession) Get(caller context.Context, rawURL string) (string, error) {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	// Daily structural inspection needs the requested DOM, not a fetch body
	// while the tab still displays an earlier page. Ordinary reads keep fetch.
	s.mu.Lock()
	readOnly := s.readOnly
	s.mu.Unlock()
	if readByFetch && !readOnly {
		html, ok, err := s.fetchHTML(ctx, rawURL)
		if err != nil {
			return "", err
		}
		if ok {
			return html, nil
		}
	}
	if err := s.navigate(ctx, rawURL); err != nil {
		return "", err
	}
	var html string
	err := chromedp.Run(ctx, chromex.Evaluate(`document.documentElement.outerHTML`, &html))
	return html, err
}

// fetchHTML reads rawURL with cgp.FetchHTML. ok=false (nil error) means "render
// instead"; an error is only ever the caller's ctx ending.
func (s *liveBrowserSession) fetchHTML(ctx context.Context, rawURL string) (string, bool, error) {
	if err := s.pace.wait(ctx); err != nil {
		return "", false, err
	}
	html, ok, reason, err := cgp.FetchHTML(ctx, s.abs(rawURL))
	if err != nil {
		return "", false, err
	}
	if !ok {
		lvlog("read %s: %s — rendering instead", cgpShortURL(rawURL), reason)
	}
	return html, ok, nil
}

// cgpShortURL trims a URL's query for logs (it can carry the CNIC).
func cgpShortURL(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// Submit performs ONE live APEX submit and classifies the reply (R1).
// Submit is every CDC page submit. It logs one "cdc answer" line for each
// (owner, 2026-10-27: every page keeps CDC's reason, so a rejection like the
// issue date's "did not move on" is never recorded without one).
func (s *liveBrowserSession) Submit(caller context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	s.mu.Lock()
	readOnly := s.readOnly
	s.mu.Unlock()
	if readOnly {
		return cgp.SubmitResult{}, errors.New("CDC walk is read-only")
	}
	if err := s.guardSpec(spec); err != nil {
		return cgp.SubmitResult{}, err
	}
	if spec.ChangeOnly {
		return s.changeOnly(caller, spec)
	}
	res, err := s.submitOnce(caller, spec)
	s.logCDCAnswer(caller, spec, res, err)
	if observer := cdcmap.ObserverFrom(caller); observer != nil {
		var hold *cdcmap.HoldError
		if !errors.As(err, &hold) {
			o := cdcmap.Observation{Version: cdcmap.FromContext(caller).Version(), Page: spec.PageID, Outcome: "success"}
			if err != nil {
				o.Outcome = "expired"
				var validation *cgp.ValidationError
				var challenge *cgp.ChallengeError
				if errors.As(err, &validation) {
					o.Outcome = "validation"
				}
				if errors.As(err, &challenge) {
					o.Outcome = "challenge"
				}
			}
			// Only a non-empty unrecognized CDC success message is text drift.
			// A timeout or a validation rejection must not freeze the whole page.
			if res.SuccessMessage != "" && spec.Expect != "" && !strings.Contains(res.SuccessMessage, spec.Expect) {
				o.Outcome = "unknown"
			}
			for key := range res.NextQuery {
				if strings.HasPrefix(key, "p") && strings.HasSuffix(key, "_current_step") {
					o.RedirectPage = strings.TrimSuffix(strings.TrimPrefix(key, "p"), "_current_step")
					break
				}
			}
			// Once CDC accepted a write, observer storage failure must not turn it
			// into a rejected password/OTP (CDC_PROTECTED G4). Keep the CDC answer.
			if e := observer.Observe(caller, o); e != nil {
				lvlog("CDC outcome observation unavailable")
			}
		}
	}
	return res, err
}

func (s *liveBrowserSession) submitOnce(caller context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	ctx, done := s.op(caller, opSubmitTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return cgp.SubmitResult{}, err
	}
	defer s.unlock()
	lvlog("submit page=%s request=%s items=%v url=%s skipNav=%v", spec.PageID, spec.Request, itemKeys(spec.Items), cgpShortURL(spec.URL), spec.SkipNavigate)
	prepared := s.consumePreparedSignup(ctx, spec)
	if prepared {
		lvlog("using one-use prepared signup form")
	} else if spec.SkipNavigate {
		// Submit on the page the browser is already on (signup Register on the warm
		// page-66 window). Optionally guard the expected item is present so a Register
		// never fires on a drifted/expired page.
		if spec.RequireItem != "" {
			var present bool
			_ = chromedp.Run(ctx, chromex.Evaluate(
				fmt.Sprintf(`!!document.getElementById(%q)`, spec.RequireItem), &present))
			if !present {
				lvlog("skip-nav submit: required item %s absent on current page — session drifted", spec.RequireItem)
				return cgp.SubmitResult{}, &cgp.SessionExpiredError{}
			}
		}
	} else {
		// R3: a fresh render per submit — never reuse a page/token.
		if err := s.navigate(ctx, spec.URL); err != nil {
			return cgp.SubmitResult{}, fmt.Errorf("render page %s: %w", spec.PageID, err)
		}
	}

	// One action, several CDC names (cdcmap.Action.Alternatives): press the one
	// this render shows. 2026-10-28: step 1 shows Proceed_Biometric before the
	// CNIC is verified and BIO_Next after; one fixed name held the IBAN job.
	if len(spec.RequestAlternatives) > 0 {
		var shown []string
		_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('[onclick]')).map(e=>{const x=e.getAttribute('onclick')||'';const m=x.match(/request\s*:\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]/i)||x.match(/apex\.submit\(\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]/i);return m?m[1]:''}).filter(Boolean)`, &shown))
		has := map[string]bool{}
		for _, b := range shown {
			has[b] = true
		}
		if !has[spec.Request] {
			for _, alt := range spec.RequestAlternatives {
				if has[alt] {
					lvlog("page %s shows %s for this action (not %s); using it", spec.PageID, alt, spec.Request)
					spec.Request = alt
					break
				}
			}
		}
	}

	// One field, several CDC names, and fields CDC may no longer show (owner,
	// 2026-10-30: nothing is deleted from the map). Send the name this render
	// has; drop an optional item it does not render. Without either list in
	// the spec nothing here runs.
	if len(spec.ItemAlternatives) > 0 || len(spec.OptionalItems) > 0 {
		var rendered []string
		_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('[id^="P"],[name^="P"]')).map(e=>e.id||e.name)`, &rendered))
		has := map[string]bool{}
		for _, id := range rendered {
			has[id] = true
		}
		items := make(map[string]string, len(spec.Items))
		for k, v := range spec.Items {
			items[k] = v
		}
		for name, alts := range spec.ItemAlternatives {
			if v, ok := items[name]; ok && !has[name] {
				for _, alt := range alts {
					if has[alt] {
						lvlog("page %s shows %s for this field (not %s); using it", spec.PageID, alt, name)
						delete(items, name)
						items[alt] = v
						break
					}
				}
			}
		}
		for _, name := range spec.OptionalItems {
			if _, ok := items[name]; ok && !has[name] {
				lvlog("page %s does not show %s; not sent", spec.PageID, name)
				delete(items, name)
			}
		}
		spec.Items = items
	}

	// Repair plan phases 2-3: inspect this existing render before any item fill.
	// SkipNavigate and all existing protected timing/submit guards remain intact.
	if err := s.observeCDCPage(caller, ctx, spec); err != nil {
		return cgp.SubmitResult{}, err
	}

	// Diagnostic: log what landed
	{
		var diag string
		_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){try{
			var out={url:location.origin+location.pathname};
			var cs=document.querySelector('[id$="_CURRENT_STEP"]'); out.current_step=cs?cs.value:null;
			out.has_email=!!document.getElementById('P50_EMAIL_ADDRESS');
			out.has_email_otp=!!document.getElementById('P50_EMAIL_OTP');
			out.has_mobile=!!document.getElementById('P50_MOBILE_NUMBER');
			out.has_iban=!!document.getElementById('P50_IBAN');
			out.has_bank=!!document.getElementById('P50_BANK_NAME');
			return JSON.stringify(out);
		}catch(e){return 'diag err '+e}})()`, &diag))
		lvlog("landed: %s", diag)
	}

	// A Normal profile on a fresh render was refused here from 2026-10-22 (owner:
	// Sahulat only) until 2026-11-12 (owner: Normal is offered too). Nothing else
	// depended on the stop; CDC's own type now decides (steps/identity_gate.go).

	fireSet := map[string]bool{}
	for _, n := range spec.FireChangeFor {
		fireSet[n] = true
	}
	var quiet, fire [][2]string
	for k, v := range spec.Items {
		if fireSet[k] {
			fire = append(fire, [2]string{k, v})
		} else {
			quiet = append(quiet, [2]string{k, v})
		}
	}

	if len(fire) > 0 {
		// Guard against stray auto-submit during change cascade (Python _fill_items).
		_ = chromedp.Run(ctx, chromex.Evaluate(
			`(function(){if(window.apex&&!window.__cgpRealSubmit){window.__cgpRealSubmit=apex.submit;window.__cgpSwallowed=[];apex.submit=function(o){try{window.__cgpSwallowed.push(String(typeof o==='string'?o:((o&&o.request)||'')).slice(0,40))}catch(_){}};}})()`, nil))
		var missFire []string
		fillErr := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, fire), &missFire))
		lvlog("filled(change) %v missing=%v", keysOf(fire), missFire)
		cgp.SleepCtx(ctx, 900*time.Millisecond)
		if spec.AwaitChangeRequests {
			// Let CDC's own action on the field finish (cgp.SubmitSpec). Bounded so a
			// stuck request cannot hold the job; the submit then goes as before.
			start := time.Now()
			active := -1
			for time.Since(start) < 15*time.Second {
				_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){var jq=(window.apex&&apex.jQuery)||window.jQuery;return jq?jq.active:0})()`, &active))
				if active == 0 || ctx.Err() != nil {
					break
				}
				cgp.SleepCtx(ctx, 250*time.Millisecond)
			}
			lvlog("change requests settled=%v after %dms (page %s)", active == 0, time.Since(start).Milliseconds(), spec.PageID)
		}

		if fillErr == nil && len(quiet) > 0 {
			var missQuiet []string
			fillErr = chromedp.Run(ctx, chromex.Evaluate(fillJS(fillQuietFn, quiet), &missQuiet))
			lvlog("filled(quiet) %v missing=%v", keysOf(quiet), missQuiet)
		}
		// The mobile owner as the page holds it after the fill (2026-11-13: CDC said
		// "Mobile Number Belongs To must be selected" after a fill that reported it
		// found). Structure and CDC's own option codes (Self, Father, ...) only.
		if _, ok := spec.Items["P50_BELONG_TO"]; ok && spec.PageID == "50" {
			var state string
			_ = chromedp.Run(ctx, chromex.Evaluate(`(function(n){var e=document.getElementById(n),r=[].slice.call(document.querySelectorAll('input[name="'+n+'"]'));`+
				`if(!e&&!r.length)return 'not on the page';var a=(window.apex&&apex.item(n))?String(apex.item(n).getValue()).slice(0,20):'?';`+
				`if(r.length)return 'radio x'+r.length+' checked='+(r.filter(function(x){return x.checked}).map(function(x){return x.value}).join(',')||'none')+' disabled='+r.some(function(x){return x.disabled})+' apex='+a;`+
				`var o=e.options?[].slice.call(e.options).map(function(x){return x.value}).join(','):'';`+
				`return e.tagName.toLowerCase()+(e.type?' type='+e.type:'')+' value='+String(e.value).slice(0,20)+' disabled='+e.disabled+' readonly='+!!e.readOnly+' shown='+(e.offsetParent!==null)+' options=['+o.slice(0,120)+'] apex='+a})(`+strconv.Quote("P50_BELONG_TO")+`)`, &state))
			lvlog("page 50 owner item after fill: %s", state)
		}
		// Ticks, as the page now holds them (present / ticked, never a value):
		// shows whether a required tick was on the page when the submit went.
		for _, kv := range quiet {
			if kv[1] != "Y" {
				continue
			}
			var state string
			_ = chromedp.Run(ctx, chromex.Evaluate(`(function(n){var b=[].slice.call(document.querySelectorAll('input[type=checkbox][name="'+n+'"],input[type=checkbox]#'+n));return b.length?(b.some(function(x){return x.checked})?'ticked':'present, not ticked'):'not on the page'})(`+strconv.Quote(kv[0])+`)`, &state))
			if state != "" && state != "ticked" {
				lvlog("tick %s on page %s: %s", kv[0], spec.PageID, state)
			}
		}
		// Record, by request name only, any page submit the guard swallowed: a
		// field action that submits the page would otherwise vanish unseen.
		var swallowed []string
		_ = chromedp.Run(ctx, chromex.Evaluate(`(window.__cgpSwallowed||[]).slice(0,10)`, &swallowed))
		if len(swallowed) > 0 {
			lvlog("guard swallowed page submits during change fill on page %s: %v", spec.PageID, swallowed)
		}
		// Restore real apex.submit
		_ = chromedp.Run(ctx, chromex.Evaluate(
			`(function(){if(window.apex&&window.__cgpRealSubmit){apex.submit=window.__cgpRealSubmit;delete window.__cgpRealSubmit;}})()`, nil))
		if fillErr != nil {
			return cgp.SubmitResult{}, fmt.Errorf("fill (change) page %s: %w", spec.PageID, fillErr)
		}
	} else if len(quiet) > 0 {
		var missQuiet []string
		if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillQuietFn, quiet), &missQuiet)); err != nil {
			return cgp.SubmitResult{}, fmt.Errorf("fill page %s: %w", spec.PageID, err)
		}
		lvlog("filled(quiet-only) %v missing=%v", keysOf(quiet), missQuiet)
	}

	// Remember where we are, so "nothing came back" can be told apart from "CDC
	// redirected us" (see awaitOutcome).
	var before string
	_ = chromedp.Run(ctx, chromedp.Location(&before))

	// Arm the interceptor
	s.mu.Lock()
	s.gen++
	s.body = ""
	s.redirectURL = ""
	s.statusCode = 0
	s.haveBody = false
	s.acceptCount = 0
	s.acceptSeen = map[string]struct{}{}
	s.acceptID = ""
	s.targetRequest = spec.Request
	s.interceptArmed = true
	useReplay := replayEnabled && !spec.SkipNavigate && spec.ClickLabel == "" && !signupPages[spec.PageID]
	s.replayMode = useReplay
	s.replayArmed = useReplay
	s.replaying = false
	s.captured = make(chan captured, 1)
	s.landedText = ""
	capCh := s.captured
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.interceptArmed = false
		s.replayMode = false
		s.replayArmed = false
		s.replaying = false
		s.targetRequest = ""
		s.mu.Unlock()
	}()

	// A button CDC draws disabled does nothing when pressed: said at once, not after
	// the 30 s answer wait and eight tries (2026-11-22, 10bcfca1: the hub's "Submit
	// Asset Class" was drawn disabled, known-issues #453). It may be enabled by the
	// page's own script just after load, so it is given 3 s.
	if spec.ClickLabel != "" {
		probe := fmt.Sprintf(`(function(){var b=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].find(x=>((x.innerText||x.value||'').trim()===%q));return !!b&&(b.disabled||b.getAttribute('aria-disabled')==='true')})()`, spec.ClickLabel)
		disabled := false
		for i := 0; i < 7; i++ {
			if err := chromedp.Run(ctx, chromex.Evaluate(probe, &disabled)); err != nil || !disabled {
				break
			}
			cgp.SleepCtx(ctx, 500*time.Millisecond)
		}
		if disabled {
			return cgp.SubmitResult{}, &cgp.StepError{Page: spec.PageID, Request: spec.ClickLabel,
				Message: "CDC drew \"" + spec.ClickLabel + "\" disabled, so pressing it does nothing"}
		}
	}

	var dispatch string
	if spec.ClickLabel != "" {
		dispatch = fmt.Sprintf(`(function(){var b=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].find(x=>((x.innerText||x.value||'').trim()===%q));if(b){b.click();return 'clicked'}return 'button-not-found'})()`, spec.ClickLabel)
	} else if spec.SkipValidate {
		// flow/drafts.save_draft: validate=False — a draft must accept incomplete data.
		dispatch = fmt.Sprintf(`(function(){try{apex.submit({request:%q,validate:false});return 'ok'}catch(e){return 'apex.submit threw: '+String(e)}})()`, spec.Request)
	} else {
		dispatch = fmt.Sprintf(`(function(){try{apex.submit({request:%q,validate:true});return 'ok'}catch(e){return 'apex.submit threw: '+String(e)}})()`, spec.Request)
	}
	if err := s.pace.wait(ctx); err != nil { // the POST is a CGP request too
		return cgp.SubmitResult{}, err
	}
	var dispatchRes string
	if err := chromedp.Run(ctx, chromex.Evaluate(dispatch, &dispatchRes)); err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("dispatch submit %s/%s: %w", spec.PageID, spec.Request, err)
	}
	lvlog("dispatched %s/%s -> %q", spec.PageID, spec.Request, dispatchRes)
	if dispatchRes == "button-not-found" || strings.HasPrefix(dispatchRes, "apex.submit threw") {
		return cgp.SubmitResult{}, &cgp.StepError{Page: spec.PageID, Request: spec.Request,
			Message: "the page did not fire the submit (" + dispatchRes + ") — wrong sub-step rendered or the page layout changed"}
	}

	var body, finalURL string
	if useReplay {
		// Replay mode: the page has built its submit; it is caught before it leaves
		// the browser, and re-sent here so CDC's reply is read directly.
		var c captured
		select {
		case c = <-capCh:
		case <-time.After(captureTimeout):
			return cgp.SubmitResult{}, &cgp.StepError{Page: spec.PageID, Request: spec.Request,
				Message: fmt.Sprintf("the page did not issue its %s submit within %s", spec.Request, captureTimeout)}
		case <-ctx.Done():
			return cgp.SubmitResult{}, fmt.Errorf("submit %s/%s: %w", spec.PageID, spec.Request, ctx.Err())
		}
		var err error
		body, err = s.replay(ctx, c, spec)
		if err != nil {
			return cgp.SubmitResult{}, err
		}
	} else {
		// Await outcome: 302 location or 200 response body
		body, finalURL = s.awaitOutcome(ctx, acceptWaitTimeout, before)
	}
	lvlog("outcome page=%s request=%s bodyLen=%d finalURL=%s", spec.PageID, spec.Request, len(body), cgpShortURL(finalURL))

	if body == "" {
		if err := caller.Err(); err != nil {
			return cgp.SubmitResult{}, fmt.Errorf("submit %s/%s: %w", spec.PageID, spec.Request, err)
		}
		// No captured accept body. A bounce to /login means the session died
		// (surfaces as SessionExpired so the warm window re-logs-in).
		if finalURL != "" && strings.Contains(strings.ToLower(finalURL), "/login") {
			return cgp.SubmitResult{}, &cgp.SessionExpiredError{}
		}
		// Still on the page we submitted from: CDC never answered. This used to be
		// reported as a SUCCESSFUL redirect to the page we never left (a silent
		// false positive for BIO_Next and every ExpectRedirect step). Python's
		// send() would have timed out here; it is a retryable transport failure.
		if finalURL == "" || sameDocument(finalURL, before) {
			if s.confirmOnPage(ctx, spec.Expect, 3*time.Second) {
				return cgp.SubmitResult{OK: true, Redirect: finalURL, SuccessMessage: spec.Expect}, nil
			}
			s.mu.Lock()
			status := s.statusCode
			s.mu.Unlock()
			switch {
			case status == 403:
				return cgp.SubmitResult{}, &cgp.ChallengeError{Msg: fmt.Sprintf("CDC/Cloudflare answered %s/%s with HTTP 403", spec.PageID, spec.Request)}
			case status != 0:
				return cgp.SubmitResult{}, &cgp.UnavailableError{Msg: fmt.Sprintf("CDC answered %s/%s with HTTP %d and no usable body", spec.PageID, spec.Request, status)}
			}
			return cgp.SubmitResult{}, &cgp.UnavailableError{Msg: fmt.Sprintf(
				"CDC did not answer %s/%s within %s (no response, page did not move)", spec.PageID, spec.Request, acceptWaitTimeout)}
		}
		out := cgp.SubmitResult{
			OK: true, Redirect: finalURL, NextQuery: queryOf(finalURL),
			SuccessMessage: cgp.DecodeRedirectParam(finalURL, "success_msg"),
		}
		if spec.Expect == "" {
			lvlog("redirect OK for %s/%s (no expect) finalURL=%s", spec.PageID, spec.Request, cgpShortURL(finalURL))
			return out, nil
		}
		if strings.Contains(out.SuccessMessage, spec.Expect) {
			lvlog("redirect OK for %s/%s success_msg=%q", spec.PageID, spec.Request, out.SuccessMessage)
			return out, nil
		}
		// Backstop: read the confirmation off the landed page (the redirect race).
		if s.confirmOnPage(ctx, spec.Expect, 6*time.Second) {
			out.SuccessMessage = spec.Expect
			lvlog("confirmed %s/%s via landed-page banner (redirect omitted success_msg)", spec.PageID, spec.Request)
			return out, nil
		}
		return out, &cgp.ValidationError{StepError: cgp.StepError{Page: spec.PageID, Request: spec.Request,
			Message: "expected \"" + spec.Expect + "\" but CGP did not confirm it on the redirect or the landed page"}}
	}

	resp, err := cgp.ParseResponse(body)
	if err != nil {
		return cgp.SubmitResult{}, err
	}
	out := cgp.SubmitResult{
		OK: resp.OK, Raw: resp.Raw, Redirect: resp.RedirectURL,
		SuccessMessage: resp.SuccessMessage, Errors: resp.Errors,
		NextQuery: queryOf(resp.RedirectURL),
	}
	if resp.OK && spec.Expect != "" && !strings.Contains(resp.SuccessMessage+resp.Raw, spec.Expect) {
		// The accept succeeded (302/OK) but its redirect carried no success_msg — CDC
		// sometimes omits it (observed live on EMAIL_OTP/SMS_OTP). Confirm off the
		// landed page before calling a real send a failure (the false-negative bug).
		if s.confirmOnPage(ctx, spec.Expect, 6*time.Second) {
			out.SuccessMessage = spec.Expect
			lvlog("confirmed %s/%s via landed-page banner (accept redirect omitted success_msg)", spec.PageID, spec.Request)
			return out, nil
		}
		return out, &cgp.ValidationError{StepError: cgp.StepError{Page: spec.PageID, Request: spec.Request,
			Message: "expected \"" + spec.Expect + "\" but CGP did not confirm it (got: " + resp.SuccessMessage + ")"}, PortalErrors: resp.Errors}
	}
	if !resp.OK {
		return out, cgp.NewValidationError(spec.PageID, spec.Request, resp.Errors)
	}
	return out, nil
}

// replayEnabled selects the replay transport (default). KYC_SUBMIT_MODE=inpage
// restores the old in-page submit + event capture for every page.
var replayEnabled = strings.ToLower(os.Getenv("KYC_SUBMIT_MODE")) != "inpage"

// signupPages keep the in-page submit: signup's page-66 Register runs on the very
// render the page-65 redirect left in the tab, and re-rendering page 66 could
// dispatch another OTP — so the tab must follow CDC's redirect itself there.
// Page 94 (Forgot Password) likewise: Reset Password runs on the render Generate
// OTP left in the tab.
var signupPages = map[string]bool{"1": true, "63": true, "65": true, "66": true, "94": true}

// captureTimeout bounds the wait for the page to issue its own submit after
// apex.submit() — normally a few milliseconds.
const captureTimeout = 15 * time.Second

// replay sends a captured submit with fetch() from the page — the browser's own
// connection, cookies and TLS, like Python's context.request.post — following
// CDC's 302 to the landed page. It returns the body in the shape
// cgp.ParseResponse reads: CDC's JSON as is, or {"redirectURL": <landed URL>} for
// a redirect (the landed page's text is kept for confirmOnPage).
func (s *liveBrowserSession) replay(ctx context.Context, c captured, spec cgp.SubmitSpec) (string, error) {
	pass, err := s.guardBody(c, spec)
	if err != nil {
		return "", err
	}
	defer pass()
	s.mu.Lock()
	s.replaying = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.replaying = false
		s.mu.Unlock()
	}()
	js := fmt.Sprintf(`(async function(u, b, ct){
		try {
			var h = {};
			if (ct) h['Content-Type'] = ct;
			h['`+replayHeader+`'] = '1';
			var r = await fetch(u, {method: 'POST', body: b, headers: h, credentials: 'same-origin', redirect: 'follow', cache: 'no-store'});
			var t = await r.text();
			return {status: r.status, redirected: r.redirected, url: r.url, ct: r.headers.get('content-type') || '', body: t};
		} catch (e) {
			return {err: String(e)};
		}
	})(%q, %q, %q)`, c.URL, c.Body, c.ContentType)
	var res struct {
		Err        string `json:"err"`
		Status     int    `json:"status"`
		Redirected bool   `json:"redirected"`
		URL        string `json:"url"`
		CT         string `json:"ct"`
		Body       string `json:"body"`
	}
	start := time.Now()
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &res, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	})); err != nil {
		return "", fmt.Errorf("replay %s/%s: %w", spec.PageID, spec.Request, err)
	}
	lvlog("replay %s/%s -> status=%d redirected=%v in %s", spec.PageID, spec.Request, res.Status, res.Redirected, time.Since(start).Round(time.Millisecond))
	s.mu.Lock()
	s.statusCode = res.Status
	s.mu.Unlock()
	switch {
	case res.Err != "":
		return "", &cgp.UnavailableError{Msg: fmt.Sprintf("CDC did not answer %s/%s: %s", spec.PageID, spec.Request, res.Err)}
	case res.Status == 403:
		return "", &cgp.ChallengeError{Msg: fmt.Sprintf("CDC/Cloudflare answered %s/%s with HTTP 403", spec.PageID, spec.Request)}
	case res.Status >= 400:
		return "", &cgp.UnavailableError{Msg: fmt.Sprintf("CDC answered %s/%s with HTTP %d", spec.PageID, spec.Request, res.Status)}
	case strings.Contains(strings.ToLower(res.CT), "json"):
		return res.Body, nil
	case res.Redirected:
		s.mu.Lock()
		s.landedText = res.Body
		s.mu.Unlock()
		return fmt.Sprintf(`{"redirectURL":%q}`, res.URL), nil
	default:
		return res.Body, nil
	}
}

// sameDocument reports whether two URLs name the same page render (ignoring a
// trailing fragment) — i.e. the tab never navigated away.
func sameDocument(a, b string) bool {
	strip := func(u string) string {
		if i := strings.IndexByte(u, '#'); i >= 0 {
			u = u[:i]
		}
		return strings.TrimRight(u, "/")
	}
	return strip(a) == strip(b)
}

// ReadLiveValue types items (firing DAs) and reads back a value CGP computes (e.g. IBAN -> bank name).
// Port of transport.read_live_value: blank the target first, poll for empty→filled with
// jQuery.active===0, survive IBAN DA navigation, and NEVER raise — degrades to ("", nil).
func (s *liveBrowserSession) ReadLiveValue(caller context.Context, rawURL string, items map[string]string, waitForItem string) (val string, err error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	// Contract: read_live_value NEVER raises (Python docstring). A missed bank name
	// must not fail the caller — degrade to empty.
	defer func() {
		if err != nil {
			lvlog("ReadLiveValue(%s) degraded to empty: %v", waitForItem, err)
			val, err = "", nil
		}
	}()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()

	const timeout = 20 * time.Second
	const grace = 3 * time.Second // accept non-empty even if jQuery still active after this

	if navErr := s.navigate(ctx, rawURL); navErr != nil {
		return "", navErr
	}
	// 1. Blank target BEFORE typing — on a resume the field already holds the old bank
	// name; polling for "non-empty" would echo it before the DA ran (Python 2026-08-23).
	blankJS := fmt.Sprintf(`(function(id){
		var e=document.getElementById(id); if(e) e.value='';
		if(window.apex && apex.item && apex.item(id)){
			try{ apex.item(id).setValue('', null, true); }catch(_){}
		}
	})(%q)`, waitForItem)
	_ = chromedp.Run(ctx, chromex.Evaluate(blankJS, nil))

	// 2. Live fill (fires change — the DA IS the thing being read)
	pairs := make([][2]string, 0, len(items))
	for k, v := range items {
		pairs = append(pairs, [2]string{k, v})
	}
	_ = chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, pairs), nil))
	cgp.SleepCtx(ctx, 300*time.Millisecond)

	// 3. Poll for empty→filled transition and jQuery.active === 0
	read := fmt.Sprintf(`(function(id){
		try{
			var jq=(window.apex && apex.jQuery) || window.jQuery;
			var active=jq ? jq.active : 0;
			var val='';
			if(window.apex && apex.item && apex.item(id)){
				try{ val=apex.item(id).getValue()||''; }catch(_){}
			}
			if(!val){
				var e=document.getElementById(id);
				val=e ? (e.value || e.innerText || e.textContent || '') : '';
			}
			return {val: String(val).trim(), active: active||0};
		}catch(e){
			return {val: '', active: 0, err: String(e)};
		}
	})(%q)`, waitForItem)

	start := time.Now()
	deadline := start.Add(timeout - 300*time.Millisecond)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		var res struct {
			Val    string `json:"val"`
			Active int    `json:"active"`
			Err    string `json:"err"`
		}
		evalErr := chromedp.Run(ctx, chromex.Evaluate(read, &res))
		if evalErr != nil || res.Err != "" {
			// IBAN Dynamic Action may have navigated — execution context destroyed.
			// Wait for the new document then re-read (port of wait_for_load_state("domcontentloaded")).
			_ = cgp.WaitAPEXReady(ctx, 3*time.Second)
			cgp.SleepCtx(ctx, 400*time.Millisecond)
			continue
		}
		if acceptLiveValue(res.Val, res.Active, time.Since(start), grace) {
			lvlog("ReadLiveValue resolved %s = %q", waitForItem, res.Val)
			return res.Val, nil
		}
		cgp.SleepCtx(ctx, 400*time.Millisecond)
	}
	lvlog("ReadLiveValue timed out for %s", waitForItem)
	return "", nil
}

// acceptLiveValue mirrors transport.read_live_value's poll decision: take a non-empty
// value when jQuery is idle, or after grace even if AJAX is still marked active.
func acceptLiveValue(val string, active int, elapsed, grace time.Duration) bool {
	if strings.TrimSpace(val) == "" {
		return false
	}
	if active == 0 {
		return true
	}
	return elapsed >= grace
}

// ReadPageSchema — port of transport.read_page_schema.
func (s *liveBrowserSession) ReadPageSchema(caller context.Context, rawURL, prefix string, setItems map[string]string) ([]cgp.PageSchemaItem, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	if len(setItems) > 0 {
		pairs := make([][2]string, 0, len(setItems))
		for k, v := range setItems {
			pairs = append(pairs, [2]string{k, v})
		}
		if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(schemaSetItemsFn, pairs), nil)); err != nil {
			return nil, fmt.Errorf("schema set_items: %w", err)
		}
		cgp.SleepCtx(ctx, 1500*time.Millisecond) // settle_s — DAs are async
	}
	var raw json.RawMessage
	js := fmt.Sprintf(`(%s)(%q)`, schemaJS, prefix)
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &raw)); err != nil {
		return nil, fmt.Errorf("read_page_schema evaluate: %w", err)
	}
	// Buttons and the requests the page submits, structure only (2026-10-29: a
	// renamed forward button on 55.1 had to be read without pressing anything).
	lvlog("page read %s buttons: %s", prefix, pageButtons(ctx, ""))
	return parsePageSchemaJSON(raw)
}

// ReadPagePrompts — port of transport.read_page_prompts.
func (s *liveBrowserSession) ReadPagePrompts(caller context.Context, rawURL string, itemIDs []string, setItems map[string]string) (map[string]*cgp.PagePrompt, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	if err := s.applySetItemsForRead(ctx, setItems); err != nil {
		return nil, err
	}
	idsJSON, _ := json.Marshal(itemIDs)
	var raw json.RawMessage
	js := "(" + promptJS + ")(" + string(idsJSON) + ")"
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &raw)); err != nil {
		return nil, fmt.Errorf("read_page_prompts evaluate: %w", err)
	}
	return parsePagePromptsJSON(raw)
}

// ReadDomDiagnostics — port of transport.read_dom_diagnostics.
func (s *liveBrowserSession) ReadDomDiagnostics(caller context.Context, rawURL string, itemIDs []string, setItems map[string]string) (map[string]cgp.DomDiagnostic, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	if err := s.applySetItemsForRead(ctx, setItems); err != nil {
		return nil, err
	}
	idsJSON, _ := json.Marshal(itemIDs)
	var raw json.RawMessage
	js := "(" + domDiagJS + ")(" + string(idsJSON) + ")"
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &raw)); err != nil {
		return nil, fmt.Errorf("read_dom_diagnostics evaluate: %w", err)
	}
	return parseDomDiagnosticsJSON(raw)
}

// applySetItemsForRead fires change for every set item (prompts/diagnostics path).
func (s *liveBrowserSession) applySetItemsForRead(ctx context.Context, setItems map[string]string) error {
	if len(setItems) == 0 {
		return nil
	}
	pairs := make([][2]string, 0, len(setItems))
	for k, v := range setItems {
		pairs = append(pairs, [2]string{k, v})
	}
	if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, pairs), nil)); err != nil {
		return fmt.Errorf("set_items for read: %w", err)
	}
	cgp.SleepCtx(ctx, 1500*time.Millisecond)
	return nil
}

// DeriveValues types setItems (firing DAs) and reads back CGP-computed readItems.
func (s *liveBrowserSession) DeriveValues(caller context.Context, rawURL string, setItems map[string]string, readItems []string) (map[string]string, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	// Blank what is read first, as ReadLiveValue does: a page that already holds a
	// value (CDC's saved province) would otherwise echo it before the action ran.
	if len(readItems) > 0 {
		names, _ := json.Marshal(readItems)
		_ = chromedp.Run(ctx, chromex.Evaluate(`(function(ns){ns.forEach(function(n){var e=document.getElementById(n);if(e)e.value='';try{if(window.apex&&apex.item(n))apex.item(n).setValue('',null,true)}catch(_){}})})(`+string(names)+`)`, nil))
	}
	pairs := make([][2]string, 0, len(setItems))
	for k, v := range setItems {
		pairs = append(pairs, [2]string{k, v})
	}
	if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, pairs), nil)); err != nil {
		return nil, err
	}
	// Wait for CDC's answer, not a fixed time. The city's action makes a round trip
	// to CDC's server, and a read before it lands is empty. The Python worker this
	// was ported from waited 3 s for that reason (transport.derive_values); the port
	// waited 900 ms. On 2026-12-09 (application b4931fa1, CDC rendering in 3 s) the
	// read came back empty, no province was sent, and CDC refused 52.2 with
	// "Mailing Address Province must be filled". Now: poll until every read item has
	// a value and no request is in flight, bounded by deriveWait.
	return s.readDerived(ctx, readItems, deriveWait), nil
}

// deriveWait bounds DeriveValues' wait for CDC's own action (see there). CDC's
// slowest answers in the 2026-12-09 worker log are 3-4 s; 15 s is the bound the
// other change waits use (Submit's AwaitChangeRequests, settle).
var deriveWait = 15 * time.Second

// readDerived reads items as the page holds them once each has a value and the
// page has no request in flight, or when wait has passed (then as they are: an
// item CDC never fills reads empty, and the caller sends nothing for it).
func (s *liveBrowserSession) readDerived(ctx context.Context, items []string, wait time.Duration) map[string]string {
	names, _ := json.Marshal(items)
	js := `(function(ns){var jq=(window.apex&&apex.jQuery)||window.jQuery;var out={};ns.forEach(function(n){var v='';try{v=String(apex.item(n).getValue()||'')}catch(e){}out[n]=v});return JSON.stringify({active:jq?jq.active:0,values:out})})(` + string(names) + `)`
	start := time.Now()
	var got struct {
		Active int               `json:"active"`
		Values map[string]string `json:"values"`
	}
	for {
		var raw string
		if chromedp.Run(ctx, chromex.Evaluate(js, &raw)) == nil {
			_ = json.Unmarshal([]byte(raw), &got)
		}
		filled := got.Active == 0
		for _, it := range items {
			if strings.TrimSpace(got.Values[it]) == "" {
				filled = false
			}
		}
		if filled || time.Since(start) >= wait || ctx.Err() != nil {
			break
		}
		cgp.SleepCtx(ctx, 250*time.Millisecond)
	}
	out := make(map[string]string, len(items))
	var named []string
	for _, it := range items {
		out[it] = got.Values[it]
		if strings.TrimSpace(out[it]) != "" {
			named = append(named, it)
		}
	}
	// Item names only, never values.
	lvlog("derive: %d of %d read %v after %dms (in flight %d)", len(named), len(items), named, time.Since(start).Milliseconds(), got.Active)
	return out
}

// GetBytes fetches binary bytes (e.g. image/PDF document) inside the authenticated session.
func (s *liveBrowserSession) GetBytes(caller context.Context, rawURL string) ([]byte, string, error) {
	ctx, done := s.op(caller, opBytesTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, "", err
	}
	defer s.unlock()
	targetURL := s.abs(rawURL)
	var res struct {
		B64         string `json:"b64"`
		ContentType string `json:"contentType"`
		Err         string `json:"err"`
	}
	js := fmt.Sprintf(`(async function(){
		try {
			var resp = await fetch(%q, {credentials: 'include'});
			if (!resp.ok) { return {err: 'HTTP ' + resp.status + ' ' + resp.statusText}; }
			var ct = resp.headers.get('content-type') || '';
			var blob = await resp.blob();
			return new Promise(function(resolve){
				var reader = new FileReader();
				reader.onloadend = function(){
					var dataUrl = reader.result || '';
					var parts = dataUrl.split(',');
					var b64 = parts.length > 1 ? parts[1] : '';
					resolve({b64: b64, contentType: ct});
				};
				reader.readAsDataURL(blob);
			});
		} catch(e) {
			return {err: String(e)};
		}
	})()`, targetURL)

	if err := chromedp.Run(ctx, chromex.Evaluate(js, &res, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	})); err != nil {
		return nil, "", fmt.Errorf("evaluate GetBytes: %w", err)
	}
	if res.Err != "" {
		return nil, "", fmt.Errorf("GetBytes error: %s", res.Err)
	}
	data, err := base64.StdEncoding.DecodeString(res.B64)
	if err != nil {
		return nil, "", fmt.Errorf("decode GetBytes b64: %w", err)
	}
	return data, res.ContentType, nil
}

// ReadButtons reads the clickable buttons and anchors on a modal dialog (port of transport.read_buttons).
func (s *liveBrowserSession) ReadButtons(caller context.Context, rawURL string) ([]cgp.Button, error) {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	var res []struct {
		Label   string `json:"label"`
		OnClick string `json:"onclick"`
	}
	js := `(function(){
		var out = [];
		var btns = document.querySelectorAll('button, input[type=button], input[type=submit], a.t-Button');
		btns.forEach(function(b){
			var lbl = (b.innerText || b.value || '').trim();
			var oc = b.getAttribute('onclick') || '';
			if(lbl) { out.push({label: lbl, onclick: oc}); }
		});
		return out;
	})()`
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &res)); err != nil {
		return nil, err
	}
	out := make([]cgp.Button, len(res))
	for i, r := range res {
		out[i] = cgp.Button{Label: r.Label, OnClick: r.OnClick}
	}
	return out, nil
}

// Upload attaches a file and commits it on ONE continuous DOM — port of transport.upload.
//
// Sequence (matches CGP's document widget): temp-attach multipart → page's own
// Dynamic Action fires the commit → optional apex.submit({request:'Upload'}) fallback.
// Dialog URLs come from the hub parser, never built by hand.
//
// Decision vs Python's route.fulfill relay: Go keeps Fetch ContinueRequest so the
// browser's own network identity drives both hops (Wave 0: in-page submit, no
// abort-and-resend / separate TLS client). The page JS still sees real responses and
// fires the commit DA the same way; we only fall back to an explicit Upload submit
// when the DA does not produce a second accept within the settle window.
func (s *liveBrowserSession) Upload(caller context.Context, dialogURL string, spec cgp.UploadSpec) (cgp.SubmitResult, error) {
	s.mu.Lock()
	readOnly := s.readOnly
	s.mu.Unlock()
	if readOnly {
		return cgp.SubmitResult{}, errors.New("CDC walk is read-only")
	}
	ctx, done := s.op(caller, opUploadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return cgp.SubmitResult{}, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, dialogURL); err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("navigate to document dialog: %w", err)
	}

	// 1. Temp file with CGP-safe name (one DOM — file input cannot survive a reload)
	safeName := cgp.CGPSafeFilename(spec.Filename, spec.PageID)
	tmpDir, err := os.MkdirTemp("", "kyc_doc_*")
	if err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("create temp doc dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	tmpPath := filepath.Join(tmpDir, safeName)
	if err := os.WriteFile(tmpPath, spec.FileBytes, 0600); err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("write temp doc file: %w", err)
	}

	// 2. Arm interceptor — allow temp-attach and DA commit (any p_request)
	s.mu.Lock()
	s.gen++
	s.body = ""
	s.redirectURL = ""
	s.haveBody = false
	s.acceptCount = 0
	s.acceptSeen = map[string]struct{}{}
	s.acceptID = ""
	s.targetRequest = ""
	s.interceptArmed = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.interceptArmed = false
		s.targetRequest = ""
		s.mu.Unlock()
	}()

	// 3. Temp-attach via the file input (fires change → multipart accept)
	fileSelector := fmt.Sprintf(`input[type="file"], #P%s_FILE_NAME, [id$="_FILE_NAME"]`, spec.PageID)
	var setOk bool
	err = chromedp.Run(ctx,
		chromedp.SetUploadFiles(fileSelector, []string{tmpPath}, chromedp.ByQuery),
		chromex.Evaluate(`(function(){
			var inp = document.querySelector('input[type="file"]');
			if(inp){
				inp.dispatchEvent(new Event('input', {bubbles: true}));
				inp.dispatchEvent(new Event('change', {bubbles: true}));
				return true;
			}
			return false;
		})()`, &setOk),
	)
	if err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("set upload file on page %s: %w", spec.PageID, err)
	}

	// 4. Wait for phase-1 accept (temp attach), then phase-2 (DA commit)
	if !s.awaitAcceptCount(ctx, 1, 20*time.Second) {
		return cgp.SubmitResult{}, fmt.Errorf("browser did not emit an upload request for %q on page %s (file-input selector may be wrong)", safeName, spec.PageID)
	}
	// CDC's answer to the attach (2026-10-30: a CNIC back PDF got a 482-byte
	// answer, then no commit; the answer was not logged). Digits masked.
	s.mu.Lock()
	attach := s.body
	s.mu.Unlock()
	lvlog("document upload attach answer page=%s: %s", spec.PageID, maskAnswer(truncateRunes(attach, 600)))
	if !s.awaitAcceptCount(ctx, 2, 3*time.Second) {
		// DA did not auto-commit — same fallback as Python: apex.submit Upload /
		// click the dialog's Save Document button (read off the live page, not a hand-built URL).
		var clickRes string
		_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){
			var b = [...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].find(x=>{
				var t = (x.innerText || x.value || '').trim().toLowerCase();
				return t === 'save document' || t === 'upload' || t === 'save' || t === 'submit';
			});
			if(b){ b.click(); return 'clicked'; }
			try{ if(window.apex) { apex.submit({request:'Upload',validate:true}); return 'apex.submit'; } }catch(e){}
			return 'none';
		})()`, &clickRes))
		lvlog("document upload commit fallback: %s", clickRes)
		if !s.awaitAcceptCount(ctx, 2, 20*time.Second) {
			// What the dialog shows now: CDC's error messages (2026-10-30: a PDF on
			// page 69 got "Invalid file type. Supported file types image/png,
			// image/jpeg.") and whether APEX's "Processing" indicator is still up.
			// "Processing" is not a refusal: a 449 KB PNG was still being processed
			// after 20 s and was wrongly reported as rejected. While it shows, wait
			// up to 60 s more for the commit.
			read := func() (msgs []string, processing bool, accept string) {
				var shown struct {
					Messages   []string `json:"messages"`
					Processing bool     `json:"processing"`
					Accept     string   `json:"accept"`
				}
				_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){
					var vis=function(e){return e.offsetParent!==null};
					var txt=function(e){return (e.innerText||'').replace(/\s+/g,' ').trim().slice(0,200)};
					var err='#APEX_ERROR_MESSAGE,.t-Form-error,.a-Form-error,.apex-page-error,.a-Notification--error,.t-Alert--danger,.t-Alert--warning,.htmldbStdErr';
					var m=[].slice.call(document.querySelectorAll(err)).filter(vis).map(txt).filter(function(t){return t&&!/^processing\.?$/i.test(t)});
					var busy=[].slice.call(document.querySelectorAll('.u-Processing,[role=alert],.a-Notification,.t-Alert')).filter(vis).some(function(e){return /^processing\.?$/i.test(txt(e))});
					var inp=document.querySelector('input[type="file"]');
					var seen={};m=m.filter(function(t){if(seen[t])return false;seen[t]=1;return true});
					return {messages:m.slice(0,6),processing:busy,accept:inp?(inp.getAttribute('accept')||''):''};
				})()`, &shown))
				return shown.Messages, shown.Processing, shown.Accept
			}
			msgs, processing, accept := read()
			if len(msgs) == 0 && processing {
				// 2026-10-30 live (pages 67, 69, 70): CDC's answer to the attach closes
				// and reopens its upload dialog; opened here as a page, not inside the
				// hub, the dialog cannot close, so "Processing" stays up for good while
				// CDC's list already shows the file. Waiting 60 s more found nothing
				// each time (three documents, five minutes). CDC's list decides, now.
				return cgp.SubmitResult{}, fmt.Errorf("%w on page %s: CDC still shows \"Processing\" (dialog accepts %q)", errUploadUnconfirmed, spec.PageID, accept)
			}
			reason := maskAnswer(strings.Join(msgs, " | "))
			lvlog("document upload not committed page=%s: dialog messages=[%s] processing=%v accept=%q", spec.PageID, reason, processing, accept)
			if reason != "" {
				return cgp.SubmitResult{}, &cgp.StepError{Page: spec.PageID, Request: "upload", Message: "CDC did not accept the file: " + reason}
			}
			return cgp.SubmitResult{}, fmt.Errorf("the upload commit for %q on page %s never fired (neither the file item's Dynamic Action nor an explicit Upload submit produced a second request); processing=%v, dialog accepts %q", safeName, spec.PageID, processing, accept)
		}
	}

	s.mu.Lock()
	body := s.body
	accepts := s.acceptCount
	s.mu.Unlock()
	lvlog("document upload outcome page=%s accepts=%d bodyLen=%d", spec.PageID, accepts, len(body))

	if body == "" {
		var finalURL string
		_ = chromedp.Run(ctx, chromedp.Location(&finalURL))
		if finalURL != "" && !strings.Contains(strings.ToLower(finalURL), "/login") {
			return cgp.SubmitResult{
				OK: true, Redirect: finalURL, NextQuery: queryOf(finalURL),
				SuccessMessage: cgp.DecodeRedirectParam(finalURL, "success_msg"),
			}, nil
		}
		return cgp.SubmitResult{}, fmt.Errorf("no response captured for document upload on page %s", spec.PageID)
	}

	resp, err := cgp.ParseResponse(body)
	if err != nil {
		return cgp.SubmitResult{}, err
	}
	out := cgp.SubmitResult{
		OK: resp.OK, Raw: resp.Raw, Redirect: resp.RedirectURL,
		SuccessMessage: resp.SuccessMessage, Errors: resp.Errors,
		NextQuery: queryOf(resp.RedirectURL),
	}
	if !resp.OK {
		return out, cgp.NewValidationError(spec.PageID, "Upload", resp.Errors)
	}
	return out, nil
}

// awaitAcceptCount waits until at least n distinct wwv_flow.accept responses were captured.
func (s *liveBrowserSession) awaitAcceptCount(ctx context.Context, n int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		c := s.acceptCount
		s.mu.Unlock()
		if c >= n {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
	s.mu.Lock()
	c := s.acceptCount
	s.mu.Unlock()
	return c >= n
}

// awaitOutcome waits up to timeout for a captured accept body, returning it as soon
// as it lands. With none, it reports where the tab now is so the caller can tell a
// real redirect from "CDC never answered".
func (s *liveBrowserSession) awaitOutcome(ctx context.Context, timeout time.Duration, before string) (body, finalURL string) {
	deadline := time.Now().Add(timeout)
	var lastLoc time.Time
	for time.Now().Before(deadline) {
		s.mu.Lock()
		b, have, answered := s.body, s.haveBody, s.statusCode != 0
		s.mu.Unlock()
		if have && b != "" {
			return b, ""
		}
		// CDC answered the XHR submit and the page followed its redirectURL itself
		// (signup 63 -> 65 -> 66): the navigation discards the XHR's body before it
		// can be read, so the landed URL IS the outcome. Without this every signup
		// step waited out the whole timeout (30 s) before looking.
		if answered && before != "" && time.Since(lastLoc) >= 250*time.Millisecond {
			lastLoc = time.Now()
			var loc string
			lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = chromedp.Run(lctx, chromedp.Location(&loc))
			cancel()
			if loc != "" && !sameDocument(loc, before) && !strings.Contains(loc, "wwv_flow.accept") {
				return "", loc
			}
		}
		select {
		case <-ctx.Done():
			return "", ""
		case <-time.After(100 * time.Millisecond):
		}
	}
	_ = chromedp.Run(ctx, chromedp.Location(&finalURL))
	return "", finalURL
}

// readConfirmText reads the landed page's APEX notification banners plus its body
// text — the place CDC renders "OTP has been sent" / "… Verified Successfully".
func (s *liveBrowserSession) readConfirmText(ctx context.Context) string {
	var msg string
	_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){try{
		var sel='.a-Notification,.t-Alert,#t_Alert_Notification,.apex-page-success,.t-Body-alert,.u-success,.a-Notification-item';
		var t=[];document.querySelectorAll(sel).forEach(function(e){var s=(e.innerText||'').trim();if(s)t.push(s);});
		var body=document.body?document.body.innerText:'';
		return (t.join(' | ')+' || '+body).slice(0,4000);
	}catch(e){return ''}})()`, &msg))
	return msg
}

// confirmOnPage polls the landed page for the expected success text. This is the
// robust backstop for CDC's redirect race: its wwv_flow.accept 302 SOMETIMES omits
// success_msg from the Location (observed live on EMAIL_OTP/SMS_OTP), in which case
// the URL alone can't confirm the send even though CDC rendered the banner on the
// page. The expected strings ("OTP has been sent", "… Verified Successfully") never
// appear as static page copy, so a match here is a reliable positive signal.
func (s *liveBrowserSession) confirmOnPage(ctx context.Context, expect string, timeout time.Duration) bool {
	if expect == "" {
		return false
	}
	// Replay mode: the tab did not move; the page CDC redirected to was fetched.
	s.mu.Lock()
	landed := s.landedText
	s.mu.Unlock()
	if landed != "" {
		return strings.Contains(html.UnescapeString(landed), expect)
	}
	deadline := time.Now().Add(timeout)
	for {
		if strings.Contains(s.readConfirmText(ctx), expect) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		cgp.SleepCtx(ctx, 300*time.Millisecond)
	}
}

// queryOf parses a redirect URL's query into a map (for NextQuery carry-forward).
func queryOf(rawURL string) map[string]string {
	if rawURL == "" {
		return nil
	}
	i := strings.IndexByte(rawURL, '?')
	if i < 0 {
		return nil
	}
	out := map[string]string{}
	for _, kv := range strings.Split(rawURL[i+1:], "&") {
		if eq := strings.IndexByte(kv, '='); eq >= 0 {
			out[kv[:eq]] = kv[eq+1:]
		}
	}
	return out
}

// fillJS wraps a pairs array into a call of the given fill function body.
func fillJS(fn string, pairs [][2]string) string {
	b, _ := json.Marshal(pairs)
	return "(" + fn + ")(" + string(b) + ")"
}

// ReadCurrentPageSchema inspects the held render without navigating. In
// particular, reloading signup page 66 can resend OTP and invalidate the user's
// codes; inspection must not turn a read into a second dispatch.
func (s *liveBrowserSession) ReadCurrentPageSchema(caller context.Context, prefix string) ([]cgp.PageSchemaItem, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	// The 2026-10-23 live inspection saw page-65 success before page-66
	// inputs appeared. Wait for the expected render without reloading/resending.
	deadline := time.Now().Add(15 * time.Second)
	for {
		var raw json.RawMessage
		if err := chromedp.Run(ctx, chromex.Evaluate(fmt.Sprintf(`(%s)(%q)`, schemaJS, prefix), &raw)); err == nil {
			items, e := parsePageSchemaJSON(raw)
			if e == nil && len(items) > 0 {
				return items, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, errors.New("expected current page schema did not appear")
		}
		cgp.SleepCtx(ctx, 100*time.Millisecond)
	}

}

// ReadConsentText reads the portal's rendered text, never input values or scripts.
// Registration uses the held page: navigating page 66 could dispatch new codes.
func (s *liveBrowserSession) ReadConsentText(caller context.Context, url, prefix string) (string, error) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if e := s.lock(ctx); e != nil {
		return "", e
	}
	defer s.unlock()
	// Get may fetch without rendering. Consent requires the actual dialog DOM.
	if url != "" {
		if e := s.navigate(ctx, url); e != nil {
			return "", e
		}
	}
	var text string
	// The page's message banner is left out: page 66 shows "OTPs have been sent…"
	// after a resend and not later, so hashing it made the same agreement look
	// changed between the read and Register (2026-10-27, register failed in 14 ms).
	script := fmt.Sprintf(`(()=>{if(!Array.from(document.querySelectorAll('[id]')).some(e=>e.id.startsWith(%q)))return '';const root=document.body.cloneNode(true);root.querySelectorAll('script,style,input,textarea,select,nav,header,footer,#APEX_SUCCESS_MESSAGE,#APEX_ERROR_MESSAGE,#t_Alert_Success,#t_Alert_Notification,.t-Body-alert,.a-Notification').forEach(e=>e.remove());return (root.innerText||root.textContent||'').replace(/\s+/g,' ').trim().slice(0,64001)})()`, prefix)
	e := chromedp.Run(ctx, chromex.Evaluate(script, &text))
	return text, e
}

// answerMask hides personal data in CDC's words before they are logged: digits
// (CNIC, mobile, codes) and email addresses. Field values are never read.
var answerMask = regexp.MustCompile(`\d{4,}|[^\s@"]+@[^\s@"]+`)

func maskAnswer(s string) string { return answerMask.ReplaceAllString(s, "#") }

// logCDCAnswer records where CDC sent the browser and, when the submit failed or
// CDC kept it on the same page and step, CDC's own on-page messages (the error
// banner, field errors). It only reads the page.
func (s *liveBrowserSession) logCDCAnswer(caller context.Context, spec cgp.SubmitSpec, res cgp.SubmitResult, err error) {
	to, step := cgpShortURL(res.Redirect), ""
	for k, v := range res.NextQuery {
		if strings.HasSuffix(k, "_current_step") {
			step = v
		}
	}
	fromStep := ""
	for k, v := range queryOf(spec.URL) {
		if strings.HasSuffix(k, "_current_step") {
			fromStep = v
		}
	}
	stayed := to == "" || to == cgpShortURL(spec.URL) && step == fromStep
	var msgs []string
	if err != nil || stayed {
		if ctx, done := s.op(caller, opReadTimeout); ctx != nil {
			if s.lock(ctx) == nil {
				_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('#APEX_ERROR_MESSAGE,#APEX_SUCCESS_MESSAGE,.a-Notification-item,.t-Alert-body,.t-Form-error,.a-Form-error,.apex-page-error')).map(e=>(e.innerText||'').replace(/\s+/g,' ').trim()).filter(Boolean).slice(0,8)`, &msgs))
				s.unlock()
			}
			done()
		}
		for i := range msgs {
			msgs[i] = maskAnswer(msgs[i])
		}
	}
	errText := ""
	if err != nil {
		errText = maskAnswer(err.Error())
	}
	errs := make([]string, 0, len(res.Errors))
	for _, e := range res.Errors {
		errs = append(errs, maskAnswer(e))
	}
	lvlog("cdc answer page=%s request=%s moved=%v to=%s step=%s success=%q errors=%q page_messages=%q err=%q",
		spec.PageID, spec.Request, !stayed, to, step, maskAnswer(res.SuccessMessage), errs, msgs, errText)
}

// errUploadUnconfirmed: the upload's commit was not seen in the dialog, and
// no refusal either. The caller reads CDC's document list (runner.documents).
var errUploadUnconfirmed = errors.New("upload not confirmed in CDC's dialog")

// truncateRunes keeps the first n runes of s.
func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// emptyRequest: an APEX page submit with no request name, as a Dynamic Action's
// "Submit Page" sends it (p_request empty or absent).
func emptyRequest(postData string) bool {
	return !strings.Contains(postData, "p_request=") || reEmptyRequest.MatchString(postData)
}

var reEmptyRequest = regexp.MustCompile(`(^|&)p_request=(&|$)`)

// changeOnly sets spec's FireChangeFor items as typing does, lets the page submit
// CDC's own change handler makes go through (cdcOwnSubmit) and waits, up to 20 s,
// for the page it lands on. Nothing is pressed and nothing else may submit
// (cgp.SubmitSpec.ChangeOnly). OK is false when CDC did not submit the page.
func (s *liveBrowserSession) changeOnly(caller context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	ctx, done := s.op(caller, opSubmitTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return cgp.SubmitResult{}, err
	}
	defer s.unlock()
	if !spec.SkipNavigate {
		if err := s.navigate(ctx, spec.URL); err != nil {
			return cgp.SubmitResult{}, err
		}
	}
	var fire [][2]string
	for _, n := range spec.FireChangeFor {
		if v, ok := spec.Items[n]; ok {
			fire = append(fire, [2]string{n, v})
		}
	}
	if len(fire) == 0 {
		return cgp.SubmitResult{}, errors.New("change-only step without an item to change")
	}
	_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){window.__cgpBeforeChange=1})()`, nil))
	s.mu.Lock()
	s.cdcOwnSubmit = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cdcOwnSubmit = false
		s.mu.Unlock()
	}()
	var missing []string
	if err := chromedp.Run(ctx, chromex.Evaluate(fillJS(fillLiveFn, fire), &missing)); err != nil {
		return cgp.SubmitResult{}, fmt.Errorf("change-only fill page %s: %w", spec.PageID, err)
	}
	start, landed := time.Now(), false
	for time.Since(start) < 20*time.Second && ctx.Err() == nil {
		var st string
		if chromedp.Run(ctx, chromex.Evaluate(`(function(){return (window.__cgpBeforeChange?'same':'new')+'|'+document.readyState+'|'+(window.apex&&apex.item?'apex':'')})()`, &st)) == nil && strings.HasPrefix(st, "new|complete|apex") {
			landed = true
			break
		}
		cgp.SleepCtx(ctx, 250*time.Millisecond)
	}
	if landed {
		_ = cgp.WaitAPEXReady(ctx, 15*time.Second)
	}
	lvlog("change-only %v on page %s: missing=%v, CDC's page submit landed=%v after %dms", keysOf(fire), spec.PageID, missing, landed, time.Since(start).Milliseconds())
	return cgp.SubmitResult{OK: landed}, nil
}
