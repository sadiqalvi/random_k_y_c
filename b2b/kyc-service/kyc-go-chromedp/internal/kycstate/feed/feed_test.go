package feed

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestLoadReadsTruthDraftProofsAndJobs(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app, err := st.CreateApplication(ctx, store.Application{ID: "a1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", AccountType: "NOR"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := Load(ctx, st, app, kycstate.Signals{}, time.Now()); ok {
		t.Fatal("loaded with no state row")
	}
	truth := kycstate.CDCTruth{AuthReady: true, AccountType: kycstate.Normal}
	if _, err := st.UpdateCDCTruth(ctx, "t1", "a1", store.ActorWorker, func(json.RawMessage) (json.RawMessage, store.StateEvent, error) {
		return truth.Encode(), store.StateEvent{Type: "test"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.SaveDraftSection(ctx, "t1", "a1", "personal", json.RawMessage(`{"details":{"a":1}}`))
	_ = st.SaveDraftDocument(ctx, "t1", "a1", store.DraftDocument{Kind: "signature", ContentType: "image/png", Data: []byte("sig")})
	if _, err := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "a1", Step: "submission"}); err != nil {
		t.Fatal(err)
	}
	in, row, ok := Load(ctx, st, app, kycstate.Signals{EmailProved: true}, time.Now())
	if !ok || row.StateVersion != 2 || in.TruthVersion != 2 || in.RequestedType != "NOR" || !in.Truth.AuthReady {
		t.Fatalf("input: %+v %+v", in, row)
	}
	if string(in.Draft["personal"]) == "" || len(in.Documents) != 1 || in.Documents[0].SHA256 != store.FileDigest([]byte("sig")) {
		t.Fatalf("draft and documents: %+v", in)
	}
	if !in.Signals.EmailProved || !in.Signals.SubmissionRunning {
		t.Fatalf("signals: %+v", in.Signals)
	}
	if j, _, ok := Evaluate(ctx, st, app, kycstate.Signals{}, time.Now()); !ok || j.Stage != kycstate.StageSubmitting {
		t.Fatalf("journey: %+v", j)
	}
}
