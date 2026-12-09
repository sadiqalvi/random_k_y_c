package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// The first screen (owner, 2026-12-01; D11): the hosted page's exchange and entry
// action and the Elements route "entry" give the same descriptor. Case A: once the
// intake is saved, a new browser on a fresh link is not asked it again.
func TestEntryDescriptorOnBothVariants(t *testing.T) {
	s, _, a, call := hostedFixture(t)
	ctx := context.Background()
	entryOf := func(body []byte) kycstate.Entry {
		t.Helper()
		var out struct {
			Entry kycstate.Entry `json:"entry"`
		}
		if err := json.Unmarshal(body, &out); err != nil || len(out.Entry.Paths) != 2 {
			t.Fatalf("no entry: %s", body)
		}
		return out.Entry
	}
	r := call("entry", `{}`)
	if r.Code != 200 || entryOf(r.Body.Bytes()).IntakeSaved {
		t.Fatalf("entry before the intake: %d %s", r.Code, r.Body)
	}
	if want := kycstate.EntryFor(false); !sameJSON(t, entryOf(r.Body.Bytes()), want) {
		t.Fatalf("hosted entry is not kycstate.EntryFor: %s", r.Body)
	}
	if r := call("intake", `{"issue_date":"01/01/2015","iban":"PK36SCBL0000001123456702","email":"person@example.test","mobile":"03001234567"}`); r.Code != 200 {
		t.Fatalf("intake: %d %s", r.Code, r.Body)
	}
	if e := entryOf(call("entry", `{}`).Body.Bytes()); !e.IntakeSaved {
		t.Fatalf("intake saved, still asked: %+v", e)
	}
	// Case A: a new browser (no cookie, no remembered device) opens a fresh link.
	token, err := s.managed.Handoff(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/kyc/hosted/exchange", strings.NewReader(`{"token":"`+token+`"}`))
	req.Header.Set("Origin", "https://kyc.example.test")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("exchange: %d %s", rec.Code, rec.Body)
	}
	e := entryOf(rec.Body.Bytes())
	for _, p := range e.Paths {
		for _, f := range p.Fields {
			if f == kycstate.EntryIssueDate || f == kycstate.EntryIBAN {
				t.Fatalf("a new browser is asked the saved intake again (%s on %s): %s", f, p.Key, rec.Body)
			}
		}
	}
	if !e.IntakeSaved {
		t.Fatalf("exchange: %s", rec.Body)
	}
	// (The secure fields' GET .../entry gave the same descriptor until Step 2b, 2026-12-08.)
}

// Case B (owner, 2026-12-01): "I already have a CDC account" goes from pyPSX's email
// code to CDC's sign-in, with the form closed, on both variants; no registration
// (page 63) is ever started for it.
func TestExistingAccountPathSignsInFirst(t *testing.T) {
	_, st, a, call := hostedFixtureOn(t, "existing")
	var state struct {
		Canonical kycstate.Journey `json:"canonical"`
	}
	r := call("state", `{}`)
	if err := json.Unmarshal(r.Body.Bytes(), &state); err != nil || r.Code != 200 {
		t.Fatalf("state: %d %s", r.Code, r.Body)
	}
	c := state.Canonical
	if c.Next != "sign_in" || c.FormOpen || c.Drawer.Step != "sign_in" {
		t.Fatalf("hosted existing path: next %q form_open %v drawer %q", c.Next, c.FormOpen, c.Drawer.Step)
	}
	call("state", `{}`)
	jobs, _ := st.ListJobs(context.Background(), a.Tenant, a.ID)
	for _, j := range jobs {
		if j.Step == "signup" {
			t.Fatalf("registration started on the existing path: %+v", j)
		}
	}
	// Nothing can go to CDC before the sign-in (a draft save is pyPSX's only, as on
	// every closed stage).
	if !hasBlocker(c.SubmitBlockers, "not_signed_in_on_cdc") || c.CanSubmit {
		t.Fatalf("submit open before the sign-in: %v", c.SubmitBlockers)
	}

	// The partner's masked journey says the same (it was the secure fields' until Step 2b).
	f := newUIFixture(t)
	f.verify("existing")
	var j struct {
		Canonical kycstate.Journey `json:"canonical"`
	}
	raw, _ := json.Marshal(f.journey())
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	if j.Canonical.Next != "sign_in" || j.Canonical.FormOpen {
		t.Fatalf("partner's journey on the existing path: next %q form_open %v", j.Canonical.Next, j.Canonical.FormOpen)
	}
}

func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
