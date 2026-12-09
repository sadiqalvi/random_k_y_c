package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// asWorker writes a truth the way kyc-worker does (only the worker writes it; this
// test stands in for the worker's reads).
func asWorker(t *testing.T, st store.Store, a store.Application, truth kycstate.CDCTruth) {
	t.Helper()
	if _, err := st.(store.ApplicationStates).UpdateCDCTruth(context.Background(), a.Tenant, a.ID, store.ActorWorker, func(json.RawMessage) (json.RawMessage, store.StateEvent, error) {
		return truth.Encode(), store.StateEvent{Type: "test_read"}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func done(job store.Job, st store.Store, t *testing.T, result string) {
	t.Helper()
	ctx := context.Background()
	if err := st.SetJobResult(ctx, job.ID, result); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
}

func verifiedTruth() kycstate.CDCTruth {
	tr := kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat}
	tr.Page50 = kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified, IBANFlag: "Y"}
	return tr
}

func nowUTC() time.Time { return time.Now().UTC() }

// identityDone: the identity steps finished, as the worker leaves them.
func identityDone(t *testing.T, st store.Store, a *store.Application) {
	ctx := context.Background()
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)})
	done(j, st, t, `{"ok":true,"sub_step":"read_state","next":"form","email_verified":true,"mobile_verified":true,"iban_verified":true}`)
	_ = st.UpdateProgress(ctx, a.Tenant, a.ID, "identity:complete")
	*a, _ = st.GetApplication(ctx, a.Tenant, a.ID)
}

// No canonical state yet (the worker has not read CDC for it): nothing is compared
// and nothing is logged as a difference.
func TestShadowParityWithoutState(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011"})
	if c := s.compareParity(ctx, a, "journey", s.safeJourney(ctx, a), nil); c.ok {
		t.Fatal("compared without a state row")
	}
}
