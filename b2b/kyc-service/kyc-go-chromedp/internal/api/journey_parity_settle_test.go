package api

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// midJob is the rehearsal's moment of 2026-12-03 (162bccff): CDC's truth is written, the
// job that read it still runs, and the old path routes by the sign-in before it.
func midJob(t *testing.T, running bool) (st store.Store, app store.Application, read store.Job, get func(), logged func() string) {
	t.Helper()
	t.Setenv("KYC_STATE_PARITY", "on")
	ctx := context.Background()
	_, st, app, call := hostedFixtureOn(t, "existing")
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"verify_credentials"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"next":"resume"}`)
	_ = st.CompleteJob(ctx, j.ID)
	_ = st.SetCredentialLinked(ctx, app.Tenant, app.ID, true)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "resume:67")
	if running {
		read, _ = st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)})
	}
	yes := true
	asWorker(t, st, app, kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, DateLocked: &yes, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified, IBANFlag: "Y"},
		ReadAt: map[string]time.Time{kycstate.SourceHome: nowUTC(), kycstate.SourcePage50: nowUTC()}})
	buf := &lockedBuf{}
	log.SetOutput(buf)
	settle, every := paritySettle, parityEvery
	paritySettle, parityEvery = 2*time.Second, 20*time.Millisecond
	t.Cleanup(func() { log.SetOutput(os.Stderr); paritySettle, parityEvery = settle, every })
	get = func() {
		t.Helper()
		if rec := call("journey", `{}`); rec.Code != 200 {
			t.Fatalf("answer: %d", rec.Code)
		}
	}
	return st, app, read, get, buf.String
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

// Seen while the job runs: held, then compared when it ends, and explained.
func TestJourneyParityWaitsForTheRunningJob(t *testing.T) {
	st, _, read, get, logged := midJob(t, true)
	get()
	if l := logged(); !strings.Contains(l, "parity-held") || strings.Contains(l, "unexplained=1") {
		t.Fatalf("mid-job:\n%s", l)
	}
	ctx := context.Background()
	_ = st.SetJobResult(ctx, read.ID, `{"next":"form"}`)
	_ = st.CompleteJob(ctx, read.ID)
	eventually(t, "the settled line", func() bool { return strings.Contains(logged(), "parity-settled") })
	if l := logged(); strings.Contains(l, "unexplained=1") || !strings.Contains(l, "source=journey agree=false unexplained=0") {
		t.Fatalf("settled:\n%s", l)
	}
}

// A real difference is still logged unexplained: at once when nothing runs, and after the
// job ends when it stays.
func TestJourneyParityRealDifferenceStillFails(t *testing.T) {
	_, _, _, get, logged := midJob(t, false)
	get()
	if l := logged(); !strings.Contains(l, "unexplained=1") || strings.Contains(l, "parity-held") {
		t.Fatalf("nothing runs, the difference is real:\n%s", l)
	}
}

func TestJourneyParityDifferenceThatStaysStillFails(t *testing.T) {
	st, _, read, get, logged := midJob(t, true)
	get()
	ctx := context.Background()
	_ = st.SetJobResult(ctx, read.ID, `{"next":"resume"}`)
	_ = st.CompleteJob(ctx, read.ID)
	eventually(t, "the unexplained line", func() bool {
		return strings.Contains(logged(), "unexplained=1") && strings.Contains(logged(), "parity-settled")
	})
}

// A job that never ends does not hide it either.
func TestJourneyParityNeverSettlesStillFails(t *testing.T) {
	_, _, _, get, logged := midJob(t, true)
	get()
	eventually(t, "the unexplained line", func() bool {
		return strings.Contains(logged(), "unexplained=1") && strings.Contains(logged(), "parity-settled")
	})
}
