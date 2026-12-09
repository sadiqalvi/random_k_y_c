package store

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

// Documents are stored sealed, read back whole, refused without a sealer, and
// gone after their keep date (owner, 2026-10-28: encrypted, kept a week).
func TestPostgres_DocumentsSealedAndExpire(t *testing.T) {
	p := pgForTest(t)
	ctx := context.Background()
	tenant := "pgdoc-" + NewID()[:8]
	app, err := p.CreateApplication(ctx, Application{Tenant: tenant, CNIC: "42101" + time.Now().Format("150405") + "34", Status: string(ledger.InProgress), AccountType: "ASN"})
	if err != nil {
		t.Fatal(err)
	}
	file := []byte("%PDF-1.4 CNIC FRONT TEST")
	if err := p.SaveDraftDocument(ctx, tenant, app.ID, DraftDocument{Kind: "cnic_front", Filename: "front.pdf", ContentType: "application/pdf", Data: file}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	var sealed bool
	var expires time.Time
	if err := p.pool.QueryRow(ctx, `SELECT data, sealed, expires_at FROM kyc_draft_documents WHERE application_id=$1`, app.ID).Scan(&raw, &sealed, &expires); err != nil {
		t.Fatal(err)
	}
	if !sealed || bytes.Contains(raw, file) {
		t.Fatal("document stored as plain bytes")
	}
	if d := time.Until(expires); d < 6*24*time.Hour || d > 8*24*time.Hour {
		t.Fatalf("kept for %v, want a week", d)
	}
	docs, err := p.ListDraftDocuments(ctx, tenant, app.ID, true)
	if err != nil || len(docs) != 1 || !bytes.Equal(docs[0].Data, file) || docs[0].Size != len(file) {
		t.Fatalf("read back: %v %+v", err, docs)
	}
	unsealed := &Postgres{pool: p.pool}
	if err := unsealed.SaveDraftDocument(ctx, tenant, app.ID, DraftDocument{Kind: "cnic_back", Data: file}); err != ErrDocumentsUnsealed {
		t.Fatalf("stored without a sealer: %v", err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE kyc_draft_documents SET expires_at = now() - interval '1 minute' WHERE application_id=$1`, app.ID); err != nil {
		t.Fatal(err)
	}
	if docs, _ := p.ListDraftDocuments(ctx, tenant, app.ID, false); len(docs) != 0 {
		t.Fatal("an expired document is still listed")
	}
	if n, err := p.PurgeExpiredDocuments(ctx); err != nil || n < 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
}
