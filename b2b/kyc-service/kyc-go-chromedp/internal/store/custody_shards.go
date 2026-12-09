package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"sync"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/0029_custody_split.sql
var custodySplitSQL string

// CustodyRepository holds custody's rows, one per person and one per application
// (migration 0029, Stage 3). The single 'custody' row of kyc_managed_state made every
// hosted request of every partner wait on one row lock. Callbacks must not do I/O.
//
// An optional interface: custody falls back to the old single row on a store without it.
type CustodyRepository interface {
	// CustodyUpdate runs fn on one shard under that shard's lock only ({} when new).
	CustodyUpdate(ctx context.Context, shard string, fn func(*json.RawMessage) error) error
	// CustodyGet reads one shard without a lock or a write ({} when there is none).
	CustodyGet(ctx context.Context, shard string) (json.RawMessage, error)
	// CustodyLink records which shard holds key (kind 's' session, 'd' device, 'a'
	// application). A second link of the same key moves it.
	CustodyLink(ctx context.Context, kind, key, shard string) error
	// CustodyUnlink forgets keys whose objects are gone.
	CustodyUnlink(ctx context.Context, kind string, keys []string) error
	// CustodyLookup is the shard of key, "" when there is none.
	CustodyLookup(ctx context.Context, kind, key string) (string, error)
}

// memCustody is Memory's custody rows. Its own lock, so the shards' callbacks never run
// under Memory.mu (a callback may not call the store, but the old row did not either).
type memCustody struct {
	mu     sync.Mutex
	shards map[string]json.RawMessage
	keys   map[string]string
	// shardLocks: one lock per shard, as Postgres's row locks.
	shardLocks map[string]*sync.Mutex
}

var memCustodyInit sync.Mutex

func (m *Memory) custodyRows() *memCustody {
	memCustodyInit.Lock()
	defer memCustodyInit.Unlock()
	if m.custody == nil {
		m.custody = &memCustody{shards: map[string]json.RawMessage{}, keys: map[string]string{}, shardLocks: map[string]*sync.Mutex{}}
	}
	return m.custody
}

func (m *Memory) CustodyUpdate(ctx context.Context, shard string, fn func(*json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := m.custodyRows()
	c.mu.Lock()
	l := c.shardLocks[shard]
	if l == nil {
		l = &sync.Mutex{}
		c.shardLocks[shard] = l
	}
	c.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	c.mu.Lock()
	raw := append(json.RawMessage(nil), c.shards[shard]...)
	c.mu.Unlock()
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if err := fn(&raw); err != nil {
		return err
	}
	c.mu.Lock()
	c.shards[shard] = append(json.RawMessage(nil), raw...)
	c.mu.Unlock()
	return nil
}

func (m *Memory) CustodyGet(ctx context.Context, shard string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := m.custodyRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw := c.shards[shard]; len(raw) > 0 {
		return append(json.RawMessage(nil), raw...), nil
	}
	return json.RawMessage(`{}`), nil
}

func (m *Memory) CustodyLink(ctx context.Context, kind, key, shard string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := m.custodyRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys[kind+"\x00"+key] = shard
	return nil
}

func (m *Memory) CustodyUnlink(ctx context.Context, kind string, keys []string) error {
	c := m.custodyRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		delete(c.keys, kind+"\x00"+k)
	}
	return nil
}

func (m *Memory) CustodyLookup(ctx context.Context, kind, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	c := m.custodyRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keys[kind+"\x00"+key], nil
}

// CustodyRows is every custody shard as stored, by name (tests only: a test that proves no
// plaintext code is kept reads every row).
func (m *Memory) CustodyRows() map[string]json.RawMessage {
	c := m.custodyRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]json.RawMessage{}
	names := make([]string, 0, len(c.shards))
	for k := range c.shards {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		out[k] = append(json.RawMessage(nil), c.shards[k]...)
	}
	return out
}

func (p *Postgres) CustodyUpdate(ctx context.Context, shard string, fn func(*json.RawMessage) error) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO kyc_custody_shards(shard) VALUES($1) ON CONFLICT DO NOTHING`, shard); err != nil {
		return err
	}
	var raw json.RawMessage
	if err = tx.QueryRow(ctx, `SELECT value FROM kyc_custody_shards WHERE shard=$1 FOR UPDATE`, shard).Scan(&raw); err != nil {
		return err
	}
	if err = fn(&raw); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE kyc_custody_shards SET value=$2, updated_at=now() WHERE shard=$1`, shard, raw); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) CustodyGet(ctx context.Context, shard string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := p.pool.QueryRow(ctx, `SELECT value FROM kyc_custody_shards WHERE shard=$1`, shard).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return json.RawMessage(`{}`), nil
	}
	return raw, err
}

func (p *Postgres) CustodyLink(ctx context.Context, kind, key, shard string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_custody_keys(kind, key, shard) VALUES($1,$2,$3)
		ON CONFLICT (kind, key) DO UPDATE SET shard = EXCLUDED.shard`, kind, key, shard)
	return err
}

func (p *Postgres) CustodyUnlink(ctx context.Context, kind string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := p.pool.Exec(ctx, `DELETE FROM kyc_custody_keys WHERE kind=$1 AND key = ANY($2)`, kind, keys)
	return err
}

func (p *Postgres) CustodyLookup(ctx context.Context, kind, key string) (string, error) {
	var shard string
	err := p.pool.QueryRow(ctx, `SELECT shard FROM kyc_custody_keys WHERE kind=$1 AND key=$2`, kind, key).Scan(&shard)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return shard, err
}
