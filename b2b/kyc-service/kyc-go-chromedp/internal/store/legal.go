package store

import (
	"context"
	_ "embed"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/legal"
)

//go:embed migrations/0023_legal_documents.sql
var legalDocumentsSQL string

func (m *Memory) SaveLegalDocument(_ context.Context, d legal.Document) (bool, error) {
	if d.ID == "" || d.Version == "" {
		return false, errors.New("invalid legal document")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.legalDocs == nil {
		m.legalDocs = map[string][]legal.Document{}
	}
	for _, o := range m.legalDocs[d.ID] {
		if o.Version == d.Version {
			return false, nil
		}
	}
	m.legalDocs[d.ID] = append(m.legalDocs[d.ID], d)
	return true, nil
}

func (m *Memory) LegalDocuments(context.Context) ([]legal.Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]legal.Document, 0, len(m.legalDocs))
	for _, versions := range m.legalDocs {
		out = append(out, versions[len(versions)-1])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out, nil
}

func (m *Memory) LegalDocument(_ context.Context, id string) (legal.Document, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	versions := m.legalDocs[id]
	if len(versions) == 0 {
		return legal.Document{}, false, nil
	}
	return versions[len(versions)-1], true, nil
}

func (m *Memory) LegalSyncedAt(context.Context) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.legalSynced, nil
}

func (m *Memory) SetLegalSyncedAt(_ context.Context, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.legalSynced = at
	return nil
}

func (p *Postgres) SaveLegalDocument(ctx context.Context, d legal.Document) (bool, error) {
	if d.ID == "" || d.Version == "" {
		return false, errors.New("invalid legal document")
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO kyc_legal_documents(id,version,title,source,draft,markdown,fetched_at) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(id,version) DO NOTHING`,
		d.ID, d.Version, d.Title, d.Source, d.Draft, d.Markdown, d.FetchedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

const legalDocumentCols = `id,version,title,source,draft,markdown,fetched_at`

func scanLegalDocument(row pgx.Row) (legal.Document, error) {
	var d legal.Document
	err := row.Scan(&d.ID, &d.Version, &d.Title, &d.Source, &d.Draft, &d.Markdown, &d.FetchedAt)
	return d, err
}

func (p *Postgres) LegalDocuments(ctx context.Context) ([]legal.Document, error) {
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT ON (id) `+legalDocumentCols+` FROM kyc_legal_documents ORDER BY id, fetched_at DESC, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []legal.Document{}
	for rows.Next() {
		d, err := scanLegalDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out, rows.Err()
}

func (p *Postgres) LegalDocument(ctx context.Context, id string) (legal.Document, bool, error) {
	d, err := scanLegalDocument(p.pool.QueryRow(ctx, `SELECT `+legalDocumentCols+` FROM kyc_legal_documents WHERE id=$1 ORDER BY fetched_at DESC, version LIMIT 1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return legal.Document{}, false, nil
	}
	return d, err == nil, err
}

func (p *Postgres) LegalSyncedAt(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := p.pool.QueryRow(ctx, `SELECT synced_at FROM kyc_legal_sync WHERE singleton`).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return at, err
}

func (p *Postgres) SetLegalSyncedAt(ctx context.Context, at time.Time) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_legal_sync(singleton,synced_at) VALUES(TRUE,$1) ON CONFLICT(singleton) DO UPDATE SET synced_at=EXCLUDED.synced_at`, at)
	return err
}

func (m *Memory) SaveLegalForm(_ context.Context, f legal.Form) (bool, error) {
	if f.Name == "" || f.Version == "" {
		return false, errors.New("invalid legal form")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.legalForms == nil {
		m.legalForms = map[string][]legal.Form{}
	}
	for _, o := range m.legalForms[f.Name] {
		if o.Version == f.Version {
			return false, nil
		}
	}
	m.legalForms[f.Name] = append(m.legalForms[f.Name], f)
	return true, nil
}

func (m *Memory) LegalForms(context.Context) ([]legal.Form, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]legal.Form, 0, len(m.legalForms))
	for _, versions := range m.legalForms {
		out = append(out, versions[len(versions)-1])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *Memory) LegalForm(_ context.Context, name string) (legal.Form, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	versions := m.legalForms[name]
	if len(versions) == 0 {
		return legal.Form{}, false, nil
	}
	return versions[len(versions)-1], true, nil
}

func (p *Postgres) SaveLegalForm(ctx context.Context, f legal.Form) (bool, error) {
	if f.Name == "" || f.Version == "" {
		return false, errors.New("invalid legal form")
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO kyc_legal_forms(name,version,source,content,fetched_at) VALUES($1,$2,$3,$4,$5) ON CONFLICT(name,version) DO NOTHING`, f.Name, f.Version, f.Source, f.Content, f.FetchedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) LegalForms(ctx context.Context) ([]legal.Form, error) {
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT ON (name) name,version,source,content,fetched_at FROM kyc_legal_forms ORDER BY name, fetched_at DESC, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []legal.Form{}
	for rows.Next() {
		var f legal.Form
		if err := rows.Scan(&f.Name, &f.Version, &f.Source, &f.Content, &f.FetchedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (p *Postgres) LegalForm(ctx context.Context, name string) (legal.Form, bool, error) {
	var f legal.Form
	err := p.pool.QueryRow(ctx, `SELECT name,version,source,content,fetched_at FROM kyc_legal_forms WHERE name=$1 ORDER BY fetched_at DESC, version LIMIT 1`, name).Scan(&f.Name, &f.Version, &f.Source, &f.Content, &f.FetchedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return legal.Form{}, false, nil
	}
	return f, err == nil, err
}
