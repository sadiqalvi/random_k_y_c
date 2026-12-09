package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// Owner, 2026-11-23: CDC's answers to the response checks are kept, each marked
// first, same or changed against the last answer to the same check with the same
// outcome on the same account type, with CDC's words masked.
func TestCDCResponsesMemory(t *testing.T) { checkCDCResponses(t, NewMemory()) }

func TestCDCResponsesPostgres(t *testing.T) { checkCDCResponses(t, cdcPostgresForTest(t)) }

func checkCDCResponses(t *testing.T, st interface {
	CDCResponseStore
	TestCodeRunStore
}) {
	ctx := context.Background()
	at := time.Now().Add(-time.Minute)
	rec := func(check, accountType, outcome, words string) CDCResponse {
		t.Helper()
		r, err := st.RecordCDCResponse(ctx, CDCResponse{At: at, Fingerprint: "fp-" + t.Name(), Label: "iban-pending", AccountType: accountType, Check: check + "-" + t.Name(), Outcome: outcome, Words: words})
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		return r
	}
	if r := rec("issue_date_wrong", "ASN", ResponseRefused, "Incorrect issue date for 4210112345671"); r.Wording != WordingFirst || bytes.Contains([]byte(r.Words), []byte("4210112345671")) {
		t.Fatalf("first answer: %+v", r)
	}
	if r := rec("issue_date_wrong", "ASN", ResponseRefused, "Incorrect  issue date for 4210112345671"); r.Wording != WordingSame {
		t.Fatalf("same words, other spacing: %+v", r)
	}
	if r := rec("issue_date_wrong", "NOR", ResponseRefused, "Incorrect issue date"); r.Wording != WordingFirst {
		t.Fatalf("another account type is its own question: %+v", r)
	}
	if r := rec("issue_date_wrong", "ASN", ResponseRefused, "Date of issuance does not match"); r.Wording != WordingChanged {
		t.Fatalf("changed words: %+v", r)
	}
	if _, err := st.RecordCDCResponse(ctx, CDCResponse{Fingerprint: "fp", Check: "x", Outcome: "maybe"}); err == nil {
		t.Fatal("an unknown outcome must be refused")
	}
	list, err := st.CDCResponsesSince(ctx, time.Now().Add(-time.Hour), 0)
	if err != nil || len(list) < 4 {
		t.Fatalf("list %d %v", len(list), err)
	}

	// Code runs: one open run per account; a code only while it waits; the code
	// is taken once.
	run, err := st.CreateTestCodeRun(ctx, TestCodeRun{Fingerprint: "fp-run-" + t.Name(), Channel: "mobile", Sealed: []byte("sealed"), BelongsTo: "Self"})
	if err != nil || run.Status != CodeRunQueued || run.ID == "" {
		t.Fatalf("create %+v %v", run, err)
	}
	if _, err := st.CreateTestCodeRun(ctx, TestCodeRun{Fingerprint: run.Fingerprint, Channel: "email", Sealed: []byte("s")}); !errors.Is(err, ErrCodeRunBusy) {
		t.Fatalf("second open run: %v", err)
	}
	if err := st.SetTestCodeRunCode(ctx, run.ID, "sealed-code"); !errors.Is(err, ErrCodeRunNotWaiting) {
		t.Fatalf("code before the send: %v", err)
	}
	var claimed TestCodeRun
	for {
		c, ok, err := st.ClaimTestCodeRun(ctx)
		if err != nil || !ok {
			t.Fatalf("claim: %v %v", ok, err)
		}
		if c.ID == run.ID {
			claimed = c
			break
		}
		_ = st.UpdateTestCodeRun(ctx, c.ID, CodeRunFailed, "another test's run")
	}
	if claimed.Status != CodeRunSending || !bytes.Equal(claimed.Sealed, []byte("sealed")) {
		t.Fatalf("claimed %+v", claimed)
	}
	if err := st.UpdateTestCodeRun(ctx, run.ID, CodeRunWaiting, "CDC sent a code to 03001234567"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTestCodeRunCode(ctx, run.ID, "sealed-code"); err != nil {
		t.Fatal(err)
	}
	if code, err := st.TakeTestCodeRunCode(ctx, run.ID); err != nil || code != "sealed-code" {
		t.Fatalf("take %q %v", code, err)
	}
	if code, _ := st.TakeTestCodeRunCode(ctx, run.ID); code != "" {
		t.Fatal("a code is taken once")
	}
	if err := st.UpdateTestCodeRun(ctx, run.ID, CodeRunDone, "Mobile verified"); err != nil {
		t.Fatal(err)
	}
	runs, err := st.TestCodeRuns(ctx, run.Fingerprint, 5)
	if err != nil || len(runs) != 1 || runs[0].Status != CodeRunDone || bytes.Contains([]byte(runs[0].Words), []byte("03001234567")) {
		t.Fatalf("runs %+v %v", runs, err)
	}
	if _, err := st.CreateTestCodeRun(ctx, TestCodeRun{Fingerprint: run.Fingerprint, Channel: "email", Sealed: []byte("s")}); err != nil {
		t.Fatalf("a new run after the last one ended: %v", err)
	}
}

// The IBAN pair and a fresh account's contact stay sealed when only one detail
// is saved again (owner, 2026-11-23: saving a password dropped them).
func TestSealTestAccountDetailsKeepsWhatIsNotReplaced(t *testing.T) {
	ctx := context.Background()
	var s fakeSealer
	fp, sealed, err := SealTestAccountDetails(ctx, s, "4210100002009", TestAccountDetails{Password: "pw", OwnIBAN: "PK78BAHL1127007800234001", OtherIBAN: "PK32MEZN0001310107513652"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, d, ok, err := OpenTestAccountDetails(ctx, s, CDCTestAccount{Fingerprint: fp, Sealed: sealed})
	if err != nil || !ok || d.OwnIBAN == "" {
		t.Fatalf("open %+v %v", d, err)
	}
	_, sealed2, _ := SealTestAccountDetails(ctx, s, "4210100002009", TestAccountDetails{Password: "pw2"}, &d, nil)
	_, d2, _, _ := OpenTestAccountDetails(ctx, s, CDCTestAccount{Fingerprint: fp, Sealed: sealed2})
	if d2.Password != "pw2" || d2.OwnIBAN != d.OwnIBAN || d2.OtherIBAN != d.OtherIBAN {
		t.Fatalf("a new password dropped the IBANs: %+v", d2)
	}
	_, sealed3, _ := SealTestAccountDetails(ctx, s, "4210100002009", TestAccountDetails{}, &d2, map[string]bool{"own_iban": true, "other_iban": true})
	_, d3, _, _ := OpenTestAccountDetails(ctx, s, CDCTestAccount{Fingerprint: fp, Sealed: sealed3})
	if d3.Password != "pw2" || d3.OwnIBAN != "" || d3.OtherIBAN != "" {
		t.Fatalf("clearing the IBANs: %+v", d3)
	}
	// The older sealing reads the same.
	if _, password, ok, _ := OpenTestAccount(ctx, s, CDCTestAccount{Fingerprint: fp, Sealed: sealed3}); !ok || password != "pw2" {
		t.Fatal("OpenTestAccount reads the new sealing")
	}
}

// F30 (2026-11-29, Night 1 email): home_status said "changed 5" on words identical
// to the night before, because each answer was compared with the last answer of
// another account. An account's answer is compared with its own last answer only.
func TestCDCResponsesPerAccountMemory(t *testing.T) { checkCDCResponsesPerAccount(t, NewMemory()) }

func TestCDCResponsesPerAccountPostgres(t *testing.T) {
	checkCDCResponsesPerAccount(t, cdcPostgresForTest(t))
}

func checkCDCResponsesPerAccount(t *testing.T, st CDCResponseStore) {
	ctx := context.Background()
	at := time.Now().Add(-time.Minute)
	check := "home_status-" + t.Name()
	rec := func(fp, words string) string {
		t.Helper()
		r, err := st.RecordCDCResponse(ctx, CDCResponse{At: at, Fingerprint: fp + t.Name(), Label: fp, AccountType: "ASN", Check: check, Outcome: ResponseAccepted, Words: words})
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		return r.Wording
	}
	night := func() []string {
		return []string{rec("a", "Account Opened | Account Opened"), rec("b", "no application"), rec("c", "Approval Pending at Intermediary")}
	}
	for i, w := range night() {
		if w != WordingFirst {
			t.Fatalf("night 1, account %d: %s, want first", i, w)
		}
	}
	for i, w := range night() {
		if w != WordingSame {
			t.Fatalf("night 2, account %d: %s, want same (the words did not change)", i, w)
		}
	}
	if w := rec("b", "Approval Pending at Intermediary"); w != WordingChanged {
		t.Fatalf("account b's own words changed: %s", w)
	}
}
