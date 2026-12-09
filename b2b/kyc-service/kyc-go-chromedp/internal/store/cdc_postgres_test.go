package store

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Release state is product-wide, so CDC lifecycle tests need their own schema,
// not just separate tenants. A failed test must not change another test's map.
func cdcPostgresForTest(t *testing.T) *Postgres {
	t.Helper()
	admin := pgForTest(t)
	ctx := context.Background()
	schema := "cdc_test_" + NewID()
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("KYC_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	p, err := NewPostgres(ctx, u.String())
	if err != nil {
		_, _ = admin.pool.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Close()
		if _, err := admin.pool.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	return p
}
