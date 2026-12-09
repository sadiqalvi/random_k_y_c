package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A live ID, 2026-12-07 (owner): CDC's form read had the CNIC's Date of Expiry from NADRA with its
// box drawn open, while pyPSX's CDC schema (and CGP, to the person) locks it. The form had drawn it
// locked before the read and required it after, so every save was refused with "Please answer:
// Date of Expiry". Now a question CDC's schema locks, with CDC's value, stays locked and is never
// asked; "valid for life" is hidden then. Empty on CDC, the date is still the person's to answer.
func TestCDCSchemaLockedExpiryIsNeverAsked(t *testing.T) {
	s, st, a, call := hostedFixture(t)
	ctx := context.Background()
	page := func(expiry string) map[string][]cgp.PageSchemaItem {
		return map[string][]cgp.PageSchemaItem{"52.1": {
			{ID: "P52_FULL_NAME", Kind: "text", Visible: true, Readonly: true, Required: true, Value: "TEST NAME"},
			{ID: "P52_FATHER_HUSBAND_NAME", Kind: "text", Visible: true, Readonly: true, Required: true, Value: "TEST FATHER"},
			{ID: "P52_UIN_DOC_TYPE", Kind: "select", Visible: true, Readonly: true, Required: true, Value: "1"},
			{ID: "P52_UIN_DATE_OF_ISSUANCE", Kind: "text", Visible: true, Readonly: true, Required: true, Value: "01/01/2015"},
			{ID: "P52_UIN_DATE_OF_EXPIRY", Kind: "text", Visible: true, Required: true, Value: expiry},
			{ID: "P52_UIN_LIFETIME", Kind: "checkbox", Visible: true},
			{ID: "P52_COUNTRY_OF_BIRTH", Kind: "select", Visible: true, Readonly: true, Required: true, Value: "PAK"},
			{ID: "P52_DATE_OF_BIRTH", Kind: "text", Visible: true, Readonly: true, Required: true, Value: "01/01/1990"},
			{ID: "P52_GENDER", Kind: "select", Visible: true, Readonly: true, Required: true, Value: "M"},
		}}
	}
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": formReader, "pages": page("01/02/2031")})
	details := formByName(t, s, a.Tenant, a.ID, "personal", "details")
	expiry, _ := fieldByKey(details, "cnic_expiry_date")
	if !expiry.Readonly || !expiry.CDCLocked || expiry.Value != "01/02/2031" {
		t.Fatalf("CDC's expiry must be locked with its value: %+v", expiry)
	}
	if life, _ := fieldByKey(details, "cnic_lifetime"); !life.Hidden || life.Value != false {
		t.Fatalf("'valid for life' must be hidden and off while CDC holds the expiry: %+v", life)
	}
	if w := call("save_form", `{"section":"personal","group":"details","fields":{}}`); w.Code != 200 {
		t.Fatalf("the save was refused for a question CDC locks: %d %s", w.Code, w.Body.String())
	}
	d, _ := st.GetDraft(ctx, a.Tenant, a.ID)
	var personal struct{ Details map[string]any }
	json.Unmarshal(d.Sections["personal"], &personal)
	if personal.Details["cnic_expiry_date"] == nil || personal.Details["cnic_expiry_date"] == "" {
		t.Fatalf("CDC's expiry must be what goes: %+v", personal.Details)
	}

	// No date on CDC: the question is the person's, and asked.
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": formReader, "pages": page("")})
	details = formByName(t, s, a.Tenant, a.ID, "personal", "details")
	if expiry, _ = fieldByKey(details, "cnic_expiry_date"); expiry.Readonly || !expiry.Required {
		t.Fatalf("an expiry CDC does not hold must be asked: %+v", expiry)
	}
}

// The NADRA facts store their locks as lists of CDC item ids (steps/schema.go); they were read
// as maps, so every lock before CDC's full read was dropped (2026-12-07).
func TestItemFlagsReadsListsAndMaps(t *testing.T) {
	var list any
	json.Unmarshal([]byte(`["P52_UIN","P52_MOTHER_NAME"]`), &list)
	if f := itemFlags(list); f["P52_UIN"] != true || f["P52_MOTHER_NAME"] != true || len(f) != 2 {
		t.Fatalf("list: %v", f)
	}
	if f := itemFlags(map[string]any{"P52_UIN": false}); f["P52_UIN"] != false {
		t.Fatalf("map: %v", f)
	}
	if f := itemFlags(nil); len(f) != 0 {
		t.Fatalf("nil: %v", f)
	}
}

// A live ID, 2026-12-07 (owner: "my iban is still being shown as Waiting for CDC"): CDC answers
// the IBAN press late, and nothing read page 50 again. While CDC says pending after the press,
// the chain queues a read (never a press) every ibanRecheckEvery, at most ibanRechecks times.
func TestIBANRecheckWhileCDCPending(t *testing.T) {
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	mem := st.(*store.Memory)
	at := func(ago time.Duration) { mem.SetClock(func() time.Time { return time.Now().Add(-ago) }) }
	defer mem.SetClock(time.Now)
	pending := kycstate.Journey{Gates: []kycstate.Gate{{Key: "iban", Status: kycstate.GatePending}}}
	jobs := func() []store.Job {
		js, err := st.ListJobs(ctx, a.Tenant, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return js
	}
	if s.ibanRecheck(ctx, a, pending, jobs()) {
		t.Fatal("no re-check before the IBAN was pressed")
	}
	at(6 * time.Minute)
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(`{"sub_step":"iban_verify"}`)})
	st.CompleteJob(ctx, j.ID)
	mem.SetClock(time.Now)
	if !s.ibanRecheck(ctx, a, pending, jobs()) {
		t.Fatal("pending 6 minutes after the press: a read must be queued")
	}
	reads := 0
	for _, x := range jobs() {
		if x.Step == "identity" && subStepOf(x.Payload) == "read_state_full" {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("one read_state_full expected, got %d", reads)
	}
	if s.ibanRecheck(ctx, a, pending, jobs()) {
		t.Fatal("a second read within ibanRecheckEvery")
	}
	for i := 0; i < ibanRechecks; i++ {
		at(time.Duration(5+i) * time.Minute)
		st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)})
	}
	mem.SetClock(time.Now)
	if s.ibanRecheck(ctx, a, pending, jobs()) {
		t.Fatal("more than ibanRechecks reads after one press")
	}
	verified := kycstate.Journey{Gates: []kycstate.Gate{{Key: "iban", Status: kycstate.GateVerified}}}
	if s.ibanRecheck(ctx, a, verified, nil) {
		t.Fatal("a verified IBAN is never read again")
	}
}
