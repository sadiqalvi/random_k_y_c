package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func TestSignAndVerify(t *testing.T) {
	now := time.Unix(1764800000, 0)
	body := []byte(`{"event":"kyc.test"}`)
	h := Sign("whsec_x", now, body)
	if !strings.HasPrefix(h, "t=1764800000,v1=") {
		t.Fatal(h)
	}
	if err := Verify("whsec_x", h, body, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		secret, header string
		body           []byte
		at             time.Time
	}{
		"other secret":   {"whsec_y", h, body, now},
		"changed body":   {"whsec_x", h, []byte(`{"event":"kyc.tesT"}`), now},
		"too old":        {"whsec_x", h, body, now.Add(6 * time.Minute)},
		"no v1":          {"whsec_x", "t=1764800000", body, now},
		"garbage":        {"whsec_x", "nonsense", body, now},
		"timestamp swap": {"whsec_x", strings.Replace(h, "t=1764800000", "t=1764800001", 1), body, now},
	} {
		if Verify(c.secret, c.header, c.body, c.at) == nil {
			t.Errorf("%s verified", name)
		}
	}
}

func TestBackoffStopsAfter24Hours(t *testing.T) {
	created := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	at, n := created, 0
	for {
		next, ok := NextAttempt(created, at, n+1)
		if !ok {
			break
		}
		if !next.After(at) {
			t.Fatal("backoff does not move forward")
		}
		at, n = next, n+1
	}
	if n < 8 || at.Sub(created) > MaxAge {
		t.Fatalf("%d retries, last at +%s", n, at.Sub(created))
	}
}

func TestSSRFBlocksPrivateAddresses(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "224.0.0.1"} {
		if PublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if !PublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as private", s)
		}
	}
	for _, u := range []string{"http://partner.example.com/hook", "https://127.0.0.1/hook", "https://[::1]/hook", "https://169.254.169.254/latest/meta-data",
		"https://localhost/hook", "https://db.internal/hook", "https://intranet/hook", "https://user:pw@partner.example.com/", "ftp://partner.example.com/", "/relative", "https://10.0.0.5:8443/x"} {
		if CheckURL(u, false) == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if err := CheckURL("https://hooks.partner.example.com/kyc?x=1", false); err != nil {
		t.Fatal(err)
	}
	if err := CheckURL("http://localhost:3002/api/kyc/webhook", true); err != nil {
		t.Fatal("dev toggle refused localhost:", err)
	}
	// The dialer refuses a private address after resolution (a public-looking name that
	// resolves to 127.0.0.1 is refused at connect time).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	if _, err := Client(false).Get(srv.URL); err == nil || describe(err) != "blocked address" {
		t.Fatalf("a loopback address was reached: %v (%s)", err, describe(err))
	}
	if r, err := Client(true).Get(srv.URL); err != nil || r.StatusCode != 200 {
		t.Fatal("the dev toggle's client could not reach a local server", err)
	}
}

func TestDevToggleIsNeverOnForAPublicOrigin(t *testing.T) {
	t.Setenv("KYC_WEBHOOK_DEV_ALLOW_PRIVATE", "on")
	t.Setenv("KYC_HOSTED_ORIGIN", "https://kyc.pypsx.com")
	if DevAllowPrivate() {
		t.Fatal("the dev toggle took effect on kyc.pypsx.com")
	}
	t.Setenv("KYC_HOSTED_ORIGIN", "")
	if DevAllowPrivate() {
		t.Fatal("the dev toggle took effect with no hosted origin (a worker env file that copied the line)")
	}
	t.Setenv("KYC_HOSTED_ORIGIN", "http://localhost:8088")
	if !DevAllowPrivate() {
		t.Fatal("the dev toggle did not take effect on localhost")
	}
	t.Setenv("KYC_WEBHOOK_DEV_ALLOW_PRIVATE", "")
	if DevAllowPrivate() {
		t.Fatal("on without the toggle")
	}
}

type fixture struct {
	*store.Memory
	now time.Time
}

