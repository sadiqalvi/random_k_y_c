package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

// Stage 3 (migrations 0029, 0030): the same calls on Memory and on Postgres, so the two
// stores the api and worker tests and production use answer alike. The Postgres half runs
// when KYC_TEST_DATABASE_URL is set (pgForTest), as the other Postgres tests here.

func settingsStores(t *testing.T) map[string]interface {
	PartnerSettings
	Webhooks
	CustodyRepository
} {
	out := map[string]interface {
		PartnerSettings
		Webhooks
		CustodyRepository
	}{"memory": NewMemory()}
	if p := pgOrNil(t); p != nil {
		out["postgres"] = p
	}
	return out
}

// pgOrNil is pgForTest without the skip, so the Memory half always runs.
func pgOrNil(t *testing.T) *Postgres {
	t.Helper()
	dsn := os.Getenv("KYC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Log("KYC_TEST_DATABASE_URL not set: Memory only")
		return nil
	}
	p, err := NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open + migrate: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func sameJSON(t *testing.T, got, want json.RawMessage) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("stored JSON does not parse: %v (%s)", err, got)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("stored JSON = %s, want %s", got, want)
	}
}

func TestPartnerSettingsStoresAgree(t *testing.T) {
	for name, st := range settingsStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			tenant, other := "s3-"+NewID()[:10], "s3-"+NewID()[:10]

			// Themes: a draft, then the published copy; a later draft leaves it as it was.
			if _, found, err := st.Theme(ctx, tenant, ""); err != nil || found {
				t.Fatalf("new tenant has a theme: found=%v err=%v", found, err)
			}
			draft := json.RawMessage(`{"button_fill":"#7c3aed","card_radius":16}`)
			if err := st.SaveThemeDraft(ctx, tenant, "", draft, "owner@example.com"); err != nil {
				t.Fatal(err)
			}
			if err := st.PublishTheme(ctx, tenant, "", draft, "hash1", "owner@example.com"); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveThemeDraft(ctx, tenant, "", json.RawMessage(`{"button_fill":"#000000"}`), "member@example.com"); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveThemeDraft(ctx, tenant, "TK1", json.RawMessage(`{"font":"inter"}`), "owner@example.com"); err != nil {
				t.Fatal(err)
			}
			row, found, err := st.Theme(ctx, tenant, "")
			if err != nil || !found || row.PublishedHash != "hash1" || row.PublishedAt == nil {
				t.Fatalf("theme = %+v found=%v err=%v", row, found, err)
			}
			sameJSON(t, row.Draft, json.RawMessage(`{"button_fill":"#000000"}`))
			sameJSON(t, row.Published, draft)
			rows, err := st.Themes(ctx, tenant)
			if err != nil || len(rows) != 2 {
				t.Fatalf("Themes = %d rows, err=%v; want the tenant's and the key's", len(rows), err)
			}
			pub, err := st.PublishedThemes(ctx)
			if err != nil {
				t.Fatal(err)
			}
			mine := 0
			for _, r := range pub {
				if r.Tenant == tenant {
					mine++
					if r.KeyScope != "" || r.PublishedHash != "hash1" {
						t.Fatalf("published row = %+v", r)
					}
				}
			}
			if mine != 1 {
				t.Fatalf("PublishedThemes has %d rows of the tenant, want 1 (the unpublished key draft is not one)", mine)
			}

			// Logo: kept by its hash, with its tenant.
			png := []byte("\x89PNG-not-checked-here")
			logoID := "logo-" + NewID() // fresh, as every id here: the Postgres half re-runs on one database
			if err := st.PutLogo(ctx, tenant, logoID, png); err != nil {
				t.Fatal(err)
			}
			if lt, b, ok, err := st.Logo(ctx, logoID); err != nil || !ok || lt != tenant || string(b) != string(png) {
				t.Fatalf("Logo = %q %v %v", lt, ok, err)
			}

			// Slug: one partner per slug; cleared frees it.
			slug := "s" + NewID()[:8]
			if err := st.SetTenantSlug(ctx, tenant, slug); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.TenantBySlug(ctx, slug); got != tenant {
				t.Fatalf("TenantBySlug = %q", got)
			}
			if err := st.SetTenantSlug(ctx, other, slug); !errors.Is(err, ErrSlugTaken) {
				t.Fatalf("second partner on the slug: %v, want ErrSlugTaken", err)
			}
			if err := st.SetTenantSlug(ctx, tenant, ""); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.TenantBySlug(ctx, slug); got != "" {
				t.Fatalf("cleared slug still answers %q", got)
			}

			// Lists: never saved is "not managed" (the environment applies), saved is sorted and
			// unique, and a saved empty list stays managed: none allowed (owner, Stage 3
			// hardening, 2026-12-05, ERRATA §4n N18; it was "not managed" again, N8).
			if _, managed, _ := st.ReturnURLs(ctx, tenant); managed {
				t.Fatal("a new tenant's return list is managed")
			}
			if err := st.SetReturnURLs(ctx, tenant, []string{"https://b.example/done", "https://a.example/done", "https://a.example/done"}); err != nil {
				t.Fatal(err)
			}
			if got, managed, _ := st.ReturnURLs(ctx, tenant); !managed || !reflect.DeepEqual(got, []string{"https://a.example/done", "https://b.example/done"}) {
				t.Fatalf("ReturnURLs = %v managed=%v", got, managed)
			}
			if err := st.SetEmbedOrigins(ctx, tenant, []string{"https://app.example"}); err != nil {
				t.Fatal(err)
			}
			if got, managed, _ := st.EmbedOrigins(ctx, tenant); !managed || len(got) != 1 {
				t.Fatalf("EmbedOrigins = %v managed=%v", got, managed)
			}
			if err := st.SetReturnURLs(ctx, tenant, nil); err != nil {
				t.Fatal(err)
			}
			if got, managed, _ := st.ReturnURLs(ctx, tenant); !managed || len(got) != 0 {
				t.Fatalf("an emptied return list = %v managed=%v, want saved and empty (none allowed)", got, managed)
			}
			if _, managed, _ := st.EmbedOrigins(ctx, other); managed {
				t.Fatal("another tenant sees the embed origins")
			}
		})
	}
}

