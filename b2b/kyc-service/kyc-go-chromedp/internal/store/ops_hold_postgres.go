package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The Postgres half of the ops hold (ops_hold.go, migration 0033).

//go:embed migrations/0033_ops_hold.sql
var opsHoldSQL string

const opsHoldCols = `j.id, j.application_id, j.tenant, COALESCE(a.broker_code,''), j.step, j.status, j.hold_fault, j.hold_signature,
	j.hold_page, j.hold_field, COALESCE(j.last_error,''), j.attempts, j.held_at, j.hold_retry_at, j.hold_build,
	j.hold_replay_requested_at, j.hold_replay_by, j.hold_replay_note, j.hold_replay_check_job,
	COALESCE(j.result,''), COALESCE(j.payload::text,'{}'), j.created_at`

func scanOpsHold(r scanner) (OpsHold, error) {
	var h OpsHold
	var payload string
	var held *time.Time
	err := r.Scan(&h.JobID, &h.ApplicationID, &h.Tenant, &h.BrokerCode, &h.Step, &h.Status, &h.Fault, &h.Signature,
		&h.Page, &h.Field, &h.Reason, &h.Attempts, &held, &h.RetryAt, &h.Build,
		&h.ReplayRequestedAt, &h.ReplayBy, &h.ReplayNote, &h.ReplayCheckJob, &h.Result, &payload, &h.CreatedAt)
	if held != nil {
		h.HeldAt = *held
	}
	h.Payload = []byte(payload)
	return h, err
}

// holdSet is the SET list of a hold ($4 onwards): kept in one place for the worker's hold and
// the reaper's. held_at keeps the first hold (D1 counts its 24 hours from it); the retry is
// due RetryEvery from now while that first hold is younger than RetryFor.
const holdSet = `status='WAITING_PYPSX', last_error=COALESCE(NULLIF($4,''),last_error), hold_fault=$5, hold_signature=$6,
	hold_page=$7, hold_field=$8, hold_build=$9, held_at=COALESCE(held_at, now()),
	hold_retry_at=CASE WHEN $10 AND COALESCE(held_at, now()) > now() - $12 * interval '1 second'
	                   THEN now() + $11 * interval '1 second' END,
	hold_replay_requested_at=NULL, hold_replay_by='', hold_replay_note='', hold_replay_check_job='', updated_at=now()`

func holdArgs(h OpsHoldSpec) []any {
	return []any{h.Reason, h.Fault, h.Signature, h.Page, h.Field, h.Build, h.AutoRetry,
		int64(h.RetryEvery / time.Second), int64(h.RetryFor / time.Second)}
}

