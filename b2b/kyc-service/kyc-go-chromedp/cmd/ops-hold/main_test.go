package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The team's tool (D5) on a held submission: list, show, a refused replay, a replay, the
// breaker. No CNIC in what it prints, the error masked.
func TestOpsHoldCLI(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	out := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := run(ctx, st, args, &b)
		return b.String(), err
	}
	if got, err := out("list"); err != nil || !strings.Contains(got, "No submission is held") || !strings.Contains(got, "not tripped") {
		t.Fatalf("empty list: %q %v", got, err)
	}
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "PARTNER", CNIC: "4210100000011", BrokerCode: "00208"})
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "submission", Payload: []byte(`{}`)})
	c, _ := st.ClaimJobFor(ctx, "w", nil)
	_, _ = st.HoldClaimedOpsJob(ctx, j.ID, "w", c.Attempts, store.OpsHoldSpec{Fault: "pypsx_filled_field", Signature: "pypsx_filled_field|52|mailing_province",
		Page: "52", Field: "mailing_province", Reason: "submission: held for pyPSX in personal (CNIC 4210100000011)", Build: "b1"})
	got, err := out("list")
	if err != nil || !strings.Contains(got, j.ID) || !strings.Contains(got, "mailing_province") || strings.Contains(got, "4210100000011") {
		t.Fatalf("list: %q %v", got, err)
	}
	if got, err := out("show", j.ID, "--json"); err != nil || !strings.Contains(got, `"fault": "pypsx_filled_field"`) {
		t.Fatalf("show: %q %v", got, err)
	}
	if _, err := out("replay", j.ID); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Fatalf("replay with no name: %v", err)
	}
	if got, err := out("replay", j.ID, "--by", "sadiq", "--why", "province wait fixed"); err != nil || !strings.Contains(got, "replay asked") {
		t.Fatalf("replay: %q %v", got, err)
	}
	if _, err := out("release", j.ID, "--by", "sadiq", "--why", "x"); err == nil || !strings.Contains(err.Error(), "--to-person") {
		t.Fatalf("release without --to-person: %v", err)
	}
	if got, err := out("breaker-status"); err != nil || !strings.Contains(got, "not tripped") {
		t.Fatalf("breaker: %q %v", got, err)
	}
	if _, err := out("nonsense"); err == nil {
		t.Fatal("an unknown command ran")
	}
}
