// Package heartbeat is the nightly walk's dead-man's switch (KYC overhaul 5.3,
// owner 2026-11-27): it tells an outside watchdog (Healthchecks.io, or any service
// with the same three addresses) that the 04:00 walk started, finished, or failed.
// Silence is what the watchdog alerts on: a worker that crashed or never claimed the
// day sends nothing, and the watchdog emails the owner after its grace time.
//
// The address is KYC_WALK_HEARTBEAT_URL (docs/SECRETS.md): never in git, never
// logged (it is the check's secret). Unset, every call does nothing.
//
//	<url>/start  the day's walk was claimed (each try, a portal-down retry included)
//	<url>        the walk completed (the night's masked report as the body)
//	<url>/fail   the walk ended in error, CDC's portal stayed down after the last
//	             retry, a retried account used up its tries, or a retry crashed
//	<url>/log    a retried account's outcome that changes nothing yet (Gate 6b):
//	             tried again later, or its try moved by a portal outage
//
// The exact sequence (pinned by steps.TestWalkHeartbeatRetrySequence):
//
//	04:00 claim                 /start
//	  every account walked      success "walk COMPLETED"
//	  some skipped, tries booked success "walk COMPLETED" naming them; each try
//	                            reports on its own below (a later /fail turns the
//	                            check red, so nothing is masked)
//	  portal down, retry booked nothing; the retry's claim sends /start again
//	  portal down, last retry   /fail "walk PORTAL_DOWN"
//	  error / tries used up     /fail
//	a skipped account's try     no /start (its try can be 8 hours on, past the grace)
//	  walked                    success "walk RETRY_COMPLETED"
//	  skipped again, try booked /log "walk RETRY_REBOOKED"
//	  portal down               /log "walk RETRY_PORTAL_DOWN" (the try moved, not counted)
//	  the try crashed           /fail "walk RETRY_ERROR"
//	  tries used up             /fail "walk PARTIAL_ERROR"
//
// Every ping is a POST. The success, /fail and /log bodies are the night's
// report (steps.walkSummary): status, duration, map, one line per account
// (label, stage, status, pages, hub_forward, proof_item_missing, changes), the
// response checks by verdict, the page audit, skipped accounts and their next
// try; counts and masked words only, at most 64 kB. /start has no body.
//
// Grace on the watchdog: 6 hours (DEPLOY_SINGAPORE.md, Gate 6b). The walk's budget
// is 170 minutes (steps.WalkBudget) and a portal-down retry that lands in DeepSeek's
// 06:00-09:00 PKT peak is moved to 09:00, so the last /start can be at 09:00 and
// its walk end near 12:00: within 6 hours of it. Silence after 10:00 PKT (04:00 + 6
// hours) with no /start means the walk never ran.
package heartbeat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Client pings one check.
type Client struct {
	url  string
	http *http.Client
	logf func(string, ...any)
}

// MaxBody caps a ping's body: 64 kB (owner, 2026-11-28), under the 100 kB of a
// body Healthchecks.io keeps and shows in the Events tab. The walk's report is
// built to fit (steps.WalkReportMax); this cut is the backstop, at a rune edge.
const MaxBody = 64_000

// New is a client for base (https only, or a loopback http address for tests).
// It refuses anything else so a typo cannot send the walk's summary elsewhere.
func New(base string) (*Client, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, errors.New("heartbeat: KYC_WALK_HEARTBEAT_URL is not a URL")
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("heartbeat: KYC_WALK_HEARTBEAT_URL must be https")
	}
	return &Client{url: base, http: &http.Client{Timeout: 10 * time.Second}, logf: log.Printf}, nil
}

// FromEnv is New(KYC_WALK_HEARTBEAT_URL); nil (and a log line, never the URL) when
// unset or refused.
func FromEnv() *Client {
	c, err := New(os.Getenv("KYC_WALK_HEARTBEAT_URL"))
	if err != nil {
		log.Printf("[heartbeat] not configured: %v", err)
		return nil
	}
	return c
}

func (c *Client) Start(ctx context.Context)                { c.ping(ctx, "/start", "") }
func (c *Client) Success(ctx context.Context, body string) { c.ping(ctx, "", body) }
func (c *Client) Fail(ctx context.Context, body string)    { c.ping(ctx, "/fail", body) }
func (c *Client) Log(ctx context.Context, body string)     { c.ping(ctx, "/log", body) }

// ping sends one POST, tried twice; a failure is logged and never stops the walk.
func (c *Client) ping(ctx context.Context, suffix, body string) {
	if c == nil {
		return
	}
	if len(body) > MaxBody {
		cut := MaxBody
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = body[:cut]
	}
	var last error
	for try := 0; try < 2; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+suffix, bytes.NewBufferString(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		req.Header.Set("User-Agent", "pypsx-kyc-worker")
		res, err := c.http.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode < 300 {
				return
			}
			err = fmt.Errorf("status %d", res.StatusCode)
		}
		last = err
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	c.logf("[heartbeat] %s ping not delivered: %v", map[string]string{"": "success", "/start": "start", "/fail": "fail", "/log": "log"}[suffix], redact(last, c.url))
}

// redact keeps the check's address out of a logged error.
func redact(err error, secret string) string {
	if err == nil {
		return ""
	}
	return strings.ReplaceAll(err.Error(), secret, "<KYC_WALK_HEARTBEAT_URL>")
}