func (p *Postgres) HoldClaimedOpsJob(ctx context.Context, id, worker string, attempt int, h OpsHoldSpec) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET `+holdSet+`
		WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3`, append([]any{id, worker, attempt}, holdArgs(h)...)...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) HoldStaleSubmissions(ctx context.Context, staleAfter time.Duration, tries int, h OpsHoldSpec) ([]OpsHold, error) {
	rows, err := p.pool.Query(ctx, `UPDATE kyc_jobs SET `+holdSet+`
		WHERE status='CLAIMED' AND step=$1 AND attempts >= $2 AND updated_at < now() - $3 * interval '1 second'
		RETURNING id`, append([]any{"submission", tries, staleAfter.Seconds()}, holdArgs(h)...)...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]OpsHold, 0, len(ids))
	for _, id := range ids {
		if hold, err := p.GetOpsHold(ctx, id); err == nil {
			out = append(out, hold)
		}
	}
	return out, nil
}

func (p *Postgres) ListOpsHolds(ctx context.Context) ([]OpsHold, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+opsHoldCols+` FROM kyc_jobs j LEFT JOIN kyc_applications a ON a.id=j.application_id
		WHERE j.status='WAITING_PYPSX' ORDER BY j.held_at, j.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpsHold
	for rows.Next() {
		h, err := scanOpsHold(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (p *Postgres) GetOpsHold(ctx context.Context, jobID string) (OpsHold, error) {
	h, err := scanOpsHold(p.pool.QueryRow(ctx, `SELECT `+opsHoldCols+` FROM kyc_jobs j LEFT JOIN kyc_applications a ON a.id=j.application_id
		WHERE j.id=$1 AND j.held_at IS NOT NULL`, jobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return OpsHold{}, ErrNotFound
	}
	return h, err
}

func (p *Postgres) CountOpsHolds(ctx context.Context, signature string, since time.Time) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM kyc_jobs WHERE hold_signature=$1 AND held_at >= $2`, signature, since).Scan(&n)
	return n, err
}

func (p *Postgres) ReleaseOpsRetry(ctx context.Context, jobID string, now time.Time) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET status='RETRY', available_at=now(), hold_retry_at=NULL, updated_at=now()
		WHERE id=$1 AND status='WAITING_PYPSX' AND hold_retry_at IS NOT NULL AND hold_retry_at <= $2 AND hold_replay_requested_at IS NULL`, jobID, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) RequestOpsReplay(ctx context.Context, jobID, by, note, checkJob string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET hold_replay_requested_at=now(), hold_replay_by=$2, hold_replay_note=$3,
		hold_replay_check_job=$4, hold_retry_at=NULL, updated_at=now()
		WHERE id=$1 AND status='WAITING_PYPSX' AND hold_replay_requested_at IS NULL`, jobID, by, note, checkJob)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) ClearOpsReplay(ctx context.Context, jobID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET hold_replay_requested_at=NULL, hold_replay_by='', hold_replay_note='',
		hold_replay_check_job='', updated_at=now() WHERE id=$1`, jobID)
	return err
}

// ContinueOpsHold takes the application lock first, as EnqueueJob and the CDC continuation
// do (repair plan 3.3): an applicant's newer submission queued meanwhile wins, and none can
// slip in between the check and the continuation.
func (p *Postgres) ContinueOpsHold(ctx context.Context, jobID string) (string, bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT a.id FROM kyc_applications a JOIN kyc_jobs j ON j.application_id=a.id WHERE j.id=$1 FOR UPDATE OF a`, jobID); err != nil {
		return "", false, err
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM kyc_jobs WHERE id=$1 FOR UPDATE`, jobID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, ErrNotFound
		}
		return "", false, err
	}
	if status != JobWaitingPyPSX {
		return "", false, ErrConflict
	}
	var newer string
	err = tx.QueryRow(ctx, `SELECT n.id FROM kyc_jobs n JOIN kyc_jobs old ON old.id=$1
		WHERE n.application_id=old.application_id AND n.step=old.step AND n.id<>old.id AND n.status IN ('PENDING','RETRY','CLAIMED')
		ORDER BY n.created_at DESC LIMIT 1`, jobID).Scan(&newer)
	switch {
	case err == nil:
		if _, err := tx.Exec(ctx, `UPDATE kyc_jobs SET status='SUPERSEDED', last_error='superseded by a newer submission of this step', updated_at=now() WHERE id=$1`, jobID); err != nil {
			return "", false, err
		}
		return newer, true, tx.Commit(ctx)
	case !errors.Is(err, pgx.ErrNoRows):
		return "", false, err
	}
	next := NewID()
	if _, err := tx.Exec(ctx, `INSERT INTO kyc_jobs(id,application_id,tenant,step,payload,cdc_continuation_of)
		SELECT $2,application_id,tenant,step,payload,id FROM kyc_jobs WHERE id=$1`, jobID, next); err != nil {
		return "", false, err
	}
	res, _ := json.Marshal(map[string]string{"next": "continuing", "continuation_job_id": next})
	if _, err := tx.Exec(ctx, `UPDATE kyc_jobs SET status='SUPERSEDED', result=$2, updated_at=now() WHERE id=$1`, jobID, string(res)); err != nil {
		return "", false, err
	}
	return next, false, tx.Commit(ctx)
}

func (p *Postgres) CloseOpsHold(ctx context.Context, jobID, result string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET status='COMPLETED', result=$2, last_error=NULL, hold_retry_at=NULL, updated_at=now()
		WHERE id=$1 AND status='WAITING_PYPSX'`, jobID, result)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) ReleaseOpsHold(ctx context.Context, jobID, result, lastError string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET status='FAILED', result=$2, last_error=$3, hold_retry_at=NULL, updated_at=now()
		WHERE id=$1 AND status='WAITING_PYPSX'`, jobID, result, lastError)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) RecordOpsAudit(ctx context.Context, a OpsAudit) error {
	if a.ID == "" {
		a.ID = NewID()
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_ops_audit(id,operator,action,job_id,continuation_job_id,application_id,tenant,fault,build,note)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, a.ID, a.Operator, a.Action, a.JobID, a.ContinuationJobID, a.ApplicationID, a.Tenant, a.Fault, a.Build, a.Note)
	return err
}

func (p *Postgres) ListOpsAudit(ctx context.Context, jobID string, limit int) ([]OpsAudit, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT id, at, operator, action, job_id, continuation_job_id, application_id, tenant, fault, build, note
		FROM kyc_ops_audit WHERE $1='' OR job_id=$1 OR continuation_job_id=$1 ORDER BY at DESC, id LIMIT $2`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpsAudit
	for rows.Next() {
		var a OpsAudit
		if err := rows.Scan(&a.ID, &a.At, &a.Operator, &a.Action, &a.JobID, &a.ContinuationJobID, &a.ApplicationID, &a.Tenant, &a.Fault, &a.Build, &a.Note); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) OldestWaitingSubmission(ctx context.Context, before time.Time) (*Job, error) {
	j, err := scanJob(p.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM kyc_jobs
		WHERE step='submission' AND status IN ('PENDING','RETRY') AND available_at <= $1 ORDER BY available_at LIMIT 1`, before))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}
