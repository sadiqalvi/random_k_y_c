package webhooks

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Sealer opens and seals the signing secret (vault.BlobSealer with KYC_VAULT_KEY).
type Sealer interface {
	Seal(ctx context.Context, aad, plain []byte) ([]byte, error)
	Open(ctx context.Context, aad, sealed []byte) ([]byte, error)
}

// Apps is what the emitter reads of the applications (store.Store has both).
type Apps interface {
	ListApplications(ctx context.Context, tenant string, f store.ApplicationFilter) ([]store.Application, int, error)
}

// States is the canonical state, when the store keeps it (the #510 stages are only there).
type States interface {
	GetApplicationState(ctx context.Context, tenant, appID string) (store.ApplicationState, error)
}

// Category is what an application's status and stage mean to a partner, as one of the
// events, "" for "in progress". stage is the canonical stage when known, else the
// dashboard's stage key.
func Category(a store.Application, canonicalStage string) (category string, actionRequired bool) {
	switch canonicalStage {
	case "pending_at_other_broker", "broker_connect", "submission_failed":
		actionRequired = true
	}
	if strings.HasPrefix(a.CurrentPage, "submission:action_required:") {
		actionRequired = true
	}
	switch {
	case a.Status == "COMPLETED" || canonicalStage == "approved" || canonicalStage == "account_opened":
		return EventApproved, actionRequired
	case a.Status == "REJECTED" || canonicalStage == "rejected":
		return EventRejected, actionRequired
	case canonicalStage == "needs_correction":
		return EventNeedsCorrection, actionRequired
	case a.Status == "SUBMITTED" || canonicalStage == "submitted" || canonicalStage == "under_review" || canonicalStage == "waiting_for_cdc_update":
		return EventSubmitted, actionRequired
	}
	return "", actionRequired
}

// DedupKey is an event's key in Postgres (migration 0031, unique per tenant): created,
// approved and rejected happen once in an application's life, so their key is the event and
// the application; submitted, needs_correction and action_required can come again (a return
// for correction, then a new submission), so theirs adds the transition's number. A second
// emitter, or a kyc_webhook_seen write that was lost, makes the same key: nothing is queued
// twice, however often CDC's status is read (every 30 minutes, KYC_STATUS_SCAN_TICK).
func DedupKey(event, app string, seq int) string {
	switch event {
	case EventCreated, EventApproved, EventRejected, EventLinked:
		return event + "|" + app
	}
	return event + "|" + app + "|" + strconv.Itoa(seq)
}

// PublicStage is the stage a payload names: the canonical stage, else "in_progress".
func PublicStage(canonicalStage string) string {
	if canonicalStage == "" {
		return "in_progress"
	}
	return canonicalStage
}

// PublicStatus is the application's status in the masked view's words
// (store.Application.ReviewStatus). It was the stored status in lower case, so a
// kyc.application.needs_correction event said "status":"submitted" (b4931fa1,
// 2026-12-09, read by test3); now the body agrees with its event.
func PublicStatus(a store.Application) string { return a.ReviewStatus() }

// Emitter queues an event for each change of each application of a partner with an active
// webhook.
type Emitter struct {
	Store interface {
		store.Webhooks
		Apps
	}
	Now func() time.Time
	// Scan is how many of a partner's newest applications are compared each tick.
	Scan int
}

func (e *Emitter) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

// Tick compares once and queues what changed. An application created before the webhook
// was set up is recorded without an event (setting up a webhook does not replay history).
func (e *Emitter) Tick(ctx context.Context) (queued int, err error) {
	eps, err := e.Store.ActiveWebhookEndpoints(ctx)
	if err != nil {
		return 0, err
	}
	scan := e.Scan
	if scan <= 0 {
		scan = 500
	}
	states, _ := e.Store.(States)
	for _, ep := range eps {
		apps, _, err := e.Store.ListApplications(ctx, ep.Tenant, store.ApplicationFilter{Limit: scan})
		if err != nil {
			return queued, err
		}
		seen, err := e.Store.WebhookSeenFor(ctx, ep.Tenant)
		if err != nil {
			return queued, err
		}
		for _, a := range apps {
			stage := ""
			if states != nil {
				if st, err := states.GetApplicationState(ctx, a.Tenant, a.ID); err == nil {
					stage = st.CurrentStage
				}
			}
			cat, action := Category(a, stage)
			prev, had := seen[a.ID]
			cur := store.WebhookSeen{Status: PublicStatus(a), Stage: cat, ActionRequired: action, Seq: prev.Seq}
			var events []string
			switch {
			case !had && a.CreatedAt.Before(ep.Since):
				// history: recorded, not sent
			case !had:
				events = append(events, EventCreated)
				if cat != "" {
					events = append(events, cat)
				}
				if action {
					events = append(events, EventActionRequired)
				}
			default:
				if cat != "" && cat != prev.Stage {
					events = append(events, cat)
				}
				if action && !prev.ActionRequired {
					events = append(events, EventActionRequired)
				}
			}
			if had && prev == cur {
				continue
			}
			if len(events) > 0 {
				cur.Seq = prev.Seq + 1
			}
			for _, ev := range events {
				id := NewEventID()
				p := Payload{EventID: id, Event: ev, ApplicationID: a.ID, Status: cur.Status, Stage: PublicStage(stage), Timestamp: e.now().Format(time.RFC3339)}
				if err := e.Store.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: id, Tenant: ep.Tenant, Event: ev, ApplicationID: a.ID, Payload: Body(p), NextAttemptAt: e.now(),
					DedupKey: DedupKey(ev, a.ID, cur.Seq)}); err != nil {
					return queued, err
				}
				queued++
			}
			if err := e.Store.MarkWebhookSeen(ctx, ep.Tenant, a.ID, cur); err != nil {
				return queued, err
			}
		}
	}
	return queued, nil
}

