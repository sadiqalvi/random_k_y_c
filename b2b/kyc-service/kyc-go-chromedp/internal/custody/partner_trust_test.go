package custody

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A person who passed the code before vouches were kept (test3's account, 2026-12-10)
// has only a remembered browser for the application: the partner's link on a new device
// opens from it, and from then on the vouch is kept, so it outlives that browser.
func TestPartnerVouchFromAnEarlierDevice(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	device, e := m.RememberDevice(ctx, token2(t, m, mail, app), "")
	if e != nil {
		t.Fatal(e)
	}
	// As before this change: no vouch kept; two days on, the session and the 24 h
	// enrollment are gone and only the browser remains.
	if e := m.updateShard(ctx, m.personShard(app.CNIC, app.Tenant, app.ID), func(s *State) { s.Vouched = nil }); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(48 * time.Hour)
	link := func() string {
		h, e := m.Handoff(ctx, app)
		if e != nil {
			t.Fatal(e)
		}
		fresh, e := m.Exchange(ctx, h)
		if e != nil {
			t.Fatal(e)
		}
		return fresh
	}
	fresh := link()
	if !m.VerifyByPartner(ctx, fresh) {
		t.Fatal("a new device was not opened from the earlier browser")
	}
	v, e := m.Authorize(ctx, fresh)
	if e != nil || v.Email != "owner@example.test" || v.Path != "new" || v.AppID != app.ID {
		t.Fatalf("restored session: %+v %v", v, e)
	}
	// The browser signs out and the session ends (idle limit); the kept vouch still opens
	// a new device.
	if e := m.ForgetDevice(ctx, device, ""); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(time.Hour)
	if !m.VerifyByPartner(ctx, link()) {
		t.Fatal("the vouch was not kept")
	}
}

// A new password proved for this application (ReplaceProven) keeps this application's
// vouch, as it keeps its devices; another partner's application for the same CNIC is
// asked again.
func TestReplaceProvenKeepsThisApplicationsVouch(t *testing.T) {
	m, mail, app, _, now := fixture(t)
	ctx := context.Background()
	token2(t, m, mail, app)
	other := store.Application{ID: "elsewhere", Tenant: "two", CNIC: app.CNIC}
	*now = now.Add(2 * time.Minute) // the one-minute send guard
	token2(t, m, mail, other)
	if e := m.Prove(ctx, app); e != nil {
		t.Fatal(e)
	}
	if e := m.ReplaceProven(ctx, app.CNIC, app.Tenant, app.ID); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(48 * time.Hour) // sessions and enrollments gone: only vouches count
	open := func(a store.Application) bool {
		h, e := m.Handoff(ctx, a)
		if e != nil {
			t.Fatal(e)
		}
		fresh, e := m.Exchange(ctx, h)
		if e != nil {
			t.Fatal(e)
		}
		return m.VerifyByPartner(ctx, fresh)
	}
	if !open(app) {
		t.Fatal("this application's vouch ended with the new password")
	}
	if open(other) {
		t.Fatal("another partner's vouch outlived the new password")
	}
}
