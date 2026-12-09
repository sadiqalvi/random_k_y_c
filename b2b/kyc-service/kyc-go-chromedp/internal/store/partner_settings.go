package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed migrations/0030_partner_settings_webhooks.sql
var partnerSettingsSQL string

//go:embed migrations/0031_lists_saved_and_webhook_dedup.sql
var listsSavedDedupSQL string

// Partner settings managed in the dashboard's KYC tab (migration 0030, Stage 3): the hosted
// page's theme (a draft and the published copy), logos, the subdomain slug, return
// addresses and embed origins. Optional interfaces, so every Store fake keeps compiling.

// ThemeRow is one theme of a partner: key_scope "" is every key, else a trading key id.
type ThemeRow struct {
	Tenant         string          `json:"-"`
	KeyScope       string          `json:"key_scope"`
	Draft          json.RawMessage `json:"draft"`
	Published      json.RawMessage `json:"published,omitempty"`
	PublishedHash  string          `json:"published_hash,omitempty"`
	DraftUpdatedAt time.Time       `json:"draft_updated_at"`
	PublishedAt    *time.Time      `json:"published_at,omitempty"`
	UpdatedBy      string          `json:"updated_by,omitempty"`
}

// ErrSlugTaken: another partner has this subdomain slug.
var ErrSlugTaken = errors.New("store: this subdomain is taken")

type PartnerSettings interface {
	Theme(ctx context.Context, tenant, scope string) (ThemeRow, bool, error)
	Themes(ctx context.Context, tenant string) ([]ThemeRow, error)
	SaveThemeDraft(ctx context.Context, tenant, scope string, draft json.RawMessage, by string) error
	PublishTheme(ctx context.Context, tenant, scope string, published json.RawMessage, hash, by string) error
	// PublishedThemes is every partner's published theme (the hosted page's lookup).
	PublishedThemes(ctx context.Context) ([]ThemeRow, error)
	PutLogo(ctx context.Context, tenant, sha string, png []byte) error
	Logo(ctx context.Context, sha string) (tenant string, png []byte, ok bool, err error)
	TenantSlug(ctx context.Context, tenant string) (string, error)
	SetTenantSlug(ctx context.Context, tenant, slug string) error
	TenantBySlug(ctx context.Context, slug string) (string, error)
	// ReturnURLs and EmbedOrigins: the partner's saved list; managed is false only when the
	// partner never saved it (then the environment variable is read, as before migration
	// 0030). A saved empty list is managed: none allowed (migration 0031).
	ReturnURLs(ctx context.Context, tenant string) (urls []string, managed bool, err error)
	SetReturnURLs(ctx context.Context, tenant string, urls []string) error
	EmbedOrigins(ctx context.Context, tenant string) (origins []string, managed bool, err error)
	SetEmbedOrigins(ctx context.Context, tenant string, origins []string) error
}

