package custody

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Custody's rows (Stage 3, 2026-12-04; HOSTED_ROADMAP.md Step 3a.1, migration 0029).
//
// Until now the whole State (every person, session, enrollment, remembered device, limit,
// password fence and action lease) was one JSON document in one row, and every hosted
// request of every partner took that row's lock. Now:
//
//   - a person's row ("p:" + HMAC-SHA256 of the CNIC's digits, rowHash) holds their Person, their
//     send and password limits, and every session, enrollment and remembered device of an
//     application started with that CNIC. Everything that crosses objects (Stale,
//     ReplaceProven, Prove, a device's version check) stays inside one person's row, under
//     one lock, as before;
//   - an application's row ("a:" + HMAC-SHA256 of tenant:app) holds its password fence (Generated)
//     and its action lease (Actions), which never touch a person;
//   - kyc_custody_keys finds the row of a session token ('s'), a remembered device ('d')
//     and an application ('a', for SignIn, Enrolled and Existing).
//
// A State value is still the type of every row, so each method's code is what it was; only
// which row it locks changed. The index is written after the row commits: a token is
// handed out only after its link exists, and a link left pointing at a row that no longer
// holds the object is the same as no link (the row is the truth).

// cleanupTimeout bounds the unlink of keys a call removed (best effort, after the commit).
const cleanupTimeout = 3 * time.Second

// legacyKey is the old single row in kyc_managed_state.
const legacyKey = "custody"

// Index kinds (kyc_custody_keys.kind).
const (
	kindSession = "s"
	kindDevice  = "d"
	kindApp     = "a"
)

// legacyRepo keeps the old single row for a store without custody rows: every shard is
// that row and every lookup finds it.
type legacyRepo struct{ r store.ManagedRepository }

func (l legacyRepo) CustodyUpdate(ctx context.Context, _ string, fn func(*json.RawMessage) error) error {
	return l.r.ManagedUpdate(ctx, legacyKey, fn)
}
func (l legacyRepo) CustodyGet(ctx context.Context, _ string) (json.RawMessage, error) {
	if g, ok := l.r.(store.ManagedReader); ok {
		return g.ManagedGet(ctx, legacyKey)
	}
	var out json.RawMessage
	err := l.r.ManagedUpdate(ctx, legacyKey, func(raw *json.RawMessage) error { out = append(out, (*raw)...); return nil })
	return out, err
}
func (legacyRepo) CustodyLink(context.Context, string, string, string) error { return nil }
func (legacyRepo) CustodyUnlink(context.Context, string, []string) error     { return nil }
func (legacyRepo) CustodyLookup(context.Context, string, string) (string, error) {
	return legacyKey, nil
}

// rows is the store's custody rows, or the old single row.
func (m *Manager) rows() (store.CustodyRepository, bool) {
	if r, ok := m.Repo.(store.CustodyRepository); ok {
		return r, true
	}
	return legacyRepo{m.Repo}, false
}

// rowHash names a row and an application's link: HMAC-SHA256 with the row key, cut to 160
// bits. Keyed (owner, Stage 3 hardening, 2026-12-05): a CNIC has about seven free digits
// once its region and gender digits are known, so a plain hash of it, in a backup or a log
// line that names a row, could be reversed by trying every CNIC. The key is not the session
// key (Manager.Key, kyc-api only): kyc-worker's managers have none, and they must find the
// same rows as kyc-api. It is derived from KYC_VAULT_KEY, which kyc-api, kyc-worker and the
// repair tools all read from the same env file (RowKey).
func rowHash(s string) string {
	h := hmac.New(sha256.New, RowKey())
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil)[:20])
}

// devRowKey names rows when KYC_VAULT_KEY is unset, only in tests (testing.Testing) and in a
// kyc-api or kyc-worker that runs on the in-memory store (AllowDevRowKey: nothing is kept).
var devRowKey = []byte("pypsx kyc custody rows: development and tests only")

var (
	rowKeyOnce sync.Once
	rowKeyVal  []byte
	// devRowKeyAllowed: AllowDevRowKey was called (an in-memory store).
	devRowKeyAllowed atomic.Bool
)

