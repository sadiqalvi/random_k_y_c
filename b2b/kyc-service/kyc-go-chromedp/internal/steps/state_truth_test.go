package steps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func truthOf(t *testing.T, st store.Store) (kycstate.CDCTruth, []store.StateEvent) {
	t.Helper()
	ss := st.(store.ApplicationStates)
	row, err := ss.GetApplicationState(context.Background(), "t1", "app1")
	if err != nil {
		t.Fatalf("no state row: %v", err)
	}
	events, _ := ss.ListStateEvents(context.Background(), "t1", "app1", 0)
	return kycstate.ParseTruth(row.CDCTruth), events
}

// 2.2: the IBAN press's own read of 50.4 goes into the truth, as the worker: N is
// pending (D4), with the contract's verdict; the job does what it did before.
func TestWorkerWritesTheIBANIntoTheTruth(t *testing.T) {
	st := newIDStore(t)
	if _, err := runIdentityJob(t, st, &fakeProvider{sess: &fakeIDSession{ibanAfter: page50IBANFlagN}}, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`); err != nil {
		t.Fatal(err)
	}
	tr, events := truthOf(t, st)
	if tr.Page50.IBAN != kycstate.GatePending || tr.Page50.IBANFlag != "N" || tr.Verdicts["50/verify_iban"] != "pending" || tr.Page50.IBANBoxLocked == nil || *tr.Page50.IBANBoxLocked {
		t.Fatalf("truth: %+v", tr.Page50)
	}
	found := false
	for _, e := range events {
		if e.Type == "iban_press" {
			found = e.Actor == store.ActorWorker && e.Page == "50" && e.Verdict == "pending" && !strings.Contains(string(e.Payload), "PK36")
		}
	}
	if !found {
		t.Fatalf("events: %+v", events)
	}
}

// D5 on the worker: a Normal account CDC moved on while the liveness flag reads N.
func TestWorkerWritesNormalStep1IntoTheTruth(t *testing.T) {
	st := newIDStore(t)
	if _, err := runIdentityJob(t, st, &wizardProvider{sess: normalStep1Session(), instance: "INST"}, `{"password":"pw","sub_step":"issue_date","issue_date":"2020-03-10"}`); err != nil {
		t.Fatal(err)
	}
	tr, _ := truthOf(t, st)
	if tr.AccountType != kycstate.Normal || tr.Page50.Liveness != kycstate.GateInProgress || tr.Page50.DateLocked == nil || !*tr.Page50.DateLocked || tr.Verdicts["50/next"] != "failed" {
		t.Fatalf("truth: %+v %v", tr.Page50, tr.Verdicts)
	}
}

// CDC's home through recordCDC (resume, status checks, the submission's end).
func TestWorkerWritesHomeIntoTheTruth(t *testing.T) {
	st := newIDStore(t)
	home := cgp.ResumeState{AccountType: "ASN", Applications: []cgp.ApplicationRow{{TranID: "2026-127953", Status: "Approval Pending at Intermediary"}},
		DiscrepancyCheck: true, Discrepancies: []cgp.Discrepancy{{Section: "Documents", FieldName: "CNIC Back", Note: "blurry, call 0800-12345"}}}
	recordCDC(context.Background(), st, "t1", "app1", home)
	tr, _ := truthOf(t, st)
	if tr.ProfileStatus != kycstate.ProfileTBR || tr.Submission.Reference != "2026-127953" || len(tr.Submission.Remarks) != 1 || strings.Contains(tr.Submission.Remarks[0].Note, "12345") || !tr.AuthReady {
		t.Fatalf("truth: %+v", tr)
	}
	// The worker evaluates each new truth and keeps it with its version.
	row, _ := st.(store.ApplicationStates).GetApplicationState(context.Background(), "t1", "app1")
	if row.CurrentStage != kycstate.StageNeedsCorrection || row.EvaluatedVersion != row.StateVersion || row.Evaluator != kycstate.Version {
		t.Fatalf("evaluation: stage %s, version %d of %d, %s", row.CurrentStage, row.EvaluatedVersion, row.StateVersion, row.Evaluator)
	}
	noteHub(context.Background(), st, "t1", "app1", []cgp.DocumentRow{{PageID: "69", Required: true, Uploaded: true}}, "")
	noteDeclared(context.Background(), st, "t1", "app1")
	tr, _ = truthOf(t, st)
	if !tr.Hub.Slots["cnic_back"].Listed || !tr.Submission.Declared {
		t.Fatalf("hub and declaration: %+v", tr)
	}
}

// KYC_STATE_SHADOW=off: no row is written.
func TestStateShadowOff(t *testing.T) {
	t.Setenv("KYC_STATE_SHADOW", "off")
	st := newIDStore(t)
	recordCDC(context.Background(), st, "t1", "app1", cgp.ResumeState{AccountType: "ASN"})
	if _, err := st.(store.ApplicationStates).GetApplicationState(context.Background(), "t1", "app1"); err != store.ErrNotFound {
		t.Fatalf("a row with the shadow off: %v", err)
	}
}

// The API never writes cdc_truth, nor what CDC holds of a document: only the
// worker does (canonical-state spec §1.1). Checked on the source, every file.
func TestAPINeverWritesCDCTruth(t *testing.T) {
	files, _ := filepath.Glob("../api/*.go")
	if len(files) < 20 {
		t.Fatalf("%d API files found", len(files))
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue // tests set up state as the worker would; the rule is about API code
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"UpdateCDCTruth(", "RecordDocumentAtCDC(", "ActorWorker", "noteTruth("} {
			if strings.Contains(string(b), call) {
				t.Errorf("%s calls %s", f, call)
			}
		}
	}
}

// 2.4: after a page 50 read the worker logs identityNext beside Evaluate's next
// step (identity_gate.go is one of the old state paths). Log only.
func TestWorkerParityLineAfterPage50(t *testing.T) {
	l := captureLogs(t)
	if _, err := runIssueDate(t); err != nil {
		t.Fatal(err)
	}
	got := l.lines("source=identity_gate")
	if len(got) == 0 || !strings.Contains(got[0], "unexplained=0") || !strings.Contains(got[0], "(liveness_assumed)") || strings.Contains(got[0], "4210100000011") {
		t.Fatalf("parity lines: %q", got)
	}
}