// WebhookEndpoint is a partner's webhook. SecretSealed is the signing secret sealed with
// the vault key; it is never returned to anyone after it is made.
type WebhookEndpoint struct {
	Tenant       string    `json:"-"`
	URL          string    `json:"url"`
	SecretSealed []byte    `json:"-"`
	SecretHint   string    `json:"secret_hint"`
	Active       bool      `json:"active"`
	Since        time.Time `json:"since"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// WebhookSeen is what the last event of an application said. Seq counts the application's
// transitions that queued events (the dedup key of a repeatable event, migration 0031).
type WebhookSeen struct {
	Status, Stage  string
	ActionRequired bool
	Seq            int
}

// WebhookEvent is one event to deliver; Payload is the exact body.
type WebhookEvent struct {
	ID            string          `json:"event_id"`
	Tenant        string          `json:"-"`
	Event         string          `json:"event"`
	ApplicationID string          `json:"application_id"`
	Payload       json.RawMessage `json:"-"`
	// DedupKey makes a second copy of the same transition a no-op (unique per tenant,
	// migration 0031); "" for none (kyc.test).
	DedupKey      string     `json:"-"`
	CreatedAt     time.Time  `json:"created_at"`
	NextAttemptAt time.Time  `json:"next_attempt_at"`
	Attempts      int        `json:"attempts"`
	DeliveredAt   *time.Time `json:"delivered_at,omitempty"`
	FailedAt      *time.Time `json:"failed_at,omitempty"`
	LastStatus    int        `json:"last_status"`
	LastError     string     `json:"last_error,omitempty"`
}

// WebhookAttempt is one delivery attempt as the dashboard shows it.
type WebhookAttempt struct {
	EventID     string    `json:"event_id"`
	Tenant      string    `json:"-"`
	AttemptedAt time.Time `json:"attempted_at"`
	StatusCode  int       `json:"status_code"`
	Error       string    `json:"error,omitempty"`
	DurationMS  int       `json:"duration_ms"`
}

type Webhooks interface {
	WebhookEndpoint(ctx context.Context, tenant string) (WebhookEndpoint, bool, error)
	SaveWebhookEndpoint(ctx context.Context, ep WebhookEndpoint) error
	ActiveWebhookEndpoints(ctx context.Context) ([]WebhookEndpoint, error)
	WebhookSeenFor(ctx context.Context, tenant string) (map[string]WebhookSeen, error)
	MarkWebhookSeen(ctx context.Context, tenant, app string, s WebhookSeen) error
	// EnqueueWebhookEvent adds an event; an event id, or a (tenant, dedup key), already there
	// is left as it is.
	EnqueueWebhookEvent(ctx context.Context, ev WebhookEvent) error
	// ClaimWebhookEvents takes up to limit due events for lease (one worker each).
	ClaimWebhookEvents(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]WebhookEvent, error)
	// FinishWebhookAttempt records an attempt and the event's new state: delivered, failed
	// for good, or due again at next.
	FinishWebhookAttempt(ctx context.Context, ev WebhookEvent, a WebhookAttempt, delivered, failed bool, next time.Time) error
	WebhookDeliveries(ctx context.Context, tenant string, limit int) ([]WebhookEvent, []WebhookAttempt, error)
}

// ---- Memory --------------------------------------------------------------------------------

type memSettings struct {
	mu     sync.Mutex
	themes map[string]ThemeRow // tenant\x00scope
	logos  map[string]struct {
		tenant string
		png    []byte
	}
	slugs     map[string]string // tenant -> slug
	returns   map[string][]string
	embeds    map[string][]string
	saved     map[string]bool // tenant\x00list: the partner saved that list (migration 0031)
	dedup     map[string]bool // tenant\x00dedup key
	endpoints map[string]WebhookEndpoint
	seen      map[string]map[string]WebhookSeen
	events    map[string]*WebhookEvent
	order     []string
	claimed   map[string]time.Time
	attempts  []WebhookAttempt
}

var memSettingsInit sync.Mutex

func (m *Memory) settings() *memSettings {
	memSettingsInit.Lock()
	defer memSettingsInit.Unlock()
	if m.partner == nil {
		m.partner = &memSettings{themes: map[string]ThemeRow{}, logos: map[string]struct {
			tenant string
			png    []byte
		}{}, slugs: map[string]string{}, returns: map[string][]string{}, embeds: map[string][]string{}, saved: map[string]bool{}, dedup: map[string]bool{},
			endpoints: map[string]WebhookEndpoint{}, seen: map[string]map[string]WebhookSeen{}, events: map[string]*WebhookEvent{}, claimed: map[string]time.Time{}}
	}
	return m.partner
}

func (m *Memory) clock() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now != nil {
		return m.now().UTC()
	}
	return time.Now().UTC()
}

func (m *Memory) Theme(_ context.Context, tenant, scope string) (ThemeRow, bool, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.themes[tenant+"\x00"+scope]
	return r, ok, nil
}

func (m *Memory) Themes(_ context.Context, tenant string) ([]ThemeRow, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ThemeRow
	for _, r := range s.themes {
		if r.Tenant == tenant {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].KeyScope < out[j].KeyScope })
	return out, nil
}

func (m *Memory) SaveThemeDraft(_ context.Context, tenant, scope string, draft json.RawMessage, by string) error {
	now := m.clock()
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.themes[tenant+"\x00"+scope]
	r.Tenant, r.KeyScope, r.Draft, r.DraftUpdatedAt, r.UpdatedBy = tenant, scope, append(json.RawMessage(nil), draft...), now, by
	s.themes[tenant+"\x00"+scope] = r
	return nil
}

func (m *Memory) PublishTheme(_ context.Context, tenant, scope string, published json.RawMessage, hash, by string) error {
	now := m.clock()
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.themes[tenant+"\x00"+scope]
	if r.Draft == nil {
		r.Draft = append(json.RawMessage(nil), published...)
		r.DraftUpdatedAt = now
	}
	r.Tenant, r.KeyScope, r.Published, r.PublishedHash, r.PublishedAt, r.UpdatedBy = tenant, scope, append(json.RawMessage(nil), published...), hash, &now, by
	s.themes[tenant+"\x00"+scope] = r
	return nil
}

func (m *Memory) PublishedThemes(context.Context) ([]ThemeRow, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ThemeRow
	for _, r := range s.themes {
		if r.Published != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Memory) PutLogo(_ context.Context, tenant, sha string, png []byte) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.logos[sha]; !ok {
		s.logos[sha] = struct {
			tenant string
			png    []byte
		}{tenant, append([]byte(nil), png...)}
	}
	return nil
}

func (m *Memory) Logo(_ context.Context, sha string) (string, []byte, bool, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logos[sha]
	return l.tenant, l.png, ok, nil
}

func (m *Memory) TenantSlug(_ context.Context, tenant string) (string, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slugs[tenant], nil
}

func (m *Memory) SetTenantSlug(_ context.Context, tenant, slug string) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	for t, v := range s.slugs {
		if v == slug && t != tenant && slug != "" {
			return ErrSlugTaken
		}
	}
	if slug == "" {
		delete(s.slugs, tenant)
	} else {
		s.slugs[tenant] = slug
	}
	return nil
}

func (m *Memory) TenantBySlug(_ context.Context, slug string) (string, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	for t, v := range s.slugs {
		if v == slug {
			return t, nil
		}
	}
	return "", nil
}

func (m *Memory) ReturnURLs(_ context.Context, tenant string) ([]string, bool, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := append([]string{}, s.returns[tenant]...)
	return v, s.saved[tenant+"\x00"+ListReturnURLs], nil
}

func (m *Memory) SetReturnURLs(_ context.Context, tenant string, urls []string) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.returns[tenant] = sortedUnique(urls)
	s.saved[tenant+"\x00"+ListReturnURLs] = true
	return nil
}

func (m *Memory) EmbedOrigins(_ context.Context, tenant string) ([]string, bool, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := append([]string{}, s.embeds[tenant]...)
	return v, s.saved[tenant+"\x00"+ListEmbedOrigins], nil
}

func (m *Memory) SetEmbedOrigins(_ context.Context, tenant string, origins []string) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.embeds[tenant] = sortedUnique(origins)
	s.saved[tenant+"\x00"+ListEmbedOrigins] = true
	return nil
}

// The two lists' names in kyc_tenant_lists_saved (migration 0031).
const (
	ListReturnURLs   = "return_urls"
	ListEmbedOrigins = "embed_origins"
)

func sortedUnique(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func (m *Memory) WebhookEndpoint(_ context.Context, tenant string) (WebhookEndpoint, bool, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	ep, ok := s.endpoints[tenant]
	return ep, ok, nil
}

func (m *Memory) SaveWebhookEndpoint(_ context.Context, ep WebhookEndpoint) error {
	now := m.clock()
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	if ep.Since.IsZero() {
		ep.Since = now
	}
	ep.UpdatedAt = now
	s.endpoints[ep.Tenant] = ep
	return nil
}

func (m *Memory) ActiveWebhookEndpoints(context.Context) ([]WebhookEndpoint, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []WebhookEndpoint
	for _, ep := range s.endpoints {
		if ep.Active {
			out = append(out, ep)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tenant < out[j].Tenant })
	return out, nil
}

func (m *Memory) WebhookSeenFor(_ context.Context, tenant string) (map[string]WebhookSeen, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]WebhookSeen{}
	for k, v := range s.seen[tenant] {
		out[k] = v
	}
	return out, nil
}

func (m *Memory) MarkWebhookSeen(_ context.Context, tenant, app string, v WebhookSeen) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[tenant] == nil {
		s.seen[tenant] = map[string]WebhookSeen{}
	}
	if old := s.seen[tenant][app]; old.Seq > v.Seq {
		v.Seq = old.Seq // as Postgres: seq never goes back
	}
	s.seen[tenant][app] = v
	return nil
}

func (m *Memory) EnqueueWebhookEvent(_ context.Context, ev WebhookEvent) error {
	now := m.clock()
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.events[ev.ID]; ok {
		return nil
	}
	if ev.DedupKey != "" {
		if s.dedup[ev.Tenant+"\x00"+ev.DedupKey] {
			return nil
		}
		s.dedup[ev.Tenant+"\x00"+ev.DedupKey] = true
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = now
	}
	if ev.NextAttemptAt.IsZero() {
		ev.NextAttemptAt = now
	}
	ev.Payload = append(json.RawMessage(nil), ev.Payload...)
	s.events[ev.ID] = &ev
	s.order = append(s.order, ev.ID)
	return nil
}

func (m *Memory) ClaimWebhookEvents(_ context.Context, now time.Time, limit int, lease time.Duration) ([]WebhookEvent, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []WebhookEvent
	for _, id := range s.order {
		ev := s.events[id]
		if len(out) >= limit {
			break
		}
		if ev.DeliveredAt != nil || ev.FailedAt != nil || ev.NextAttemptAt.After(now) || s.claimed[id].After(now) {
			continue
		}
		s.claimed[id] = now.Add(lease)
		c := *ev
		c.Payload = append(json.RawMessage(nil), ev.Payload...)
		out = append(out, c)
	}
	return out, nil
}

func (m *Memory) FinishWebhookAttempt(_ context.Context, ev WebhookEvent, a WebhookAttempt, delivered, failed bool, next time.Time) error {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.events[ev.ID]
	if !ok {
		return ErrNotFound
	}
	cur.Attempts++
	cur.LastStatus, cur.LastError = a.StatusCode, a.Error
	at := a.AttemptedAt
	switch {
	case delivered:
		cur.DeliveredAt = &at
	case failed:
		cur.FailedAt = &at
	default:
		cur.NextAttemptAt = next
	}
	delete(s.claimed, ev.ID)
	a.Tenant = cur.Tenant
	s.attempts = append(s.attempts, a)
	return nil
}

func (m *Memory) WebhookDeliveries(_ context.Context, tenant string, limit int) ([]WebhookEvent, []WebhookAttempt, error) {
	s := m.settings()
	s.mu.Lock()
	defer s.mu.Unlock()
	var evs []WebhookEvent
	for i := len(s.order) - 1; i >= 0 && len(evs) < limit; i-- {
		if ev := s.events[s.order[i]]; ev.Tenant == tenant {
			evs = append(evs, *ev)
		}
	}
	var at []WebhookAttempt
	for i := len(s.attempts) - 1; i >= 0 && len(at) < limit; i-- {
		if s.attempts[i].Tenant == tenant {
			at = append(at, s.attempts[i])
		}
	}
	return evs, at, nil
}

// ---- Postgres ------------------------------------------------------------------------------

func (p *Postgres) Theme(ctx context.Context, tenant, scope string) (ThemeRow, bool, error) {
	r := ThemeRow{Tenant: tenant, KeyScope: scope}
	var hash *string
	err := p.pool.QueryRow(ctx, `SELECT draft, published, published_hash, draft_updated_at, published_at, updated_by
		FROM kyc_tenant_themes WHERE tenant=$1 AND key_scope=$2`, tenant, scope).
		Scan(&r.Draft, &r.Published, &hash, &r.DraftUpdatedAt, &r.PublishedAt, &r.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThemeRow{}, false, nil
	}
	if hash != nil {
		r.PublishedHash = *hash
	}
	return r, err == nil, err
}

func (p *Postgres) Themes(ctx context.Context, tenant string) ([]ThemeRow, error) {
	rows, err := p.pool.Query(ctx, `SELECT key_scope, draft, published, COALESCE(published_hash,''), draft_updated_at, published_at, updated_by
		FROM kyc_tenant_themes WHERE tenant=$1 ORDER BY key_scope`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThemeRow
	for rows.Next() {
		r := ThemeRow{Tenant: tenant}
		if err := rows.Scan(&r.KeyScope, &r.Draft, &r.Published, &r.PublishedHash, &r.DraftUpdatedAt, &r.PublishedAt, &r.UpdatedBy); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) SaveThemeDraft(ctx context.Context, tenant, scope string, draft json.RawMessage, by string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_tenant_themes(tenant, key_scope, draft, updated_by) VALUES($1,$2,$3,$4)
		ON CONFLICT (tenant, key_scope) DO UPDATE SET draft=EXCLUDED.draft, draft_updated_at=now(), updated_by=EXCLUDED.updated_by`,
		tenant, scope, draft, by)
	return err
}

