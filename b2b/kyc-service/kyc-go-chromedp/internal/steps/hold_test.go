package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A held test identity never sends page 62 or page 86 (owner, 2026-10-29);
// others are unchanged.
func TestHeldNeverSubmits(t *testing.T) {
	t.Setenv("KYC_HOLD_SUBMIT_CNICS", "42101-0000000-1, 4210199999999")
	if !Held("4210100000001") || !Held("42101-9999999-9") || Held("4210100000002") || Held("") || HeldCount() != 2 {
		t.Fatal("hold list read wrong")
	}
	st := newIDStore(t)
	ctx := context.Background()
	app, _ := st.GetApplication(ctx, "t1", "app1")
	t.Setenv("KYC_HOLD_SUBMIT_CNICS", app.CNIC)
	for _, step := range []string{"broker_tag", "declaration"} {
		job, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: step, Payload: []byte(`{"password":"pw","dialog_url":"https://example.invalid/86"}`)})
		h := BrokerTag(&fakeWarmProvider{sessions: nil, instance: "INST"}, st)
		if step == "declaration" {
			h = Declaration(&fakeWarmProvider{sessions: nil, instance: "INST"}, st)
		}
		err := h(ctx, job)
		if err == nil || !strings.Contains(err.Error(), "Held") {
			t.Fatalf("%s held identity: %v", step, err)
		}
		got, _ := st.GetJob(ctx, "t1", "app1", job.ID)
		if !strings.Contains(got.Result, `"held":true`) || strings.Contains(got.Result, app.CNIC) {
			t.Fatalf("%s result = %s", step, got.Result)
		}
	}
}

// A broker-only hold (owner, 2026-10-30): page 86 goes, page 62 never does.
func TestBrokerOnlyHold(t *testing.T) {
	t.Setenv("KYC_HOLD_SUBMIT_CNICS", "")
	t.Setenv("KYC_HOLD_BROKER_CNICS", "42101-0000000-1")
	if Held("4210100000001") || !BrokerHeld("4210100000001") || BrokerHeld("4210100000002") || BrokerHeldCount() != 1 {
		t.Fatal("broker-only hold read wrong")
	}
	t.Setenv("KYC_HOLD_SUBMIT_CNICS", "4210100000009")
	if !BrokerHeld("4210100000009") {
		t.Fatal("a never-submitted identity must also never reach page 62")
	}
	st := newIDStore(t)
	ctx := context.Background()
	app, _ := st.GetApplication(ctx, "t1", "app1")
	t.Setenv("KYC_HOLD_SUBMIT_CNICS", "")
	t.Setenv("KYC_HOLD_BROKER_CNICS", app.CNIC)
	job, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "broker_tag", Payload: []byte(`{"password":"pw"}`)})
	if err := BrokerTag(&fakeWarmProvider{instance: "INST"}, st)(ctx, job); err == nil || !strings.Contains(err.Error(), "KYC_HOLD_BROKER_CNICS") {
		t.Fatalf("broker_tag ran for a broker-held identity: %v", err)
	}
}