// ErrNoRowKey: a custody row was to be named without KYC_VAULT_KEY outside a test or an
// in-memory store.
var ErrNoRowKey = errors.New("custody: KYC_VAULT_KEY is not set, so custody rows cannot be named; set it (docs/SECRETS.md §5.1)")

// AllowDevRowKey lets this process name custody rows with the development key when
// KYC_VAULT_KEY is unset. Only kyc-api and kyc-worker on the in-memory store call it.
func AllowDevRowKey() { devRowKeyAllowed.Store(true) }

// RowKey is the key of every custody row name: HMAC-SHA256(KYC_VAULT_KEY, a fixed label),
// read once per process. Changing KYC_VAULT_KEY changes every row name (as it already makes
// every parked password unreadable, docs/SECRETS.md §5.1): never rotate it; there is no
// re-keying tool (owner, 2026-12-05).
//
// It fails closed (owner, pre-deploy check 2026-12-05): without KYC_VAULT_KEY it panics,
// unless this is a test or a process on the in-memory store (AllowDevRowKey). A row is never
// named with an empty key or, on Postgres, with the development key: a process that did so
// would write rows the real processes never find. kyc-api, kyc-worker and custody-repair also
// stop at start without the key, with a plain message (RowKeyConfigured).
func RowKey() []byte {
	rowKeyOnce.Do(func() {
		if v := os.Getenv("KYC_VAULT_KEY"); v != "" {
			rowKeyVal = RowKeyFromVaultKey(v)
		}
	})
	k, err := rowKeyFor(rowKeyVal, testing.Testing() || devRowKeyAllowed.Load())
	if err != nil {
		panic(err)
	}
	return k
}

// rowKeyFor is RowKey's choice: the vault key's row key, else the development key where it is
// allowed, else ErrNoRowKey.
func rowKeyFor(fromVault []byte, devAllowed bool) ([]byte, error) {
	switch {
	case len(fromVault) > 0:
		return fromVault, nil
	case devAllowed:
		return devRowKey, nil
	}
	return nil, ErrNoRowKey
}

// RowKeyFromVaultKey derives the row key; the label keeps it apart from every other use
// of the vault key. An empty vault key panics: a row is never named with an empty key.
func RowKeyFromVaultKey(vaultKey string) []byte {
	if vaultKey == "" {
		panic(ErrNoRowKey)
	}
	h := hmac.New(sha256.New, []byte(vaultKey))
	h.Write([]byte("pypsx-kyc custody row names v1"))
	return h.Sum(nil)
}

// RowKeyConfigured is whether row names use a real key (KYC_VAULT_KEY is set).
func RowKeyConfigured() bool { return os.Getenv("KYC_VAULT_KEY") != "" }

// personShard is the row of everything started with this CNIC. An application with no CNIC
// (none is made today; the old Elements create could) keeps its sessions in its own row.
func (m *Manager) personShard(cnic, tenant, app string) string {
	if d := onlyDigits(cnic); d != "" {
		return "p:" + rowHash("custody-person:"+d)
	}
	return m.appShard(tenant, app)
}

// appShard is the row of one application's password fence and action lease.
func (m *Manager) appShard(tenant, app string) string { return m.appShardKey(tenant + ":" + app) }

func (m *Manager) appShardKey(tenantApp string) string {
	return "a:" + rowHash("custody-app:"+tenantApp)
}

// lookup finds the row of a session token hash, a device hash or an application; "" when
// there is none. Any content still in the old row is moved first, so it is found.
func (m *Manager) lookup(ctx context.Context, kind, key string) (string, error) {
	r, sharded := m.rows()
	if sharded {
		if err := m.splitLegacy(ctx, r); err != nil {
			return "", err
		}
	}
	return r.CustodyLookup(ctx, kind, key)
}

func (m *Manager) tokenShard(ctx context.Context, token string) (string, error) {
	return m.lookup(ctx, kindSession, m.hash(token))
}

func (m *Manager) deviceShard(ctx context.Context, device string) (string, error) {
	return m.lookup(ctx, kindDevice, m.hash(device))
}

func (m *Manager) appLookup(ctx context.Context, tenant, app string) (string, error) {
	return m.lookup(ctx, kindApp, rowHash("custody-app:"+tenant+":"+app))
}

