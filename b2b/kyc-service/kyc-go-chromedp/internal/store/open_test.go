package store

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// F28: an operator tool opens a migrated database without DDL, and refuses an
// unmigrated one without creating anything in it.
func TestOpenPostgresRunsNoMigration(t *testing.T) {
	admin := pgForTest(t)
	ctx := context.Background()
	schema := "open_test_" + NewID()
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.pool.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE") })
	u, err := url.Parse(os.Getenv("KYC_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	if _, err := OpenPostgres(ctx, u.String()); !errors.Is(err, ErrSchemaNotMigrated) {
		t.Fatalf("empty schema: %v, want ErrSchemaNotMigrated", err)
	}
	var tables int
	if err := admin.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=$1`, schema).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("OpenPostgres made %d tables (%v); it must run no DDL", tables, err)
	}
	migrated, err := NewPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	migrated.Close()
	p, err := OpenPostgres(ctx, u.String())
	if err != nil {
		t.Fatalf("migrated schema: %v", err)
	}
	p.Close()
}

// The marker must be the newest migration's object, or a tool would open a
// database one migration behind.
func TestOpenPostgresSeesTheNewestMigration(t *testing.T) {
	all := migrations()
	newest := all[len(all)-1]
	if !strings.Contains(newest, schemaMarker.column) || !strings.Contains(newest, schemaMarker.table) {
		t.Fatalf("schemaMarker %+v is not in the newest migration; move it to that migration's table and column", schemaMarker)
	}
}
