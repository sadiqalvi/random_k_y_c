package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// known-issues #558: opening a paused test account's application signs nobody in to CDC;
// the answer still carries status_check, and active again it is read as before.
func TestStatusCheckOnView_PausedTestAccount(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	const cnic = "4210100000011"
	a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: cnic, BrokerCode: "00208", Status: string(ledger.Submitted)})
	if err != nil {
		t.Fatal(err)
	}
	fp := store.TestIdentityFingerprint(cnic)
	if err := st.SaveCDCTestAccount(ctx, store.CDCTestAccount{Fingerprint: fp, Label: "paused-one", Stage: store.StageBrokerDone, Sealed: []byte("x"), Active: false}); err != nil {
		t.Fatal(err)
	}
	view := func() (checking bool, scans int) {
		t.Helper()
		rec := do(t, h, "GET", "/v1/kyc/applications/"+a.ID, "", "good", "s3cret")
		var out struct {
			StatusCheck *StatusCheck `json:"status_check"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.StatusCheck == nil {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		jobs, _ := st.ListJobs(ctx, "t1", a.ID)
		return out.StatusCheck.Checking, len(jobs)
	}
	if checking, scans := view(); checking || scans != 0 {
		t.Fatalf("paused: checking %v, %d scans", checking, scans)
	}
	if err := st.SetCDCTestAccountActive(ctx, fp, true); err != nil {
		t.Fatal(err)
	}
	if checking, scans := view(); !checking || scans != 1 {
		t.Fatalf("active again: checking %v, %d scans", checking, scans)
	}
}
