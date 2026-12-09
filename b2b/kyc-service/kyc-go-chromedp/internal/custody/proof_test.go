package custody

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// #518 (7e80b24e, 2026-12-02): the email code was typed, the browser remembered, and CDC
// took both registration codes two days later. The enrollment (24 hours) had ended, so
// Prove changed nothing and said nothing.
func TestProveSaysWhenNothingWasProven(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	device, e := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	if e != nil {
		t.Fatal(e)
	}
	*now = now.Add(48 * time.Hour)
	if e := m.Prove(ctx, app); !errors.Is(e, ErrNothingProven) {
		t.Fatalf("no enrollment: %v, want ErrNothingProven", e)
	}
	if p, _ := m.Person(ctx, app.CNIC); !p.ProvenAt.IsZero() {
		t.Fatal("proven with no enrollment")
	}
	// The same person on the remembered device: their signed-in session counts (H4).
	tok, e := m.ResumeDevice(ctx, device)
	if e != nil {
		t.Fatal(e)
	}
	v, e := m.Authorize(ctx, tok)
	if e != nil {
		t.Fatal(e)
	}
	if e := m.RefreshEnrollment(ctx, v); e != nil {
		t.Fatal(e)
	}
	// A device session proves no code: the email code's time stays unknown (H28).
	if in := m.SignIn(ctx, app.Tenant, app.ID); !in.ProvedAt.IsZero() {
		t.Fatalf("a refreshed enrollment moved the email code's time to %v", in.ProvedAt)
	}
	if e := m.Prove(ctx, app); e != nil {
		t.Fatal(e)
	}
	p, _ := m.Person(ctx, app.CNIC)
	if p.ProvenAt.IsZero() || p.Stale || p.Email != "owner@example.test" {
		t.Fatalf("person %+v", p)
	}
	// The next CDC steps of a proven person find no enrollment, and that is no fault.
	if e := m.Prove(ctx, app); e != nil {
		t.Fatalf("already proven: %v", e)
	}
	if got, _ := m.Person(ctx, app.CNIC); !got.ProvenAt.Equal(p.ProvenAt) {
		t.Fatal("a proof with no enrollment moved the person's proof")
	}
	// A stale person is not proven, whatever they were before.
	if e := m.Stale(ctx, app.CNIC); e != nil {
		t.Fatal(e)
	}
	if e := m.Prove(ctx, app); !errors.Is(e, ErrNothingProven) {
		t.Fatalf("stale: %v, want ErrNothingProven", e)
	}
}

// The code's own time stays with the enrollment through a refresh.
func TestRefreshEnrollmentKeepsTheCodesTime(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	tok := token2(t, m, mail, app)
	at := m.SignIn(ctx, app.Tenant, app.ID).ProvedAt
	if at.IsZero() {
		t.Fatal("no code time")
	}
	*now = now.Add(10 * time.Minute)
	v, e := m.Authorize(ctx, tok)
	if e != nil {
		t.Fatal(e)
	}
	if e := m.RefreshEnrollment(ctx, v); e != nil {
		t.Fatal(e)
	}
	if got := m.SignIn(ctx, app.Tenant, app.ID).ProvedAt; !got.Equal(at) {
		t.Fatalf("code time %v, want %v", got, at)
	}
}

// Only an open, verified session at the person's version refreshes anything.
func TestRefreshEnrollmentNeedsTheOpenSession(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(*Manager, store.Application, string, *time.Time){
		"signed out":          func(m *Manager, _ store.Application, tok string, _ *time.Time) { _ = m.ForgetDevice(ctx, "", tok) },
		"idle limit":          func(_ *Manager, _ store.Application, _ string, now *time.Time) { *now = now.Add(48 * time.Hour) },
		"record moved on":     func(m *Manager, app store.Application, _ string, _ *time.Time) { _ = m.Stale(ctx, app.CNIC) },
		"another application": nil,
		"not verified":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			m, mail, app, plain, now := fixture(t)
			tok := token2(t, m, mail, app)
			v, e := m.Authorize(ctx, tok)
			if e != nil {
				t.Fatal(e)
			}
			switch name {
			case "another application":
				v.AppID = "elsewhere"
			case "not verified":
				if v, e = m.Get(ctx, plain); e != nil {
					t.Fatal(e)
				}
				v.Verified, v.Consent = true, true // whatever a caller claims
				v.VerifiedAt = time.Time{}
			default:
				end(m, app, tok, now)
			}
			if e := m.RefreshEnrollment(ctx, v); !errors.Is(e, ErrDenied) {
				t.Fatalf("refreshed: %v", e)
			}
		})
	}
}

