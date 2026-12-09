package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestBrokerApplicationsSerializeSameIdentity(t *testing.T) {
	testBrokerApplications(t, NewMemory())
}
func TestBrokerApplicationsPostgres(t *testing.T) { testBrokerApplications(t, pgForTest(t)) }
func testBrokerApplications(t *testing.T, st Store) {
	t.Helper()
	ctx := context.Background()
	person := NewID()[:13]
	tenant := "broker-test-" + NewID()
	a, e := st.CreateApplication(ctx, Application{Tenant: tenant, CNIC: person, BrokerCode: "00208"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := st.CreateApplication(ctx, Application{Tenant: tenant, CNIC: person, BrokerCode: "00999"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = st.CreateApplication(ctx, Application{Tenant: tenant, CNIC: person, BrokerCode: "00999"}); e != ErrConflict {
		t.Fatal("duplicate broker", e)
	}
	own, e := st.GetApplicationByBroker(ctx, tenant, person, "00999")
	if e != nil || own.ID != b.ID {
		t.Fatal(own, e)
	}
	for _, app := range []Application{a, b} {
		if _, e = st.EnqueueJob(ctx, Job{ApplicationID: app.ID, Tenant: tenant, Step: "schema"}); e != nil {
			t.Fatal(e)
		}
	}
	first, e := st.ClaimJobFor(ctx, "one", []string{"schema"})
	if e != nil || first == nil {
		t.Fatal(e)
	}
	second, e := st.ClaimJobFor(ctx, "two", []string{"schema"})
	if e != nil || second != nil {
		t.Fatal("same identity claimed concurrently", e)
	}
	st.CompleteJob(ctx, first.ID)
	second, e = st.ClaimJobFor(ctx, "two", []string{"schema"})
	if e != nil || second == nil {
		t.Fatal(e)
	}
	st.CompleteJob(ctx, second.ID)
}

func TestConcurrentIdentityClaimsPostgres(t *testing.T) {
	st := pgForTest(t)
	ctx := context.Background()
	person := NewID()[:13]
	step := "identity-fence-" + NewID()
	for i := 0; i < 8; i++ {
		a, e := st.CreateApplication(ctx, Application{Tenant: "claim-" + NewID(), CNIC: person, BrokerCode: "00208"})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = st.EnqueueJob(ctx, Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: step}); e != nil {
			t.Fatal(e)
		}
	}
	var count atomic.Int32
	var wg sync.WaitGroup
	var claimed sync.Map
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j, e := st.ClaimJobFor(ctx, NewID(), []string{step})
			if e != nil {
				t.Error(e)
			}
			if j != nil {
				count.Add(1)
				claimed.Store(j.ID, true)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("concurrent person claims", count.Load())
	}
	claimed.Range(func(key, value any) bool { st.CompleteJob(ctx, key.(string)); return true })
}
