package custody

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// update writes fn's changes through the old single row, as the custody code did before
// the split (tests written before Stage 3 set people up with it). The next custody call
// moves them into their rows (splitLegacy).
func (m *Manager) update(ctx context.Context, fn func(*State)) error {
	return m.Repo.ManagedUpdate(ctx, legacyKey, func(raw *json.RawMessage) error {
		s, err := m.decode(*raw)
		if err != nil {
			return err
		}
		fn(&s)
		b, err := json.Marshal(s)
		*raw = b
		return err
	})
}

// Two people's sessions are in two rows, an application's fence in a third, and the old
// single row is never written by a custody call (Stage 3, migration 0029).
func TestCustodyRowsPerPerson(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	mail := &sent{}
	m := &Manager{Repo: mem, Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	a := store.Application{ID: "a1", Tenant: "one", CNIC: "4210100000011"}
	b := store.Application{ID: "b1", Tenant: "two", CNIC: "4210100000022"}
	ta, err := m.Handoff(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	tb, err := m.Handoff(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveGeneration(ctx, a.Tenant, a.ID); err != nil {
		t.Fatal(err)
	}
	rows := mem.CustodyRows()
	if len(rows) != 3 {
		t.Fatalf("want a row per person and one for the fence, got %d", len(rows))
	}
	for name, raw := range rows {
		if strings.Contains(name, a.CNIC) || strings.Contains(string(raw), ta) || strings.Contains(string(raw), tb) {
			t.Fatal("a row name or value holds a CNIC or a token as given")
		}
	}
	if raw, _ := mem.ManagedGet(ctx, legacyKey); string(raw) != "{}" {
		t.Fatalf("the old row was written: %s", raw)
	}
	if _, err := m.Exchange(ctx, ta); err != nil {
		t.Fatal("token not found in its row:", err)
	}
	if _, err := m.Get(ctx, ta); !errors.Is(err, ErrDenied) {
		t.Fatal("a used handoff token still found")
	}
	if shard, _ := mem.CustodyLookup(ctx, kindSession, m.hash(ta)); shard != "" {
		t.Fatal("a used token's link was not removed")
	}
}

// A lock held on one person's row does not stop another person's call (the reason for the
// split: one row made every partner's users wait on each other).
func TestCustodyRowLockIsPerPerson(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	m := &Manager{Repo: mem, Key: []byte(strings.Repeat("k", 32)), Mail: &sent{}}
	a := store.Application{ID: "a1", Tenant: "one", CNIC: "4210100000011"}
	b := store.Application{ID: "b1", Tenant: "two", CNIC: "4210100000022"}
	held, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = mem.CustodyUpdate(ctx, m.personShard(a.CNIC, a.Tenant, a.ID), func(*json.RawMessage) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	done := make(chan error, 1)
	go func() { _, err := m.Handoff(ctx, b); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("another person's handoff waited on a held row")
	}
	close(release)
	wg.Wait()
}

// The old single row (production before migration 0029) is moved into the rows on first use:
// its sessions, devices, people and fences keep working, and it is left empty.
func TestCustodyLegacyRowIsSplit(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	old := &Manager{Repo: legacyOnly{mem}, Key: []byte(strings.Repeat("k", 32)), Mail: &sent{}, Now: func() time.Time { return now }}
	a := store.Application{ID: "a1", Tenant: "one", CNIC: "4210100000011"}
	tok, err := old.Handoff(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ReserveGeneration(ctx, a.Tenant, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.RecordKYCContact(ctx, a.CNIC, "kyc@example.test", "03001234567"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := mem.ManagedGet(ctx, legacyKey); len(raw) < 10 {
		t.Fatal("the old manager did not write the old row")
	}
	m := &Manager{Repo: mem, Key: old.Key, Mail: &sent{}, Now: old.Now}
	if _, err := m.Exchange(ctx, tok); err != nil {
		t.Fatal("a session of the old row is lost:", err)
	}
	if p, _ := m.Person(ctx, a.CNIC); !p.KYC || p.Email != "kyc@example.test" {
		t.Fatal("a person of the old row is lost")
	}
	if again, _ := m.ReserveGeneration(ctx, a.Tenant, a.ID); again {
		t.Fatal("the password fence of the old row is lost: a second password could be made")
	}
	if raw, _ := mem.ManagedGet(ctx, legacyKey); string(raw) != "{}" {
		t.Fatalf("the old row was not emptied: %s", raw)
	}
}

// legacyOnly hides the custody rows, as a build before migration 0029 saw the store.
type legacyOnly struct{ m *store.Memory }

func (l legacyOnly) ManagedUpdate(ctx context.Context, k string, fn func(*json.RawMessage) error) error {
	return l.m.ManagedUpdate(ctx, k, fn)
}

// Row names are keyed (Stage 3 hardening, 2026-12-05): a CNIC has about seven free digits,
// so a plain hash in a backup could be reversed by trying them all. The name is HMAC-SHA256
// with the row key, never the plain SHA-256, and the key is derived from the vault key with
// its own label (never the vault key itself).
func TestCustodyRowNamesAreKeyed(t *testing.T) {
	m := &Manager{}
	cnic := "4210100000011"
	name := m.personShard(cnic, "one", "a1")
	plain := sha256.Sum256([]byte("custody-person:" + cnic))
	if name == "p:"+hex.EncodeToString(plain[:20]) {
		t.Fatal("a person's row is named by a plain hash of the CNIC")
	}
	mac := hmac.New(sha256.New, RowKey())
	mac.Write([]byte("custody-person:" + cnic))
	if name != "p:"+hex.EncodeToString(mac.Sum(nil)[:20]) {
		t.Fatalf("a person's row is not named by the row key's HMAC: %s", name)
	}
	if strings.Contains(name, cnic) || strings.Contains(m.appShard("one", "a1"), "one:a1") {
		t.Fatal("a row name holds what it names")
	}
	a, b := RowKeyFromVaultKey("vault-key-one"), RowKeyFromVaultKey("vault-key-two")
	if bytes.Equal(a, b) || bytes.Equal(a, []byte("vault-key-one")) || len(a) != 32 {
		t.Fatal("the row key is not a 32-byte derivation of the vault key")
	}
}

// legacyCountingRepo counts reads of the old row; it is the store as a process sees it.
type legacyCountingRepo struct {
	*store.Memory
	legacyReads int
}

func (c *legacyCountingRepo) ManagedGet(ctx context.Context, key string) (json.RawMessage, error) {
	if key == legacyKey {
		c.legacyReads++
	}
	return c.Memory.ManagedGet(ctx, key)
}

// Normal traffic does not read the old global row on every call (Stage 3 hardening,
// Decision 4): once found empty it is read again only after a write to it in this process
// (seen exactly, at the next call) or, for other processes, at most every 30 s for 10
// minutes after the start.
func TestCustodyLegacyRowIsNotReadOnEveryCall(t *testing.T) {
	ctx := context.Background()
	repo := &legacyCountingRepo{Memory: store.NewMemory()}
	if err := DrainLegacy(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if repo.legacyReads != 1 {
		t.Fatalf("the start read the old row %d times, want 1", repo.legacyReads)
	}
	m := &Manager{Repo: repo, Key: []byte(strings.Repeat("k", 32)), Mail: &sent{}}
	a := store.Application{ID: "a1", Tenant: "one", CNIC: "4210100000011"}
	for i := 0; i < 20; i++ {
		tok, err := m.Handoff(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Exchange(ctx, tok); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Person(ctx, a.CNIC); err != nil {
			t.Fatal(err)
		}
	}
	if repo.legacyReads != 1 {
		t.Fatalf("60 custody calls read the old row %d more times, want 0", repo.legacyReads-1)
	}
	// A write to the old row in this process (as a test, or an old tool, makes) is moved at
	// the next call.
	if err := m.update(ctx, func(s *State) {
		s.People["4210100000022"] = Person{Email: "old@example.test"}
	}); err != nil {
		t.Fatal(err)
	}
	if p, err := m.Person(ctx, "4210100000022"); err != nil || p.Email != "old@example.test" {
		t.Fatalf("a person written to the old row after the start is lost: %+v %v", p, err)
	}
	if raw, _ := repo.Memory.ManagedGet(ctx, legacyKey); string(raw) != "{}" {
		t.Fatalf("the old row was not emptied: %s", raw)
	}
	before := repo.legacyReads
	for i := 0; i < 20; i++ {
		_, _ = m.Person(ctx, a.CNIC)
	}
	if repo.legacyReads-before > 1 {
		t.Fatalf("after the move, 20 calls read the old row %d times (one to see it empty is enough)", repo.legacyReads-before)
	}
}

// The schedule of reads for other processes' writes (a deploy's old kyc-worker): every 30 s
// at most during the 10 minutes after the first empty read, never after; a write in this
// process always reads at once.
func TestCustodyLegacyRecheckSchedule(t *testing.T) {
	var d legacyDrain
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if d.skip(0, t0) {
		t.Fatal("skipped before the row was ever read")
	}
	d.clean(5, t0)
	for _, c := range []struct {
		writes uint64
		at     time.Duration
		skip   bool
	}{
		{5, 10 * time.Second, true},
		{5, 29 * time.Second, true},
		{5, 31 * time.Second, false}, // another process may have written it: read again
		{6, 1 * time.Second, false},  // this process wrote it: read at once
	} {
		if got := d.skip(c.writes, t0.Add(c.at)); got != c.skip {
			t.Fatalf("writes %d at +%s: skip=%v, want %v", c.writes, c.at, got, c.skip)
		}
	}
	d.clean(5, t0.Add(9*time.Minute))
	if !d.skip(5, t0.Add(10*time.Minute+time.Second)) || !d.skip(5, t0.Add(48*time.Hour)) {
		t.Fatal("still read for other processes after the 10 minutes")
	}
	if d.skip(6, t0.Add(48*time.Hour)) {
		t.Fatal("a write in this process is not seen after the 10 minutes")
	}
}

// BindCNIC (option (a), owner 2026-12-05): a session opened for an application without a
// CNIC lives in the application's row; given its CNIC it moves to the person's row, its link
// follows, and it works there as a session opened with the CNIC. Again with the same CNIC is
// nothing; with another, ErrCNIC; on a gone session, ErrEnded.
func TestBindCNICMovesTheSessionToThePersonsRow(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	mail := &sent{}
	m := &Manager{Repo: mem, Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	shell := store.Application{ID: "u1", Tenant: "one"}
	h, err := m.Handoff(ctx, shell)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := m.Exchange(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := mem.CustodyLookup(ctx, kindSession, m.hash(tok))
	if !strings.HasPrefix(before, "a:") {
		t.Fatalf("a session without a CNIC is not in its application's row: %q", before)
	}
	if err := m.BindCNIC(ctx, tok, "one", "app-9", "42101-0000005-1"); err != nil {
		t.Fatal(err)
	}
	after, _ := mem.CustodyLookup(ctx, kindSession, m.hash(tok))
	if after != m.personShard("4210100000051", "one", "app-9") {
		t.Fatalf("the link does not name the person's row: %q", after)
	}
	if raw, _ := mem.CustodyGet(ctx, before); strings.Contains(string(raw), m.hash(tok)) {
		t.Fatal("the session stayed in the application's row")
	}
	v, err := m.Get(ctx, tok)
	if err != nil || v.CNIC != "4210100000051" || v.AppID != "app-9" || v.Path != "entry" {
		t.Fatalf("the session after: %+v %v", v, err)
	}
	if err := m.ConfirmCNIC(ctx, tok, "4210100000051"); err != nil {
		t.Fatalf("ConfirmCNIC after the bind: %v", err)
	}
	if err := m.Begin(ctx, tok, "new", "bind@example.test", "03000000000"); err != nil {
		t.Fatalf("Begin after the bind: %v", err)
	}
	if err := m.BindCNIC(ctx, tok, "one", "app-9", "4210100000051"); err != nil {
		t.Fatalf("the same CNIC again: %v", err)
	}
	if err := m.BindCNIC(ctx, tok, "one", "app-9", "4210100000062"); !errors.Is(err, ErrCNIC) {
		t.Fatalf("another CNIC: %v", err)
	}
	if err := m.BindCNIC(ctx, "no-such-token", "one", "app-9", "4210100000051"); !errors.Is(err, ErrEnded) {
		t.Fatalf("a gone session: %v", err)
	}
	if err := m.BindCNIC(ctx, tok, "one", "app-9", "123"); !errors.Is(err, ErrCNIC) {
		t.Fatalf("not 13 digits: %v", err)
	}
}

// The row key fails closed (pre-deploy check, 2026-12-05): never an empty key, never the
// development key unless it is allowed (a test, or an in-memory store), else ErrNoRowKey.
func TestCustodyRowKeyFailsClosed(t *testing.T) {
	if _, err := rowKeyFor(nil, false); !errors.Is(err, ErrNoRowKey) {
		t.Fatalf("no vault key, dev not allowed: %v", err)
	}
	if k, err := rowKeyFor(nil, true); err != nil || !bytes.Equal(k, devRowKey) {
		t.Fatalf("dev allowed: %v", err)
	}
	real := RowKeyFromVaultKey("vault")
	if k, err := rowKeyFor(real, false); err != nil || !bytes.Equal(k, real) {
		t.Fatalf("with the vault key: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("an empty vault key was used")
		}
	}()
	RowKeyFromVaultKey("")
}
