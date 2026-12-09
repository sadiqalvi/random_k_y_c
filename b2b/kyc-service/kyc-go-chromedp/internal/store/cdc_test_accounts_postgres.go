package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const testAccountCols = `fingerprint,label,stage,purpose,sealed,active,added_by,signup_used,jsonb_array_length(uses),created_at,updated_at,last_walk_at,last_walk`

func scanTestAccount(row pgx.Row) (CDCTestAccount, error) {
	var a CDCTestAccount
	var walk []byte
	err := row.Scan(&a.Fingerprint, &a.Label, &a.Stage, &a.Purpose, &a.Sealed, &a.Active, &a.AddedBy, &a.SignupUsed, &a.Uses, &a.CreatedAt, &a.UpdatedAt, &a.LastWalkAt, &walk)
	if len(walk) > 0 {
		a.LastWalk = walk
	}
	return a, err
}

// walkedExcept counts the active accounts with credentials other than one,
// under the caller's transaction.
func walkedExcept(ctx context.Context, tx pgx.Tx, fingerprint string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM kyc_cdc_test_identities WHERE active AND sealed IS NOT NULL AND stage<>'fresh' AND fingerprint<>$1`, fingerprint).Scan(&n)
	return n, err
}

func (p *Postgres) SaveCDCTestAccount(ctx context.Context, a CDCTestAccount) error {
	if a.Fingerprint == "" || !ValidStage(a.Stage) {
		return errors.New("invalid CDC test account")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// One writer at a time, so two saves cannot both pass the limit.
	if _, err := tx.Exec(ctx, `LOCK TABLE kyc_cdc_test_identities IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var hasSealed bool
	if err := tx.QueryRow(ctx, `SELECT sealed IS NOT NULL FROM kyc_cdc_test_identities WHERE fingerprint=$1`, a.Fingerprint).Scan(&hasSealed); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// A fresh account is not one of the ten (walked), so it never meets the limit
	// itself either: on 2026-11-12 the owner's sixth account, fresh, was saved paused.
	if a.Active && a.Stage != StageFresh && (len(a.Sealed) > 0 || hasSealed) {
		n, err := walkedExcept(ctx, tx, a.Fingerprint)
		if err != nil {
			return err
		}
		if n >= MaxActiveTestAccounts {
			return ErrTooManyTestAccounts
		}
	}
	var sealed any
	if a.Sealed != nil {
		sealed = a.Sealed
	}
	if _, err := tx.Exec(ctx, `INSERT INTO kyc_cdc_test_identities(fingerprint,label,stage,purpose,sealed,active,added_by)
		VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT(fingerprint) DO UPDATE SET label=EXCLUDED.label, stage=EXCLUDED.stage, purpose=EXCLUDED.purpose,
			sealed=COALESCE(EXCLUDED.sealed, kyc_cdc_test_identities.sealed), active=EXCLUDED.active,
			added_by=CASE WHEN kyc_cdc_test_identities.added_by='' THEN EXCLUDED.added_by ELSE kyc_cdc_test_identities.added_by END,
			updated_at=now()`,
		a.Fingerprint, a.Label, a.Stage, a.Purpose, sealed, a.Active, a.AddedBy); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) CDCTestAccounts(ctx context.Context) ([]CDCTestAccount, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+testAccountCols+` FROM kyc_cdc_test_identities ORDER BY created_at, label`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CDCTestAccount{}
	for rows.Next() {
		a, err := scanTestAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) SetCDCTestAccountActive(ctx context.Context, fingerprint string, active bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `LOCK TABLE kyc_cdc_test_identities IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var hasSealed bool
	var stage string
	if err := tx.QueryRow(ctx, `SELECT sealed IS NOT NULL, stage FROM kyc_cdc_test_identities WHERE fingerprint=$1`, fingerprint).Scan(&hasSealed, &stage); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if active && hasSealed && stage != StageFresh {
		n, err := walkedExcept(ctx, tx, fingerprint)
		if err != nil {
			return err
		}
		if n >= MaxActiveTestAccounts {
			return ErrTooManyTestAccounts
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_test_identities SET active=$2, updated_at=now() WHERE fingerprint=$1`, fingerprint, active); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) RecordCDCTestAccountWalk(ctx context.Context, fingerprint string, report json.RawMessage, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_cdc_test_identities SET last_walk=$2::jsonb, last_walk_at=$3 WHERE fingerprint=$1`, fingerprint, []byte(report), at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
