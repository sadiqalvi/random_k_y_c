package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Draft is an application's saved form answers: one JSON object per form section
// (personal, profession, nominee, zakat, fatca, sdd, broker_tag), saved as the
// applicant fills the form in and sent to CDC together by the submission runner.
type Draft struct {
	Sections  map[string]json.RawMessage `json:"sections"`
	UpdatedAt *time.Time                 `json:"updated_at,omitempty"`
}

// DraftDocument is one saved document file (Data is omitted from JSON listings).
type DraftDocument struct {
	Kind        string    `json:"kind"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Size        int       `json:"size"`
	Data        []byte    `json:"-"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DraftStore persists drafts. Every method is tenant-scoped: a missing or
// other-tenant application is ErrNotFound.
type DraftStore interface {
	// SaveDraftSection replaces one section's answers (null or {} deletes it).
	SaveDraftSection(ctx context.Context, tenant, appID, section string, answers json.RawMessage) error
	GetDraft(ctx context.Context, tenant, appID string) (Draft, error)
	SaveDraftDocument(ctx context.Context, tenant, appID string, d DraftDocument) error
	DeleteDraftDocument(ctx context.Context, tenant, appID, kind string) error
	// ListDraftDocuments returns the saved files, by kind; withData loads their bytes.
	ListDraftDocuments(ctx context.Context, tenant, appID string, withData bool) ([]DraftDocument, error)
}

func emptySection(b json.RawMessage) bool {
	s := string(b)
	return len(b) == 0 || s == "null" || s == "{}"
}

// ---- Memory ----

type memDraft struct {
	sections map[string]json.RawMessage
	docs     map[string]DraftDocument
	updated  time.Time
}

// draftFor returns the application's draft (caller holds m.mu).
func (m *Memory) draftFor(tenant, appID string, create bool) (*memDraft, error) {
	a, ok := m.apps[appID]
	if !ok || a.Tenant != tenant {
		return nil, ErrNotFound
	}
	if m.drafts == nil {
		m.drafts = map[string]*memDraft{}
	}
	d := m.drafts[appID]
	if d == nil && create {
		d = &memDraft{sections: map[string]json.RawMessage{}, docs: map[string]DraftDocument{}}
		m.drafts[appID] = d
	}
	return d, nil
}

func (m *Memory) SaveDraftSection(_ context.Context, tenant, appID, section string, answers json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.draftFor(tenant, appID, true)
	if err != nil {
		return err
	}
	if emptySection(answers) {
		delete(d.sections, section)
	} else {
		d.sections[section] = append(json.RawMessage(nil), answers...)
	}
	d.updated = m.now().UTC()
	return nil
}

func (m *Memory) GetDraft(_ context.Context, tenant, appID string) (Draft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.draftFor(tenant, appID, false)
	if err != nil {
		return Draft{}, err
	}
	out := Draft{Sections: map[string]json.RawMessage{}}
	if d == nil {
		return out, nil
	}
	for k, v := range d.sections {
		out.Sections[k] = append(json.RawMessage(nil), v...)
	}
	t := d.updated
	out.UpdatedAt = &t
	return out, nil
}

func (m *Memory) SaveDraftDocument(_ context.Context, tenant, appID string, doc DraftDocument) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.draftFor(tenant, appID, true)
	if err != nil {
		return err
	}
	doc.Data = append([]byte(nil), doc.Data...)
	doc.Size = len(doc.Data)
	doc.UpdatedAt = m.now().UTC()
	d.docs[doc.Kind] = doc
	d.updated = doc.UpdatedAt
	// A new version of the file's proof, never an edit of the old one (#441).
	m.addProofLocked(appID, doc, FileDigest(doc.Data), nil)
	return nil
}

func (m *Memory) DeleteDraftDocument(_ context.Context, tenant, appID, kind string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.draftFor(tenant, appID, false)
	if err != nil {
		return err
	}
	if d == nil {
		return ErrNotFound
	}
	if _, ok := d.docs[kind]; !ok {
		return ErrNotFound
	}
	delete(d.docs, kind)
	m.retireProofLocked(appID, kind)
	return nil
}

