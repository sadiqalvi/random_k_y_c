package steps

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// b4931fa1, 2026-12-10 (known-issues #533): pyPSX sent the corrected profile at 11:50 PKT,
// CDC's profile card went "Discrepant" -> "Approval Pending" and CDC emailed that the
// profile was approved, but home kept listing the note with its flag. Every status scan
// stored it, so the application read needs_correction and test3 kept "Fix and resubmit".
// A note listed while the profile no longer reads "Discrepant" is history.
func TestNotesKeptAfterTheCorrectionAreHistory(t *testing.T) {
	ctx := context.Background()
	st := newIDStore(t)
	rows := []cgp.ApplicationRow{{TranID: "2026-158010", Status: "Approval Pending at Intermediary"}}
	note := []cgp.Discrepancy{{Section: "Personal Information", FieldName: "Father's/Husband's Name", Note: "as on the CNIC"}}
	read := func(profile string, drafts bool) store.Application {
		t.Helper()
		home := cgp.ResumeState{AccountType: "ASN", Applications: rows, DiscrepancyCheck: true, Discrepancies: note}
		if drafts {
			home.ProfileDrafts = []cgp.ProfileDraft{{ProfileID: "P1", Status: profile}}
		}
		recordCDC(ctx, st, "t1", "app1", home)
		a, err := st.GetApplication(ctx, "t1", "app1")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	stage := func() string {
		row, _ := st.(store.ApplicationStates).GetApplicationState(ctx, "t1", "app1")
		return row.CurrentStage
	}

	if a := read("Discrepant", true); !a.CorrectionsOpen() || stage() != kycstate.StageNeedsCorrection {
		t.Fatalf("before the correction: open %v, stage %s", a.CorrectionsOpen(), stage())
	}
	if a := read("Approval Pending", true); a.CorrectionsOpen() || a.HasDiscrepancies() || stage() == kycstate.StageNeedsCorrection {
		t.Fatalf("after it, the kept note still asks: open %v, stored %s, stage %s", a.CorrectionsOpen(), a.Discrepancies, stage())
	}
	if a := read("", false); !a.CorrectionsOpen() {
		t.Fatal("a note with no profile card read no longer counts")
	}
}
