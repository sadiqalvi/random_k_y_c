package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"
)

// The ops hold's store half (migration 0033), the same on Memory and on Postgres (each
// Postgres run in a schema of its own: ListOpsHolds and the stale hold are global).
func TestOpsHoldStore(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testOpsHoldStore(t, NewMemory()) })
	t.Run("postgres", func(t *testing.T) {
		if pgOrNil(t) == nil {
			t.Skip("KYC_TEST_DATABASE_URL not set")
		}
		testOpsHoldStore(t, cdcPostgresForTest(t))
	})
}

type opsStore interface {
	Store
	OpsHolds
}

func opsApp(t *testing.T, st Store) Application {
	t.Helper()
	a, err := st.CreateApplication(context.Background(), Application{Tenant: "PARTNER_" + NewID()[:6], CNIC: fmt.Sprintf("%013d", rand.Uint64N(1e13)), BrokerCode: "00208"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// opsHeld enqueues a submission, claims it and holds it with spec.
func opsHeld(t *testing.T, st opsStore, a Application, spec OpsHoldSpec) Job {
	t.Helper()
	ctx := context.Background()
	j, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "submission", Payload: []byte(`{"declaration_accepted":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.ClaimJobFor(ctx, "w1", []string{"submission"})
	if err != nil || c == nil || c.ID != j.ID {
		t.Fatalf("claim %v %v", c, err)
	}
	if maps, ok := st.(CDCMaps); ok { // the pin a held job carries (a continuation must not)
		if _, err := maps.PinClaimedCDCJob(ctx, j.ID, "w1", c.Attempts); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := st.HoldClaimedOpsJob(ctx, j.ID, "w2", c.Attempts, spec); err != nil || ok {
		t.Fatalf("another worker's claim held it: %v %v", ok, err)
	}
	if ok, err := st.HoldClaimedOpsJob(ctx, j.ID, "w1", c.Attempts, spec); err != nil || !ok {
		t.Fatalf("hold %v %v", ok, err)
	}
	return j
}

func testOpsHoldStore(t *testing.T, s Store) {
	st := s.(opsStore)
	ctx := context.Background()
	spec := OpsHoldSpec{Fault: "pypsx_filled_field", Signature: "pypsx_filled_field|52|mailing_province", Page: "52", Field: "mailing_province",
		Reason: "submission: held for pyPSX in personal", Build: "abc123def456"}
	a := opsApp(t, st)
	j := opsHeld(t, st, a, spec)

	// Held: never claimed, never reaped, never coalesced away by a newer enqueue of another step.
	if c, _ := st.ClaimJobFor(ctx, "w3", []string{"submission"}); c != nil {
		t.Fatal("a held job was claimed")
	}
	if n, _ := st.RecoverStaleJobs(ctx, 0); n != 0 {
		t.Fatal("a held job was reaped")
	}
	h, err := st.GetOpsHold(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.Status != JobWaitingPyPSX || h.Fault != spec.Fault || h.Signature != spec.Signature || h.Page != "52" || h.Field != "mailing_province" ||
		h.Build != spec.Build || h.HeldAt.IsZero() || h.RetryAt != nil || h.BrokerCode != "00208" || h.Reason != spec.Reason || h.Attempts != 1 {
		t.Fatalf("hold %+v", h)
	}
	list, _ := st.ListOpsHolds(ctx)
	if len(list) != 1 || list[0].JobID != j.ID {
		t.Fatalf("list %+v", list)
	}
	if n, _ := st.CountOpsHolds(ctx, spec.Signature, time.Now().Add(-time.Hour)); n != 1 {
		t.Fatalf("count %d", n)
	}
	if n, _ := st.CountOpsHolds(ctx, spec.Signature, time.Now().Add(time.Hour)); n != 0 {
		t.Fatalf("count in the future %d", n)
	}

	// The replay: asked once; a continuation of the same payload, its map pin cleared.
	if ok, _ := st.RequestOpsReplay(ctx, j.ID, "sadiq", "fixed", "check1"); !ok {
		t.Fatal("replay not recorded")
	}
	if ok, _ := st.RequestOpsReplay(ctx, j.ID, "other", "again", "check2"); ok {
		t.Fatal("a second replay was recorded")
	}
	if h, _ := st.GetOpsHold(ctx, j.ID); h.ReplayBy != "sadiq" || h.ReplayCheckJob != "check1" || h.ReplayRequestedAt == nil {
		t.Fatalf("replay %+v", h)
	}
	if err := st.ClearOpsReplay(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.GetOpsHold(ctx, j.ID); h.ReplayRequestedAt != nil || h.ReplayBy != "" {
		t.Fatalf("replay not cleared %+v", h)
	}
	next, newer, err := st.ContinueOpsHold(ctx, j.ID)
	if err != nil || newer || next == "" {
		t.Fatalf("continue %q %v %v", next, newer, err)
	}
	old, _ := st.GetJob(ctx, a.Tenant, a.ID, j.ID)
	var res struct {
		Next string `json:"next"`
		Job  string `json:"continuation_job_id"`
	}
	_ = json.Unmarshal([]byte(old.Result), &res)
	if old.Status != JobSuperseded || res.Next != "continuing" || res.Job != next {
		t.Fatalf("old %+v", old)
	}
	cont, _ := st.GetJob(ctx, a.Tenant, a.ID, next)
	if cont.Status != JobPending || cont.CDCContinuationOf != j.ID || cont.CDCMapVersion != "" || cont.Step != "submission" || string(cont.Payload) != `{"declaration_accepted": true}` && string(cont.Payload) != `{"declaration_accepted":true}` {
		t.Fatalf("continuation %+v payload %s", cont, cont.Payload)
	}
	if _, _, err := st.ContinueOpsHold(ctx, j.ID); err == nil {
		t.Fatal("continued twice")
	}
	_ = st.CompleteJob(ctx, next) // out of the claims below
	if h, _ := st.GetOpsHold(ctx, j.ID); h.Status != JobSuperseded {
		t.Fatalf("GetOpsHold after the replay %+v", h)
	}
	if list, _ := st.ListOpsHolds(ctx); len(list) != 0 {
		t.Fatalf("still listed %+v", list)
	}

	// A newer submission queued meanwhile wins over the replay.
	b := opsApp(t, st)
	jb := opsHeld(t, st, b, spec)
	newerJob, _ := st.EnqueueJob(ctx, Job{Tenant: b.Tenant, ApplicationID: b.ID, Step: "submission", Payload: []byte(`{}`)})
	if got, _ := st.GetJob(ctx, b.Tenant, b.ID, jb.ID); got.Status != JobWaitingPyPSX {
		t.Fatalf("the enqueue coalesced the held job away: %s", got.Status)
	}
	if id, isNewer, err := st.ContinueOpsHold(ctx, jb.ID); err != nil || !isNewer || id != newerJob.ID {
		t.Fatalf("newer %q %v %v", id, isNewer, err)
	}
	_ = st.CompleteJob(ctx, newerJob.ID)

	// Automatic retry (D1): due after RetryEvery; made runnable once.
	auto := spec
	auto.Fault, auto.Signature, auto.AutoRetry, auto.RetryEvery, auto.RetryFor = "cdc_unavailable", "cdc_unavailable||", true, time.Hour, 24*time.Hour
	c := opsApp(t, st)
	jc := opsHeld(t, st, c, auto)
	hc, _ := st.GetOpsHold(ctx, jc.ID)
	if hc.RetryAt == nil || hc.RetryAt.Sub(hc.HeldAt) < 59*time.Minute || hc.RetryAt.Sub(hc.HeldAt) > 61*time.Minute {
		t.Fatalf("retry at %v held %v", hc.RetryAt, hc.HeldAt)
	}
	if ok, _ := st.ReleaseOpsRetry(ctx, jc.ID, time.Now()); ok {
		t.Fatal("retried before it was due")
	}
	if ok, _ := st.ReleaseOpsRetry(ctx, jc.ID, time.Now().Add(2*time.Hour)); !ok {
		t.Fatal("not retried when due")
	}
	if ok, _ := st.ReleaseOpsRetry(ctx, jc.ID, time.Now().Add(2*time.Hour)); ok {
		t.Fatal("retried twice")
	}
	if got, _ := st.GetJob(ctx, c.Tenant, c.ID, jc.ID); got.Status != JobRetry {
		t.Fatalf("status %s", got.Status)
	}
	// The retry is claimed and held again: the first hold's time is kept.
	cc, _ := st.ClaimJobFor(ctx, "w1", []string{"submission"})
	if cc == nil || cc.ID != jc.ID {
		t.Fatal("claim the retry")
	}
	if ok, _ := st.HoldClaimedOpsJob(ctx, jc.ID, "w1", cc.Attempts, auto); !ok {
		t.Fatal("hold again")
	}
	if again, _ := st.GetOpsHold(ctx, jc.ID); !again.HeldAt.Equal(hc.HeldAt) || again.RetryAt == nil || again.Attempts != 2 {
		t.Fatalf("held again %+v (first %v)", again, hc.HeldAt)
	}

	// Close (CDC already had it) and release (handed back to the person).
	if ok, _ := st.CloseOpsHold(ctx, jc.ID, `{"ok":true}`); !ok {
		t.Fatal("not closed")
	}
	if got, _ := st.GetJob(ctx, c.Tenant, c.ID, jc.ID); got.Status != JobCompleted || got.LastError != "" {
		t.Fatalf("closed %+v", got)
	}
	d := opsApp(t, st)
	jd := opsHeld(t, st, d, spec)
	if ok, _ := st.ReleaseOpsHold(ctx, jd.ID, `{"action_required":true}`, "submission: action required in personal: x"); !ok {
		t.Fatal("not released")
	}
	if got, _ := st.GetJob(ctx, d.Tenant, d.ID, jd.ID); got.Status != JobFailed || got.Result != `{"action_required":true}` {
		t.Fatalf("released %+v", got)
	}
	if ok, _ := st.ReleaseOpsHold(ctx, jd.ID, "", ""); ok {
		t.Fatal("released twice")
	}

	// The reaper's hold: a submission stale after three tries.
	e := opsApp(t, st)
	je, _ := st.EnqueueJob(ctx, Job{Tenant: e.Tenant, ApplicationID: e.ID, Step: "submission", Payload: []byte(`{}`)})
	for i := 0; i < 3; i++ {
		if c, _ := st.ClaimJobFor(ctx, "dead", []string{"submission"}); c == nil || c.ID != je.ID {
			t.Fatal("claim", i)
		}
		if i < 2 {
			if _, err := st.RecoverStaleJobs(ctx, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	time.Sleep(20 * time.Millisecond)
	stale, err := st.HoldStaleSubmissions(ctx, 10*time.Millisecond, 3, OpsHoldSpec{Fault: "worker_interrupted", Signature: "worker_interrupted|submission|", Page: "submission", Build: "b"})
	if err != nil || len(stale) != 1 || stale[0].JobID != je.ID || stale[0].Fault != "worker_interrupted" {
		t.Fatalf("stale %+v %v", stale, err)
	}

	// The watchdog's question: a submission runnable and unclaimed since before.
	f := opsApp(t, st)
	jf, _ := st.EnqueueJob(ctx, Job{Tenant: f.Tenant, ApplicationID: f.ID, Step: "submission", Payload: []byte(`{}`)})
	if w, _ := st.OldestWaitingSubmission(ctx, time.Now().Add(-time.Hour)); w != nil {
		t.Fatalf("waiting an hour: %+v", w)
	}
	if w, _ := st.OldestWaitingSubmission(ctx, time.Now().Add(time.Minute)); w == nil || w.ID != jf.ID {
		t.Fatalf("oldest %+v", w)
	}

	// The audit, newest first, by job or all.
	_ = st.RecordOpsAudit(ctx, OpsAudit{Operator: "kyc-worker", Action: "held", JobID: j.ID, Fault: spec.Fault})
	time.Sleep(5 * time.Millisecond)
	_ = st.RecordOpsAudit(ctx, OpsAudit{Operator: "sadiq", Action: "replay_continued", JobID: j.ID, ContinuationJobID: next, Note: "fixed"})
	got, err := st.ListOpsAudit(ctx, j.ID, 10)
	if err != nil || len(got) != 2 || got[0].Action != "replay_continued" || got[1].Action != "held" || got[0].ContinuationJobID != next {
		t.Fatalf("audit %+v %v", got, err)
	}
	if got, _ := st.ListOpsAudit(ctx, next, 10); len(got) != 1 {
		t.Fatalf("audit by continuation %+v", got)
	}
	if _, err := st.GetOpsHold(ctx, "nope"); err != ErrNotFound {
		t.Fatalf("unknown hold: %v", err)
	}
}
