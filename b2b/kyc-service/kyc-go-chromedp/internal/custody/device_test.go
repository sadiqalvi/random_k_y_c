package custody

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The remembered device (owner, 2026-11-12): the same browser comes back to its
// own application without the CNIC and the code; nothing else does.
func TestRememberedDevice(t *testing.T) {
	m, mail, app, token, now := fixture(t)
	ctx := context.Background()
	if _, e := m.RememberDevice(ctx, token, ""); e == nil {
		t.Fatal("an unverified session was remembered")
	}
	if e := m.Begin(ctx, token, "new", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, true); e != nil {
		t.Fatal(e)
	}
	device, e := m.RememberDevice(ctx, token, "")
	if e != nil {
		t.Fatal(e)
	}

	// Away for two hours: the session ended; the device opens a new verified one.
	*now = now.Add(2 * time.Hour)
	if _, e := m.Authorize(ctx, token); e == nil {
		t.Fatal("idle session still open")
	}
	again, e := m.ResumeDevice(ctx, device)
	if e != nil {
		t.Fatal(e)
	}
	if v, e := m.Authorize(ctx, again); e != nil || v.AppID != app.ID || v.Email != "owner@example.test" {
		t.Fatalf("resumed: %+v %v", v, e)
	}

	// A new partner link for the same application: verified at once.
	h, _ := m.Handoff(ctx, app)
	fresh, _ := m.Exchange(ctx, h)
	if !m.VerifyOnDevice(ctx, fresh, device) {
		t.Fatal("same application, same browser: not verified")
	}
	if _, e := m.Authorize(ctx, fresh); e != nil {
		t.Fatal(e)
	}
	// Another application (or partner) is never opened by this device.
	other := store.Application{ID: "other", Tenant: "one", CNIC: "4210100000029"}
	h, _ = m.Handoff(ctx, other)
	fresh, _ = m.Exchange(ctx, h)
	if m.VerifyOnDevice(ctx, fresh, device) {
		t.Fatal("device opened another application")
	}
	if m.VerifyOnDevice(ctx, fresh, "made-up") {
		t.Fatal("unknown device accepted")
	}

	// Signed out on this device: gone.
	if e := m.ForgetDevice(ctx, device, again); e != nil {
		t.Fatal(e)
	}
	if _, e := m.ResumeDevice(ctx, device); e == nil {
		t.Fatal("forgotten device resumed")
	}

	// 30 days unused: gone.
	device2, _ := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	*now = now.Add(31 * 24 * time.Hour)
	if _, e := m.ResumeDevice(ctx, device2); e == nil {
		t.Fatal("expired device resumed")
	}
}

func token2(t *testing.T, m *Manager, mail *sent, app store.Application) string {
	t.Helper()
	ctx := context.Background()
	h, _ := m.Handoff(ctx, app)
	tok, _ := m.Exchange(ctx, h)
	if e := m.Begin(ctx, tok, "new", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, tok, mail.code, true); e != nil {
		t.Fatal(e)
	}
	return tok
}

// The person's record moving on (details changed: Stale) ends every remembered
// device, as it ends their sessions.
func TestRememberedDeviceEndsWithPersonVersion(t *testing.T) {
	m, mail, app, _, _ := fixture(t)
	ctx := context.Background()
	device, e := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	if e != nil {
		t.Fatal(e)
	}
	if e := m.Stale(ctx, app.CNIC); e != nil {
		t.Fatal(e)
	}
	if _, e := m.ResumeDevice(ctx, device); e == nil {
		t.Fatal("device outlived the person's record")
	}
}

// A new password proved for this application (ReplaceProven, as when CDC
// registration keeps it) keeps this application's remembered browsers, as it
// keeps its sessions; another application's still end (partner report H34,
// 2026-11-19: the person was signed out the next day).
func TestReplaceProvenKeepsThisApplicationsDevices(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	device, e := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	if e != nil {
		t.Fatal(e)
	}
	other := store.Application{ID: "elsewhere", Tenant: "two", CNIC: app.CNIC}
	*now = now.Add(2 * time.Minute) // the one-minute send guard
	elsewhere, e := m.RememberDevice(ctx, token2(t, m, mail, other), "")
	if e != nil {
		t.Fatal(e)
	}
	if e := m.Prove(ctx, app); e != nil {
		t.Fatal(e)
	}
	if e := m.ReplaceProven(ctx, app.CNIC, app.Tenant, app.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := m.ResumeDevice(ctx, device); e != nil {
		t.Fatal("this application's device ended with the new password:", e)
	}
	if _, e := m.ResumeDevice(ctx, elsewhere); e == nil {
		t.Fatal("another application's device outlived the new password")
	}
}

// A resume token works only for the kind of client it was made for: one made in
// pyPSX's secure fields (Elements) never resumes natively, and a native one, which
// the partner holds, never opens the secure fields (2026-11-12).
func TestResumeDeviceForKeepsTheClientKind(t *testing.T) {
	m, mail, app, _, _ := fixture(t)
	ctx := context.Background()
	tok := token2(t, m, mail, app)
	native, e := m.RememberDevice(ctx, tok, "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := m.ResumeDeviceFor(ctx, native, app.Tenant, app.ID, "elements-hash"); e == nil {
		t.Fatal("a native token opened the secure fields")
	}
	if _, e := m.ResumeDeviceFor(ctx, native, app.Tenant, "other-app", ""); e == nil {
		t.Fatal("resumed another application")
	}
	again, e := m.ResumeDeviceFor(ctx, native, app.Tenant, app.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	if v, e := m.Authorize(ctx, again); e != nil || v.ElementsHash != "" {
		t.Fatalf("native resume: %+v %v", v, e)
	}
}
