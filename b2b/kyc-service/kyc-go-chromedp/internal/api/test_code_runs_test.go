package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-11-23: the admin saves an IBAN pair for the response checks,
// starts an email or SMS code run on a test account, types CDC's code, and reads
// CDC's answers. A saved password is kept when only the IBANs are saved.
func TestResponseChecksAndCodeRunsForTheAdmin(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).WithTestAccountSealer(xorSealer{}).Router()
	ctx := context.Background()
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"42101-0000000-9","password":"Pw-secret-1","label":"iban-pending","stage":"registered","purpose":"IBAN"}`); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	// IBANs only: the password stays.
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000009","label":"iban-pending","stage":"registered","own_iban":"pk78 bahl 1127 0078 0023 4001","other_iban":"PK32MEZN0001310107513652"}`); rec.Code != 200 {
		t.Fatalf("save IBANs: %d %s", rec.Code, rec.Body)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000009","label":"iban-pending","stage":"registered","own_iban":"PK78BAHL1127007800234001","other_iban":"PK78BAHL1127007800234001"}`); rec.Code != 422 {
		t.Fatalf("the same IBAN twice: %d", rec.Code)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000009","label":"iban-pending","stage":"registered","own_iban":"GB29NWBK60161331926819"}`); rec.Code != 422 {
		t.Fatalf("a foreign IBAN: %d", rec.Code)
	}
	accounts, _ := st.CDCTestAccounts(ctx)
	_, d, _, _ := store.OpenTestAccountDetails(ctx, xorSealer{}, accounts[0])
	if d.Password != "Pw-secret-1" || d.OwnIBAN != "PK78BAHL1127007800234001" || d.OtherIBAN != "PK32MEZN0001310107513652" || accounts[0].Purpose != "IBAN" {
		t.Fatalf("details %+v purpose %q", d, accounts[0].Purpose)
	}
	fp := accounts[0].Fingerprint
	rec := doInternal(t, h, "GET", "/v1/internal/kyc/test-accounts")
	var list struct {
		Accounts []map[string]any `json:"accounts"`
		Limit    int              `json:"limit"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Limit != 10 || list.Accounts[0]["iban_pair_saved"] != true || strings.Contains(rec.Body.String(), "BAHL") {
		t.Fatalf("list: limit %d, %v (IBANs must never be sent back)", list.Limit, list.Accounts[0])
	}

	// A code run: started, one at a time, a code only while it waits.
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/"+fp+"/code-runs", `{"channel":"mobile","value":"0300 1234567"}`); rec.Code != 200 || strings.Contains(rec.Body.String(), "1234567") {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/"+fp+"/code-runs", `{"channel":"email","value":"owner@example.test"}`); rec.Code != 409 {
		t.Fatalf("a second open run: %d", rec.Code)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/"+fp+"/code-runs", `{"channel":"fax","value":"1"}`); rec.Code != 422 {
		t.Fatalf("unknown channel: %d", rec.Code)
	}
	runs, _ := st.TestCodeRuns(ctx, fp, 1)
	if v, err := store.OpenCodeRunValue(ctx, xorSealer{}, runs[0]); err != nil || v != "03001234567" || runs[0].BelongsTo != "Self" {
		t.Fatalf("sealed value %q %v %+v", v, err, runs[0])
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-code-runs/"+runs[0].ID+"/code", `{"code":"123456"}`); rec.Code != 409 {
		t.Fatalf("a code before CDC sent one: %d", rec.Code)
	}
	_, _, _ = st.ClaimTestCodeRun(ctx)
	_ = st.UpdateTestCodeRun(ctx, runs[0].ID, store.CodeRunWaiting, "CDC sent a code")
	if rec := postInternal(t, h, "/v1/internal/kyc/test-code-runs/"+runs[0].ID+"/code", `{"code":"12 34"}`); rec.Code != 422 {
		t.Fatalf("a malformed code: %d", rec.Code)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-code-runs/"+runs[0].ID+"/code", `{"code":"123456"}`); rec.Code != 200 {
		t.Fatalf("code: %d %s", rec.Code, rec.Body)
	}
	stored, _ := st.TakeTestCodeRunCode(ctx, runs[0].ID)
	if strings.Contains(stored, "123456") {
		t.Fatal("the code must be sealed in the store")
	}
	if code, err := store.OpenCodeRunCode(ctx, xorSealer{}, runs[0], stored); err != nil || code != "123456" {
		t.Fatalf("code %q %v", code, err)
	}
	// A fresh account (no CDC sign-in) cannot have a code run.
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000701","label":"fresh-one","stage":"fresh"}`); rec.Code != 200 {
		t.Fatalf("fresh: %d", rec.Code)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/"+store.TestIdentityFingerprint("4210100000701")+"/code-runs", `{"channel":"email","value":"owner@example.test"}`); rec.Code != 422 {
		t.Fatalf("code run on a fresh account: %d", rec.Code)
	}

	// CDC's answers, for the admin and the agents.
	_, _ = st.RecordCDCResponse(ctx, store.CDCResponse{Fingerprint: fp, Label: "iban-pending", Check: "issue_date_wrong", Outcome: store.ResponseRefused, Words: "Incorrect issue date"})
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/cdc-responses?check=issue_date_wrong")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Incorrect issue date") || !strings.Contains(rec.Body.String(), `"wording":"first"`) {
		t.Fatalf("responses: %d %s", rec.Code, rec.Body)
	}
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/test-accounts")
	if !strings.Contains(rec.Body.String(), `"last_checks":[{`) || !strings.Contains(rec.Body.String(), `"code_runs":[{`) {
		t.Fatalf("the list carries each account's checks and code runs: %s", rec.Body)
	}
}