// decode reads a row as State with every map made and the ended sessions, enrollments and
// devices dropped, as the old update did on every call.
func (m *Manager) decode(raw json.RawMessage) (State, error) {
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if s.People == nil {
		s.People = map[string]Person{}
	}
	if s.Sessions == nil {
		s.Sessions = map[string]Session{}
	}
	if s.Limits == nil {
		s.Limits = map[string]Limit{}
	}
	if s.Enrollment == nil {
		s.Enrollment = map[string]Session{}
	}
	for k, v := range s.Sessions {
		if m.now().After(v.Expires) {
			delete(s.Sessions, k)
		}
	}
	for k, v := range s.Enrollment {
		if m.now().After(v.Expires) {
			delete(s.Enrollment, k)
		}
	}
	return s, nil
}

// keyset is what a row holds that the index points at.
type keyset struct {
	sessions, devices, apps map[string]bool
}

func (m *Manager) keysOf(s *State) keyset {
	k := keyset{sessions: map[string]bool{}, devices: map[string]bool{}, apps: map[string]bool{}}
	app := func(v Session) {
		if v.Tenant != "" || v.AppID != "" {
			k.apps[rowHash("custody-app:"+v.Tenant+":"+v.AppID)] = true
		}
	}
	for h, v := range s.Sessions {
		k.sessions[h] = true
		app(v)
	}
	for _, v := range s.Enrollment {
		app(v)
	}
	for h, d := range s.Devices {
		k.devices[h] = true
		app(d.Session)
	}
	return k
}

// updateShard runs fn on one row under that row's lock, then brings the index up to date:
// new sessions, devices and applications are linked (an error here fails the call, so no
// token is handed out without its link), gone ones unlinked.
func (m *Manager) updateShard(ctx context.Context, shard string, fn func(*State)) error {
	r, sharded := m.rows()
	if sharded {
		if err := m.splitLegacy(ctx, r); err != nil {
			return err
		}
	}
	var before, after keyset
	err := r.CustodyUpdate(ctx, shard, func(raw *json.RawMessage) error {
		var old State
		_ = json.Unmarshal(*raw, &old)
		before = m.keysOf(&old)
		s, err := m.decode(*raw)
		if err != nil {
			return err
		}
		fn(&s)
		s.devices(m.now())
		after = m.keysOf(&s)
		b, err := json.Marshal(s)
		*raw = b
		return err
	})
	if err != nil || !sharded {
		return err
	}
	return m.relink(ctx, r, shard, before, after)
}

func (m *Manager) relink(ctx context.Context, r store.CustodyRepository, shard string, before, after keyset) error {
	for _, kind := range []struct {
		name      string
		was, will map[string]bool
	}{{kindSession, before.sessions, after.sessions}, {kindDevice, before.devices, after.devices}, {kindApp, before.apps, after.apps}} {
		var gone []string
		for k := range kind.will {
			if !kind.was[k] {
				if err := r.CustodyLink(ctx, kind.name, k, shard); err != nil {
					return err
				}
			}
		}
		for k := range kind.was {
			if !kind.will[k] {
				gone = append(gone, k)
			}
		}
		// An application stays linked: its row may hold it again (a new handoff), and the
		// link always names the same person's row.
		if kind.name != kindApp && len(gone) > 0 {
			// Best effort: a link left behind finds a row without the object (ErrDenied).
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			_ = r.CustodyUnlink(cctx, kind.name, gone)
			cancel()
		}
	}
	return nil
}