func (m *Memory) ListDraftDocuments(_ context.Context, tenant, appID string, withData bool) ([]DraftDocument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.draftFor(tenant, appID, false)
	if err != nil || d == nil {
		return nil, err
	}
	out := make([]DraftDocument, 0, len(d.docs))
	for _, doc := range d.docs {
		if withData {
			doc.Data = append([]byte(nil), doc.Data...)
		} else {
			doc.Data = nil
		}
		out = append(out, doc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out, nil
}

// ---- Postgres ----

func (p *Postgres) ownsApp(ctx context.Context, tenant, appID string) error {
	var one int
	err := p.pool.QueryRow(ctx, `SELECT 1 FROM kyc_applications WHERE id=$1 AND tenant=$2`, appID, tenant).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) SaveDraftSection(ctx context.Context, tenant, appID, section string, answers json.RawMessage) error {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return err
	}
	if emptySection(answers) {
		_, err := p.pool.Exec(ctx, `UPDATE kyc_drafts SET sections = sections - $3::text, updated_at = now()
			WHERE application_id=$1 AND tenant=$2`, appID, tenant, section)
		return err
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO kyc_drafts (application_id, tenant, sections)
		VALUES ($1, $2, jsonb_build_object($3::text, $4::jsonb))
		ON CONFLICT (application_id) DO UPDATE
		SET sections = kyc_drafts.sections || jsonb_build_object($3::text, $4::jsonb), updated_at = now()`,
		appID, tenant, section, string(answers))
	return err
}

func (p *Postgres) GetDraft(ctx context.Context, tenant, appID string) (Draft, error) {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return Draft{}, err
	}
	out := Draft{Sections: map[string]json.RawMessage{}}
	var raw []byte
	var at time.Time
	err := p.pool.QueryRow(ctx, `SELECT sections, updated_at FROM kyc_drafts WHERE application_id=$1 AND tenant=$2`,
		appID, tenant).Scan(&raw, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return Draft{}, err
	}
	if err := json.Unmarshal(raw, &out.Sections); err != nil {
		return Draft{}, err
	}
	out.UpdatedAt = &at
	return out, nil
}

func (p *Postgres) SaveDraftDocument(ctx context.Context, tenant, appID string, d DraftDocument) error {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return err
	}
	// Sealed before it reaches the database, kept docTTL from this upload.
	if p.docs == nil {
		return ErrDocumentsUnsealed
	}
	sealed, err := p.docs.Seal(ctx, documentAAD(tenant, appID, d.Kind), d.Data)
	if err != nil {
		return err
	}
	// The bytes and a new version of the file's proof (migration 0027) in one
	// transaction: a replacement is a new version, never an edit (#441), and the
	// proof outlives the bytes' week (ERRATA E15).
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `
		INSERT INTO kyc_draft_documents (application_id, tenant, kind, filename, content_type, data, sealed, size, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, true, $7, now() + make_interval(secs => $8))
		ON CONFLICT (application_id, kind) DO UPDATE SET filename = EXCLUDED.filename,
			content_type = EXCLUDED.content_type, data = EXCLUDED.data, sealed = true,
			size = EXCLUDED.size, expires_at = EXCLUDED.expires_at, updated_at = now()`,
		appID, tenant, d.Kind, d.Filename, d.ContentType, sealed, len(d.Data), p.docTTL.Seconds()); err != nil {
		return err
	}
	if err := addProof(ctx, tx, tenant, appID, d, FileDigest(d.Data), p.docTTL); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) DeleteDraftDocument(ctx context.Context, tenant, appID, kind string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM kyc_draft_documents WHERE application_id=$1 AND tenant=$2 AND kind=$3`,
		appID, tenant, kind)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// The proof is kept, no longer the person's current file.
	if _, err := tx.Exec(ctx, `UPDATE kyc_document_proofs SET active=false, superseded_at=now() WHERE application_id=$1 AND tenant=$2 AND kind=$3 AND active`, appID, tenant, kind); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ListDraftDocuments(ctx context.Context, tenant, appID string, withData bool) ([]DraftDocument, error) {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return nil, err
	}
	data := `NULL::bytea`
	if withData {
		data = `data`
	}
	// An expired document is gone even before the sweeper deletes it.
	rows, err := p.pool.Query(ctx, `SELECT kind, filename, content_type, COALESCE(size, length(data)), updated_at, sealed, `+data+`
		FROM kyc_draft_documents WHERE application_id=$1 AND tenant=$2 AND (expires_at IS NULL OR expires_at > now()) ORDER BY kind`, appID, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DraftDocument
	for rows.Next() {
		var d DraftDocument
		var sealed bool
		if err := rows.Scan(&d.Kind, &d.Filename, &d.ContentType, &d.Size, &d.UpdatedAt, &sealed, &d.Data); err != nil {
			return nil, err
		}
		if withData && sealed {
			if p.docs == nil {
				return nil, ErrDocumentsUnsealed
			}
			plain, err := p.docs.Open(ctx, documentAAD(tenant, appID, d.Kind), d.Data)
			if err != nil {
				return nil, err
			}
			d.Data = plain
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
