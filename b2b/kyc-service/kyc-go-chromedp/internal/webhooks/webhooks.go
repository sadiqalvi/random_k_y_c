// Package webhooks tells a partner's server when one of its KYC applications moves (Stage 3,
// 2026-12-04; HOSTED_ROADMAP.md Step 6.2, owner H10: webhooks before self-serve partners).
//
// kyc-worker does both halves: Emitter compares each application of a partner with a webhook
// against what the last event said and queues an event on a change; Deliverer posts queued
// events, signed, with retries for up to 24 hours. Polling (GET /journey, GET /applications/
// {id}) stays the source of truth: an event says "look again", never more.
//
// The body is the same six fields for every event (Payload), never a CNIC, a name, a phone
// number, an email or a document. Each request carries X-PyPSX-Signature: t=<unix>,v1=<hex
// HMAC-SHA256 of "<t>.<body>" with the partner's signing secret>, as Stripe signs.
package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Events. kyc.test is the dashboard's "Send test event".
const (
	EventCreated         = "kyc.application.created"
	EventSubmitted       = "kyc.application.submitted"
	EventNeedsCorrection = "kyc.application.needs_correction"
	EventApproved        = "kyc.application.approved"
	EventRejected        = "kyc.application.rejected"
	EventActionRequired  = "kyc.application.action_required"
	// EventLinked: an application made without a CNIC turned out to be an earlier one of the
	// same person (option (a), 2026-12-05); its application_id is the id the partner made,
	// which GET now answers with resolved_application_id.
	EventLinked = "kyc.application.linked"
	EventTest   = "kyc.test"
)

// Events lists every event a partner may receive.
var Events = []string{EventCreated, EventSubmitted, EventNeedsCorrection, EventApproved, EventRejected, EventActionRequired, EventLinked, EventTest}

// Payload is the whole body. Six fields only: anything else is a review finding.
type Payload struct {
	EventID       string `json:"event_id"`
	Event         string `json:"event"`
	ApplicationID string `json:"application_id"`
	Status        string `json:"status"`
	Stage         string `json:"stage"`
	Timestamp     string `json:"timestamp"` // RFC 3339, UTC
}

// SignatureHeader carries the signature; EventHeader and IDHeader repeat the body's.
const (
	SignatureHeader = "X-PyPSX-Signature"
	EventHeader     = "X-PyPSX-Event"
	IDHeader        = "X-PyPSX-Event-Id"
)

// Tolerance is how old a signed timestamp may be when a receiver checks it (Verify).
const Tolerance = 5 * time.Minute

// Sign is the header value for body at t.
func Sign(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + mac(secret, ts, body)
}

func mac(secret, ts string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts))
	h.Write([]byte("."))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// ErrSignature: the header is missing, malformed, too old or does not match.
var ErrSignature = errors.New("webhook signature does not verify")

// Verify checks a header as a partner's server should (the test terminal uses the same
// steps in JavaScript): parse t and every v1, refuse a t older than Tolerance, compare in
// constant time.
func Verify(secret, header string, body []byte, now time.Time) error {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return ErrSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > Tolerance || d < -Tolerance {
		return ErrSignature
	}
	want := mac(secret, ts, body)
	for _, s := range sigs {
		if subtle.ConstantTimeCompare([]byte(s), []byte(want)) == 1 {
			return nil
		}
	}
	return ErrSignature
}

// NewSecret is a new signing secret: whsec_ and 32 random bytes in hex.
func NewSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("secure randomness unavailable")
	}
	return "whsec_" + hex.EncodeToString(b)
}

// NewEventID is a new event id.
func NewEventID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic("secure randomness unavailable")
	}
	return "evt_" + hex.EncodeToString(b)
}

// Body is the JSON of a payload.
func Body(p Payload) []byte {
	b, _ := json.Marshal(p)
	return b
}

// MaxAge is how long an event is retried; Backoff is the wait after each failed attempt.
const MaxAge = 24 * time.Hour

var backoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 8 * time.Hour}

// NextAttempt is when an event created at created is tried again after its attempts-th
// failed attempt (1 = the first), and false when it is not tried again (24 hours).
func NextAttempt(created, failedAt time.Time, attempts int) (time.Time, bool) {
	i := attempts - 1
	if i < 0 {
		i = 0
	}
	if i >= len(backoff) {
		i = len(backoff) - 1
	}
	next := failedAt.Add(backoff[i])
	if next.Sub(created) > MaxAge {
		return time.Time{}, false
	}
	return next, true
}

// SecretAAD binds a sealed secret to its partner: a row copied to another partner does not open.
func SecretAAD(tenant string) []byte { return []byte("kyc-webhook-secret\x00" + tenant) }

// Hint is the last four characters of a secret, for the dashboard.
func Hint(secret string) string {
	if len(secret) < 4 {
		return ""
	}
	return secret[len(secret)-4:]
}

func describe(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrBlockedAddress):
		return "blocked address"
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return "timeout"
	case strings.Contains(err.Error(), "connection refused"):
		return "connection refused"
	case strings.Contains(err.Error(), "no such host"):
		return "no such host"
	case strings.Contains(err.Error(), "certificate"):
		return "TLS certificate"
	}
	return "connection failed"
}

func statusText(code int) string { return fmt.Sprintf("HTTP %d", code) }