func TestWebhookQueueStoresAgree(t *testing.T) {
	for name, st := range settingsStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			tenant := "s3-" + NewID()[:10]
			ep := WebhookEndpoint{Tenant: tenant, URL: "https://hooks.example/kyc", SecretSealed: []byte("sealed"), SecretHint: "whsec_…abcd", Active: true}
			if err := st.SaveWebhookEndpoint(ctx, ep); err != nil {
				t.Fatal(err)
			}
			got, found, err := st.WebhookEndpoint(ctx, tenant)
			if err != nil || !found || got.URL != ep.URL || string(got.SecretSealed) != "sealed" || !got.Active || got.Since.IsZero() {
				t.Fatalf("endpoint = %+v found=%v err=%v", got, found, err)
			}
			active, err := st.ActiveWebhookEndpoints(ctx)
			if err != nil {
				t.Fatal(err)
			}
			listed := false
			for _, a := range active {
				listed = listed || a.Tenant == tenant
			}
			if !listed {
				t.Fatal("the active endpoint is not listed")
			}

			if err := st.MarkWebhookSeen(ctx, tenant, "app1", WebhookSeen{Status: "in_progress", Stage: "kyc.application.submitted", ActionRequired: true}); err != nil {
				t.Fatal(err)
			}
			seen, err := st.WebhookSeenFor(ctx, tenant)
			if err != nil || seen["app1"] != (WebhookSeen{Status: "in_progress", Stage: "kyc.application.submitted", ActionRequired: true}) {
				t.Fatalf("seen = %+v err=%v", seen, err)
			}

			// One event, enqueued twice, is one event.
			id := "evt_" + NewID()
			body := json.RawMessage(`{"event_id":"` + id + `","event":"kyc.application.created","application_id":"app1","status":"in_progress","stage":"in_progress","timestamp":"2026-12-04T10:00:00Z"}`)
			ev := WebhookEvent{ID: id, Tenant: tenant, Event: "kyc.application.created", ApplicationID: "app1", Payload: body}
			for i := 0; i < 2; i++ {
				if err := st.EnqueueWebhookEvent(ctx, ev); err != nil {
					t.Fatal(err)
				}
			}
			claim := func(at time.Time) []WebhookEvent {
				t.Helper()
				all, err := st.ClaimWebhookEvents(ctx, at, 1000, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				var mine []WebhookEvent
				for _, e := range all {
					if e.Tenant == tenant {
						mine = append(mine, e)
					}
				}
				return mine
			}
			now := time.Now().UTC().Add(time.Second)
			first := claim(now)
			if len(first) != 1 || first[0].ID != id || first[0].Attempts != 0 {
				t.Fatalf("first claim = %+v", first)
			}
			sameJSON(t, first[0].Payload, body)
			if again := claim(now); len(again) != 0 {
				t.Fatalf("a leased event was claimed twice: %+v", again)
			}

			// A failed attempt, due again; then delivered: never claimed after.
			if err := st.FinishWebhookAttempt(ctx, first[0], WebhookAttempt{EventID: id, Tenant: tenant, AttemptedAt: now, StatusCode: 500, Error: "HTTP 500", DurationMS: 12}, false, false, now.Add(30*time.Second)); err != nil {
				t.Fatal(err)
			}
			if early := claim(now.Add(10 * time.Second)); len(early) != 0 {
				t.Fatal("claimed before its next attempt")
			}
			second := claim(now.Add(31 * time.Second))
			if len(second) != 1 || second[0].Attempts != 1 || second[0].LastStatus != 500 {
				t.Fatalf("second claim = %+v", second)
			}
			if err := st.FinishWebhookAttempt(ctx, second[0], WebhookAttempt{EventID: id, Tenant: tenant, AttemptedAt: now.Add(31 * time.Second), StatusCode: 204, DurationMS: 8}, true, false, time.Time{}); err != nil {
				t.Fatal(err)
			}
			if after := claim(now.Add(48 * time.Hour)); len(after) != 0 {
				t.Fatalf("a delivered event was claimed: %+v", after)
			}
			evs, attempts, err := st.WebhookDeliveries(ctx, tenant, 50)
			if err != nil || len(evs) != 1 || evs[0].DeliveredAt == nil || evs[0].Attempts != 2 || len(attempts) != 2 {
				t.Fatalf("deliveries = %+v attempts=%+v err=%v", evs, attempts, err)
			}
		})
	}
}

