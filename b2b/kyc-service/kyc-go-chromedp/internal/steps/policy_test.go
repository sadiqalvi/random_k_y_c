package steps

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
	"testing"
)

// An unknown account type stops a job before any credential is opened; Sahulat
// and Normal both run (Normal since 2026-11-12).
func TestPolicyBlocksUnknownTypesBeforeCredentialAccess(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	for _, tc := range []struct {
		at, payload string
		runs        bool
	}{{"BUS", `{}`, false}, {"ASN", `{"answers":{"AccountType":"CORP"}}`, false}, {"NOR", `{}`, true}, {"ASN", `{"answers":{"AccountType":"NOR"}}`, true}} {
		app, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: store.NewID(), AccountType: tc.at})
		called := false
		prep := policyPreparer(st, func(_ context.Context, j store.Job) (store.Job, error) { called = true; return j, nil })
		_, err := prep(ctx, store.Job{Tenant: "t", ApplicationID: app.ID, Payload: []byte(tc.payload)})
		if tc.runs && (err != nil || !called) {
			t.Fatalf("%s %s: err=%v called=%v", tc.at, tc.payload, err, called)
		}
		if !tc.runs && (!worker.IsTerminal(err) || called) {
			t.Fatalf("%s %s: err=%v credential access=%v", tc.at, tc.payload, err, called)
		}
	}
}
