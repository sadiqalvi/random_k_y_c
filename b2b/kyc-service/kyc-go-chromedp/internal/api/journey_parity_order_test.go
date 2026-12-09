package api

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The moment after an existing account's sign-in: CDC's home was read, page 50 was not,
// and no read of it is queued yet. GET journey queues it and answers checking_cdc; the
// parity line must be about that answer, not about the step before the queue, which
// nobody is shown (rehearsal, 2026-12-03: next:resume->issue_date, unexplained).
func TestJourneyParityComparesWhatIsAnswered(t *testing.T) {
	t.Setenv("KYC_STATE_PARITY", "on")
	ctx := context.Background()
	_, st, app, call := hostedFixtureOn(t, "existing")
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"verify_credentials"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"next":"resume"}`)
	_ = st.CompleteJob(ctx, j.ID)
	_ = st.SetCredentialLinked(ctx, app.Tenant, app.ID, true)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "resume:67")
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ReadAt: map[string]time.Time{kycstate.SourceHome: nowUTC()}})

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	rec := call("journey", `{}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"checking_cdc":true`) {
		t.Fatalf("answer: %d %.300s", rec.Code, rec.Body.String())
	}
	line := ""
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "source=journey") && strings.Contains(l, app.ID) {
			line = l
		}
	}
	if !strings.Contains(line, "unexplained=0") || !strings.Contains(line, "next:resume->checking_cdc(page50_read_pending)") {
		t.Fatalf("parity: %q", line)
	}
}
