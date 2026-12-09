package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

//go:embed migrations/0019_cdc_repairs.sql
var cdcRepairsSQL string

func (p *Postgres) ActiveCDCRelease(ctx context.Context) (string, string, error) {
	var active string
	var previous *string
	err := p.pool.QueryRow(ctx, `SELECT active_version, previous_version FROM kyc_cdc_release WHERE singleton`).Scan(&active, &previous)
	if previous == nil {
		return active, "", err
	}
	return active, *previous, err
}

func (p *Postgres) OpenCDCChanges(ctx context.Context) ([]CDCChangeEvent, error) {
	rows, err := p.pool.Query(ctx, `SELECT c.id,c.map_version,c.page,c.changes,c.blocking,c.created_at FROM kyc_cdc_changes c JOIN kyc_cdc_release r ON r.singleton AND c.map_version=r.active_version WHERE c.resolved_at IS NULL ORDER BY c.page, c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDCChangeEvent
	for rows.Next() {
		var e CDCChangeEvent
		var raw []byte
		if err := rows.Scan(&e.ID, &e.Version, &e.Page, &raw, &e.Blocking, &e.Created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &e.Changes); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) LatestCDCObservations(ctx context.Context, page string, limit int) ([]cdcmap.Observation, error) {
	rows, err := p.pool.Query(ctx, `SELECT evidence FROM kyc_cdc_observations WHERE page=$1 ORDER BY observed_at DESC, id DESC LIMIT $2`, page, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cdcmap.Observation
	for rows.Next() {
		var raw []byte
		var o cdcmap.Observation
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &o) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func (p *Postgres) CDCOutcomesSince(ctx context.Context, version string, pages []string, since time.Time) ([]cdcmap.Observation, error) {
	rows, err := p.pool.Query(ctx, `SELECT evidence FROM kyc_cdc_observations WHERE job_id IS NOT NULL AND map_version=$1 AND page = ANY($2) AND observed_at >= $3 AND COALESCE(evidence->>'outcome','')<>'' ORDER BY observed_at, id`, version, pages, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cdcmap.Observation
	for rows.Next() {
		var raw []byte
		var o cdcmap.Observation
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &o) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func rawOr(raw json.RawMessage, empty string) []byte {
	if len(raw) == 0 {
		return []byte(empty)
	}
	return raw
}

func (p *Postgres) SaveCDCRepair(ctx context.Context, r CDCRepair) error {
	if r.ID == "" || r.Status == "" {
		return errors.New("invalid CDC repair")
	}
	ids, _ := json.Marshal(r.ChangeIDs)
	var patch any
	if len(r.Patch) > 0 {
		patch = string(r.Patch)
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_repairs(id,base_version,page,change_ids,status,decisions,patch,candidate_version,proof,pr_url,attempts,summary,notified_status,released_at)
		VALUES($1,$2,$3,$4::jsonb,$5,$6::jsonb,$7::jsonb,$8,$9::jsonb,$10,$11,$12,$13,$14)
		ON CONFLICT(id) DO UPDATE SET status=EXCLUDED.status,decisions=EXCLUDED.decisions,patch=EXCLUDED.patch,candidate_version=EXCLUDED.candidate_version,proof=EXCLUDED.proof,pr_url=EXCLUDED.pr_url,attempts=EXCLUDED.attempts,summary=EXCLUDED.summary,notified_status=EXCLUDED.notified_status,released_at=EXCLUDED.released_at,updated_at=now()`,
		r.ID, r.BaseVersion, r.Page, ids, r.Status, rawOr(r.Decisions, "[]"), patch, r.CandidateVersion, rawOr(r.Proof, "[]"), r.PRURL, r.Attempts, r.Summary, r.NotifiedStatus, r.ReleasedAt)
	return err
}

