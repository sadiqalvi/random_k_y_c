package steps

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// #510 (Phase B1, owner 2026-11-30): CDC's home is read after the sign-in, and an
// application with another broker is told apart: waiting for CDC's approval
// (pending: stop early), approved (opened: connect to this broker), or none. A row
// with this application's own broker is never "elsewhere": its own status decides.
func TestOtherBrokerPendingVersusOpened(t *testing.T) {
	app := store.Application{BrokerCode: "00208"} // Alpha Capital
	other := func(status string) cgp.ApplicationRow {
		return cgp.ApplicationRow{TranID: "1", ElementID: "OTHERBROKER1", ElementName: "OTHER SECURITIES LIMITED", Status: status}
	}
	mine := func(status string) cgp.ApplicationRow {
		return cgp.ApplicationRow{TranID: "2", ElementID: "A5YQC6H0LH1IW", ElementName: "ALPHA CAPITAL (PRIVATE) LIMITED", Status: status}
	}
	cases := []struct {
		name string
		home cgp.ResumeState
		want string
	}{
		{"none: the ordinary flow", cgp.ResumeState{}, ""},
		{"approval pending at another broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("Approval Pending at Intermediary")}}, kycstate.ElsewherePending},
		{"submitted at another broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("Submitted")}}, kycstate.ElsewherePending},
		{"in process at another broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("In Process")}}, kycstate.ElsewherePending},
		{"TBR at another broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("TBR")}}, kycstate.ElsewherePending},
		{"a submitted profile with no broker row", cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{ProfileID: "P1", Status: "Submitted"}}}, kycstate.ElsewherePending},
		{"account opened at another broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("Account Opened")}}, kycstate.ElsewhereOpened},
		{"opened at one broker, pending at another: pending", cgp.ResumeState{Applications: []cgp.ApplicationRow{other("Account Opened"), {ElementID: "THIRD", ElementName: "THIRD", Status: "Approval Pending at Intermediary"}}}, kycstate.ElsewherePending},
		{"pending with this broker: its own status view", cgp.ResumeState{Applications: []cgp.ApplicationRow{mine("Approval Pending at Intermediary")}}, ""},
		{"opened with this broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{mine("Account Opened"), other("Account Opened")}}, ""},
		{"a draft profile only", cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{ProfileID: "P1", Status: "Draft"}}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := otherBroker(c.home, app); got != c.want {
				t.Fatalf("otherBroker = %q, want %q", got, c.want)
			}
			// The canonical home reading carries it, so Evaluate routes by it.
			if got := homeReading(c.home, app).Elsewhere; got != c.want {
				t.Fatalf("homeReading.Elsewhere = %q, want %q", got, c.want)
			}
		})
	}
	// An application with no broker (historical, tests) is never "elsewhere".
	if got := otherBroker(cgp.ResumeState{Applications: []cgp.ApplicationRow{other("Account Opened")}}, store.Application{}); got != "" {
		t.Fatalf("no broker: %q", got)
	}
}

// The home read job (recordCDC, as steps.Resume, the status scan and the submission
// call it) writes #510 into the canonical truth: it hands noteHome every row, not only
// this broker's (rehearsal journey 12 found the scoped home hid another broker's row).
func TestHomeReadRecordsAnotherBrokersApplication(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ status, want string }{{"Approval Pending at Intermediary", kycstate.ElsewherePending}, {"Account Opened", kycstate.ElsewhereOpened}} {
		st := store.NewMemory()
		if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
			t.Fatal(err)
		}
		recordCDC(ctx, st, "t1", "app1", cgp.ResumeState{AccountType: "ASN", Applications: []cgp.ApplicationRow{{TranID: "9", ElementID: "SM", ElementName: "ZETA SECURITIES LIMITED", Status: c.status}}})
		row, err := st.GetApplicationState(ctx, "t1", "app1")
		if err != nil {
			t.Fatal(err)
		}
		if tr := kycstate.ParseTruth(row.CDCTruth); tr.Elsewhere != c.want {
			t.Fatalf("%s: truth elsewhere %q, want %q", c.status, tr.Elsewhere, c.want)
		}
		if a, _ := st.GetApplication(ctx, "t1", "app1"); a.Status != "IN_PROGRESS" {
			t.Fatalf("%s: another broker's row changed this application's status to %s", c.status, a.Status)
		}
	}
}
