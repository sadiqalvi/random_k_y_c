package proofrepair

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// preSplit hides the custody rows, as a build before migration 0029 saw the store: every
// custody write goes to the old single row ("custody" in kyc_managed_state).
type preSplit struct{ r store.ManagedRepository }

func (p preSplit) ManagedUpdate(ctx context.Context, k string, fn func(*json.RawMessage) error) error {
	return p.r.ManagedUpdate(ctx, k, fn)
}

type legacyStore interface {
	store.Store
	store.ManagedRepository
}

// 7e80b24e was left unproven before migration 0029 (pre-deploy check, owner 2026-12-05): its
// person, remembered device and enrollment are in the old single custody row. At start kyc-api
// and kyc-worker move that row into the HMAC-named rows (custody.DrainLegacy); custody-repair
// must then find the person there and repair them, exactly as for a row written after 0029.
// Run on Memory always, and on Postgres when KYC_TEST_DATABASE_URL is set.
func TestRepairFindsAPersonDrainedFromTheOldRow(t *testing.T) {
	stores := map[string]func(t *testing.T) legacyStore{"memory": func(*testing.T) legacyStore { return store.NewMemory() }}
	if dsn := os.Getenv("KYC_TEST_DATABASE_URL"); dsn != "" {
		stores["postgres"] = func(t *testing.T) legacyStore {
			pg, err := store.NewPostgres(context.Background(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pg.Close)
			return pg
		}
	}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			now := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
			mail := &mailbox{}
			key := []byte(strings.Repeat("k", 32))
			old := &custody.Manager{Repo: preSplit{st}, Key: key, Mail: mail, Now: func() time.Time { return now }}
			cnic := "42101" + store.NewID()[:8]
			cnic = cnic[:5] + digitsOnly(cnic[5:])
			app, err := st.CreateApplication(ctx, store.Application{Tenant: "t-7e80", CNIC: cnic, Status: "IN_PROGRESS", BrokerCode: "00208"})
			if err != nil {
				t.Fatal(err)
			}
			h, _ := old.Handoff(ctx, app)
			tok, _ := old.Exchange(ctx, h)
			if e := old.Begin(ctx, tok, "new", "owner@example.test", "03000000000"); e != nil {
				t.Fatal(e)
			}
			if e := old.Verify(ctx, tok, mail.code, true); e != nil {
				t.Fatal(e)
			}
			if _, e := old.RememberDevice(ctx, tok, ""); e != nil {
				t.Fatal(e)
			}
			if _, e := old.RecordKYCContact(ctx, app.CNIC, "owner@example.test", "03000000000"); e != nil {
				t.Fatal(e)
			}
			now = now.Add(48 * time.Hour)
			kms, _ := vault.NewLocalKMS("proofrepair-legacy-test")
			ms := vault.NewMemoryStore()
			v := vault.New(kms, ms, time.Hour)
			v.Retained = ms
			if e := v.Retain(ctx, app.CNIC, app.Tenant, app.ID, vault.Secret{Password: keptPassword}); e != nil {
				t.Fatal(e)
			}
			j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"register"}`)})
			_ = st.CompleteJob(ctx, j.ID)
			_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:complete")
			_ = st.SetCredentialLinked(ctx, app.Tenant, app.ID, true)
			// The person is in the old row only.
			raw, _ := st.(store.ManagedReader).ManagedGet(ctx, "custody")
			if !strings.Contains(string(raw), "People") || len(raw) < 50 {
				t.Fatalf("the old row does not hold the person: %d bytes", len(raw))
			}

			// Start: the drain, then the repair with today's manager.
			if err := custody.DrainLegacy(ctx, st); err != nil {
				t.Fatal(err)
			}
			if raw, _ := st.(store.ManagedReader).ManagedGet(ctx, "custody"); string(raw) != "{}" {
				t.Fatalf("the old row was not emptied: %s", raw)
			}
			m := &custody.Manager{Repo: st, Key: key, Mail: mail, Now: func() time.Time { return now }}
			r, err := Run(ctx, st, m, v, app.Tenant, []string{app.ID}, false)
			if err != nil || !r[0].Found || !r[0].Eligible || r[0].Repaired {
				t.Fatalf("preview after the drain: %+v %v", r, err)
			}
			r, err = Run(ctx, st, m, v, app.Tenant, []string{app.ID}, true)
			if err != nil || !r[0].Repaired {
				t.Fatalf("write after the drain: %+v %v", r, err)
			}
			if p, _ := m.Person(ctx, app.CNIC); p.ProvenAt.IsZero() || p.Stale || !p.KYC {
				t.Fatalf("person after the repair: %+v", p)
			}
		})
	}
}

func digitsOnly(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' {
			c = '0' + (c-'a')%10
		}
		out = append(out, c)
	}
	return string(out)
}
