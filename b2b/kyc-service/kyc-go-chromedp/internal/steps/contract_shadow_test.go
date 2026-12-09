package steps

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"testing"
)

// logs captures the standard logger for one test.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) lines(prefix string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.Contains(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

func captureLogs(t *testing.T) *logs {
	t.Helper()
	l := &logs{}
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return l
}

// 50.4 not verified, with CDC's flag (as 10bcfca1 read on 2026-11-23).
const page50IBANFlagN = page50IBANNotVerified + `<input type="hidden" id="P50_RAAST_CHECK" value="N"><input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="enabled">`

// 50.4 with the green tick and no flag: Go reads it verified from the image, the
// contract has no flag to read.
const page50IBANImageOnly = `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">` +
	`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y"><input type="hidden" id="P50_PMD_VERIFIED" value="Y">` +
	`<input type="hidden" id="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/tick_green.png">`

func runIBAN(t *testing.T, page string) (map[string]any, bool) {
	t.Helper()
	st := newIDStore(t)
	job, err := runIdentityJob(t, st, &fakeProvider{sess: &fakeIDSession{ibanAfter: page}}, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)
	if err != nil {
		t.Fatalf("iban_verify: %v", err)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(job.Result), &res)
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	return res, app.IdentityDone()
}

// 1.7: the shadow verdict is logged beside Go's and changes nothing. Its line has
// names and flag codes only: no IBAN, no CNIC.
func TestContractShadowLogsTheIBANVerdict(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "")
	l := captureLogs(t)
	res, done := runIBAN(t, page50IBANFlagN)
	if res["ok"] != true || res["iban_verified"] != false || !done {
		t.Fatalf("result %v, identity done %v", res, done)
	}
	got := l.lines("[contracts] shadow")
	if len(got) != 1 {
		t.Fatalf("shadow lines: %q", got)
	}
	line := got[0]
	for _, want := range []string{"page=50", "action=verify_iban", "account=ASN", "go=warned", "contract=pending", "agree=yes", "blocks_submit=false", "raast_flag=pending(N)", "application=app1"} {
		if !strings.Contains(line, want) {
			t.Errorf("line lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "PK36") || strings.Contains(line, "1123456702") || strings.Contains(line, "4210100000011") {
		t.Fatalf("line carries a value: %s", line)
	}
}

// The shadow shows where Go and the contract differ: Go takes the image's tick,
// the contract has no flag to read, so it says unknown, and the job is as before.
func TestContractShadowShowsTheDifference(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "")
	l := captureLogs(t)
	res, done := runIBAN(t, page50IBANImageOnly)
	if _, warned := res["iban_verified"]; warned || !done {
		t.Fatalf("Go's decision changed: %v", res)
	}
	got := l.lines("action=verify_iban")
	if len(got) != 1 || !strings.Contains(got[0], "go=verified") || !strings.Contains(got[0], "contract=unread") || !strings.Contains(got[0], "agree=unknown") || !strings.Contains(got[0], "raast_flag=missing") {
		t.Fatalf("shadow: %q", got)
	}
}

// KYC_CONTRACTS_SHADOW=off: no line, same job.
func TestContractShadowOff(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_SHADOW", "off")
	l := captureLogs(t)
	if res, done := runIBAN(t, page50IBANFlagN); res["iban_verified"] != false || !done {
		t.Fatalf("result %v", res)
	}
	if got := l.lines("[contracts]"); len(got) != 0 {
		t.Fatalf("lines with the shadow off: %q", got)
	}
}

// Normal step 1: CDC moved the applicant to step 2, but step 1 still reads the
// liveness flag N. Go calls step 1 cleared; the contract (D5) does not.
func normalStep1Session() *fakeIDSession {
	return &fakeIDSession{page50: page50New("NOR", "", false, "N"), bioNextStep: "2", page50After: page50New("NOR", "10/03/2020", true, "N")}
}

func runIssueDate(t *testing.T) (map[string]any, error) {
	t.Helper()
	st := newIDStore(t)
	got, err := runIdentityJob(t, st, &wizardProvider{sess: normalStep1Session(), instance: "INST"}, `{"password":"pw","sub_step":"issue_date","issue_date":"2020-03-10"}`)
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	return res, err
}

func TestContractShadowStep1Disagreement(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "")
	l := captureLogs(t)
	res, err := runIssueDate(t)
	if err != nil || res["next"] != "identity" {
		t.Fatalf("shadow changed the job: %v %v", err, res)
	}
	got := l.lines("action=next")
	if len(got) != 1 || !strings.Contains(got[0], "account=NOR") || !strings.Contains(got[0], "go=cleared") || !strings.Contains(got[0], "contract=failed") || !strings.Contains(got[0], "agree=no") ||
		!strings.Contains(got[0], "step_advanced=proven(50.2)") || !strings.Contains(got[0], "date_locked=proven(disabled)") || !strings.Contains(got[0], "liveness_done=failed(N)") {
		t.Fatalf("shadow: %q", got)
	}
}

// 1.8: enforcement is off unless KYC_CONTRACTS_ENFORCE_P50 is on.
func TestPage50EnforcementIsOffByDefault(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "")
	if contractsEnforceP50() {
		t.Fatal("enforcement on without the flag")
	}
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "on")
	if !contractsEnforceP50() {
		t.Fatal("the flag does not turn it on")
	}
}

// 1.8, step 1: under enforcement the contract decides; the Normal applicant with
// the liveness flag N goes to the liveness check, not on to email.
func TestPage50EnforcementStep1(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "on")
	res, err := runIssueDate(t)
	if err != nil {
		t.Fatalf("issue_date: %v", err)
	}
	if res["next"] != "biometric" || res["liveness_required"] != true {
		t.Fatalf("result: %v", res)
	}
}

// 1.8, IBAN: under enforcement N stays warn-and-continue (D4, blocks_submit
// false): the job succeeds and identity is done. Y is verified. A page with no flag
// but CDC's own verified image counts as verified (F25, owner 2026-11-27: option a
// with a positive-signal guardrail; it was a warning until then); with no positive
// signal it is still the warning (TestEnforcedIBANUnreadNeedsAPositiveSignal).
func TestPage50EnforcementIBANNeverBlocks(t *testing.T) {
	t.Setenv("KYC_CONTRACTS_ENFORCE_P50", "on")
	res, done := runIBAN(t, page50IBANFlagN)
	if res["ok"] != true || res["iban_verified"] != false || !done || !strings.Contains(res["detail"].(string), "has not been verified") {
		t.Fatalf("N: %v, identity done %v", res, done)
	}
	res, done = runIBAN(t, page50IBANVerified)
	if _, warned := res["iban_verified"]; warned || res["ok"] != true || !done {
		t.Fatalf("Y: %v", res)
	}
	res, done = runIBAN(t, page50IBANImageOnly)
	if _, warned := res["iban_verified"]; warned || res["ok"] != true || !done { // F25: the verified image counts
		t.Fatalf("no flag: %v, identity done %v", res, done)
	}
}
