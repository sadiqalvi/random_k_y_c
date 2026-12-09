package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

type repairTestStore interface {
	Store
	CDCMaps
	CDCWatch
	CDCWalkStore
	CDCRepairStore
}

func heldOn(t *testing.T, st repairTestStore, page string) Job {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	step := "cdc_repair_" + page
	j, err := st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: step})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := st.ClaimJobFor(ctx, "w-"+page, []string{step})
	if err != nil || claim == nil || claim.ID != j.ID {
		t.Fatalf("claim: %v", err)
	}
	if _, err := st.PinClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.HoldClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts, page); err != nil || !ok {
		t.Fatalf("hold: %v", err)
	}
	return j
}

func renamedIBAN(t *testing.T) *cdcmap.Snapshot {
	t.Helper()
	base := cdcmap.Baseline()
	s, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpRenameField, Page: "50", Key: "iban", Name: "P50_IBAN_NO"}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func continuation(t *testing.T, st repairTestStore, j Job) *Job {
	t.Helper()
	jobs, err := st.ListJobs(context.Background(), j.Tenant, j.ApplicationID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range jobs {
		if jobs[i].CDCContinuationOf == j.ID {
			return &jobs[i]
		}
	}
	return nil
}

func testCDCRepairs(t *testing.T, st repairTestStore) {
	ctx := context.Background()
	base := cdcmap.Baseline()
	// Two pages differ: page 50 (the fix) and page 54 (not fixed by it).
	for _, o := range []cdcmap.Observation{
		{Version: base.Version(), Page: "50", Controls: []cdcmap.ObservedControl{{ID: "P50_NEW_A", Kind: "text", Visible: true}}},
		{Version: base.Version(), Page: "54", Controls: []cdcmap.ObservedControl{{ID: "P54_NEW_B", Kind: "text", Visible: true}}},
	} {
		if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	j50, j54 := heldOn(t, st, "50"), heldOn(t, st, "54")
	open, err := st.OpenCDCChanges(ctx)
	if err != nil || len(open) != 2 || !open[0].Blocking || open[0].Changes[0].Kind != "field_added" {
		t.Fatalf("open: %v %+v", err, open)
	}
	readings, err := st.LatestCDCObservations(ctx, "54", 5)
	if err != nil || len(readings) != 1 || readings[0].Controls[0].ID != "P54_NEW_B" {
		t.Fatalf("readings: %v %+v", err, readings)
	}

	candidate := renamedIBAN(t)
	if err := st.ReleaseCDCRepair(ctx, base.Version(), candidate, []string{"50"}); err != errNotProven {
		t.Fatalf("an unproven map was released: %v", err)
	}
	if err := st.SaveProvenCDCMap(ctx, candidate, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseCDCRepair(ctx, "stale", candidate, []string{"50"}); err != ErrConflict {
		t.Fatalf("stale base: %v", err)
	}
	if err := st.ReleaseCDCRepair(ctx, base.Version(), candidate, []string{"50"}); err != nil {
		t.Fatal(err)
	}
	active, previous, _ := st.ActiveCDCRelease(ctx)
	if active != candidate.Version() || previous != base.Version() {
		t.Fatalf("release: %.12s %.12s", active, previous)
	}
	// Page 54's change was carried to the new map: its job keeps waiting.
	open, _ = st.OpenCDCChanges(ctx)
	if len(open) != 1 || open[0].Page != "54" || open[0].Version != candidate.Version() {
		t.Fatalf("carried: %+v", open)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "54"); !blocked {
		t.Fatal("page 54 released by a page-50 fix")
	}
	if c := continuation(t, st, j50); c == nil || c.CDCMapVersion != candidate.Version() || c.Status != JobPending {
		t.Fatalf("page 50 job did not continue: %+v", c)
	}
	if c := continuation(t, st, j54); c != nil {
		t.Fatalf("page 54 job continued: %+v", c)
	}

	// Rollback: back to base, page 50's change reopened, nothing resumes on it.
	if err := st.RollbackCDCRepair(ctx, base.Version(), candidate.Version(), []string{"50"}); err != ErrConflict {
		t.Fatalf("rollback from a map that is not active: %v", err)
	}
	if err := st.RollbackCDCRepair(ctx, candidate.Version(), base.Version(), []string{"50"}); err != nil {
		t.Fatal(err)
	}
	active, _, _ = st.ActiveCDCRelease(ctx)
	if active != base.Version() {
		t.Fatalf("rollback: %.12s", active)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); !blocked {
		t.Fatal("page 50 not waiting again after the rollback")
	}

	// Rule changes: non-blocking, resolvable; a blocking change is not.
	fp := TestIdentityFingerprint("4210000000001")
	if err := st.SyncCDCTestIdentities(ctx, []CDCTestIdentity{{Fingerprint: fp, Label: "a", Stage: StageApproved}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncCDCTestIdentities(ctx, []CDCTestIdentity{{Fingerprint: fp, Label: "a2", Stage: StageRegistered}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCDCWalkFlags(ctx, fp, base.Version(), "50", map[string]string{"email": "needed"}); err != nil {
		t.Fatal(err)
	}
	changes, err := st.RecordCDCWalkFlags(ctx, fp, base.Version(), "50", map[string]string{"email": "verified"})
	if err != nil || len(changes) != 1 {
		t.Fatalf("flags: %v %+v", err, changes)
	}
	open, _ = st.OpenCDCChanges(ctx)
	var rule, structural string
	for _, e := range open {
		if !e.Blocking {
			rule = e.ID
		} else if e.Page == "50" {
			structural = e.ID
		}
	}
	if rule == "" || structural == "" {
		t.Fatalf("open after flags: %+v", open)
	}
	if err := st.ResolveCDCChanges(ctx, []string{structural}); err != ErrConflict {
		t.Fatalf("a blocking change was resolved without a release: %v", err)
	}
	if err := st.ResolveCDCChanges(ctx, []string{rule}); err != nil {
		t.Fatal(err)
	}

	// Ledger: the stage never moves back; a sign-up is spent once.
	ids, _ := st.CDCTestIdentities(ctx)
	if len(ids) != 1 || ids[0].Stage != StageApproved || ids[0].Label != "a2" || ids[0].Flags["email"] != "verified" {
		t.Fatalf("ledger: %+v", ids)
	}
	fresh := TestIdentityFingerprint("4210000000002")
	if err := st.SyncCDCTestIdentities(ctx, []CDCTestIdentity{{Fingerprint: fresh, Label: "f", Stage: StageFresh}}); err != nil {
		t.Fatal(err)
	}
	use := CDCIdentityUse{Repair: "r1", Page: "63", Proof: "write", At: time.Now().UTC()}
	if err := st.RecordCDCTestIdentityUse(ctx, fresh, use, true); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCDCTestIdentityUse(ctx, fresh, use, true); err != ErrConflict {
		t.Fatalf("a sign-up was spent twice: %v", err)
	}
	ids, _ = st.CDCTestIdentities(ctx)
	for _, id := range ids {
		if id.Fingerprint == fresh && (!id.SignupUsed || id.Stage != StageRegistered || len(id.Uses) != 1) {
			t.Fatalf("spent identity: %+v", id)
		}
	}

	// Budget per provider per Karachi day.
	day := time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if ok, err := st.ReserveRepairRequest(ctx, "gemini", day, 2); err != nil || !ok {
			t.Fatalf("reserve %d: %v", i, err)
		}
	}
	if ok, _ := st.ReserveRepairRequest(ctx, "gemini", day, 2); ok {
		t.Fatal("budget exceeded")
	}
	if ok, _ := st.ReserveRepairRequest(ctx, "openrouter", day, 2); !ok {
		t.Fatal("providers share a budget")
	}
	if ok, _ := st.ReserveRepairRequest(ctx, "gemini", day.Add(24*time.Hour), 2); !ok {
		t.Fatal("budget did not reset the next day")
	}

	// Repair rows round-trip.
	rep := CDCRepair{ID: RepairID(base.Version(), "54", []string{open[0].ID}), BaseVersion: base.Version(), Page: "54", ChangeIDs: []string{open[0].ID}, Status: RepairHeldForOwner, Decisions: json.RawMessage(`{"blocking":true}`), Summary: "s"}
	if err := st.SaveCDCRepair(ctx, rep); err != nil {
		t.Fatal(err)
	}
	rep.Status, rep.PRURL = RepairConfirmed, "https://example.test/pr/1"
	if err := st.SaveCDCRepair(ctx, rep); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListCDCRepairs(ctx, 10)
	if err != nil || len(list) != 1 || list[0].Status != RepairConfirmed || list[0].PRURL == "" || list[0].Page != "54" {
		t.Fatalf("repairs: %v %+v", err, list)
	}
}

func TestMemoryCDCRepairs(t *testing.T)   { testCDCRepairs(t, NewMemory()) }
func TestPostgresCDCRepairs(t *testing.T) { testCDCRepairs(t, cdcPostgresForTest(t)) }

func TestPostgresCDCOutcomesSinceAreLiveJobsOnly(t *testing.T) {
	st := cdcPostgresForTest(t)
	ctx := context.Background()
	base := cdcmap.Baseline()
	since := time.Now().Add(-time.Minute)
	if err := st.RecordCDCWalkObservation(ctx, cdcmap.Observation{Version: base.Version(), Page: "50", Outcome: "success"}); err != nil {
		t.Fatal(err)
	}
	out, err := st.CDCOutcomesSince(ctx, base.Version(), []string{"50"}, since)
	if err != nil || len(out) != 0 {
		t.Fatalf("a walk reading counted as a live outcome: %v %+v", err, out)
	}
}
