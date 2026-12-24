package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrSchemaNotMigrated: OpenPostgres found a database kyc-api has not migrated
// to this binary's schema. Start (or deploy) kyc-api first; it applies the schema.
var ErrSchemaNotMigrated = errors.New("store: the database schema is not at this build's version; start kyc-api first, it applies the migrations")

// schemaMarker is the object the newest migration adds.
// OpenPostgres reads it to know the schema is there without running any DDL. A new
// migration moves the marker to its own object (TestOpenPostgresSeesTheNewestMigration).
var schemaMarker = struct{ table, column string }{"kyc_ops_audit", "note"} // 0033 (the ops hold)

// OpenPostgres opens a pool for an operator tool (state-backfill, cdc-walk,
// cdcmap-release, cdc-repair, legal-sync) and runs no migration.
//
// Why (F28, cutover 2026-11-28 12:13 PKT): NewPostgres re-runs every migration,
// and their idempotent DDL (ALTER TABLE ... ADD COLUMN IF NOT EXISTS, CREATE INDEX
// IF NOT EXISTS) still takes table locks. The state-backfill dry run met the live
// worker's job claim (UPDATE kyc_jobs ... JOIN kyc_applications) and stopped with
// "deadlock detected (SQLSTATE 40P01)". The #470 advisory lock serialises migrators
// only, not application queries. kyc-api and kyc-worker keep migrating at start, and
// try again when a deadlock stops them (migrate, #559).
func OpenPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	var ok bool
	err = pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2)`,
		schemaMarker.table, schemaMarker.column).Scan(&ok)
	if err != nil {
		pool.Close()
		return nil, err
	}
	if !ok {
		pool.Close()
		return nil, ErrSchemaNotMigrated
	}
	return &Postgres{pool: pool}, nil
}

// SeedCDCMaps writes this binary's shipped map versions (DML only, no DDL), for
// cdcmap-release, which relied on NewPostgres's seed.
func (p *Postgres) SeedCDCMaps(ctx context.Context) error { return p.seedCDCMaps(ctx) }