func TestCustodyShardStoresAgree(t *testing.T) {
	for name, st := range settingsStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			shard := "p:" + NewID()
			if raw, err := st.CustodyGet(ctx, shard); err != nil || string(raw) != "{}" {
				t.Fatalf("missing shard = %s, %v; want {}", raw, err)
			}
			if err := st.CustodyUpdate(ctx, shard, func(raw *json.RawMessage) error {
				*raw = json.RawMessage(`{"Digest":"d1"}`)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			refused := errors.New("refused")
			if err := st.CustodyUpdate(ctx, shard, func(raw *json.RawMessage) error {
				*raw = json.RawMessage(`{"Digest":"lost"}`)
				return refused
			}); !errors.Is(err, refused) {
				t.Fatalf("update error = %v", err)
			}
			raw, err := st.CustodyGet(ctx, shard)
			if err != nil {
				t.Fatal(err)
			}
			sameJSON(t, raw, json.RawMessage(`{"Digest":"d1"}`))

			key := "sess-" + NewID()
			if err := st.CustodyLink(ctx, "s", key, shard); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.CustodyLookup(ctx, "s", key); got != shard {
				t.Fatalf("lookup = %q", got)
			}
			if got, _ := st.CustodyLookup(ctx, "d", key); got != "" {
				t.Fatalf("another kind found the key: %q", got)
			}
			if err := st.CustodyUnlink(ctx, "s", []string{key}); err != nil {
				t.Fatal(err)
			}
			if got, _ := st.CustodyLookup(ctx, "s", key); got != "" {
				t.Fatalf("unlinked key still found: %q", got)
			}
		})
	}
}

// One row per (tenant, dedup key) in both stores (migration 0031); kyc.test events have no
// key and are never merged; another tenant's same key is its own.
func TestWebhookDedupKeyStoresAgree(t *testing.T) {
	for name, st := range settingsStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			tenant, other := "s3-"+NewID()[:10], "s3-"+NewID()[:10]
			body := json.RawMessage(`{"event":"kyc.application.approved"}`)
			for _, ev := range []WebhookEvent{
				{ID: "evt_" + NewID(), Tenant: tenant, Event: "kyc.application.approved", ApplicationID: "a1", Payload: body, DedupKey: "kyc.application.approved|a1"},
				{ID: "evt_" + NewID(), Tenant: tenant, Event: "kyc.application.approved", ApplicationID: "a1", Payload: body, DedupKey: "kyc.application.approved|a1"},
				{ID: "evt_" + NewID(), Tenant: other, Event: "kyc.application.approved", ApplicationID: "a1", Payload: body, DedupKey: "kyc.application.approved|a1"},
				{ID: "evt_" + NewID(), Tenant: tenant, Event: "kyc.test", ApplicationID: "app_test_0000", Payload: body},
				{ID: "evt_" + NewID(), Tenant: tenant, Event: "kyc.test", ApplicationID: "app_test_0000", Payload: body},
			} {
				if err := st.EnqueueWebhookEvent(ctx, ev); err != nil {
					t.Fatalf("a repeated key is no error: %v", err)
				}
			}
			mine, _, _ := st.WebhookDeliveries(ctx, tenant, 50)
			theirs, _, _ := st.WebhookDeliveries(ctx, other, 50)
			if len(mine) != 3 || len(theirs) != 1 {
				t.Fatalf("rows: %d for the tenant (want 1 approved + 2 tests), %d for the other (want 1)", len(mine), len(theirs))
			}
			// seq never goes back (a second emitter's older row).
			if err := st.MarkWebhookSeen(ctx, tenant, "a1", WebhookSeen{Status: "submitted", Seq: 3}); err != nil {
				t.Fatal(err)
			}
			if err := st.MarkWebhookSeen(ctx, tenant, "a1", WebhookSeen{Status: "submitted", Seq: 2}); err != nil {
				t.Fatal(err)
			}
			if seen, _ := st.WebhookSeenFor(ctx, tenant); seen["a1"].Seq != 3 {
				t.Fatalf("seq went back to %d", seen["a1"].Seq)
			}
		})
	}
}
