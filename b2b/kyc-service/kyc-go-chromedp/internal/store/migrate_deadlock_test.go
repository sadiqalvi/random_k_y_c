package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// withParam is dsn with one more connection setting.
func withParam(t *testing.T, dsn, name, value string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	q := u.Query()
	q.Set(name, value)
	u.RawQuery = q.Encode()
	return u.String()
}

// Known-issues #559: every start of kyc-api and kyc-worker runs the migrations again, and
// their DDL can deadlock with a query of the service that is already running. Postgres
// stops one of the two; when it was the start, the process exited.
//
// The deadlock here is made, not hoped for. The running side holds kyc_jobs. The start
// takes kyc_applications in 0001 and waits for kyc_jobs. Then the running side asks for
// kyc_applications. The start looks for a deadlock after 3 s, the running side after 60 s,
// so it is the start that Postgres stops.
func TestPostgresStartSurvivesADeadlock(t *testing.T) {
	dsn := emptySchemaDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	first, err := NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	conn, err := pgx.Connect(ctx, withParam(t, dsn, "deadlock_timeout", "60s"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	running, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := running.Exec(ctx, `LOCK TABLE kyc_jobs IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	started := make(chan error, 1)
	go func() {
		p, err := NewPostgres(ctx, withParam(t, dsn, "deadlock_timeout", "3s"))
		if err == nil {
			p.Close()
		}
		started <- err
	}()

	// The start waits for kyc_jobs and holds kyc_applications.
	for waiting := false; !waiting; {
		err := first.pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks w JOIN pg_locks h ON h.pid = w.pid
			WHERE NOT w.granted AND w.relation = 'kyc_jobs'::regclass
			  AND h.granted AND h.relation = 'kyc_applications'::regclass AND h.mode = 'ShareLock')`).Scan(&waiting)
		if err != nil {
			t.Fatalf("the start never waited for kyc_jobs with kyc_applications held (did a migration change its lock order?): %v", err)
		}
		if !waiting {
			time.Sleep(10 * time.Millisecond)
		}
	}
	// Given only once Postgres has stopped the start: kyc_jobs is still held here.
	if _, err := running.Exec(ctx, `LOCK TABLE kyc_applications IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatalf("the running side lost, so this run proves nothing: %v", err)
	}
	if err := running.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err != nil {
		t.Fatalf("the process did not start: %v", err)
	}
}

// The rules of the retry, without a database.
func TestMigrateRetriesOnlyADeadlock(t *testing.T) {
	was := migrateRetryWait
	migrateRetryWait = time.Millisecond
	t.Cleanup(func() { migrateRetryWait = was })

	deadlock := fmt.Errorf("0005: %w", &pgconn.PgError{Code: "40P01", Message: "deadlock detected"})
	duplicate := &pgconn.PgError{Code: "23505", Message: "duplicate key value"}
	down := errors.New("connection refused")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, tc := range []struct {
		name  string
		ctx   context.Context
		errs  []error // each try's answer; the last one repeats
		tries int
		want  error
	}{
		{"no error", context.Background(), []error{nil}, 1, nil},
		{"two deadlocks, then it runs", context.Background(), []error{deadlock, deadlock, nil}, 3, nil},
		{"a deadlock every time stops", context.Background(), []error{deadlock}, migrateTries, deadlock},
		{"another database error is not tried again", context.Background(), []error{duplicate}, 1, duplicate},
		{"a deadlock, then another error", context.Background(), []error{deadlock, duplicate}, 2, duplicate},
		{"no database is not tried again", context.Background(), []error{down}, 1, down},
		{"a process told to stop does not wait", cancelled, []error{deadlock}, 1, deadlock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ctx == cancelled {
				migrateRetryWait = time.Hour
				defer func() { migrateRetryWait = time.Millisecond }()
			}
			tries := 0
			err := retryDeadlock(tc.ctx, func() error {
				tries++
				return tc.errs[min(tries, len(tc.errs))-1]
			})
			if tries != tc.tries || !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("%d tries, %v; want %d tries, %v", tries, err, tc.tries, tc.want)
			}
		})
	}
}
