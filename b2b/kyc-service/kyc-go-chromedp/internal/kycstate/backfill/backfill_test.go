package backfill

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Rows for applications made before 0027: created once with the type on record and
// an empty truth (only the worker fills it); a dry run writes nothing; a second run
// changes nothing.
func TestBackfillIsIdempotentAndWritesNoTruth(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	for i, at := range []string{"NOR", "", "ASN"} {
		if _, err := st.CreateApplication(ctx, store.Application{ID: "a" + string(rune('0'+i)), Tenant: "t1", CNIC: "4210100000" + string(rune('0'+i)) + "11", Status: "IN_PROGRESS", AccountType: at}); err != nil {
			t.Fatal(err)
		}
	}
	dry, err := Run(ctx, st, 0, true)
	if err != nil || dry.Candidates != 3 || dry.Rows != 3 || !dry.DryRun {
		t.Fatalf("dry: %+v %v", dry, err)
	}
	if _, err := st.GetApplicationState(ctx, "t1", "a0"); err != store.ErrNotFound {
		t.Fatalf("a dry run wrote: %v", err)
	}
	r, err := Run(ctx, st, 0, false)
	if err != nil || r.Rows != 3 || r.Errors != 0 {
		t.Fatalf("run: %+v %v", r, err)
	}
	row, _ := st.GetApplicationState(ctx, "t1", "a0")
	if row.RequestedType != "NOR" || string(row.CDCTruth) != `{}` || row.StateVersion != 1 {
		t.Fatalf("row: %+v", row)
	}
	events, _ := st.ListStateEvents(ctx, "t1", "a0", 0)
	if len(events) != 1 || events[0].Actor != store.ActorBackfill || events[0].Type != "state_created" {
		t.Fatalf("events: %+v", events)
	}
	again, err := Run(ctx, st, 0, false)
	if err != nil || again.Candidates != 0 || again.Rows != 0 || again.Proofs != 0 {
		t.Fatalf("second run: %+v %v", again, err)
	}
}

// A file saved before 0027 (Postgres; no proof row): the backfill adds version 1
// with the digest of the sealed file, once.
func TestBackfillPostgresProofsForOldFiles(t *testing.T) {
	dsn := os.Getenv("KYC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("KYC_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	// A schema of its own: the run covers every application it can see.
	admin, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "backfill_test_" + store.NewID()
	if _, err := admin.Pool().Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		t.Fatal(err)
	}
	defer admin.Pool().Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	p, err := store.NewPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	kms, err := vault.NewLocalKMS("backfill-test-master-secret-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	p.SetDocumentSealer(vault.NewBlobSealer(kms), store.DefaultDocumentTTL)
	id, tenant := "bf-"+store.NewID(), "t-"+store.NewID()
	if _, err := p.CreateApplication(ctx, store.Application{ID: id, Tenant: tenant, CNIC: "42101" + store.NewID()[:8], Status: "IN_PROGRESS"}); err != nil {
		t.Fatal(err)
	}
	file := []byte("a file saved before migration 0027")
	if err := p.SaveDraftDocument(ctx, tenant, id, store.DraftDocument{Kind: "signature", Filename: "s.png", ContentType: "image/png", Data: file}); err != nil {
		t.Fatal(err)
	}
	// As before 0027: the bytes and no proof.
	if _, err := p.Pool().Exec(ctx, `DELETE FROM kyc_document_proofs WHERE application_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if _, err := Run(ctx, p, 100000, false); err != nil {
			t.Fatal(err)
		}
	}
	proofs, err := p.ListDocumentProofs(ctx, tenant, id, true)
	if err != nil || len(proofs) != 1 || proofs[0].Version != 1 || proofs[0].SHA256 != store.FileDigest(file) || !proofs[0].Active {
		t.Fatalf("proofs: %+v %v", proofs, err)
	}
	row, err := p.GetApplicationState(ctx, tenant, id)
	if err != nil || !strings.Contains(string(row.CDCTruth), "{}") {
		t.Fatalf("row: %+v %v", row, err)
	}
}