// Deliverer posts due events.
type Deliverer struct {
	Store  store.Webhooks
	Sealer Sealer
	Client *http.Client
	Now    func() time.Time
	// AllowPrivate: the dev toggle (DevAllowPrivate), for the address rule at delivery.
	AllowPrivate bool
}

func (d *Deliverer) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

// Tick delivers up to limit due events; it returns how many it tried.
func (d *Deliverer) Tick(ctx context.Context, limit int) (int, error) {
	evs, err := d.Store.ClaimWebhookEvents(ctx, d.now(), limit, 2*time.Minute)
	if err != nil {
		return 0, err
	}
	for _, ev := range evs {
		d.deliver(ctx, ev)
	}
	return len(evs), nil
}

func (d *Deliverer) deliver(ctx context.Context, ev store.WebhookEvent) {
	start := d.now()
	status, reason := d.post(ctx, ev)
	delivered := status >= 200 && status < 300 && reason == ""
	a := store.WebhookAttempt{EventID: ev.ID, Tenant: ev.Tenant, AttemptedAt: start, StatusCode: status, Error: reason,
		DurationMS: int(d.now().Sub(start) / time.Millisecond)}
	next, again := NextAttempt(ev.CreatedAt, start, ev.Attempts+1)
	failed := !delivered && (!again || reason == "no webhook")
	if err := d.Store.FinishWebhookAttempt(context.WithoutCancel(ctx), ev, a, delivered, failed, next); err != nil {
		log.Printf("[webhooks] event=%s could not record the attempt: %v", ev.ID, err)
	}
	// Never the URL, the body or the secret: the event id, its kind and the outcome.
	log.Printf("[webhooks] event=%s kind=%s attempt=%d status=%d delivered=%v failed=%v %s", ev.ID, ev.Event, ev.Attempts+1, status, delivered, failed, reason)
}

func (d *Deliverer) post(ctx context.Context, ev store.WebhookEvent) (int, string) {
	ep, ok, err := d.Store.WebhookEndpoint(ctx, ev.Tenant)
	if err != nil {
		return 0, "store unavailable"
	}
	if !ok || !ep.Active {
		return 0, "no webhook"
	}
	if err := CheckURL(ep.URL, d.AllowPrivate); err != nil {
		return 0, describe(err)
	}
	secret, err := d.Sealer.Open(ctx, SecretAAD(ev.Tenant), ep.SecretSealed)
	if err != nil {
		return 0, "signing secret unreadable"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(ev.Payload))
	if err != nil {
		return 0, "bad address"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pyPSX-Webhooks/1.0")
	req.Header.Set(EventHeader, ev.Event)
	req.Header.Set(IDHeader, ev.ID)
	req.Header.Set(SignatureHeader, Sign(string(secret), d.now(), ev.Payload))
	client := d.Client
	if client == nil {
		client = Client(d.AllowPrivate)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, describe(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, statusText(resp.StatusCode)
	}
	return resp.StatusCode, ""
}

// Run is kyc-worker's loop: the emitter every scanEvery, deliveries every second, until ctx ends.
func Run(ctx context.Context, e *Emitter, d *Deliverer, scanEvery time.Duration) {
	if scanEvery <= 0 {
		scanEvery = 15 * time.Second
	}
	log.Printf("[webhooks] running: changes every %s, deliveries every 1s, retries for %s", scanEvery, MaxAge)
	scan := time.NewTicker(scanEvery)
	send := time.NewTicker(time.Second)
	defer scan.Stop()
	defer send.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-scan.C:
			if n, err := e.Tick(ctx); err != nil {
				log.Printf("[webhooks] scan: %v", err)
			} else if n > 0 {
				log.Printf("[webhooks] queued %d event(s)", n)
			}
		case <-send.C:
			for {
				n, err := d.Tick(ctx, 20)
				if err != nil {
					log.Printf("[webhooks] deliver: %v", err)
				}
				if n < 20 {
					break
				}
			}
		}
	}
}