func (p *Postgres) PublishTheme(ctx context.Context, tenant, scope string, published json.RawMessage, hash, by string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_tenant_themes(tenant, key_scope, draft, published, published_hash, published_at, updated_by)
		VALUES($1,$2,$3,$3,$4,now(),$5)
		ON CONFLICT (tenant, key_scope) DO UPDATE SET published=EXCLUDED.published, published_hash=EXCLUDED.published_hash,
		published_at=now(), updated_by=EXCLUDED.updated_by`, tenant, scope, published, hash, by)
	return err
}

func (p *Postgres) PublishedThemes(ctx context.Context) ([]ThemeRow, error) {
	rows, err := p.pool.Query(ctx, `SELECT tenant, key_scope, draft, published, COALESCE(published_hash,''), draft_updated_at, published_at, updated_by
		FROM kyc_tenant_themes WHERE published IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThemeRow
	for rows.Next() {
		var r ThemeRow
		if err := rows.Scan(&r.Tenant, &r.KeyScope, &r.Draft, &r.Published, &r.PublishedHash, &r.DraftUpdatedAt, &r.PublishedAt, &r.UpdatedBy); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) PutLogo(ctx context.Context, tenant, sha string, png []byte) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_tenant_logos(sha, tenant, png) VALUES($1,$2,$3) ON CONFLICT (sha) DO NOTHING`, sha, tenant, png)
	return err
}

func (p *Postgres) Logo(ctx context.Context, sha string) (string, []byte, bool, error) {
	var tenant string
	var png []byte
	err := p.pool.QueryRow(ctx, `SELECT tenant, png FROM kyc_tenant_logos WHERE sha=$1`, sha).Scan(&tenant, &png)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	return tenant, png, err == nil, err
}

func (p *Postgres) TenantSlug(ctx context.Context, tenant string) (string, error) {
	var slug string
	err := p.pool.QueryRow(ctx, `SELECT slug FROM kyc_tenant_domains WHERE tenant=$1`, tenant).Scan(&slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return slug, err
}

func (p *Postgres) SetTenantSlug(ctx context.Context, tenant, slug string) error {
	if slug == "" {
		_, err := p.pool.Exec(ctx, `DELETE FROM kyc_tenant_domains WHERE tenant=$1`, tenant)
		return err
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_tenant_domains(tenant, slug) VALUES($1,$2)
		ON CONFLICT (tenant) DO UPDATE SET slug=EXCLUDED.slug, updated_at=now()`, tenant, slug)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrSlugTaken
	}
	return err
}

