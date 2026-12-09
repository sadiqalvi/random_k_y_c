package store

import (
	"context"
	_ "embed"
	"errors"
	"time"
)

//go:embed migrations/0018_document_sealing.sql
var documentSealingSQL string

// DocumentSealer encrypts uploaded documents (vault.BlobSealer).
type DocumentSealer interface {
	Seal(ctx context.Context, aad, plain []byte) ([]byte, error)
	Open(ctx context.Context, aad, sealed []byte) ([]byte, error)
}

// DefaultDocumentTTL: uploaded documents are kept a week, then deleted (owner,
// 2026-10-28, "for now"; KYC_DOCUMENT_TTL changes it).
const DefaultDocumentTTL = 7 * 24 * time.Hour

// ErrDocumentsUnsealed: no sealer is configured, so a document is refused rather
// than stored as plain bytes.
var ErrDocumentsUnsealed = errors.New("document storage needs KYC_VAULT_KEY (documents are stored encrypted)")

// SetDocumentSealer turns on document encryption and sets how long documents are
// kept. Both the server (uploads) and the worker (submission reads) set it.
func (p *Postgres) SetDocumentSealer(s DocumentSealer, ttl time.Duration) {
	if ttl <= 0 {
		ttl = DefaultDocumentTTL
	}
	p.docs, p.docTTL = s, ttl
}

func documentAAD(tenant, appID, kind string) []byte {
	return []byte("kyc-document\x00" + tenant + "\x00" + appID + "\x00" + kind)
}

// PurgeExpiredDocuments deletes every document past its keep date.
func (p *Postgres) PurgeExpiredDocuments(ctx context.Context) (int, error) {
	// The same rows as before; each one's proof records that its bytes are gone
	// (migration 0027), so what CDC accepted is still known (ERRATA E15).
	var n int
	err := p.pool.QueryRow(ctx, `
		WITH gone AS (
			DELETE FROM kyc_draft_documents WHERE expires_at IS NOT NULL AND expires_at <= now()
			RETURNING application_id, kind
		), stamped AS (
			UPDATE kyc_document_proofs d SET bytes_purged_at = now() FROM gone g
			WHERE d.application_id = g.application_id AND d.kind = g.kind AND d.active AND d.bytes_purged_at IS NULL
		)
		SELECT count(*) FROM gone`).Scan(&n)
	return n, err
}
