package proofrepair

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

type mailbox struct{ code string }

func (m *mailbox) Send(_ context.Context, _, code string) error { m.code = code; return nil }

const keptPassword = "Kept#Pass12ab"

// stuck makes 7e80b24e's state: signed in once, remembered, registered two days later,
// the password kept, nobody proven.
func stuck(t *testing.T) (*store.Memory, *custody.Manager, *vault.Vault, store.Application) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemory()
	now := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	mail := &mailbox{}
	m := &custody.Manager{Repo: st, Key: []byte(strings.Repeat("k", 32)), Mail: mail, Now: func() time.Time { return now }}
	app, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"})
	if err != nil {
		t.Fatal(err)
	}
	h, _ := m.Handoff(ctx, app)
	tok, _ := m.Exchange(ctx, h)
	if e := m.Begin(ctx, tok, "new", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, tok, mail.code, true); e != nil {
		t.Fatal(e)
	}
	if _, e := m.RememberDevice(ctx, tok, ""); e != nil {
		t.Fatal(e)
	}
	now = now.Add(48 * time.Hour)
	kms, _ := vault.NewLocalKMS("proofrepair-test")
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
	_, _ = m.RecordKYCContact(ctx, app.CNIC, "owner@example.test", "03000000000")
	return st, m, v, app
}

func TestPreviewThenWrite(t *testing.T) {
	ctx := context.Background()
	st, m, v, app := stuck(t)
	for i := 0; i < 2; i++ { // a preview changes nothing, however often it runs
		r, err := Run(ctx, st, m, v, "t1", []string{app.ID, "no-such-application"}, false)
		if err != nil || !r[0].Eligible || r[0].Repaired || r[1].Found || r[1].Eligible {
			t.Fatalf("preview %+v %v", r, err)
		}
		if p, _ := m.Person(ctx, app.CNIC); !p.ProvenAt.IsZero() {
			t.Fatal("the preview wrote")
		}
		b, _ := json.Marshal(r)
		for _, secret := range []string{app.CNIC, keptPassword, "owner@", "0300"} {
			if strings.Contains(string(b), secret) {
				t.Fatalf("the report shows a value: %s", b)
			}
		}
	}
	if r, _ := Run(ctx, st, m, v, "another-partner", []string{app.ID}, true); r[0].Found || r[0].Repaired {
		t.Fatalf("another partner's application: %+v", r)
	}
	r, err := Run(ctx, st, m, v, "t1", []string{app.ID}, true)
	if err != nil || !r[0].Repaired {
		t.Fatalf("write %+v %v", r, err)
	}
	if p, _ := m.Person(ctx, app.CNIC); p.ProvenAt.IsZero() || p.Stale {
		t.Fatalf("person %+v", p)
	}
	if r, _ = Run(ctx, st, m, v, "t1", []string{app.ID}, true); r[0].Eligible || r[0].Repaired {
		t.Fatalf("a second write: %+v", r)
	}
}

// Every condition stops it on its own.
func TestEachConditionStopsTheWrite(t *testing.T) {
	ctx := context.Background()
	for name, break1 := range map[string]func(*store.Memory, *custody.Manager, *vault.Vault, store.Application){
		"not at signup:complete": func(st *store.Memory, _ *custody.Manager, _ *vault.Vault, a store.Application) {
			_ = st.UpdateProgress(ctx, a.Tenant, a.ID, "signup:awaiting_otp")
		},
		"not linked": func(st *store.Memory, _ *custody.Manager, _ *vault.Vault, a store.Application) {
			_ = st.SetCredentialLinked(ctx, a.Tenant, a.ID, false)
		},
		"no kept password": func(_ *store.Memory, _ *custody.Manager, v *vault.Vault, a store.Application) {
			_ = v.ForgetRetained(ctx, a.CNIC)
		},
		"another application's password": func(_ *store.Memory, _ *custody.Manager, v *vault.Vault, a store.Application) {
			_ = v.Retain(ctx, a.CNIC, a.Tenant, "elsewhere", vault.Secret{Password: "x"})
		},
		"stale": func(_ *store.Memory, m *custody.Manager, _ *vault.Vault, a store.Application) {
			_ = m.Stale(ctx, a.CNIC)
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, m, v, app := stuck(t)
			break1(st, m, v, app)
			r, err := Run(ctx, st, m, v, "t1", []string{app.ID}, true)
			if err != nil || r[0].Eligible || r[0].Repaired {
				t.Fatalf("%+v %v", r, err)
			}
			if p, _ := m.Person(ctx, app.CNIC); !p.ProvenAt.IsZero() {
				t.Fatal("proven")
			}
		})
	}
	// No COMPLETED register job.
	st, m, v, app := stuck(t)
	jobs, _ := st.ListJobs(ctx, app.Tenant, app.ID)
	if len(jobs) != 1 {
		t.Fatal(len(jobs))
	}
	if r := one(ctx, noJobs{st}, m, v, "t1", app.ID, true); r.RegisterDone || r.Repaired {
		t.Fatalf("%+v", r)
	}
}

type noJobs struct{ *store.Memory }

func (noJobs) ListJobs(context.Context, string, string) ([]store.Job, error) { return nil, nil }