func (p *Postgres) TenantBySlug(ctx context.Context, slug string) (string, error) {
	var tenant string
	err := p.pool.QueryRow(ctx, `SELECT tenant FROM kyc_tenant_domains WHERE slug=$1`, slug).Scan(&tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return tenant, err
}

// listColumn reads one saved list; managed is whether the partner ever saved it
// (kyc_tenant_lists_saved), so a saved empty list is "none allowed".
func (p *Postgres) listColumn(ctx context.Context, q, list, tenant string) ([]string, bool, error) {
	var saved bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM kyc_tenant_lists_saved WHERE tenant=$1 AND list=$2)`, tenant, list).Scan(&saved); err != nil {
		return nil, false, err
	}
	rows, err := p.pool.Query(ctx, q, tenant)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, false, err
		}
		out = append(out, v)
	}
	// Rows with no saved mark were written before migration 0031: saved, by that build.
	return out, saved || len(out) > 0, rows.Err()
}

func (p *Postgres) replaceColumn(ctx context.Context, table, column, list, tenant string, values []string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// table and column are constants of this file, never input.
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE tenant=$1`, tenant); err != nil {
		return err
	}
	for _, v := range sortedUnique(values) {
		if _, err := tx.Exec(ctx, `INSERT INTO `+table+`(tenant, `+column+`) VALUES($1,$2)`, tenant, v); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO kyc_tenant_lists_saved(tenant, list) VALUES($1,$2)
		ON CONFLICT (tenant, list) DO UPDATE SET saved_at=now()`, tenant, list); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ReturnURLs(ctx context.Context, tenant string) ([]string, bool, error) {
	return p.listColumn(ctx, `SELECT url FROM kyc_tenant_return_urls WHERE tenant=$1 ORDER BY url`, ListReturnURLs, tenant)
}
func (p *Postgres) SetReturnURLs(ctx context.Context, tenant string, urls []string) error {
	return p.replaceColumn(ctx, "kyc_tenant_return_urls", "url", ListReturnURLs, tenant, urls)
}
func (p *Postgres) EmbedOrigins(ctx context.Context, tenant string) ([]string, bool, error) {
	return p.listColumn(ctx, `SELECT origin FROM kyc_tenant_embed_origins WHERE tenant=$1 ORDER BY origin`, ListEmbedOrigins, tenant)
}
func (p *Postgres) SetEmbedOrigins(ctx context.Context, tenant string, origins []string) error {
	return p.replaceColumn(ctx, "kyc_tenant_embed_origins", "origin", ListEmbedOrigins, tenant, origins)
}

func (p *Postgres) WebhookEndpoint(ctx context.Context, tenant string) (WebhookEndpoint, bool, error) {
	ep := WebhookEndpoint{Tenant: tenant}
	err := p.pool.QueryRow(ctx, `SELECT url, secret_sealed, secret_hint, active, since, updated_at FROM kyc_webhook_endpoints WHERE tenant=$1`, tenant).
		Scan(&ep.URL, &ep.SecretSealed, &ep.SecretHint, &ep.Active, &ep.Since, &ep.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEndpoint{}, false, nil
	}
	return ep, err == nil, err
}

func (p *Postgres) SaveWebhookEndpoint(ctx context.Context, ep WebhookEndpoint) error {
	since := ep.Since
	if since.IsZero() {
		since = time.Now().UTC()
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_webhook_endpoints(tenant, url, secret_sealed, secret_hint, active, since)
		VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (tenant) DO UPDATE SET url=EXCLUDED.url, secret_sealed=EXCLUDED.secret_sealed, secret_hint=EXCLUDED.secret_hint,
		active=EXCLUDED.active, since=EXCLUDED.since, updated_at=now()`, ep.Tenant, ep.URL, ep.SecretSealed, ep.SecretHint, ep.Active, since)
	return err
}

