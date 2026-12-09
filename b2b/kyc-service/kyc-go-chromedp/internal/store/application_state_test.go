package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type stateStore interface {
	Store
	ApplicationStates
}

func newStateApp(t *testing.T, st Store, accountType string) (tenant, id string) {
	t.Helper()
	tenant, id = "t-"+NewID(), "app-"+NewID()
	if _, err := st.CreateApplication(context.Background(), Application{ID: id, Tenant: tenant, CNIC: "42101" + NewID()[:8], Status: "IN_PROGRESS", AccountType: accountType}); err != nil {
		t.Fatal(err)
	}
	return tenant, id
}

func put(v string) func(json.RawMessage) (json.RawMessage, StateEvent, error) {
	return func(json.RawMessage) (json.RawMessage, StateEvent, error) {
		return json.RawMessage(`{"profile_status":"` + v + `"}`), StateEvent{Type: "home_read", Page: "1", Verdict: "proven", Payload: json.RawMessage(`{"status":"` + v + `"}`)}, nil
	}
}

func checkApplicationStates(t *testing.T, st stateStore) {
	ctx := context.Background()
	tenant, id := newStateApp(t, st, "NOR")

	// The row: created once, with the application's type; another tenant sees nothing.
	if created, err := st.EnsureApplicationState(ctx, tenant, id, "", ActorBackfill); err != nil || !created {
		t.Fatalf("ensure: %v %v", created, err)
	}
	if created, err := st.EnsureApplicationState(ctx, tenant, id, "ASN", ActorBackfill); err != nil || created {
		t.Fatalf("ensure again: %v %v", created, err)
	}
	row, err := st.GetApplicationState(ctx, tenant, id)
	if err != nil || row.RequestedType != "NOR" || row.StateVersion != 1 || row.CurrentStage != "unknown" {
		t.Fatalf("row: %+v %v", row, err)
	}
	if _, err := st.GetApplicationState(ctx, "other", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant: %v", err)
	}

	// Only the worker writes cdc_truth.
	for _, actor := range []string{ActorAPI, ActorBackfill, ""} {
		if _, err := st.UpdateCDCTruth(ctx, tenant, id, actor, put("DRAFT")); !errors.Is(err, ErrNotWorker) {
			t.Fatalf("actor %q wrote cdc_truth: %v", actor, err)
		}
	}
	row, err = st.UpdateCDCTruth(ctx, tenant, id, ActorWorker, put("DRAFT"))
	if err != nil || row.StateVersion != 2 || !strings.Contains(string(row.CDCTruth), "DRAFT") || row.CDCTruthAt == nil {
		t.Fatalf("worker write: %+v %v", row, err)
	}
	// Nothing to change: no new version.
	row, err = st.UpdateCDCTruth(ctx, tenant, id, ActorWorker, func(json.RawMessage) (json.RawMessage, StateEvent, error) { return nil, StateEvent{}, nil })
	if err != nil || row.StateVersion != 2 {
		t.Fatalf("no-op: %+v %v", row, err)
	}
	// A failed update rolls back: same version, same truth, no event.
	boom := errors.New("boom")
	if _, err := st.UpdateCDCTruth(ctx, tenant, id, ActorWorker, func(json.RawMessage) (json.RawMessage, StateEvent, error) {
		return json.RawMessage(`{"x":1}`), StateEvent{}, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("failed update: %v", err)
	}
	row, _ = st.GetApplicationState(ctx, tenant, id)
	if row.StateVersion != 2 || strings.Contains(string(row.CDCTruth), `"x"`) {
		t.Fatalf("after a failed update: %+v", row)
	}
	events, err := st.ListStateEvents(ctx, tenant, id, 0)
	if err != nil || len(events) != 2 || events[0].Type != "home_read" || events[0].Actor != ActorWorker || events[0].StateVersion != 2 || events[1].Type != "state_created" {
		t.Fatalf("events: %+v %v", events, err)
	}

	// An evaluation of an older version is refused; the current one is kept.
	if err := st.SaveEvaluation(ctx, tenant, id, 1, "form", "test", json.RawMessage(`{"stage":"form"}`)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale evaluation: %v", err)
	}
	if err := st.SaveEvaluation(ctx, tenant, id, 2, "identity", "test", json.RawMessage(`{"stage":"identity"}`)); err != nil {
		t.Fatal(err)
	}
	row, _ = st.GetApplicationState(ctx, tenant, id)
	if row.CurrentStage != "identity" || row.EvaluatedVersion != 2 || row.Evaluator != "test" {
		t.Fatalf("evaluation: %+v", row)
	}

	// Documents: a replacement is a new version; a delete keeps the history (#441).
	first := []byte("first file")
	second := []byte("second file, longer")
	for _, b := range [][]byte{first, second} {
		if err := st.SaveDraftDocument(ctx, tenant, id, DraftDocument{Kind: "cnic_front", Filename: "f.png", ContentType: "image/png", Data: b}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.ListDocumentProofs(ctx, tenant, id, true)
	if err != nil || len(all) != 2 || all[0].Active || all[0].SupersededAt == nil || !all[1].Active || all[1].Version != 2 ||
		all[0].SHA256 != FileDigest(first) || all[1].SHA256 != FileDigest(second) || all[1].Size != len(second) || all[1].CDCSlotStatus != SlotNotSent {
		t.Fatalf("versions: %+v %v", all, err)
	}
	if err := st.RecordDocumentAtCDC(ctx, tenant, id, "cnic_front", "67", SlotListed, time.Now()); err != nil {
		t.Fatal(err)
	}
	active, _ := st.ListDocumentProofs(ctx, tenant, id, false)
	if len(active) != 1 || active[0].CDCSlotStatus != SlotListed || active[0].SlotPage != "67" || active[0].CDCUploadedAt == nil {
		t.Fatalf("at CDC: %+v", active)
	}
	if err := st.RecordDocumentAtCDC(ctx, tenant, id, "cnic_front", "67", "maybe", time.Now()); err == nil {
		t.Fatal("unknown slot status taken")
	}
	if added, err := st.BackfillDocumentProof(ctx, tenant, id, DraftDocument{Kind: "cnic_front", ContentType: "image/png"}, "x", nil); err != nil || added {
		t.Fatalf("backfill over a proof: %v %v", added, err)
	}
	if err := st.DeleteDraftDocument(ctx, tenant, id, "cnic_front"); err != nil {
		t.Fatal(err)
	}
	if active, _ := st.ListDocumentProofs(ctx, tenant, id, false); len(active) != 0 {
		t.Fatalf("active after delete: %+v", active)
	}
	if all, _ := st.ListDocumentProofs(ctx, tenant, id, true); len(all) != 2 {
		t.Fatalf("history after delete: %+v", all)
	}
	if _, err := st.ListDocumentProofs(ctx, "other", id, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant's proofs: %v", err)
	}

	// Two jobs writing at once: one version each, none lost.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.UpdateCDCTruth(ctx, tenant, id, ActorWorker, put("SUBMITTED")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if row, _ := st.GetApplicationState(ctx, tenant, id); row.StateVersion != 10 {
		t.Fatalf("after 8 concurrent writes: version %d, want 10", row.StateVersion)
	}
}

func TestApplicationStatesMemory(t *testing.T) { checkApplicationStates(t, NewMemory()) }

func TestApplicationStatesPostgres(t *testing.T) { checkApplicationStates(t, pgForTest(t)) }

// Migration 0027 is idempotent, and can be dropped and applied again (the tables
// are new; nothing older reads them).
func TestPostgresCanonicalStateMigration(t *testing.T) {
	dsn := emptySchemaDSN(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		p, err := NewPostgres(ctx, dsn)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		p.Close()
	}
	p, err := NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `DROP TABLE kyc_document_proofs; DROP TABLE kyc_state_events; DROP TABLE kyc_application_state;`); err != nil {
		t.Fatal(err)
	}
	p.Close()
	p, err = NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatalf("after the tables were dropped: %v", err)
	}
	defer p.Close()
	var n int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename IN ('kyc_application_state', 'kyc_state_events', 'kyc_document_proofs')`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d of 3 tables, %v", n, err)
	}
}

// ERRATA E15: the bytes are still deleted after their week; the proof says they
// are gone and still says what CDC holds.
func TestPostgresPurgeKeepsTheProof(t *testing.T) {
	p := pgForTest(t)
	ctx := context.Background()
	tenant, id := newStateApp(t, p, "ASN")
	if err := p.SaveDraftDocument(ctx, tenant, id, DraftDocument{Kind: "cnic_back", Filename: "b.png", ContentType: "image/png", Data: []byte("back")}); err != nil {
		t.Fatal(err)
	}
	if err := p.RecordDocumentAtCDC(ctx, tenant, id, "cnic_back", "69", SlotListed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE kyc_draft_documents SET expires_at = now() - interval '1 minute' WHERE application_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if n, err := p.PurgeExpiredDocuments(ctx); err != nil || n < 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if docs, _ := p.ListDraftDocuments(ctx, tenant, id, false); len(docs) != 0 {
		t.Fatalf("bytes still there: %+v", docs)
	}
	proofs, err := p.ListDocumentProofs(ctx, tenant, id, false)
	if err != nil || len(proofs) != 1 || proofs[0].BytesPurgedAt == nil || !proofs[0].BytesGone(time.Now()) || proofs[0].CDCSlotStatus != SlotListed || proofs[0].SHA256 != FileDigest([]byte("back")) {
		t.Fatalf("proof after the purge: %+v %v", proofs, err)
	}
}
