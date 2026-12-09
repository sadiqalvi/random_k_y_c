package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const stateColumns = `application_id, tenant, COALESCE(requested_type, ''), state_version, cdc_truth, cdc_truth_at,
	evaluated_snapshot, evaluated_version, COALESCE(evaluator, ''), current_stage, created_at, updated_at`

func scanState(row pgx.Row) (ApplicationState, error) {
	var s ApplicationState
	err := row.Scan(&s.ApplicationID, &s.Tenant, &s.RequestedType, &s.StateVersion, &s.CDCTruth, &s.CDCTruthAt,
		&s.Evaluated, &s.EvaluatedVersion, &s.Evaluator, &s.CurrentStage, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApplicationState{}, ErrNotFound
	}
	return s, err
}

func (p *Postgres) GetApplicationState(ctx context.Context, tenant, appID string) (ApplicationState, error) {
	return scanState(p.pool.QueryRow(ctx, `SELECT `+stateColumns+` FROM kyc_application_state WHERE application_id=$1 AND tenant=$2`, appID, tenant))
}

// ensureState creates the row (in tx) when there is none; the requested type is
// the application's own when none is given.
func ensureState(ctx context.Context, tx pgx.Tx, tenant, appID, requestedType, actor string) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO kyc_application_state (application_id, tenant, requested_type)
		SELECT a.id, a.tenant, COALESCE(NULLIF($3, ''), CASE WHEN upper(a.account_type) IN ('ASN', 'NOR') THEN upper(a.account_type) END)
		FROM kyc_applications a WHERE a.id=$1 AND a.tenant=$2
		ON CONFLICT (application_id) DO NOTHING`, appID, tenant, validRequestedType(requestedType))
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM kyc_applications WHERE id=$1 AND tenant=$2)`, appID, tenant).Scan(&owned); err != nil {
			return false, err
		}
		if !owned {
			return false, ErrNotFound
		}
		return false, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO kyc_state_events (application_id, tenant, actor, event_type, state_version) VALUES ($1, $2, $3, 'state_created', 1)`, appID, tenant, actor)
	return true, err
}

func (p *Postgres) EnsureApplicationState(ctx context.Context, tenant, appID, requestedType, actor string) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	created, err := ensureState(ctx, tx, tenant, appID, requestedType, actor)
	if err != nil {
		return false, err
	}
	return created, tx.Commit(ctx)
}

func (p *Postgres) UpdateCDCTruth(ctx context.Context, tenant, appID, actor string, fn func(json.RawMessage) (json.RawMessage, StateEvent, error)) (ApplicationState, error) {
	if actor != ActorWorker {
		return ApplicationState{}, ErrNotWorker
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return ApplicationState{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := ensureState(ctx, tx, tenant, appID, "", actor); err != nil {
		return ApplicationState{}, err
	}
	// The row lock serialises two jobs of one application writing at once.
	cur, err := scanState(tx.QueryRow(ctx, `SELECT `+stateColumns+` FROM kyc_application_state WHERE application_id=$1 AND tenant=$2 FOR UPDATE`, appID, tenant))
	if err != nil {
		return ApplicationState{}, err
	}
	next, ev, err := fn(cur.CDCTruth)
	if err != nil {
		return ApplicationState{}, err
	}
	if next == nil {
		return cur, tx.Commit(ctx)
	}
	if !json.Valid(next) {
		return ApplicationState{}, errors.New("cdc_truth is not JSON")
	}
	out, err := scanState(tx.QueryRow(ctx, `
		UPDATE kyc_application_state SET cdc_truth=$3::jsonb, cdc_truth_at=now(), state_version=state_version+1, updated_at=now()
		WHERE application_id=$1 AND tenant=$2 RETURNING `+stateColumns, appID, tenant, []byte(next)))
	if err != nil {
		return ApplicationState{}, err
	}
	payload := ev.Payload
	if payload == nil {
		payload = json.RawMessage(`{}`)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO kyc_state_events (application_id, tenant, actor, event_type, cdc_page, cdc_request, proof_verdict, state_version, payload)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), $8, $9::jsonb)`,
		appID, tenant, actor, ev.Type, ev.Page, ev.Request, ev.Verdict, out.StateVersion, []byte(payload)); err != nil {
		return ApplicationState{}, err
	}
	return out, tx.Commit(ctx)
}