func newFixture(t *testing.T) (*fixture, *vault.BlobSealer) {
	kms, err := vault.NewLocalKMS(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{Memory: store.NewMemory(), now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	f.Memory.SetClock(func() time.Time { return f.now })
	return f, vault.NewBlobSealer(kms)
}

// The events of an application's life, once each, with six fields and no personal data;
// applications from before the webhook are not replayed.
func TestEmitterSendsEachChangeOnceWithoutPII(t *testing.T) {
	ctx := context.Background()
	f, _ := newFixture(t)
	old, _ := f.CreateApplication(ctx, store.Application{Tenant: "p1", CNIC: "4210100000001", Status: "SUBMITTED"})
	f.now = f.now.Add(time.Minute)
	if err := f.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "p1", URL: "https://hooks.example.com/k", Active: true, Since: f.now}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	app, _ := f.CreateApplication(ctx, store.Application{Tenant: "p1", CNIC: "4210100000002", Status: "IN_PROGRESS"})
	e := &Emitter{Store: f, Now: func() time.Time { return f.now }}
	kinds := func() []string {
		evs, _, _ := f.WebhookDeliveries(ctx, "p1", 100)
		var out []string
		for _, ev := range evs {
			if ev.ApplicationID == old.ID {
				t.Fatal("an application from before the webhook was replayed")
			}
			out = append(out, ev.Event)
		}
		sort.Strings(out)
		return out
	}
	if _, err := e.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := kinds(); len(got) != 1 || got[0] != EventCreated {
		t.Fatalf("after create: %v", got)
	}
	if _, err := f.TransitionStatus(ctx, "p1", app.ID, ledger.Submitted); err != nil {
		t.Fatal(err)
	}
	e.Tick(ctx)
	e.Tick(ctx)
	if _, err := f.TransitionStatus(ctx, "p1", app.ID, ledger.Completed); err != nil {
		t.Fatal(err)
	}
	e.Tick(ctx)
	if got := strings.Join(kinds(), ","); got != "kyc.application.approved,kyc.application.created,kyc.application.submitted" {
		t.Fatalf("events: %s", got)
	}
	evs, _ := f.ClaimWebhookEvents(ctx, f.now, 10, time.Minute)
	for _, ev := range evs {
		var m map[string]any
		if err := json.Unmarshal(ev.Payload, &m); err != nil {
			t.Fatal(err)
		}
		keys := []string{}
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if strings.Join(keys, ",") != "application_id,event,event_id,stage,status,timestamp" {
			t.Fatalf("payload fields: %v", keys)
		}
		if strings.Contains(string(ev.Payload), "4210100000002") {
			t.Fatal("a CNIC in a payload")
		}
	}
}

// A failed delivery is retried later with the same body and a fresh signature; a 2xx ends it;
// the log keeps the status, never the partner's answer.
func TestDelivererSignsRetriesAndLogs(t *testing.T) {
	ctx := context.Background()
	f, sealer := newFixture(t)
	secret := NewSecret()
	sealed, err := sealer.Seal(ctx, SecretAAD("p1"), []byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		body := make([]byte, r.ContentLength)
		r.Body.Read(body)
		if err := Verify(secret, r.Header.Get(SignatureHeader), body, f.now); err != nil {
			t.Error("signature:", err)
		}
		got = append(got, r.Header.Get(EventHeader))
		if calls == 1 {
			w.WriteHeader(500)
			w.Write([]byte("partner secret stack trace"))
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	f.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "p1", URL: srv.URL + "/hook", SecretSealed: sealed, Active: true})
	p := Payload{EventID: "evt_1", Event: EventTest, ApplicationID: "test", Status: "test", Stage: "test", Timestamp: f.now.Format(time.RFC3339)}
	f.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: "evt_1", Tenant: "p1", Event: EventTest, ApplicationID: "test", Payload: Body(p)})
	d := &Deliverer{Store: f, Sealer: sealer, AllowPrivate: true, Now: func() time.Time { return f.now }}
	if n, err := d.Tick(ctx, 10); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, _ := d.Tick(ctx, 10); n != 0 {
		t.Fatal("retried before its time")
	}
	f.now = f.now.Add(31 * time.Second)
	if n, _ := d.Tick(ctx, 10); n != 1 {
		t.Fatal("not retried after the backoff")
	}
	evs, at, _ := f.WebhookDeliveries(ctx, "p1", 10)
	if len(evs) != 1 || evs[0].DeliveredAt == nil || evs[0].Attempts != 2 || len(at) != 2 {
		t.Fatalf("event %+v attempts %+v", evs, at)
	}
	for _, a := range at {
		if strings.Contains(a.Error, "stack") {
			t.Fatal("the partner's answer was logged")
		}
	}
	if at[1].StatusCode != 500 || at[0].StatusCode != 204 {
		t.Fatalf("attempt log %+v", at)
	}
	// A sealed secret moved to another partner does not open.
	f.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "p2", URL: srv.URL, SecretSealed: sealed, Active: true})
	f.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: "evt_2", Tenant: "p2", Event: EventTest, ApplicationID: "test", Payload: Body(p)})
	d.Tick(ctx, 10)
	_, at2, _ := f.WebhookDeliveries(ctx, "p2", 10)
	if len(at2) != 1 || at2[0].Error != "signing secret unreadable" {
		t.Fatalf("a copied secret: %+v", at2)
	}
}

// lossySeen drops every kyc_webhook_seen write, as a write lost after its events were queued,
// or a second emitter that read the row before the first wrote it, would look.
type lossySeen struct{ *fixture }

func (lossySeen) MarkWebhookSeen(context.Context, string, string, store.WebhookSeen) error {
	return nil
}

