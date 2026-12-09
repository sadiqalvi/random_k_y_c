package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// H46.4: the application read carries the account type, as the create answer does.
func TestApplicationReadCarriesTheAccountType(t *testing.T) {
	f := newUIFixture(t)
	app := f.application()
	if app["account_type"] != "ASN" || app["account_label"] == nil {
		t.Fatalf("application read: account_type=%v account_label=%v", app["account_type"], app["account_label"])
	}
}

// H46.5, changed by the owner on 2026-11-22: a form read is kept, however old,
// until something changes on CDC's side (the form's answers stay in pyPSX's draft
// until the submit): a later CDC step that writes to CDC, or another CDC map.
// Only reads may follow it. Until then a read older than 6 hours was repeated.
func TestFormReadIsKeptUntilCDCChanges(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS"})
	if s.formReadCurrent(ctx, "t1", a.ID) {
		t.Fatal("no read yet")
	}
	job := func(step, payload, result, mapVersion string) {
		time.Sleep(5 * time.Millisecond)
		j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: step, Payload: []byte(payload), CDCMapVersion: mapVersion})
		if result != "" {
			_ = st.SetJobResult(ctx, j.ID, result)
		}
		_ = st.CompleteJob(ctx, j.ID)
	}
	read := func(mapVersion string) {
		job("schema", `{"sub_step":"form_pages","offline_after":true}`, fmt.Sprintf(`{"ok":true,"sub_step":"form_pages","reader":%d}`, formReader), mapVersion)
	}
	active := s.activeCDCMap(ctx).Version()

	// A read from a day ago, with the map still active: kept.
	st.SetClock(func() time.Time { return time.Now().Add(-24 * time.Hour) })
	read(active)
	st.SetClock(time.Now)
	if !s.formReadCurrent(ctx, "t1", a.ID) {
		t.Fatal("a read from a day ago, with nothing changed on CDC's side, was read again")
	}
	// Reads after it change nothing.
	job("documents", `{"sub_step":"list"}`, "", active)
	job("resume", `{}`, "", active)
	job("schema", `{"sub_step":"consent","page":"86"}`, "", active)
	if !s.formReadCurrent(ctx, "t1", a.ID) {
		t.Fatal("a read followed only by reads was read again")
	}
	// Each step that writes to CDC is a change; a new read after it is kept again.
	for _, step := range []string{"identity", "signup", "personal", "profession", "nominee", "zakat", "fatca", "sdd", "declaration", "submission", "broker_tag", "account_type", "biometric"} {
		job(step, `{}`, "", active)
		if s.formReadCurrent(ctx, "t1", a.ID) {
			t.Fatalf("a read made before a later %s step was kept", step)
		}
		read(active)
		if !s.formReadCurrent(ctx, "t1", a.ID) {
			t.Fatalf("a read made after the %s step was not kept", step)
		}
	}
	// A read made with another CDC map: CDC changed its portal since.
	read("an-earlier-map")
	if s.formReadCurrent(ctx, "t1", a.ID) {
		t.Fatal("a read made with another CDC map was kept")
	}
	// A read by an older reader is read again once (formReader).
	job("schema", `{"sub_step":"form_pages"}`, `{"ok":true,"sub_step":"form_pages","reader":1}`, active)
	if s.formReadCurrent(ctx, "t1", a.ID) {
		t.Fatal("only a read by an older reader, and it was kept")
	}
}
