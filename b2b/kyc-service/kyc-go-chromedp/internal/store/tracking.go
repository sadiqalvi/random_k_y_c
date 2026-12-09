package store

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// TrackingStore keeps the application's broker and CDC reading current, and lists
// a partner's KYC keys (the Broker API dashboard's KYC pages read these).
type TrackingStore interface {
	// RecordCDCStatus stores CDC's own status text, reference (TRAN_ID) and
	// discrepancy rows as last read (nil discrepancies = none flagged).
	RecordCDCStatus(ctx context.Context, tenant, id, status, reference string, discrepancies json.RawMessage, at time.Time) error
	// TouchActivity stamps last_activity_at (a step, a draft save, a submit).
	TouchActivity(ctx context.Context, tenant, id string, at time.Time) error
	// SetLastError records (msg != "") or clears (msg == "") the application's
	// last problem, e.g. the submission runner's "action required".
	SetLastError(ctx context.Context, tenant, id, msg string) error
	// ListAPIKeys returns a partner's KYC keys (active and revoked), newest first.
	ListAPIKeys(ctx context.Context, partnerID string) ([]APIKey, error)
	// RevokeAPIKey deactivates one of the partner's keys; false when none matched.
	RevokeAPIKey(ctx context.Context, partnerID, id string) (bool, error)
}

// ---- Memory ----

func (m *Memory) RecordCDCStatus(_ context.Context, tenant, id, status, reference string, discrepancies json.RawMessage, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.CDCStatus, a.CDCReference = status, reference
	a.Discrepancies = append(json.RawMessage(nil), discrepancies...)
	t := at.UTC()
	a.CDCCheckedAt = &t
	m.apps[id] = a
	return nil
}

func (m *Memory) TouchActivity(_ context.Context, tenant, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	t := at.UTC()
	a.LastActivityAt = &t
	m.apps[id] = a
	return nil
}

func (m *Memory) SetLastError(_ context.Context, tenant, id, msg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.LastError = msg
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	return nil
}

func (m *Memory) ListAPIKeys(_ context.Context, partnerID string) ([]APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIKey
	for _, k := range m.keys {
		if k.PartnerID == partnerID {
			k.KeyHash = ""
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) RevokeAPIKey(_ context.Context, partnerID, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for prefix, k := range m.keys {
		if k.ID == id && k.PartnerID == partnerID {
			k.IsActive = false
			m.keys[prefix] = k
			return true, nil
		}
	}
	return false, nil
}

// ---- Postgres ----

func (p *Postgres) RecordCDCStatus(ctx context.Context, tenant, id, status, reference string, discrepancies json.RawMessage, at time.Time) error {
	var disc any
	if len(discrepancies) > 0 && string(discrepancies) != "null" {
		disc = string(discrepancies)
	}
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications
		SET cdc_status=NULLIF($3,''), cdc_reference=COALESCE(NULLIF($4,''), cdc_reference),
		    discrepancies=$5::jsonb, cdc_checked_at=$6
		WHERE id=$1 AND tenant=$2`, id, tenant, status, reference, disc, at.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) TouchActivity(ctx context.Context, tenant, id string, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET last_activity_at=$3 WHERE id=$1 AND tenant=$2`, id, tenant, at.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) SetLastError(ctx context.Context, tenant, id, msg string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET last_error=NULLIF($3,''), updated_at=now() WHERE id=$1 AND tenant=$2`, id, tenant, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListAPIKeys(ctx context.Context, partnerID string) ([]APIKey, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, prefix, partner_id, COALESCE(label,''), scopes, environment, is_active, last_used, created_at,
		       COALESCE(trading_key_id,''), COALESCE(trading_key_label,''), COALESCE(broker_code,''), partner_ui
		FROM kyc_api_keys WHERE partner_id=$1 ORDER BY created_at DESC`, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		var k APIKey
		var scopes []byte
		if err := rows.Scan(&k.ID, &k.Prefix, &k.PartnerID, &k.Label, &scopes, &k.Environment, &k.IsActive, &k.LastUsed, &k.CreatedAt,
			&k.TradingKeyID, &k.TradingKeyLabel, &k.BrokerCode, &k.PartnerUI); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(scopes, &k.Scopes)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (p *Postgres) RevokeAPIKey(ctx context.Context, partnerID, id string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_api_keys SET is_active=FALSE WHERE id=$1 AND partner_id=$2`, id, partnerID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
