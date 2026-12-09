package steps

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// TestAccountStatusPassword wraps the vault's Prepare hook for the status check
// only (StatusScanStep): when the vault has no password for the application
// (none parked, none retained) and its CNIC is one of the owner's test accounts
// with a saved password (admin dashboard), that password is used. Owner,
// 2026-10-31: the earlier version submitted 4210156297009 with wrong documents;
// its 30-minute checks and remarks are to be tested on the new version, and the
// earlier version may not have kept the password. Every other step, and every
// applicant who is not a test account, is unchanged.
func TestAccountStatusPassword(next func(context.Context, store.Job) (store.Job, error), st store.Store, sealer store.DocumentSealer) func(context.Context, store.Job) (store.Job, error) {
	ts, ok := st.(store.CDCTestAccountStore)
	if !ok || sealer == nil {
		return next
	}
	return func(ctx context.Context, job store.Job) (store.Job, error) {
		if next != nil {
			var err error
			if job, err = next(ctx, job); err != nil {
				return job, err
			}
		}
		if job.Step != StatusScanStep {
			return job, nil
		}
		var obj map[string]json.RawMessage
		if len(job.Payload) > 0 && json.Unmarshal(job.Payload, &obj) != nil {
			return job, nil
		}
		if obj == nil {
			obj = map[string]json.RawMessage{}
		}
		if hasNonEmptyString(obj["password"]) {
			return job, nil
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return job, nil
		}
		password, err := testAccountPassword(ctx, ts, sealer, app.CNIC)
		if err != nil || password == "" {
			return job, nil
		}
		if err := setString(obj, "password", password); err != nil {
			return job, err
		}
		merged, err := json.Marshal(obj)
		if err != nil {
			return job, err
		}
		job.Payload = merged
		return job, nil
	}
}

// testAccountPassword is the saved password of the owner's test account with
// this CNIC ("" when it is not one).
func testAccountPassword(ctx context.Context, ts store.CDCTestAccountStore, sealer store.DocumentSealer, cnic string) (string, error) {
	fp := store.TestIdentityFingerprint(cnic)
	accounts, err := ts.CDCTestAccounts(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range accounts {
		if a.Fingerprint != fp {
			continue
		}
		_, password, _, err := store.OpenTestAccount(ctx, sealer, a)
		return password, err
	}
	return "", nil
}

// ManagedRepairIdentities is the repair agent's view of the owner's test
// accounts in the database: the password is opened only when a proof signs in.
func ManagedRepairIdentities(ctx context.Context, st store.Store, sealer store.DocumentSealer) ([]autorepair.Identity, error) {
	ts, ok := st.(store.CDCTestAccountStore)
	if !ok || sealer == nil {
		return nil, nil
	}
	accounts, err := ts.CDCTestAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []autorepair.Identity
	for _, a := range accounts {
		if !a.Active || len(a.Sealed) == 0 {
			continue
		}
		cnic, password, _, err := store.OpenTestAccount(ctx, sealer, a)
		if err != nil {
			return nil, errors.New("test accounts unreadable")
		}
		if password == "" {
			continue
		}
		account := a
		out = append(out, autorepair.Identity{Label: a.Label, Stage: a.Stage, CNIC: cnic, Fingerprint: a.Fingerprint,
			PasswordFrom: func(ctx context.Context) (string, error) {
				_, p, _, err := store.OpenTestAccount(ctx, sealer, account)
				return p, err
			}})
	}
	return out, nil
}