// splitLegacy moves whatever is in the old single row into the rows above, then empties it
// (only if nobody wrote it meanwhile; otherwise it is read and moved again).
//
// When it reads the old row (owner, Stage 3 hardening, 2026-12-05: normal traffic must not
// read the old global row on every call). It used to read it before every call, for two
// reasons that still hold, so each keeps its own check:
//   - during a deploy the old kyc-worker may still write the old row for a few seconds after
//     the new kyc-api split it: the row is read again at most every legacyRecheck, and only
//     for legacyGrace after this process first found it empty (DrainLegacy at start);
//   - tests, and anything else in this process, write the old row directly: the store counts
//     this process's writes to it (store.ManagedWriteCounter), so a write is seen at the next
//     call, exactly, with no read in between.
//
// Past that, a call costs two atomic loads. A row moved here never overwrites one already
// in its new place: the new place is newer.
func (m *Manager) splitLegacy(ctx context.Context, r store.CustodyRepository) error {
	reader, ok := m.Repo.(store.ManagedReader)
	if !ok {
		return nil
	}
	var d *legacyDrain
	var writes uint64
	if wc, ok := m.Repo.(store.ManagedWriteCounter); ok {
		d = drainOf(wc)
		writes = wc.ManagedWrites(legacyKey)
		if d.skip(writes, time.Now()) {
			return nil
		}
	}
	for try := 0; try < 3; try++ {
		raw, err := reader.ManagedGet(ctx, legacyKey)
		if err != nil {
			return err
		}
		if t := bytes.TrimSpace(raw); len(t) == 0 || bytes.Equal(t, []byte("{}")) {
			if d != nil {
				d.clean(writes, time.Now())
			}
			return nil
		}
		var old State
		if err := json.Unmarshal(raw, &old); err != nil {
			return err
		}
		for shard, part := range m.partition(&old) {
			part := part
			if err := m.mergeInto(ctx, r, shard, part); err != nil {
				return err
			}
		}
		moved := false
		if err := m.Repo.ManagedUpdate(ctx, legacyKey, func(cur *json.RawMessage) error {
			if bytes.Equal(bytes.TrimSpace(*cur), bytes.TrimSpace(raw)) {
				*cur = json.RawMessage(`{}`)
				moved = true
			}
			return nil
		}); err != nil {
			return err
		}
		if moved {
			return nil
		}
	}
	return nil
}

// legacyRecheck and legacyGrace bound the reads of the old row by other processes' writes:
// every 30 s at most, for 10 minutes after this process first found it empty. A deploy
// replaces kyc-api and kyc-worker within a minute (DEPLOY_SINGAPORE.md section E).
const (
	legacyRecheck = 30 * time.Second
	legacyGrace   = 10 * time.Minute
)

// legacyDrain is one store's state of the old row in this process.
type legacyDrain struct {
	isClean   atomic.Bool
	writes    atomic.Uint64 // the store's write count when the row was last found empty
	checkedAt atomic.Int64  // unix nanoseconds of that read
	firstAt   atomic.Int64  // unix nanoseconds of the first read that found it empty
}

var legacyDrains sync.Map // store.ManagedWriteCounter -> *legacyDrain

func drainOf(wc store.ManagedWriteCounter) *legacyDrain {
	v, _ := legacyDrains.LoadOrStore(wc, &legacyDrain{})
	return v.(*legacyDrain)
}

// skip is whether the old row need not be read: found empty, not written by this process
// since, and either read within legacyRecheck or past legacyGrace.
func (d *legacyDrain) skip(writes uint64, now time.Time) bool {
	if !d.isClean.Load() || d.writes.Load() != writes {
		return false
	}
	n := now.UnixNano()
	return n-d.firstAt.Load() >= int64(legacyGrace) || n-d.checkedAt.Load() < int64(legacyRecheck)
}

func (d *legacyDrain) clean(writes uint64, now time.Time) {
	d.writes.Store(writes)
	d.checkedAt.Store(now.UnixNano())
	d.firstAt.CompareAndSwap(0, now.UnixNano())
	d.isClean.Store(true)
}

// DrainLegacy moves the old single row into the custody rows once, at a process's start
// (kyc-api, kyc-worker), so the first request does not do it.
func DrainLegacy(ctx context.Context, repo store.ManagedRepository) error {
	m := &Manager{Repo: repo}
	r, sharded := m.rows()
	if !sharded {
		return nil
	}
	return m.splitLegacy(ctx, r)
}

