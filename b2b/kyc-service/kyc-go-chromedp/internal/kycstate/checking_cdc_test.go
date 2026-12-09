package kycstate

import "testing"

// Partner report #5 (2026-11-30): signed in on CDC, page 50 not read yet, and the
// issue-date step flashed before CDC said which check is due. While a read runs the
// journey says checking_cdc (action wait, no drawer step); with none running the
// steps show as before, so a read that cannot run never holds the person.
// Phase B1 (owner, 2026-11-30): the read is no wait at all: next is the form
// (action continue), checking_cdc stays a flag and no drawer step is drawn while it
// runs; the steps are the drawer's.
func TestCheckingCDCWhilePage50IsRead(t *testing.T) {
	truth := CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, AccountType: Sahulat}
	j := Evaluate(Input{Truth: truth, Signals: Signals{EmailProved: true, CheckingCDC: true}})
	if j.Stage != StageIdentity || j.Next != "personal" || j.Action != "continue" || !j.CheckingCDC || j.Drawer.Step != "" || !j.FormOpen {
		t.Fatalf("reading page 50: stage=%s next=%s action=%s checking=%v drawer=%q form_open=%v", j.Stage, j.Next, j.Action, j.CheckingCDC, j.Drawer.Step, j.FormOpen)
	}
	j = Evaluate(Input{Truth: truth, Signals: Signals{EmailProved: true}})
	if j.Next != "personal" || j.Drawer.Step != "issue_date" || !j.Page50Unread {
		t.Fatalf("no read running: next=%s drawer=%q unread=%v", j.Next, j.Drawer.Step, j.Page50Unread)
	}
	// Once CDC's page 50 is known, a running read does not hide the step.
	truth.Page50 = Page50{Step1: GateNotStarted}
	if j = Evaluate(Input{Truth: truth, Signals: Signals{EmailProved: true, CheckingCDC: true}}); j.Drawer.Step != "issue_date" || j.Page50Unread {
		t.Fatalf("page 50 known: drawer=%s unread=%v", j.Drawer.Step, j.Page50Unread)
	}
}
