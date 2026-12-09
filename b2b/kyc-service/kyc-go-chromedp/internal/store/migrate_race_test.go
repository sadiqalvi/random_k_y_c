package store

import (
	"context"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// emptySchemaDSN is a fresh, empty schema on the test database: as an empty
// database is to a first start.
func emptySchemaDSN(t *testing.T) string {
	t.Helper()
	admin := pgForTest(t)
	ctx := context.Background()
	schema := "race_test_" + NewID()
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.pool.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	u, err := url.Parse(os.Getenv("KYC_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// Known-issues #470: kyc-api and kyc-worker starting at the same moment on an empty
// database both ran the migrations and one stopped ("duplicate key value violates
// unique constraint pg_type_typname_nsp_index"). Under the advisory lock every
// process starts, three times over, and the schema is whole.
func TestPostgresMigrationsRaceOnAnEmptyDatabase(t *testing.T) {
	for round := 0; round < 3; round++ {
		dsn := emptySchemaDSN(t)
		const n = 4
		var wg sync.WaitGroup
		errs := make([]error, n)
		stores := make([]*Postgres, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				stores[i], errs[i] = NewPostgres(context.Background(), dsn)
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: process %d did not start: %v", round, i, err)
			}
			defer stores[i].Close()
		}
		var tables int
		if err := stores[0].pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename LIKE 'kyc\_%'`).Scan(&tables); err != nil || tables < 20 {
			t.Fatalf("round %d: %d kyc tables, %v", round, tables, err)
		}
		var maps int
		if err := stores[0].pool.QueryRow(context.Background(), `SELECT count(*) FROM kyc_cdc_maps`).Scan(&maps); err != nil || maps != 1 {
			t.Fatalf("round %d: %d seeded maps, %v", round, maps, err)
		}
	}
}

// The lock is released after a start, also one that failed: a later process is not
// left waiting.
func TestPostgresMigrationLockIsReleased(t *testing.T) {
	dsn := emptySchemaDSN(t)
	p, err := NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	conn, err := p.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var free bool
	if err := conn.QueryRow(context.Background(), `SELECT pg_try_advisory_lock($1)`, migrationLock).Scan(&free); err != nil || !free {
		conn.Release()
		t.Fatalf("lock still held after a start: %v %v", free, err)
	}
	_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationLock)
	conn.Release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewPostgres(ctx, dsn); err == nil {
		t.Fatal("a cancelled start succeeded")
	}
	again, err := NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatalf("a start after a failed one: %v", err)
	}
	again.Close()
}