// A recovery two days later on a remembered device (ReplaceProven marks the person stale
// first; the same silent Prove could not clear it).
func TestRememberedDeviceRecoveryClearsStale(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	device, e := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := m.RecordKYCContact(ctx, app.CNIC, "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(48 * time.Hour)
	tok, e := m.ResumeDevice(ctx, device)
	if e != nil {
		t.Fatal(e)
	}
	v, _ := m.Authorize(ctx, tok)
	if e := m.RefreshEnrollment(ctx, v); e != nil {
		t.Fatal(e)
	}
	if e := m.ReplaceProven(ctx, app.CNIC, app.Tenant, app.ID); e != nil {
		t.Fatal(e)
	}
	if e := m.Prove(ctx, app); e != nil {
		t.Fatal(e)
	}
	if p, _ := m.Person(ctx, app.CNIC); p.Stale || p.ProvenAt.IsZero() {
		t.Fatalf("after recovery: %+v", p)
	}
	if _, e := m.Authorize(ctx, tok); e != nil {
		t.Fatalf("the recovered person was signed out: %v", e)
	}
}

// countingRepo counts writes.
type countingRepo struct {
	*store.Memory
	writes int
}

func (c *countingRepo) ManagedUpdate(ctx context.Context, k string, fn func(*json.RawMessage) error) error {
	c.writes++
	return c.Memory.ManagedUpdate(ctx, k, fn)
}

// The operator's repair: a preview writes nothing; the write proves only when every
// check holds.
func TestRepairProof(t *testing.T) {
	ctx := context.Background()
	m, mail, app, _, now := fixture(t)
	repo := &countingRepo{Memory: m.Repo.(*store.Memory)}
	m.Repo = repo
	if _, e := m.RememberDevice(ctx, token2(t, m, mail, app), ""); e != nil {
		t.Fatal(e)
	}
	if _, e := m.RecordKYCContact(ctx, app.CNIC, "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(48 * time.Hour)
	repo.writes = 0
	c, e := m.PreviewProof(ctx, app)
	if e != nil || !c.OK() || repo.writes != 0 {
		t.Fatalf("preview %+v %v, %d writes", c, e, repo.writes)
	}
	if c, _ := m.PreviewProof(ctx, store.Application{ID: "elsewhere", Tenant: app.Tenant, CNIC: app.CNIC}); c.Device || c.OK() {
		t.Fatalf("another application's device counted: %+v", c)
	}
	if c, done, e := m.RepairProof(ctx, app); e != nil || !done || !c.OK() {
		t.Fatalf("repair %+v %v %v", c, done, e)
	}
	p, _ := m.Person(ctx, app.CNIC)
	if p.ProvenAt.IsZero() || p.Stale {
		t.Fatalf("person %+v", p)
	}
	if c, done, _ := m.RepairProof(ctx, app); done || c.NotProven { // once only
		t.Fatalf("repaired twice: %+v", c)
	}
	// Expired device: nothing.
	m2, mail2, app2, _, now2 := fixture(t)
	_, _ = m2.RememberDevice(ctx, token2(t, m2, mail2, app2), "")
	_, _ = m2.RecordKYCContact(ctx, app2.CNIC, "owner@example.test", "03000000000")
	*now2 = now2.Add(31 * 24 * time.Hour)
	if c, done, _ := m2.RepairProof(ctx, app2); done || c.Device {
		t.Fatalf("an expired device counted: %+v", c)
	}
}
