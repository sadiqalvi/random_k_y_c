package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

//go:embed migrations/0017_cdc_observations.sql
var cdcObservationsSQL string

func (p *Postgres) RecordCDCObservation(ctx context.Context, id, worker string, attempt int, o cdcmap.Observation) error {
	if err := o.Validate(); err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var pin string
	err = tx.QueryRow(ctx, `SELECT cdc_map_version FROM kyc_jobs WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3 FOR UPDATE`, id, worker, attempt).Scan(&pin)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && pin != o.Version {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	s, err := p.LoadCDCMap(ctx, pin)
	if err != nil {
		return err
	}
	changes, err := cdcmap.Detect(s, o)
	if err != nil {
		return err
	}
	evidence, _ := json.Marshal(o)
	if _, err = tx.Exec(ctx, `INSERT INTO kyc_cdc_observations(job_id,map_version,page,evidence) VALUES($1,$2,$3,$4::jsonb)`, id, pin, o.Page, evidence); err != nil {
		return err
	}
	if len(changes) > 0 {
		raw, _ := json.Marshal(changes)
		if _, err = tx.Exec(ctx, `INSERT INTO kyc_cdc_changes(id,map_version,page,changes,blocking) VALUES($1,$2,$3,$4::jsonb,$5) ON CONFLICT(id) DO UPDATE SET resolved_at=NULL`, cdcmap.ChangeID(pin, o.Page, changes), pin, o.Page, raw, cdcmap.AnyBlocking(changes)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func (p *Postgres) CDCPageBlocked(ctx context.Context, page string, versions ...string) (bool, error) {
	var blocked bool
	version := ""
	if len(versions) > 0 {
		version = versions[0]
	}
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM kyc_cdc_changes WHERE page=$1 AND map_version=COALESCE(NULLIF($2,''),(SELECT active_version FROM kyc_cdc_release WHERE singleton)) AND resolved_at IS NULL AND blocking)`, page, version).Scan(&blocked)
	return blocked, err
}
func (p *Postgres) HoldClaimedCDCJob(ctx context.Context, id, worker string, attempt int, page string) (bool, error) {
	if !cdcPageID(page) {
		return false, errors.New("invalid CDC hold page")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Coordinate the hold boundary with release. Otherwise a release can miss
	// a not-yet-committed hold while that hold still reads the old active hash.
	var active string
	if err := tx.QueryRow(ctx, `SELECT active_version FROM kyc_cdc_release WHERE singleton FOR SHARE`).Scan(&active); err != nil {
		return false, err
	}
	// Same application lock order as enqueue: a newer applicant edit must win
	// over any resumed snapshot (repair plan 3.3 and queue coalescing contract).
	if _, err := tx.Exec(ctx, `SELECT a.id FROM kyc_applications a JOIN kyc_jobs j ON j.application_id=a.id WHERE j.id=$1 FOR UPDATE OF a`, id); err != nil {
		return false, err
	}
	var old string
	err = tx.QueryRow(ctx, `UPDATE kyc_jobs SET status='WAITING_CDC',cdc_wait_page=$4,last_error=$5,attempts=GREATEST(attempts-1,0),updated_at=now() WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3 RETURNING cdc_map_version`, id, worker, attempt, page, cdcmap.WaitingDetail).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if old != active {
		if err := resumeCDCPostgres(ctx, tx, active, id); err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

func resumeCDCPostgres(ctx context.Context, tx pgx.Tx, version string, only string) error {
	// Serialize continuation creation with applicant edits. Lock applications
	// first, in stable order, before taking the held job rows.
	if _, err := tx.Exec(ctx, `SELECT a.id FROM kyc_applications a WHERE EXISTS(SELECT 1 FROM kyc_jobs j WHERE j.application_id=a.id AND j.status='WAITING_CDC' AND ($1='' OR j.id=$1)) ORDER BY a.id FOR UPDATE`, only); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM kyc_jobs j WHERE status='WAITING_CDC' AND ($2='' OR j.id=$2) AND NOT EXISTS(SELECT 1 FROM kyc_cdc_changes c WHERE c.page=j.cdc_wait_page AND c.map_version=$1 AND c.resolved_at IS NULL AND c.blocking) FOR UPDATE`, version, only)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		// An applicant can queue a new edit while this old job is still CLAIMED,
		// before coalescing could see it as WAITING_CDC. Never revive that snapshot.
		var newer bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM kyc_jobs n JOIN kyc_jobs old ON old.id=$1 WHERE n.application_id=old.application_id AND n.step=old.step AND n.id<>old.id AND n.status IN ('PENDING','RETRY','CLAIMED') AND COALESCE(n.payload->>'sub_step','')||'|'||COALESCE(n.payload->>'kind','')=COALESCE(old.payload->>'sub_step','')||'|'||COALESCE(old.payload->>'kind',''))`, id).Scan(&newer); err != nil {
			return err
		}
		if newer {
			if _, err := tx.Exec(ctx, `UPDATE kyc_jobs SET status='SUPERSEDED',last_error='superseded by a newer submission of this step',updated_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
			continue
		}
		next := NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO kyc_jobs(id,application_id,tenant,step,payload,cdc_map_version,cdc_continuation_of) SELECT $2,application_id,tenant,step,payload,$3,id FROM kyc_jobs WHERE id=$1`, id, next, version); err != nil {
			return err
		}
		result, _ := json.Marshal(map[string]string{"next": "continuing", "continuation_job_id": next})
		if _, err := tx.Exec(ctx, `UPDATE kyc_jobs SET status='SUPERSEDED',result=$2,updated_at=now() WHERE id=$1`, id, string(result)); err != nil {
			return err
		}
	}
	return nil
}
