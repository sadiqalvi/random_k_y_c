package store

import (
	"context"
	_ "embed"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/0032_unbound_applications.sql
var unboundSQL string

// Option (a), the CNIC typed once (owner, 2026-12-05; migration 0032). A hosted KYC key may
// start an application without a CNIC; the person types it on the hosted page. Until then it
// is an UnboundApplication, kept apart from kyc_applications: no job, custody person,
// webhook or admin count sees it. Optional interface, so every Store fake keeps compiling.

// UnboundTTL is how long an application without a CNIC waits for one (kyc-worker deletes it
// after). A handoff link lasts 10 minutes; the partner may make new ones until then.
const UnboundTTL = 24 * time.Hour

// MaxOpenUnbound is how many applications without a CNIC one partner may have waiting at
// once (an app that creates one per page view must not fill the table).
const MaxOpenUnbound = 1000

// ErrTooMany: the partner has MaxOpenUnbound applications waiting for a CNIC.
var ErrTooMany = errors.New("too many applications waiting for a CNIC")

// UnboundApplication is an application started without a CNIC. ResolvedID is set when the
// person typed it: the same id for a new application, or the application this partner
// already had for that person at this broker (the id is then its alias).
type UnboundApplication struct {
	ID              string     `json:"id"`
	Tenant          string     `json:"-"`
	BrokerCode      string     `json:"broker_code"`
	BrokerName      string     `json:"broker_name,omitempty"`
	AccountType     string     `json:"account_type,omitempty"`
	TradingKeyID    string     `json:"trading_key_id,omitempty"`
	TradingKeyLabel string     `json:"trading_key_label,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	ResolvedID      string     `json:"-"`
	ResolvedAt      *time.Time `json:"-"`
}

// Open: still waiting for its CNIC at now.
func (u UnboundApplication) Open(now time.Time) bool {
	return u.ResolvedID == "" && now.Before(u.ExpiresAt)
}

// UnboundStore keeps applications started without a CNIC and partners' own user ids.
type UnboundStore interface {
	// CreateUnbound adds u (ID, CreatedAt and ExpiresAt are set when empty). ErrTooMany when
	// the tenant has max applications waiting.
	CreateUnbound(ctx context.Context, u UnboundApplication, max int) (UnboundApplication, error)
	// GetUnbound is the tenant's row, resolved or not; ErrNotFound when there is none, or it
	// expired without a CNIC.
	GetUnbound(ctx context.Context, tenant, id string) (UnboundApplication, error)
	// ResolveUnbound records appID as the row's application, if none is recorded yet, and
	// returns the row as it is after (another caller may have resolved it first).
	ResolveUnbound(ctx context.Context, tenant, id, appID string) (UnboundApplication, error)
	// DeleteExpiredUnbound removes rows that waited past ExpiresAt without a CNIC, and their
	// external user ids; resolved rows stay (they are aliases).
	DeleteExpiredUnbound(ctx context.Context, now time.Time) (int, error)
	// ExternalUser is the application (or unbound row) id of the partner's user id; "" when none.
	ExternalUser(ctx context.Context, tenant, broker, external string) (string, error)
	// SetExternalUser points the partner's user id at id (the newest wins).
	SetExternalUser(ctx context.Context, tenant, broker, external, id string) error
}

// ---- Memory ----

type memUnbound struct {
	mu   sync.Mutex
	rows map[string]UnboundApplication
	ext  map[string]string // tenant\x00broker\x00external -> id
}

var memUnboundInit sync.Mutex

func (m *Memory) unboundRows() *memUnbound {
	memUnboundInit.Lock()
	defer memUnboundInit.Unlock()
	if m.unbound == nil {
		m.unbound = &memUnbound{rows: map[string]UnboundApplication{}, ext: map[string]string{}}
	}
	return m.unbound
}

func (m *Memory) CreateUnbound(_ context.Context, u UnboundApplication, max int) (UnboundApplication, error) {
	now := m.clock()
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	open := 0
	for _, r := range c.rows {
		if r.Tenant == u.Tenant && r.Open(now) {
			open++
		}
	}
	if max > 0 && open >= max {
		return UnboundApplication{}, ErrTooMany
	}
	if u.ID == "" {
		u.ID = NewID()
	}
	if _, taken := c.rows[u.ID]; taken {
		return UnboundApplication{}, ErrConflict
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	if u.ExpiresAt.IsZero() {
		u.ExpiresAt = u.CreatedAt.Add(UnboundTTL)
	}
	u.ResolvedID, u.ResolvedAt = "", nil
	c.rows[u.ID] = u
	return u, nil
}

func (m *Memory) GetUnbound(_ context.Context, tenant, id string) (UnboundApplication, error) {
	now := m.clock()
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.rows[id]
	if !ok || u.Tenant != tenant || (u.ResolvedID == "" && !now.Before(u.ExpiresAt)) {
		return UnboundApplication{}, ErrNotFound
	}
	return u, nil
}

func (m *Memory) ResolveUnbound(_ context.Context, tenant, id, appID string) (UnboundApplication, error) {
	now := m.clock()
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.rows[id]
	if !ok || u.Tenant != tenant || (u.ResolvedID == "" && !now.Before(u.ExpiresAt)) {
		return UnboundApplication{}, ErrNotFound
	}
	if u.ResolvedID == "" {
		u.ResolvedID, u.ResolvedAt = appID, &now
		c.rows[id] = u
	}
	return u, nil
}

func (m *Memory) DeleteExpiredUnbound(_ context.Context, now time.Time) (int, error) {
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	gone := map[string]bool{}
	for id, u := range c.rows {
		if u.ResolvedID == "" && !now.Before(u.ExpiresAt) {
			gone[id] = true
			delete(c.rows, id)
		}
	}
	for k, id := range c.ext {
		if gone[id] {
			delete(c.ext, k)
		}
	}
	return len(gone), nil
}

func (m *Memory) ExternalUser(_ context.Context, tenant, broker, external string) (string, error) {
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ext[tenant+"\x00"+broker+"\x00"+external], nil
}

func (m *Memory) SetExternalUser(_ context.Context, tenant, broker, external, id string) error {
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ext[tenant+"\x00"+broker+"\x00"+external] = id
	return nil
}

// UnboundRows is every row, oldest first (tests).
func (m *Memory) UnboundRows() []UnboundApplication {
	c := m.unboundRows()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]UnboundApplication, 0, len(c.rows))
	for _, u := range c.rows {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ---- Postgres ----

const unboundCols = `id, tenant, broker_code, broker_name, account_type, trading_key_id, trading_key_label,
	created_at, expires_at, COALESCE(resolved_application_id, ''), resolved_at`

func scanUnbound(r pgx.Row) (UnboundApplication, error) {
	var u UnboundApplication
	err := r.Scan(&u.ID, &u.Tenant, &u.BrokerCode, &u.BrokerName, &u.AccountType, &u.TradingKeyID, &u.TradingKeyLabel,
		&u.CreatedAt, &u.ExpiresAt, &u.ResolvedID, &u.ResolvedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return UnboundApplication{}, ErrNotFound
	}
	return u, err
}

func (p *Postgres) CreateUnbound(ctx context.Context, u UnboundApplication, max int) (UnboundApplication, error) {
	if u.ID == "" {
		u.ID = NewID()
	}
	if max <= 0 {
		max = 1 << 30
	}
	// The count and the insert in one statement: two creates at the limit may both pass,
	// which is one row over at most per concurrent call (the limit is against floods).
	row := p.pool.QueryRow(ctx, `INSERT INTO kyc_unbound_applications(id, tenant, broker_code, broker_name, account_type,
			trading_key_id, trading_key_label, created_at, expires_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, now(), now() + make_interval(secs => $8)
		WHERE (SELECT count(*) FROM kyc_unbound_applications
			WHERE tenant = $2 AND resolved_application_id IS NULL AND expires_at > now()) < $9
		RETURNING `+unboundCols,
		u.ID, u.Tenant, u.BrokerCode, u.BrokerName, u.AccountType, u.TradingKeyID, u.TradingKeyLabel, UnboundTTL.Seconds(), max)
	out, err := scanUnbound(row)
	if errors.Is(err, ErrNotFound) {
		return UnboundApplication{}, ErrTooMany
	}
	if isUniqueViolation(err) {
		return UnboundApplication{}, ErrConflict
	}
	return out, err
}

func (p *Postgres) GetUnbound(ctx context.Context, tenant, id string) (UnboundApplication, error) {
	return scanUnbound(p.pool.QueryRow(ctx, `SELECT `+unboundCols+` FROM kyc_unbound_applications
		WHERE id = $1 AND tenant = $2 AND (resolved_application_id IS NOT NULL OR expires_at > now())`, id, tenant))
}

func (p *Postgres) ResolveUnbound(ctx context.Context, tenant, id, appID string) (UnboundApplication, error) {
	if _, err := p.pool.Exec(ctx, `UPDATE kyc_unbound_applications SET resolved_application_id = $3, resolved_at = now()
		WHERE id = $1 AND tenant = $2 AND resolved_application_id IS NULL AND expires_at > now()`, id, tenant, appID); err != nil {
		return UnboundApplication{}, err
	}
	return p.GetUnbound(ctx, tenant, id)
}

func (p *Postgres) DeleteExpiredUnbound(ctx context.Context, now time.Time) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `WITH gone AS (
			DELETE FROM kyc_unbound_applications WHERE resolved_application_id IS NULL AND expires_at <= $1 RETURNING id),
		ext AS (DELETE FROM kyc_external_users WHERE application_id IN (SELECT id FROM gone))
		SELECT count(*) FROM gone`, now).Scan(&n)
	return n, err
}

func (p *Postgres) ExternalUser(ctx context.Context, tenant, broker, external string) (string, error) {
	var id string
	err := p.pool.QueryRow(ctx, `SELECT application_id FROM kyc_external_users
		WHERE tenant = $1 AND broker_code = $2 AND external_user_id = $3`, tenant, broker, external).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (p *Postgres) SetExternalUser(ctx context.Context, tenant, broker, external, id string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_external_users(tenant, broker_code, external_user_id, application_id)
		VALUES($1, $2, $3, $4) ON CONFLICT (tenant, broker_code, external_user_id)
		DO UPDATE SET application_id = EXCLUDED.application_id, updated_at = now()`, tenant, broker, external, id)
	return err
}
