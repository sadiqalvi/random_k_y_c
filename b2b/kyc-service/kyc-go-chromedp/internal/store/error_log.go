package store

import (
	"context"
	_ "embed"
	"errors"
	"sort"
	"time"
)

//go:embed migrations/0025_error_log.sql
var errorLogSQL string

// The partners' error log (owner, 2026-11-21; docs/ERROR_LOG.md). One row per error
// an applicant met: a refused answer or request, or a step that failed on CDC's
// portal. Fixed words only (internal/errlog): never an answer, pyPSX's specific
// message or CDC's own words. Nothing is deleted.

// ErrorEntry is one error, as a partner may see it.
type ErrorEntry struct {
	At            time.Time `json:"at"`
	Tenant        string    `json:"-"`
	ApplicationID string    `json:"application_id,omitempty"`
	Channel       string    `json:"channel,omitempty"` // hosted, secure_fields, api; empty for worker steps
	Source        string    `json:"source"`            // errlog.Source*
	Kind          string    `json:"kind"`              // errlog kinds
	Category      string    `json:"category,omitempty"`
	Page          string    `json:"page,omitempty"`    // pyPSX's form page title
	Section       string    `json:"section,omitempty"` // pyPSX's section title
	Field         string    `json:"field,omitempty"`   // pyPSX's question label
	Code          string    `json:"code,omitempty"`    // PYPSX-2xxx
	Step          string    `json:"step,omitempty"`
	JobID         string    `json:"job_id,omitempty"`
	Outcome       string    `json:"outcome,omitempty"` // a step's: retry, failed, held
}

// ErrorLog keeps the entries.
type ErrorLog interface {
	RecordErrors(ctx context.Context, entries []ErrorEntry) error
	// ErrorsFor lists a partner's entries after since, oldest first; app "" is every
	// application of the partner.
	ErrorsFor(ctx context.Context, tenant, app string, since time.Time, limit int) ([]ErrorEntry, error)
}

func validErrorEntry(e ErrorEntry) error {
	if e.Tenant == "" || e.Source == "" || e.Kind == "" {
		return errors.New("invalid error log entry")
	}
	return nil
}

func (m *Memory) RecordErrors(_ context.Context, entries []ErrorEntry) error {
	for _, e := range entries {
		if err := validErrorEntry(e); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.errLog = append(m.errLog, entries...)
	return nil
}

func (m *Memory) ErrorsFor(_ context.Context, tenant, app string, since time.Time, limit int) ([]ErrorEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ErrorEntry{}
	for _, e := range m.errLog {
		if e.Tenant == tenant && (app == "" || e.ApplicationID == app) && e.At.After(since) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:] // the newest
	}
	return out, nil
}

func (p *Postgres) RecordErrors(ctx context.Context, entries []ErrorEntry) error {
	for _, e := range entries {
		if err := validErrorEntry(e); err != nil {
			return err
		}
		if _, err := p.pool.Exec(ctx, `INSERT INTO kyc_error_log(at,tenant,application_id,channel,source,kind,category,page,section,field,code,step,job_id,outcome) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			e.At, e.Tenant, e.ApplicationID, e.Channel, e.Source, e.Kind, e.Category, e.Page, e.Section, e.Field, e.Code, e.Step, e.JobID, e.Outcome); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) ErrorsFor(ctx context.Context, tenant, app string, since time.Time, limit int) ([]ErrorEntry, error) {
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	// The newest `limit` rows, returned oldest first.
	rows, err := p.pool.Query(ctx, `SELECT at,tenant,application_id,channel,source,kind,category,page,section,field,code,step,job_id,outcome FROM (
		SELECT * FROM kyc_error_log WHERE tenant=$1 AND ($2='' OR application_id=$2) AND at > $3 ORDER BY at DESC LIMIT $4) t ORDER BY at`, tenant, app, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorEntry{}
	for rows.Next() {
		var e ErrorEntry
		if err := rows.Scan(&e.At, &e.Tenant, &e.ApplicationID, &e.Channel, &e.Source, &e.Kind, &e.Category, &e.Page, &e.Section, &e.Field, &e.Code, &e.Step, &e.JobID, &e.Outcome); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