func (p *Postgres) ListCDCRepairs(ctx context.Context, limit int) ([]CDCRepair, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.pool.Query(ctx, `SELECT id,base_version,page,change_ids,status,decisions,patch,candidate_version,proof,pr_url,attempts,summary,notified_status,released_at,created_at,updated_at FROM kyc_cdc_repairs ORDER BY updated_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDCRepair
	for rows.Next() {
		var r CDCRepair
		var ids, decisions, patch, proof []byte
		if err := rows.Scan(&r.ID, &r.BaseVersion, &r.Page, &ids, &r.Status, &decisions, &patch, &r.CandidateVersion, &proof, &r.PRURL, &r.Attempts, &r.Summary, &r.NotifiedStatus, &r.ReleasedAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(ids, &r.ChangeIDs)
		r.Decisions, r.Patch, r.Proof = decisions, patch, proof
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) ReleaseCDCRepair(ctx context.Context, expected string, s *cdcmap.Snapshot, pages []string) error {
	if s == nil || expected == s.Version() {
		return ErrConflict
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var proven bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM kyc_cdc_maps WHERE version=$1)`, s.Version()).Scan(&proven); err != nil {
		return err
	}
	if !proven {
		return errNotProven
	}
	result, err := tx.Exec(ctx, `UPDATE kyc_cdc_release SET previous_version=active_version,active_version=$2,generation=generation+1,updated_at=now() WHERE singleton AND active_version=$1`, expected, s.Version())
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_changes SET resolved_at=now() WHERE map_version=$1 AND resolved_at IS NULL AND page = ANY($2)`, expected, pages); err != nil {
		return err
	}
	// Pages this release did not fix keep waiting on the new version.
	rows, err := tx.Query(ctx, `SELECT page,changes,blocking FROM kyc_cdc_changes WHERE map_version=$1 AND resolved_at IS NULL`, expected)
	if err != nil {
		return err
	}
	type carry struct {
		page     string
		changes  []cdcmap.Change
		raw      []byte
		blocking bool
	}
	var carried []carry
	for rows.Next() {
		var c carry
		if err := rows.Scan(&c.page, &c.raw, &c.blocking); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal(c.raw, &c.changes)
		carried = append(carried, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range carried {
		if _, err := tx.Exec(ctx, `INSERT INTO kyc_cdc_changes(id,map_version,page,changes,blocking) VALUES($1,$2,$3,$4::jsonb,$5) ON CONFLICT(id) DO UPDATE SET resolved_at=NULL`, cdcmap.ChangeID(s.Version(), c.page, c.changes), s.Version(), c.page, c.raw, c.blocking); err != nil {
			return err
		}
	}
	if err := resumeCDCPostgres(ctx, tx, s.Version(), ""); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) RollbackCDCRepair(ctx context.Context, current, previous string, pages []string) error {
	if current == previous || previous == "" {
		return ErrConflict
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `UPDATE kyc_cdc_release SET previous_version=active_version,active_version=$2,generation=generation+1,updated_at=now() WHERE singleton AND active_version=$1 AND EXISTS(SELECT 1 FROM kyc_cdc_maps WHERE version=$2)`, current, previous)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_changes SET resolved_at=NULL WHERE map_version=$1 AND page = ANY($2)`, previous, pages); err != nil {
		return err
	}
	if err := resumeCDCPostgres(ctx, tx, previous, ""); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ResolveCDCChanges(ctx context.Context, ids []string) error {
	result, err := p.pool.Exec(ctx, `UPDATE kyc_cdc_changes SET resolved_at=now() WHERE id = ANY($1) AND NOT blocking AND resolved_at IS NULL`, ids)
	if err != nil {
		return err
	}
	if int(result.RowsAffected()) != len(ids) {
		return ErrConflict
	}
	return nil
}