// partition is the old row cut into its rows.
func (m *Manager) partition(s *State) map[string]*State {
	out := map[string]*State{}
	at := func(shard string) *State {
		if out[shard] == nil {
			out[shard] = &State{People: map[string]Person{}, Sessions: map[string]Session{}, Enrollment: map[string]Session{},
				Limits: map[string]Limit{}, Devices: map[string]Device{}, Generated: map[string]bool{}, Actions: map[string]ActionLease{}}
		}
		return out[shard]
	}
	for cnic, p := range s.People {
		at(m.personShard(cnic, "", "")).People[cnic] = p
	}
	for k, l := range s.Limits {
		at(m.personShard(strings.TrimPrefix(k, "password:"), "", "")).Limits[k] = l
	}
	for k, v := range s.Sessions {
		at(m.personShard(v.CNIC, v.Tenant, v.AppID)).Sessions[k] = v
	}
	for k, v := range s.Enrollment {
		at(m.personShard(v.CNIC, v.Tenant, v.AppID)).Enrollment[k] = v
	}
	for k, d := range s.Devices {
		at(m.personShard(d.Session.CNIC, d.Session.Tenant, d.Session.AppID)).Devices[k] = d
	}
	for k, g := range s.Generated {
		at(m.appShardKey(k)).Generated[k] = g
	}
	for k, a := range s.Actions {
		at(m.appShardKey(k)).Actions[k] = a
	}
	return out
}

// mergeInto adds part to a row, keeping every entry the row already has.
func (m *Manager) mergeInto(ctx context.Context, r store.CustodyRepository, shard string, part *State) error {
	var before, after keyset
	err := r.CustodyUpdate(ctx, shard, func(raw *json.RawMessage) error {
		var s State
		if err := json.Unmarshal(*raw, &s); err != nil {
			return err
		}
		before = m.keysOf(&s)
		if s.People == nil {
			s.People = map[string]Person{}
		}
		if s.Sessions == nil {
			s.Sessions = map[string]Session{}
		}
		if s.Enrollment == nil {
			s.Enrollment = map[string]Session{}
		}
		if s.Limits == nil {
			s.Limits = map[string]Limit{}
		}
		if s.Devices == nil {
			s.Devices = map[string]Device{}
		}
		for k, v := range part.People {
			if _, ok := s.People[k]; !ok {
				s.People[k] = v
			}
		}
		for k, v := range part.Sessions {
			if _, ok := s.Sessions[k]; !ok {
				s.Sessions[k] = v
			}
		}
		for k, v := range part.Enrollment {
			if _, ok := s.Enrollment[k]; !ok {
				s.Enrollment[k] = v
			}
		}
		for k, v := range part.Limits {
			if _, ok := s.Limits[k]; !ok {
				s.Limits[k] = v
			}
		}
		for k, v := range part.Devices {
			if _, ok := s.Devices[k]; !ok {
				s.Devices[k] = v
			}
		}
		if len(part.Generated) > 0 {
			if s.Generated == nil {
				s.Generated = map[string]bool{}
			}
			for k, v := range part.Generated {
				s.Generated[k] = s.Generated[k] || v
			}
		}
		if len(part.Actions) > 0 {
			if s.Actions == nil {
				s.Actions = map[string]ActionLease{}
			}
			for k, v := range part.Actions {
				if _, ok := s.Actions[k]; !ok {
					s.Actions[k] = v
				}
			}
		}
		after = m.keysOf(&s)
		b, err := json.Marshal(s)
		*raw = b
		return err
	})
	if err != nil {
		return err
	}
	return m.relink(ctx, r, shard, before, after)
}

// readShard reads one row without a lock or a write, with whatever the old row still holds
// for it (the repair tool's preview: it never writes, F28).
func (m *Manager) readShard(ctx context.Context, shard string) (State, error) {
	r, sharded := m.rows()
	raw, err := r.CustodyGet(ctx, shard)
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if !sharded {
		return s, nil
	}
	if g, ok := m.Repo.(store.ManagedReader); ok {
		if legacy, err := g.ManagedGet(ctx, legacyKey); err == nil {
			var old State
			if json.Unmarshal(legacy, &old) == nil {
				if part := m.partition(&old)[shard]; part != nil {
					if s.People == nil {
						s.People = map[string]Person{}
					}
					if s.Devices == nil {
						s.Devices = map[string]Device{}
					}
					for k, v := range part.People {
						if _, ok := s.People[k]; !ok {
							s.People[k] = v
						}
					}
					for k, v := range part.Devices {
						if _, ok := s.Devices[k]; !ok {
							s.Devices[k] = v
						}
					}
				}
			}
		}
	}
	return s, nil
}
