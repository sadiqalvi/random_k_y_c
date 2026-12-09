package store

import (
	"context"
	_ "embed"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

//go:embed migrations/0016_cdc_maps.sql
var cdcMapsSQL string

func (p *Postgres) seedCDCMaps(ctx context.Context) error {
	s := cdcmap.Baseline()
	// Seeding a new binary must not silently switch an existing release.
	if _, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_maps(version,artifact) VALUES($1,$2::jsonb) ON CONFLICT DO NOTHING`, s.Version(), s.Encode()); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_release(singleton,active_version) VALUES(TRUE,$1) ON CONFLICT DO NOTHING`, s.Version())
	return err
}
func (p *Postgres) SaveProvenCDCMap(ctx context.Context, s *cdcmap.Snapshot, verify func(context.Context, *cdcmap.Snapshot) error) error {
	if s == nil || verify == nil {
		return errors.New("CDC map needs independent proof")
	}
	if err := verify(ctx, s); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_maps(version,artifact) VALUES($1,$2::jsonb) ON CONFLICT DO NOTHING`, s.Version(), s.Encode())
	return err
}
func (p *Postgres) LoadCDCMap(ctx context.Context, version string) (*cdcmap.Snapshot, error) {
	var raw []byte
	var storedVersion string
	err := p.pool.QueryRow(ctx, `SELECT version,artifact FROM kyc_cdc_maps WHERE version=COALESCE(NULLIF($1,''),(SELECT active_version FROM kyc_cdc_release WHERE singleton))`, version).Scan(&storedVersion, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s, err := cdcmap.DecodeArtifact(raw)
	if err == nil && s.Version() != storedVersion {
		return nil, errors.New("CDC artifact hash mismatch")
	}
	return s, err
}
func (p *Postgres) ActivateCDCMap(ctx context.Context, expected, version string) error {
	if expected == version {
		return ErrConflict
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `UPDATE kyc_cdc_release SET previous_version=active_version,active_version=$2,generation=generation+1,updated_at=now() WHERE singleton AND active_version=$1 AND EXISTS(SELECT 1 FROM kyc_cdc_maps WHERE version=$2)`, expected, version)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrConflict
	}
	// Every older map's open changes close, not only the replaced one's: the walk on
	// the new map raises again whatever CDC still shows (2026-11-12: changes on a map
	// two releases back stayed open and held for the owner for days).
	if _, err := tx.Exec(ctx, `UPDATE kyc_cdc_changes SET resolved_at=now() WHERE map_version<>$1 AND resolved_at IS NULL`, version); err != nil {
		return err
	}
	if err := resumeCDCPostgres(ctx, tx, version, ""); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (p *Postgres) PinClaimedCDCJob(ctx context.Context, id, worker string, attempt int) (string, error) {
	var version string
	err := p.pool.QueryRow(ctx, `UPDATE kyc_jobs SET cdc_map_version=COALESCE(NULLIF(cdc_map_version,''),(SELECT active_version FROM kyc_cdc_release WHERE singleton)) WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3 RETURNING cdc_map_version`, id, worker, attempt).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrConflict
	}
	return version, err
}