func (p *Postgres) ReserveRepairRequest(ctx context.Context, provider string, now time.Time, limit int) (bool, error) {
	var used int
	err := p.pool.QueryRow(ctx, `INSERT INTO kyc_agent_repair_budget(day,provider,used) VALUES($1::date,$2,1)
		ON CONFLICT(day,provider) DO UPDATE SET used=kyc_agent_repair_budget.used+1 WHERE kyc_agent_repair_budget.used < $3
		RETURNING used`, karachiDay(now), provider, limit).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && used <= limit, err
}

func (p *Postgres) SyncCDCTestIdentities(ctx context.Context, ids []CDCTestIdentity) error {
	for _, id := range ids {
		if id.Fingerprint == "" || !ValidStage(id.Stage) {
			return errors.New("invalid CDC test identity")
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, id := range ids {
		var stage string
		err := tx.QueryRow(ctx, `SELECT stage FROM kyc_cdc_test_identities WHERE fingerprint=$1 FOR UPDATE`, id.Fingerprint).Scan(&stage)
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err := tx.Exec(ctx, `INSERT INTO kyc_cdc_test_identities(fingerprint,label,stage) VALUES($1,$2,$3)`, id.Fingerprint, id.Label, id.Stage); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		// The owner's file can move an identity on; nothing moves it back.
		if stageIndex(id.Stage) <= stageIndex(stage) {
			id.Stage = stage
		}
		if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_test_identities SET label=$2,stage=$3,updated_at=now() WHERE fingerprint=$1`, id.Fingerprint, id.Label, id.Stage); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *Postgres) CDCTestIdentities(ctx context.Context) ([]CDCTestIdentity, error) {
	rows, err := p.pool.Query(ctx, `SELECT fingerprint,label,stage,signup_used,uses,flags FROM kyc_cdc_test_identities ORDER BY label, fingerprint`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDCTestIdentity
	for rows.Next() {
		var id CDCTestIdentity
		var uses, flags []byte
		if err := rows.Scan(&id.Fingerprint, &id.Label, &id.Stage, &id.SignupUsed, &uses, &flags); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(uses, &id.Uses)
		_ = json.Unmarshal(flags, &id.Flags)
		out = append(out, id)
	}
	return out, rows.Err()
}

func (p *Postgres) RecordCDCTestIdentityUse(ctx context.Context, fingerprint string, use CDCIdentityUse, signup bool) error {
	raw, _ := json.Marshal([]CDCIdentityUse{use})
	// A sign-up can be spent once (decision 2): the row must still be fresh.
	q := `UPDATE kyc_cdc_test_identities SET uses=uses||$2::jsonb,updated_at=now() WHERE fingerprint=$1`
	if signup {
		q = `UPDATE kyc_cdc_test_identities SET uses=uses||$2::jsonb,signup_used=TRUE,stage='registered',updated_at=now() WHERE fingerprint=$1 AND NOT signup_used AND stage='fresh'`
	}
	result, err := p.pool.Exec(ctx, q, fingerprint, raw)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		if signup {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) RecordCDCWalkFlags(ctx context.Context, fingerprint, version, page string, flags map[string]string, expected ...string) ([]cdcmap.Change, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT flags FROM kyc_cdc_test_identities WHERE fingerprint=$1 FOR UPDATE`, fingerprint).Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	var previous map[string]string
	_ = json.Unmarshal(raw, &previous)
	changes := unexpectedFlags(cdcmap.CompareFlags(previous, flags), expected)
	next, _ := json.Marshal(flags)
	if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_test_identities SET flags=$2::jsonb,updated_at=now() WHERE fingerprint=$1`, fingerprint, next); err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		list, _ := json.Marshal(changes)
		if _, err := tx.Exec(ctx, `INSERT INTO kyc_cdc_changes(id,map_version,page,changes,blocking) VALUES($1,$2,$3,$4::jsonb,FALSE) ON CONFLICT(id) DO UPDATE SET resolved_at=NULL`, cdcmap.ChangeID(version, page, changes), version, page, list); err != nil {
			return nil, err
		}
	}
	return changes, tx.Commit(ctx)
}
