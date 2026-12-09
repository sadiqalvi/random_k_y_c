package store

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func managedContract(t *testing.T, r ManagedRepository) {
	t.Helper()
	ctx := context.Background()
	key := "test-" + NewID()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := r.ManagedUpdate(ctx, key, func(v *json.RawMessage) error {
				var n struct{ Count int }
				if e := json.Unmarshal(*v, &n); e != nil {
					return e
				}
				n.Count++
				*v, _ = json.Marshal(n)
				return nil
			}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	check := func(want int) {
		t.Helper()
		r.ManagedUpdate(ctx, key, func(v *json.RawMessage) error {
			var n struct{ Count int }
			json.Unmarshal(*v, &n)
			if n.Count != want {
				t.Fatalf("concurrent update count %d", n.Count)
			}
			return nil
		})
	}
	check(20)
	r.ManagedUpdate(ctx, key, func(v *json.RawMessage) error { *v = json.RawMessage(`{"Count":999}`); return errors.New("rollback") })
	check(20)
}
func TestMemoryManagedStateAtomic(t *testing.T)   { managedContract(t, NewMemory()) }
func TestPostgresManagedStateAtomic(t *testing.T) { managedContract(t, pgForTest(t)) }
