package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Applications started without a CNIC (option (a), owner 2026-12-05; migration 0032) behave
// the same in both stores: the first resolution wins, the limit per partner holds, an expired
// one is gone with its user id, a resolved one stays (an alias), another partner sees none.
func TestUnboundStoresAgree(t *testing.T) {
	stores := map[string]UnboundStore{"memory": NewMemory()}
	if p := pgOrNil(t); p != nil {
		stores["postgres"] = p
	}
	for name, st := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			tenant, other := "ub-"+NewID()[:10], "ub-"+NewID()[:10]
			a, err := st.CreateUnbound(ctx, UnboundApplication{Tenant: tenant, BrokerCode: "00208", BrokerName: "Alpha", AccountType: "ASN"}, 2)
			if err != nil || a.ID == "" || !a.ExpiresAt.After(a.CreatedAt.Add(UnboundTTL-time.Minute)) {
				t.Fatalf("create: %+v %v", a, err)
			}
			b, err := st.CreateUnbound(ctx, UnboundApplication{Tenant: tenant, BrokerCode: "00208"}, 2)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateUnbound(ctx, UnboundApplication{Tenant: tenant, BrokerCode: "00208"}, 2); !errors.Is(err, ErrTooMany) {
				t.Fatalf("the limit: %v", err)
			}
			if _, err := st.CreateUnbound(ctx, UnboundApplication{Tenant: other, BrokerCode: "00208"}, 2); err != nil {
				t.Fatalf("another partner's limit is its own: %v", err)
			}
			if _, err := st.GetUnbound(ctx, other, a.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("another partner reads it: %v", err)
			}
			got, err := st.GetUnbound(ctx, tenant, a.ID)
			if err != nil || got.ResolvedID != "" || got.AccountType != "ASN" || got.BrokerName != "Alpha" {
				t.Fatalf("get: %+v %v", got, err)
			}
			// First resolution wins; a second is ignored and answered with the first.
			if r, err := st.ResolveUnbound(ctx, tenant, a.ID, "app-first"); err != nil || r.ResolvedID != "app-first" || r.ResolvedAt == nil {
				t.Fatalf("resolve: %+v %v", r, err)
			}
			if r, err := st.ResolveUnbound(ctx, tenant, a.ID, "app-second"); err != nil || r.ResolvedID != "app-first" {
				t.Fatalf("second resolve: %+v %v", r, err)
			}
			// A resolved one frees its place under the limit.
			if _, err := st.CreateUnbound(ctx, UnboundApplication{Tenant: tenant, BrokerCode: "00208"}, 2); err != nil {
				t.Fatalf("after a resolution: %v", err)
			}
			// User ids: newest wins; gone with an expired application, kept with a resolved one.
			_ = st.SetExternalUser(ctx, tenant, "00208", "u1", "x")
			_ = st.SetExternalUser(ctx, tenant, "00208", "u1", b.ID)
			_ = st.SetExternalUser(ctx, tenant, "00208", "u2", a.ID)
			if id, _ := st.ExternalUser(ctx, tenant, "00208", "u1"); id != b.ID {
				t.Fatalf("user id: %q", id)
			}
			if id, _ := st.ExternalUser(ctx, tenant, "00209", "u1"); id != "" {
				t.Fatalf("another broker's user id: %q", id)
			}
			later := time.Now().UTC().Add(UnboundTTL + time.Hour)
			if n, err := st.DeleteExpiredUnbound(ctx, later); err != nil || n < 2 {
				t.Fatalf("sweep: %d %v", n, err)
			}
			if id, _ := st.ExternalUser(ctx, tenant, "00208", "u1"); id != "" {
				t.Fatal("the user id of an expired application stayed")
			}
			if id, _ := st.ExternalUser(ctx, tenant, "00208", "u2"); id != a.ID {
				t.Fatal("the user id of a resolved application went")
			}
			if r, err := st.GetUnbound(ctx, tenant, a.ID); err != nil || r.ResolvedID != "app-first" {
				t.Fatalf("a resolved application was swept: %+v %v", r, err)
			}
			if _, err := st.GetUnbound(ctx, tenant, b.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("an expired application was kept: %v", err)
			}
		})
	}
}

// Memory reads an unresolved row as gone once its clock passes the expiry (Postgres reads
// now()), and an application id given by the caller is unique (the primary key, unbound.go).
func TestUnboundMemoryExpiryAndApplicationIDs(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	now := time.Now().UTC()
	m.SetClock(func() time.Time { return now })
	u, _ := m.CreateUnbound(ctx, UnboundApplication{Tenant: "t", BrokerCode: "00208"}, 0)
	now = now.Add(UnboundTTL)
	if _, err := m.GetUnbound(ctx, "t", u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := m.ResolveUnbound(ctx, "t", u.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolving an expired one: %v", err)
	}
	if _, err := m.CreateApplication(ctx, Application{ID: "same", Tenant: "t", CNIC: "4210100000011"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateApplication(ctx, Application{ID: "same", Tenant: "t", CNIC: "4210100000022"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second application with the same id: %v", err)
	}
}
