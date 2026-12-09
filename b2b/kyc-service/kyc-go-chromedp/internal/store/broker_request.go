package store

import (
	"context"
	_ "embed"
	"time"
)

//go:embed migrations/0021_broker_request_status.sql
var brokerRequestSQL string

// BrokerRequest is page 62's read-only view of the broker request CDC has
// recorded: its status, the remarks (the intermediary's or CDC's), the status
// date and the request's reference (year-id). Values only, as CDC shows them.
type BrokerRequest struct {
	Status     string `json:"status"`
	Remarks    string `json:"remarks,omitempty"`
	StatusDate string `json:"status_date,omitempty"`
	Reference  string `json:"reference,omitempty"`
}

// BrokerRequestStore keeps the latest reading on the application (owner,
// 2026-10-30: show the submission's current status and all remarks).
// RecordCDCRemarks keeps the remarks and status date of CDC's home row.
type BrokerRequestStore interface {
	RecordBrokerRequest(ctx context.Context, tenant, id string, r BrokerRequest, at time.Time) error
	RecordCDCRemarks(ctx context.Context, tenant, id, remarks, statusDate string) error
}

func (m *Memory) RecordCDCRemarks(_ context.Context, tenant, id, remarks, statusDate string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.CDCRemarks, a.CDCStatusDate = remarks, statusDate
	m.apps[id] = a
	return nil
}

func (p *Postgres) RecordCDCRemarks(ctx context.Context, tenant, id, remarks, statusDate string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET cdc_remarks=NULLIF($3,''), cdc_status_date=NULLIF($4,'')
		WHERE id=$1 AND tenant=$2`, id, tenant, remarks, statusDate)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (m *Memory) RecordBrokerRequest(_ context.Context, tenant, id string, r BrokerRequest, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.BrokerRequestStatus, a.BrokerRequestRemarks, a.BrokerRequestStatusDate = r.Status, r.Remarks, r.StatusDate
	if r.Reference != "" {
		a.BrokerRequestReference = r.Reference
	}
	t := at.UTC()
	a.BrokerRequestCheckedAt = &t
	m.apps[id] = a
	return nil
}

func (p *Postgres) RecordBrokerRequest(ctx context.Context, tenant, id string, r BrokerRequest, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications
		SET broker_request_status=NULLIF($3,''), broker_request_remarks=NULLIF($4,''),
		    broker_request_status_date=NULLIF($5,''),
		    broker_request_reference=COALESCE(NULLIF($6,''), broker_request_reference),
		    broker_request_checked_at=$7
		WHERE id=$1 AND tenant=$2`, id, tenant, r.Status, r.Remarks, r.StatusDate, r.Reference, at.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