// Approved and rejected are sent once, however often the status scan (every 30 minutes on
// CDC's answers) finds them again, even with no memory of the last event: the dedup key is
// unique in Postgres (Stage 3 hardening, 2026-12-05).
func TestEmitterDeduplicatesTransitions(t *testing.T) {
	ctx := context.Background()
	f, _ := newFixture(t)
	if err := f.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "p1", URL: "https://hooks.example.com/k", Active: true, Since: f.now}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	ok, _ := f.CreateApplication(ctx, store.Application{Tenant: "p1", CNIC: "4210100000003", Status: "COMPLETED"})
	no, _ := f.CreateApplication(ctx, store.Application{Tenant: "p1", CNIC: "4210100000004", Status: "REJECTED"})
	lossy := &Emitter{Store: lossySeen{f}, Now: func() time.Time { return f.now }}
	for i := 0; i < 6; i++ { // three hours of 30-minute scans
		if _, err := lossy.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(30 * time.Minute)
	}
	count := map[string]int{}
	evs, _, _ := f.WebhookDeliveries(ctx, "p1", 100)
	for _, ev := range evs {
		count[ev.ApplicationID+" "+ev.Event]++
	}
	for _, want := range []string{ok.ID + " " + EventCreated, ok.ID + " " + EventApproved, no.ID + " " + EventCreated, no.ID + " " + EventRejected} {
		if count[want] != 1 {
			t.Fatalf("%s queued %d times, want 1 (all: %v)", want, count[want], count)
		}
	}
	if len(evs) != 4 {
		t.Fatalf("%d events, want 4: %v", len(evs), count)
	}
	// The same with the real seen rows: no more events.
	e := &Emitter{Store: f, Now: func() time.Time { return f.now }}
	e.Tick(ctx)
	e.Tick(ctx)
	if evs, _, _ := f.WebhookDeliveries(ctx, "p1", 100); len(evs) != 4 {
		t.Fatalf("%d events after the seen rows were written", len(evs))
	}
}

// The dedup key: once in a life for created, approved and rejected; once per transition for
// the events that can come again (a return for correction, then a new submission).
func TestDedupKeys(t *testing.T) {
	if DedupKey(EventApproved, "a1", 1) != DedupKey(EventApproved, "a1", 7) || DedupKey(EventCreated, "a1", 0) != DedupKey(EventCreated, "a1", 3) {
		t.Fatal("a once-in-a-life event's key depends on the transition")
	}
	if DedupKey(EventSubmitted, "a1", 1) == DedupKey(EventSubmitted, "a1", 3) || DedupKey(EventNeedsCorrection, "a1", 2) == DedupKey(EventNeedsCorrection, "a1", 4) {
		t.Fatal("a second submission after a correction has the first one's key")
	}
	if DedupKey(EventApproved, "a1", 1) == DedupKey(EventApproved, "a2", 1) || DedupKey(EventSubmitted, "a1", 1) == DedupKey(EventActionRequired, "a1", 1) {
		t.Fatal("two applications or two events share a key")
	}
}

// https only whenever the dev toggle is off: plain http is refused on a public name and on a
// public IP, when saved and again at delivery (an address saved under the toggle on a laptop
// is not sent over http once the toggle is off). Stage 3 hardening, 2026-12-05.
func TestWebhookURLIsHTTPSOnlyWithoutTheDevToggle(t *testing.T) {
	for _, u := range []string{"http://hooks.example.com/kyc", "http://8.8.8.8/kyc", "http://[2606:4700:4700::1111]/kyc", "HTTP://hooks.example.com/kyc", "ftp://hooks.example.com/kyc", "//hooks.example.com/kyc"} {
		if err := CheckURL(u, false); err == nil {
			t.Errorf("%s accepted without the dev toggle", u)
		}
	}
	for _, u := range []string{"https://hooks.example.com/kyc", "https://8.8.8.8/kyc"} {
		if err := CheckURL(u, false); err != nil {
			t.Errorf("%s refused: %v", u, err)
		}
	}
	if err := CheckURL("http://localhost:3002/api/kyc/webhook", true); err != nil {
		t.Fatalf("the dev toggle's local http: %v", err)
	}
	// At delivery: the stored http address is refused before any connection.
	ctx := context.Background()
	f, sealer := newFixture(t)
	sealed, _ := sealer.Seal(ctx, SecretAAD("p1"), []byte("whsec_test"))
	if err := f.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "p1", URL: "http://hooks.example.com/kyc", SecretSealed: sealed, Active: true, Since: f.now}); err != nil {
		t.Fatal(err)
	}
	called := false
	d := &Deliverer{Store: f, Sealer: sealer, Now: func() time.Time { return f.now },
		Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { called = true; return nil, errors.New("no") })}}
	if code, reason := d.post(ctx, store.WebhookEvent{ID: "evt_1", Tenant: "p1", Payload: json.RawMessage(`{}`)}); code != 0 || reason == "" || called {
		t.Fatalf("an http address was posted to at delivery: %d %q called=%v", code, reason, called)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
