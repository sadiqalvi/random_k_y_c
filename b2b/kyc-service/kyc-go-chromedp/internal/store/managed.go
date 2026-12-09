package store

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// ManagedWriteCounter counts this process's committed ManagedUpdate calls per key (Stage 3
// hardening, 2026-12-05). Custody reads the old 'custody' row again only when this count
// moved, or for its grace time after a start (custody.splitLegacy): a write made in this
// process is seen exactly, with no read of the row on every call.
type ManagedWriteCounter interface {
	ManagedWrites(key string) uint64
}

type managedWriteKey struct {
	store any
	key   string
}

var managedWrites sync.Map // managedWriteKey -> *atomic.Uint64

// bumpManagedWrite runs after a write is committed, never before: a reader that saw the old
// count and then read the row before the commit must see the count move afterwards.
func bumpManagedWrite(st any, key string) {
	v, _ := managedWrites.LoadOrStore(managedWriteKey{st, key}, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

func loadManagedWrites(st any, key string) uint64 {
	if v, ok := managedWrites.Load(managedWriteKey{st, key}); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

func (m *Memory) ManagedWrites(key string) uint64   { return loadManagedWrites(m, key) }
func (p *Postgres) ManagedWrites(key string) uint64 { return loadManagedWrites(p, key) }

// ManagedRepository serializes a small custody/config document. Callbacks must
// not perform I/O. Database row locks preserve OTP attempt limits across replicas.
type ManagedRepository interface {
	ManagedUpdate(context.Context, string, func(*json.RawMessage) error) error
}

// An ended context is refused, as Postgres refuses it (2026-11-22: the memory store
// ignored it, so no test saw the daily walk's expired finish context).
func (m *Memory) ManagedUpdate(ctx context.Context, key string, fn func(*json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.managed == nil {
		m.managed = map[string]json.RawMessage{}
	}
	raw := append(json.RawMessage(nil), m.managed[key]...)
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if e := fn(&raw); e != nil {
		return e
	}
	m.managed[key] = append(json.RawMessage(nil), raw...)
	bumpManagedWrite(m, key)
	return nil
}
func (p *Postgres) ManagedUpdate(ctx context.Context, key string, fn func(*json.RawMessage) error) error {
	tx, e := p.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `INSERT INTO kyc_managed_state(key) VALUES($1) ON CONFLICT DO NOTHING`, key); e != nil {
		return e
	}
	var raw json.RawMessage
	if e = tx.QueryRow(ctx, `SELECT value FROM kyc_managed_state WHERE key=$1 FOR UPDATE`, key).Scan(&raw); e != nil {
		return e
	}
	if e = fn(&raw); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `UPDATE kyc_managed_state SET value=$2 WHERE key=$1`, key, raw); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	bumpManagedWrite(p, key)
	return nil
}

// ManagedReader reads one managed-state value without a write. ManagedUpdate with
// no change still inserts the key and takes a row lock (FOR UPDATE), which every
// application read paid (P2-3, 2026-11-29: a 10-second poll wrote a row each time).
type ManagedReader interface {
	ManagedGet(context.Context, string) (json.RawMessage, error)
}

// ManagedGet answers {} for a key never written, as ManagedUpdate shows it.
func (m *Memory) ManagedGet(ctx context.Context, key string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if raw := m.managed[key]; len(raw) > 0 {
		return append(json.RawMessage(nil), raw...), nil
	}
	return json.RawMessage(`{}`), nil
}

func (p *Postgres) ManagedGet(ctx context.Context, key string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := p.pool.QueryRow(ctx, `SELECT value FROM kyc_managed_state WHERE key=$1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return json.RawMessage(`{}`), nil
	}
	return raw, err
}
