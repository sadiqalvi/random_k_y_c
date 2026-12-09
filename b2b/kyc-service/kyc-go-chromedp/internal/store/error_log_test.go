package store

import (
	"context"
	"testing"
	"time"
)

// The partners' error log keeps each partner's rows apart, returns the newest
// `limit` oldest first, and refuses a row without tenant, source or kind.
func testErrorLog(t *testing.T, el ErrorLog) {
	t.Helper()
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	var rows []ErrorEntry
	for i := 0; i < 3; i++ {
		rows = append(rows, ErrorEntry{At: base.Add(time.Duration(i) * time.Minute), Tenant: "t1", ApplicationID: "a1", Source: "request", Kind: "missing", Field: "Gender", Step: "save_form"})
	}
	rows = append(rows, ErrorEntry{At: base, Tenant: "t2", ApplicationID: "a2", Source: "cdc_step", Kind: "cdc_refused"})
	if err := el.RecordErrors(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := el.RecordErrors(ctx, []ErrorEntry{{Tenant: "t1", Source: "request"}}); err == nil {
		t.Fatal("row without a kind accepted")
	}
	got, err := el.ErrorsFor(ctx, "t1", "a1", time.Time{}, 2)
	if err != nil || len(got) != 2 || !got[0].At.Equal(base.Add(time.Minute)) || !got[1].At.Before(base.Add(3*time.Minute)) || got[0].Field != "Gender" {
		t.Fatalf("t1 = %+v, %v", got, err)
	}
	if all, _ := el.ErrorsFor(ctx, "t1", "", time.Time{}, 0); len(all) != 3 {
		t.Fatalf("t1 all = %d", len(all))
	}
	if other, _ := el.ErrorsFor(ctx, "t2", "", base.Add(time.Second), 0); len(other) != 0 {
		t.Fatalf("since ignored: %+v", other)
	}
}

func TestErrorLogMemory(t *testing.T) { testErrorLog(t, NewMemory()) }

func TestErrorLogPostgres(t *testing.T) { testErrorLog(t, cdcPostgresForTest(t)) }
