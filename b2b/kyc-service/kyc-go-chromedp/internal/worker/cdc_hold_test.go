package worker

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func TestPoolCDCHoldDoesNotRetryOrDeadLetter(t *testing.T) {
	m := store.NewMemory()
	j := seed(t, m, "cdc_hold")
	reg := NewRegistry()
	ran := 0
	reg.Register("cdc_hold", func(ctx context.Context, job store.Job) error {
		ran++
		if job.CDCMapVersion == "" || cdcmap.FromContext(ctx).Version() != job.CDCMapVersion {
			t.Error("handler has no durable pin")
		}
		return &cdcmap.HoldError{Page: "52"}
	})
	cfg := testConfig()
	cfg.MaxAttempts = 1
	p := New(m, reg, cfg, nil)
	runUntil(t, p, func() bool { return jobStatus(m, j.Tenant, j.ApplicationID, j.ID) == store.JobWaitingCDC })
	got, err := m.GetJob(context.Background(), j.Tenant, j.ApplicationID, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 1 || got.Attempts != 0 || got.LastError != cdcmap.WaitingDetail {
		t.Fatal("hold spent retries or did not preserve waiting state")
	}
}
