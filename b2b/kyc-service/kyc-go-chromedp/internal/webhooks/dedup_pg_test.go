package webhooks

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// pgOneTenant is the Postgres store as one partner's emitter sees it (the test database is
// shared, so other tests' partners are left alone), with the seen rows lost: every tick
// queues the same transitions again, as a second emitter or a lost write would.
type pgOneTenant struct {
	*store.Postgres
	tenant string
}

func (p pgOneTenant) ActiveWebhookEndpoints(ctx context.Context) ([]store.WebhookEndpoint, error) {
	all, err := p.Postgres.ActiveWebhookEndpoints(ctx)
	var out []store.WebhookEndpoint
	for _, ep := range all {
		if ep.Tenant == p.tenant {
			out = append(out, ep)
		}
	}
	return out, err
}

func (pgOneTenant) MarkWebhookSeen(context.Context, string, string, store.WebhookSeen) error { return nil }

// On Postgres the second copy of a transition meets the unique index kyc_webhook_events_dedup
// (migration 0031). The insert is ON CONFLICT DO NOTHING, so it is no error: the emitter's tick
// goes on, nothing is queued twice, and the status scan (its own loop in kyc-worker, not this
// one) never sees it (pre-deploy check, owner 2026-12-05).
func TestEmitterOnPostgresTakesTheUniqueViolationSilently(t *testing.T) {
	dsn := os.Getenv("KYC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("KYC_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	tenant := "whpg-" + store.NewID()[:10]
	if err := pg.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: tenant, URL: "https://hooks.example.com/k", SecretSealed: []byte("sealed"), Active: true, Since: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	app, err := pg.CreateApplication(ctx, store.Application{Tenant: tenant, CNIC: "42101" + "00000" + "991", Status: "COMPLETED", BrokerCode: "00208"})
	if err != nil {
		t.Fatal(err)
	}
	view := pgOneTenant{pg, tenant}
	one, two := &Emitter{Store: view}, &Emitter{Store: view}
	for i := 0; i < 3; i++ {
		for _, e := range []*Emitter{one, two} {
			if _, err := e.Tick(ctx); err != nil {
				t.Fatalf("tick %d: the unique violation reached the emitter: %v", i, err)
			}
		}
	}
	evs, _, err := pg.WebhookDeliveries(ctx, tenant, 50)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, ev := range evs {
		count[ev.Event]++
	}
	if len(evs) != 2 || count[EventCreated] != 1 || count[EventApproved] != 1 {
		t.Fatalf("events for %s: %v", app.ID, count)
	}
	// The insert itself, with a new event id and the same key.
	if err := pg.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: NewEventID(), Tenant: tenant, Event: EventApproved, ApplicationID: app.ID,
		Payload: []byte(`{}`), DedupKey: DedupKey(EventApproved, app.ID, 0)}); err != nil {
		t.Fatalf("a repeated dedup key: %v", err)
	}
}