func (p *Postgres) ActiveWebhookEndpoints(ctx context.Context) ([]WebhookEndpoint, error) {
	rows, err := p.pool.Query(ctx, `SELECT tenant, url, secret_sealed, secret_hint, active, since, updated_at FROM kyc_webhook_endpoints WHERE active ORDER BY tenant`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookEndpoint
	for rows.Next() {
		var ep WebhookEndpoint
		if err := rows.Scan(&ep.Tenant, &ep.URL, &ep.SecretSealed, &ep.SecretHint, &ep.Active, &ep.Since, &ep.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (p *Postgres) WebhookSeenFor(ctx context.Context, tenant string) (map[string]WebhookSeen, error) {
	rows, err := p.pool.Query(ctx, `SELECT application_id, status, stage, action_required, seq FROM kyc_webhook_seen WHERE tenant=$1`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WebhookSeen{}
	for rows.Next() {
		var id string
		var s WebhookSeen
		if err := rows.Scan(&id, &s.Status, &s.Stage, &s.ActionRequired, &s.Seq); err != nil {
			return nil, err
		}
		out[id] = s
	}
	return out, rows.Err()
}

// MarkWebhookSeen never lowers seq: a second emitter that read an older row cannot move it
// back and reuse a transition number.
func (p *Postgres) MarkWebhookSeen(ctx context.Context, tenant, app string, s WebhookSeen) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_webhook_seen(tenant, application_id, status, stage, action_required, seq) VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (tenant, application_id) DO UPDATE SET status=EXCLUDED.status, stage=EXCLUDED.stage,
		action_required=EXCLUDED.action_required, seq=GREATEST(kyc_webhook_seen.seq, EXCLUDED.seq), updated_at=now()`,
		tenant, app, s.Status, s.Stage, s.ActionRequired, s.Seq)
	return err
}

// EnqueueWebhookEvent: a repeated id or a repeated (tenant, dedup_key) is no error and no row.
func (p *Postgres) EnqueueWebhookEvent(ctx context.Context, ev WebhookEvent) error {
	next := ev.NextAttemptAt
	if next.IsZero() {
		next = time.Now().UTC()
	}
	var dedup *string
	if ev.DedupKey != "" {
		dedup = &ev.DedupKey
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_webhook_events(id, tenant, event, application_id, payload, next_attempt_at, dedup_key)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, ev.ID, ev.Tenant, ev.Event, ev.ApplicationID, ev.Payload, next, dedup)
	return err
}

func (p *Postgres) ClaimWebhookEvents(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]WebhookEvent, error) {
	rows, err := p.pool.Query(ctx, `UPDATE kyc_webhook_events SET claimed_until = $2
		WHERE id IN (SELECT id FROM kyc_webhook_events
			WHERE delivered_at IS NULL AND failed_at IS NULL AND next_attempt_at <= $1 AND (claimed_until IS NULL OR claimed_until <= $1)
			ORDER BY next_attempt_at LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING id, tenant, event, application_id, payload, created_at, next_attempt_at, attempts, last_status, last_error`,
		now, now.Add(lease), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookEvent
	for rows.Next() {
		var ev WebhookEvent
		if err := rows.Scan(&ev.ID, &ev.Tenant, &ev.Event, &ev.ApplicationID, &ev.Payload, &ev.CreatedAt, &ev.NextAttemptAt, &ev.Attempts, &ev.LastStatus, &ev.LastError); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (p *Postgres) FinishWebhookAttempt(ctx context.Context, ev WebhookEvent, a WebhookAttempt, delivered, failed bool, next time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO kyc_webhook_attempts(event_id, tenant, attempted_at, status_code, error, duration_ms) VALUES($1,$2,$3,$4,$5,$6)`,
		ev.ID, ev.Tenant, a.AttemptedAt, a.StatusCode, a.Error, a.DurationMS); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE kyc_webhook_events SET attempts = attempts + 1, last_status=$2, last_error=$3, claimed_until=NULL,
		delivered_at = CASE WHEN $4 THEN $6::timestamptz ELSE delivered_at END,
		failed_at = CASE WHEN $5 THEN $6::timestamptz ELSE failed_at END,
		next_attempt_at = CASE WHEN $4 OR $5 THEN next_attempt_at ELSE $7 END
		WHERE id=$1`, ev.ID, a.StatusCode, a.Error, delivered, failed, a.AttemptedAt, next); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) WebhookDeliveries(ctx context.Context, tenant string, limit int) ([]WebhookEvent, []WebhookAttempt, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, event, application_id, created_at, next_attempt_at, attempts, delivered_at, failed_at, last_status, last_error
		FROM kyc_webhook_events WHERE tenant=$1 ORDER BY created_at DESC LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, nil, err
	}
	var evs []WebhookEvent
	for rows.Next() {
		ev := WebhookEvent{Tenant: tenant}
		if err := rows.Scan(&ev.ID, &ev.Event, &ev.ApplicationID, &ev.CreatedAt, &ev.NextAttemptAt, &ev.Attempts, &ev.DeliveredAt, &ev.FailedAt, &ev.LastStatus, &ev.LastError); err != nil {
			rows.Close()
			return nil, nil, err
		}
		evs = append(evs, ev)
	}
	rows.Close()
	arows, err := p.pool.Query(ctx, `SELECT event_id, attempted_at, status_code, error, duration_ms FROM kyc_webhook_attempts
		WHERE tenant=$1 ORDER BY attempted_at DESC LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, nil, err
	}
	defer arows.Close()
	var at []WebhookAttempt
	for arows.Next() {
		a := WebhookAttempt{Tenant: tenant}
		if err := arows.Scan(&a.EventID, &a.AttemptedAt, &a.StatusCode, &a.Error, &a.DurationMS); err != nil {
			return nil, nil, err
		}
		at = append(at, a)
	}
	return evs, at, arows.Err()
}