func (p *Postgres) SaveEvaluation(ctx context.Context, tenant, appID string, fromVersion int64, stage, evaluator string, snapshot json.RawMessage) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_application_state SET evaluated_snapshot=$4::jsonb, evaluated_version=$3, current_stage=$5, evaluator=$6, updated_at=now()
		WHERE application_id=$1 AND tenant=$2 AND state_version=$3`, appID, tenant, fromVersion, []byte(snapshot), stage, evaluator)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := p.GetApplicationState(ctx, tenant, appID); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

func (p *Postgres) ListStateEvents(ctx context.Context, tenant, appID string, limit int) ([]StateEvent, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := p.pool.Query(ctx, `
		SELECT event_id, actor, event_type, COALESCE(cdc_page, ''), COALESCE(cdc_request, ''), COALESCE(proof_verdict, ''), COALESCE(state_version, 0), payload, created_at
		FROM kyc_state_events WHERE application_id=$1 AND tenant=$2 ORDER BY event_id DESC LIMIT $3`, appID, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StateEvent
	for rows.Next() {
		var e StateEvent
		if err := rows.Scan(&e.ID, &e.Actor, &e.Type, &e.Page, &e.Request, &e.Verdict, &e.StateVersion, &e.Payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) ListDocumentProofs(ctx context.Context, tenant, appID string, all bool) ([]DocumentProof, error) {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT kind, version, COALESCE(slot_page, ''), COALESCE(sha256, ''), COALESCE(size, 0), content_type, uploaded_at, active,
		       superseded_at, cdc_slot_status, cdc_uploaded_at, bytes_expire_at, bytes_purged_at
		FROM kyc_document_proofs WHERE application_id=$1 AND tenant=$2 AND (active OR $3) ORDER BY kind, version`, appID, tenant, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DocumentProof
	for rows.Next() {
		var d DocumentProof
		if err := rows.Scan(&d.Kind, &d.Version, &d.SlotPage, &d.SHA256, &d.Size, &d.ContentType, &d.UploadedAt, &d.Active,
			&d.SupersededAt, &d.CDCSlotStatus, &d.CDCUploadedAt, &d.BytesExpireAt, &d.BytesPurgedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *Postgres) RecordDocumentAtCDC(ctx context.Context, tenant, appID, kind, slotPage, status string, at time.Time) error {
	if !slotStatuses[status] {
		return errors.New("unknown document slot status")
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_document_proofs SET cdc_slot_status=$4, slot_page=NULLIF($5, ''),
		       cdc_uploaded_at = CASE WHEN $4 IN ('sent', 'listed') THEN $6 ELSE cdc_uploaded_at END
		WHERE application_id=$1 AND tenant=$2 AND kind=$3 AND active`, appID, tenant, kind, status, slotPage, at.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) BackfillDocumentProof(ctx context.Context, tenant, appID string, d DraftDocument, digest string, expires *time.Time) (bool, error) {
	if err := p.ownsApp(ctx, tenant, appID); err != nil {
		return false, err
	}
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO kyc_document_proofs (application_id, tenant, kind, version, sha256, size, content_type, uploaded_at, bytes_expire_at)
		SELECT $1, $2, $3, 1, NULLIF($4, ''), $5, $6, $7, $8
		WHERE NOT EXISTS (SELECT 1 FROM kyc_document_proofs WHERE application_id=$1 AND kind=$3)
		ON CONFLICT DO NOTHING`, appID, tenant, d.Kind, digest, d.Size, d.ContentType, d.UpdatedAt, expires)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) BackfillCandidates(ctx context.Context, limit int) ([]Application, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := p.pool.Query(ctx, `
		SELECT a.id, a.tenant, COALESCE(a.account_type, ''), a.created_at FROM kyc_applications a
		WHERE NOT EXISTS (SELECT 1 FROM kyc_application_state s WHERE s.application_id = a.id)
		   OR EXISTS (SELECT 1 FROM kyc_draft_documents d WHERE d.application_id = a.id
		              AND NOT EXISTS (SELECT 1 FROM kyc_document_proofs p WHERE p.application_id = d.application_id AND p.kind = d.kind))
		ORDER BY a.created_at, a.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		var a Application
		if err := rows.Scan(&a.ID, &a.Tenant, &a.AccountType, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// addProof supersedes the active version of a kind and adds the next, in tx.
func addProof(ctx context.Context, tx pgx.Tx, tenant, appID string, d DraftDocument, digest string, ttl time.Duration) error {
	if _, err := tx.Exec(ctx, `UPDATE kyc_document_proofs SET active=false, superseded_at=now() WHERE application_id=$1 AND kind=$2 AND active`, appID, d.Kind); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO kyc_document_proofs (application_id, tenant, kind, version, sha256, size, content_type, bytes_expire_at)
		SELECT $1, $2, $3, COALESCE(MAX(version), 0) + 1, $4, $5, $6, now() + make_interval(secs => $7)
		FROM kyc_document_proofs WHERE application_id=$1 AND kind=$3`, appID, tenant, d.Kind, digest, len(d.Data), d.ContentType, ttl.Seconds())
	return err
}
