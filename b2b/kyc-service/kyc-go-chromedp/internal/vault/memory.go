package vault

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is an in-process SecretStore for dev and tests. It is NOT shared
// across workers (each process has its own map) — production uses the Postgres
// store. Records are copied in and out so a caller can't mutate stored bytes.
type MemoryStore struct {
	mu       sync.Mutex
	recs     map[string]Record         // scopeKey(tenant, appID) -> Record
	retained map[string]RetainedRecord // cnic -> RetainedRecord
}

// NewMemoryStore returns an empty in-memory secret store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{recs: map[string]Record{}, retained: map[string]RetainedRecord{}}
}

func (m *MemoryStore) PutRecord(_ context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs[scopeKey(r.Tenant, r.ApplicationID)] = cloneRecord(r)
	return nil
}

func (m *MemoryStore) GetRecord(_ context.Context, tenant, appID string) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[scopeKey(tenant, appID)]
	if !ok {
		return Record{}, ErrNotFound
	}
	return cloneRecord(r), nil
}

func (m *MemoryStore) DeleteRecord(_ context.Context, tenant, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.recs, scopeKey(tenant, appID))
	return nil
}

func (m *MemoryStore) DeleteExpired(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, r := range m.recs {
		if !r.ExpiresAt.IsZero() && !now.Before(r.ExpiresAt) {
			delete(m.recs, k)
			n++
		}
	}
	return n, nil
}

func cloneRecord(r Record) Record {
	r.WrappedDataKey = append([]byte(nil), r.WrappedDataKey...)
	r.Nonce = append([]byte(nil), r.Nonce...)
	r.Ciphertext = append([]byte(nil), r.Ciphertext...)
	return r
}

func (m *MemoryStore) PutRetained(_ context.Context, r RetainedRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.retained[r.CNIC]; ok {
		r.CreatedAt = old.CreatedAt
	}
	m.retained[r.CNIC] = cloneRetained(r)
	return nil
}

func (m *MemoryStore) GetRetained(_ context.Context, cnic string) (RetainedRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.retained[cnic]
	if !ok {
		return RetainedRecord{}, ErrNotFound
	}
	return cloneRetained(r), nil
}

func (m *MemoryStore) DeleteRetained(_ context.Context, cnic string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.retained, cnic)
	return nil
}

func cloneRetained(r RetainedRecord) RetainedRecord {
	r.WrappedDataKey = append([]byte(nil), r.WrappedDataKey...)
	r.Nonce = append([]byte(nil), r.Nonce...)
	r.Ciphertext = append([]byte(nil), r.Ciphertext...)
	return r
}
