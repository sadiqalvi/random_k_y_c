package kycstate

import (
	"strings"
	"testing"
	"time"
)

func bp(b bool) *bool { return &b }

var now = time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)

// D5: Normal liveness is P50_NADRA_VERIFIED_1; with the date locked and the flag
// N, the person's turn is in CDC Access (in progress), not "not started".
func TestApplyPage50Liveness(t *testing.T) {
	var tr CDCTruth
	tr.ApplyPage50(Page50Reading{AccountType: "nor", Step1Done: bp(false), DateLocked: bp(true), Liveness: bp(false)}, now)
	if tr.AccountType != Normal || tr.Page50.Liveness != GateInProgress || tr.Page50.Step1 != GateNotStarted || !tr.AuthReady {
		t.Fatalf("%+v", tr)
	}
	tr.ApplyPage50(Page50Reading{Liveness: bp(true), Step1Done: bp(true)}, now)
	if tr.Page50.Liveness != GateVerified || tr.Page50.Step1 != GateVerified || tr.AccountType != Normal {
		t.Fatalf("%+v", tr.Page50)
	}
	// A read that does not show a channel keeps what was known.
	tr.ApplyPage50(Page50Reading{Email: bp(true)}, now)
	if tr.Page50.Liveness != GateVerified || tr.Page50.Email != GateVerified || tr.Page50.Mobile != GateUnknown {
		t.Fatalf("%+v", tr.Page50)
	}
}

// D4: P50_RAAST_CHECK decides; N is pending, never failed. Without the flag, Go's
// verdict (image or words) is used, and "not verified" is pending too.
func TestApplyPage50IBAN(t *testing.T) {
	var tr CDCTruth
	tr.ApplyPage50(Page50Reading{IBANFlag: "N", IBAN: bp(true), IBANWords: "IBAN has not been verified. Call 0800-12345"}, now)
	if tr.Page50.IBAN != GatePending || tr.Page50.IBANFlag != "N" || strings.Contains(tr.Page50.IBANWords, "12345") {
		t.Fatalf("N: %+v", tr.Page50)
	}
	tr.ApplyPage50(Page50Reading{IBANFlag: "y"}, now)
	if tr.Page50.IBAN != GateVerified || tr.Page50.IBANFlag != "Y" {
		t.Fatalf("Y: %+v", tr.Page50)
	}
	var noFlag CDCTruth
	noFlag.ApplyPage50(Page50Reading{IBAN: bp(false)}, now)
	if noFlag.Page50.IBAN != GatePending {
		t.Fatalf("no flag, not verified: %+v", noFlag.Page50)
	}
}

func TestApplyHome(t *testing.T) {
	cases := []struct {
		r    HomeReading
		want string
	}{
		{HomeReading{}, ProfileNone},
		{HomeReading{HasProfile: true}, ProfileDraft},
		{HomeReading{HasProfile: true, Submitted: true}, ProfileSubmitted},
		{HomeReading{Submitted: true, TBR: true}, ProfileTBR},
		{HomeReading{Approved: true}, ProfileApproved},
		{HomeReading{Approved: true, OpenedHere: true}, ProfileOpened},
		{HomeReading{Rejected: true, Submitted: true}, ProfileRejected},
	}
	for _, c := range cases {
		var tr CDCTruth
		tr.ApplyHome(c.r, now)
		if tr.ProfileStatus != c.want || !tr.AuthReady || tr.Verdicts["9999/LOGIN"] != "proven" || tr.ReadAt[SourceHome].IsZero() {
			t.Errorf("%+v: %+v", c.r, tr)
		}
	}
	var tr CDCTruth
	tr.ApplyHome(HomeReading{TBR: true, Remarks: []Remark{{Section: "Documents", Field: "CNIC Back", Note: "blurry; call someone@example.com"}}}, now)
	if len(tr.Submission.Remarks) != 1 || strings.Contains(tr.Submission.Remarks[0].Note, "example.com") {
		t.Fatalf("remarks: %+v", tr.Submission.Remarks)
	}
	// A later home read is a whole answer: the remarks go when CDC drops them.
	tr.ApplyHome(HomeReading{Submitted: true}, now)
	if len(tr.Submission.Remarks) != 0 || tr.ProfileStatus != ProfileSubmitted {
		t.Fatalf("after: %+v", tr.Submission)
	}
}

func TestApplyHubAndDeclared(t *testing.T) {
	var tr CDCTruth
	tr.ApplyHub(HubReading{Rows: []HubRow{{Kind: "cnic_front", Page: "67", Required: true, Uploaded: true}, {Kind: "signature", Page: "70", Required: true}}}, now)
	tr.ApplyHub(HubReading{Button: "disabled"}, now) // a button read keeps the rows
	if len(tr.Hub.Slots) != 2 || !tr.Hub.Slots["cnic_front"].Listed || tr.Hub.Slots["signature"].Listed || tr.Hub.Button != "disabled" {
		t.Fatalf("hub: %+v", tr.Hub)
	}
	tr.ApplyDeclared(now)
	if !tr.Submission.Declared || tr.Verdicts["86/Submit"] != "proven" {
		t.Fatalf("declared: %+v", tr)
	}
	back := ParseTruth(tr.Encode())
	if back.Schema != TruthSchema || !back.Submission.Declared || back.Hub.Slots["cnic_front"].Page != "67" {
		t.Fatalf("round trip: %+v", back)
	}
	if fresh := ParseTruth([]byte(`not json`)); fresh.Schema != TruthSchema || fresh.ProfileStatus != "" {
		t.Fatalf("unreadable: %+v", fresh)
	}
}
