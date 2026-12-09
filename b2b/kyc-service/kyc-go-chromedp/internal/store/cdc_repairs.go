package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Autonomous repair state (AUTONOMOUS_REPAIR_PLAN phases 4-7, migration 0019).
// Worker-only infrastructure: no partner, model or public endpoint writes it.

type CDCChangeEvent struct {
	ID       string          `json:"id"`
	Version  string          `json:"version"`
	Page     string          `json:"page"`
	Changes  []cdcmap.Change `json:"changes"`
	Blocking bool            `json:"blocking"`
	Created  time.Time       `json:"created_at"`
}

const (
	RepairAssessing       = "ASSESSING"
	RepairHeldForOwner    = "HELD_FOR_OWNER"
	RepairWaitingBudget   = "WAITING_BUDGET"
	RepairWaitingIdentity = "WAITING_IDENTITY"
	RepairProofFailed     = "PROOF_FAILED"
	RepairReleased        = "RELEASED"
	RepairConfirmed       = "CONFIRMED"
	RepairRolledBack      = "ROLLED_BACK"
	RepairResolved        = "RESOLVED"
	RepairSuperseded      = "SUPERSEDED"
)

// RepairOpen statuses are worked on by the runner; the rest are final or wait
// for something outside it (the owner, a merge).
func RepairOpen(status string) bool {
	switch status {
	case RepairAssessing, RepairWaitingBudget, RepairWaitingIdentity, RepairProofFailed, RepairReleased, RepairRolledBack:
		return true
	}
	return false
}

type CDCRepair struct {
	ID               string          `json:"id"`
	BaseVersion      string          `json:"base_version"`
	Page             string          `json:"page"`
	ChangeIDs        []string        `json:"change_ids"`
	Status           string          `json:"status"`
	Decisions        json.RawMessage `json:"decisions,omitempty"`
	Patch            json.RawMessage `json:"patch,omitempty"`
	CandidateVersion string          `json:"candidate_version,omitempty"`
	Proof            json.RawMessage `json:"proof,omitempty"`
	PRURL            string          `json:"pr_url,omitempty"`
	Attempts         int             `json:"attempts"`
	Summary          string          `json:"summary"`
	NotifiedStatus   string          `json:"notified_status,omitempty"`
	ReleasedAt       *time.Time      `json:"released_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// RepairID is stable for one page's set of open changes on one base version, so
// a restarted runner continues the same repair instead of starting another.
func RepairID(base, page string, changeIDs []string) string {
	ids := append([]string(nil), changeIDs...)
	sort.Strings(ids)
	h := sha256.Sum256([]byte(base + "|" + page + "|" + strings.Join(ids, ",")))
	return hex.EncodeToString(h[:8])
}

// Test identity stages, in the order a CDC account goes through them. The proof
// runner picks an identity whose stage still shows the changed page.
const (
	StageUnknown          = "unknown"           // fixture entry without a stage: read proofs only
	StageFresh            = "fresh"             // never signed up on CDC
	StageRegistered       = "registered"        // account exists; page 50 not finished
	StageIdentityVerified = "identity_verified" // page 50 done; form not yet saved on CDC
	StageFormSaved        = "form_saved"        // every section and document saved; not submitted
	StageSubmitted        = "submitted"         // declaration sent; CDC has not approved yet
	StageApproved         = "approved"          // CDC approved; broker page 62 not done
	StageBrokerDone       = "broker_done"       // broker request sent
)

var stageOrder = []string{StageUnknown, StageFresh, StageRegistered, StageIdentityVerified, StageFormSaved, StageSubmitted, StageApproved, StageBrokerDone}

func ValidStage(s string) bool {
	for _, v := range stageOrder {
		if v == s {
			return true
		}
	}
	return false
}

type CDCIdentityUse struct {
	Repair string    `json:"repair"`
	Page   string    `json:"page"`
	Proof  string    `json:"proof"`
	At     time.Time `json:"at"`
}

type CDCTestIdentity struct {
	Fingerprint string            `json:"fingerprint"`
	Label       string            `json:"label"`
	Stage       string            `json:"stage"`
	SignupUsed  bool              `json:"signup_used"`
	Uses        []CDCIdentityUse  `json:"uses"`
	Flags       map[string]string `json:"flags,omitempty"`
}

// TestIdentityFingerprint names a test CNIC without storing it.
func TestIdentityFingerprint(cnic string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, cnic)
	h := sha256.Sum256([]byte("pypsx-cdc-test-identity:" + digits))
	return hex.EncodeToString(h[:16])
}

type CDCRepairStore interface {
	ActiveCDCRelease(context.Context) (active, previous string, err error)
	OpenCDCChanges(context.Context) ([]CDCChangeEvent, error)
	// LatestCDCObservations returns the newest readings of a page, newest first,
	// on any map version (structure only; the caller re-targets the version).
	LatestCDCObservations(context.Context, string, int) ([]cdcmap.Observation, error)
	// CDCOutcomesSince returns live jobs' submit outcomes on these pages, made on
	// this map version after since. Read-only walks are not live outcomes.
	CDCOutcomesSince(context.Context, string, []string, time.Time) ([]cdcmap.Observation, error)
	SaveCDCRepair(context.Context, CDCRepair) error
	ListCDCRepairs(context.Context, int) ([]CDCRepair, error)
	// ReleaseCDCRepair activates an already proven version for every job at once
	// (decision 3). It resolves the released pages' changes, carries every other
	// open change over to the new version (those pages keep waiting) and creates
	// successors for held jobs that are no longer blocked.
	ReleaseCDCRepair(context.Context, string, *cdcmap.Snapshot, []string) error
	// RollbackCDCRepair returns to previous, reopens its changes on these pages
	// and leaves their held jobs waiting (plan 3.7).
	RollbackCDCRepair(context.Context, string, string, []string) error
	// ResolveCDCChanges closes non-blocking (rule) changes that need no new map.
	ResolveCDCChanges(context.Context, []string) error
	ReserveRepairRequest(context.Context, string, time.Time, int) (bool, error)
	SyncCDCTestIdentities(context.Context, []CDCTestIdentity) error
	CDCTestIdentities(context.Context) ([]CDCTestIdentity, error)
	RecordCDCTestIdentityUse(context.Context, string, CDCIdentityUse, bool) error
	// RecordCDCWalkFlags compares one test identity's page flags with its last
	// walk and records any difference as a non-blocking flag_changed change, but
	// for the expected ones: flags pyPSX moved itself (ExpectedCDCFlags).
	RecordCDCWalkFlags(ctx context.Context, fingerprint, version, page string, flags map[string]string, expected ...string) ([]cdcmap.Change, error)
}

var errNotProven = errors.New("CDC map version is not saved as proven")

func karachiDay(t time.Time) string {
	return t.In(time.FixedZone("Asia/Karachi", 5*3600)).Format("2006-01-02")
}

// ---- memory implementation (tests and local dev) ----

type memoryRepairs struct {
	repairs    map[string]CDCRepair
	identities map[string]CDCTestIdentity
	budget     map[string]int
	usage      []RepairUsage
	changeLog  []ChangeLogEntry
	accounts   map[string]CDCTestAccount // admin-managed test accounts (cdc_test_accounts.go)
}

func (m *Memory) repairsLocked() *memoryRepairs {
	if m.cdcRepairs == nil {
		m.cdcRepairs = &memoryRepairs{repairs: map[string]CDCRepair{}, identities: map[string]CDCTestIdentity{}, budget: map[string]int{}}
	}
	return m.cdcRepairs
}

func (m *Memory) ActiveCDCRelease(context.Context) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.cdcMapsLocked()
	return s.active, s.previous, nil
}

func (m *Memory) OpenCDCChanges(context.Context) ([]CDCChangeEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.cdcMapsLocked().active
	var out []CDCChangeEvent
	for id, c := range m.cdcWatchLocked().changes {
		if c.version == active && !c.resolved {
			out = append(out, CDCChangeEvent{ID: id, Version: c.version, Page: c.page, Changes: append([]cdcmap.Change(nil), c.list...), Blocking: c.blocking, Created: c.created})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Page == out[j].Page {
			return out[i].ID < out[j].ID
		}
		return out[i].Page < out[j].Page
	})
	return out, nil
}

func (m *Memory) LatestCDCObservations(_ context.Context, page string, limit int) ([]cdcmap.Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []cdcmap.Observation
	records := m.cdcWatchLocked().records
	for i := len(records) - 1; i >= 0 && len(out) < limit; i-- {
		if records[i].o.Page == page {
			out = append(out, records[i].o)
		}
	}
	return out, nil
}

func (m *Memory) CDCOutcomesSince(_ context.Context, version string, pages []string, since time.Time) ([]cdcmap.Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]bool{}
	for _, p := range pages {
		want[p] = true
	}
	var out []cdcmap.Observation
	for _, r := range m.cdcWatchLocked().records {
		if r.job != "" && r.o.Version == version && want[r.o.Page] && r.o.Outcome != "" && !r.at.Before(since) {
			out = append(out, r.o)
		}
	}
	return out, nil
}

func (m *Memory) SaveCDCRepair(_ context.Context, r CDCRepair) error {
	if r.ID == "" || r.Status == "" {
		return errors.New("invalid CDC repair")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	now := m.now().UTC()
	if old, ok := state.repairs[r.ID]; ok {
		r.CreatedAt = old.CreatedAt
	} else {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	state.repairs[r.ID] = r
	return nil
}

func (m *Memory) ListCDCRepairs(_ context.Context, limit int) ([]CDCRepair, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CDCRepair
	for _, r := range m.repairsLocked().repairs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt) || out[i].UpdatedAt.Equal(out[j].UpdatedAt) && out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) ReleaseCDCRepair(_ context.Context, expected string, s *cdcmap.Snapshot, pages []string) error {
	if s == nil || expected == s.Version() {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	maps := m.cdcMapsLocked()
	if maps.active != expected {
		return ErrConflict
	}
	if _, ok := maps.versions[s.Version()]; !ok {
		return errNotProven
	}
	released := map[string]bool{}
	for _, p := range pages {
		released[p] = true
	}
	watch := m.cdcWatchLocked()
	for id, c := range watch.changes {
		if c.version != expected || c.resolved {
			continue
		}
		if released[c.page] {
			c.resolved = true
			watch.changes[id] = c
			continue
		}
		carried := c
		carried.version = s.Version()
		carried.created = m.now().UTC()
		watch.changes[cdcmap.ChangeID(s.Version(), c.page, c.list)] = carried
	}
	maps.previous, maps.active = maps.active, s.Version()
	m.resumeCDCLocked(s.Version())
	return nil
}

func (m *Memory) RollbackCDCRepair(_ context.Context, current, previous string, pages []string) error {
	if current == previous || previous == "" {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	maps := m.cdcMapsLocked()
	if maps.active != current {
		return ErrConflict
	}
	if _, ok := maps.versions[previous]; !ok {
		return ErrNotFound
	}
	rolled := map[string]bool{}
	for _, p := range pages {
		rolled[p] = true
	}
	watch := m.cdcWatchLocked()
	for id, c := range watch.changes {
		if c.version == previous && rolled[c.page] {
			c.resolved = false
			watch.changes[id] = c
		}
	}
	maps.previous, maps.active = current, previous
	m.resumeCDCLocked(previous)
	return nil
}

func (m *Memory) ResolveCDCChanges(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	watch := m.cdcWatchLocked()
	for _, id := range ids {
		c, ok := watch.changes[id]
		if !ok || c.blocking {
			return ErrConflict
		}
		c.resolved = true
		watch.changes[id] = c
	}
	return nil
}

func (m *Memory) ReserveRepairRequest(_ context.Context, provider string, now time.Time, limit int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := karachiDay(now) + "|" + provider
	state := m.repairsLocked()
	if state.budget[key] >= limit {
		return false, nil
	}
	state.budget[key]++
	return true, nil
}

func (m *Memory) SyncCDCTestIdentities(_ context.Context, ids []CDCTestIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	for _, id := range ids {
		if id.Fingerprint == "" || !ValidStage(id.Stage) {
			return errors.New("invalid CDC test identity")
		}
		old, ok := state.identities[id.Fingerprint]
		if ok {
			old.Label = id.Label
			// The owner's file can move an identity on; a proof never moves it
			// back, and a spent sign-up stays spent.
			if stageIndex(id.Stage) > stageIndex(old.Stage) {
				old.Stage = id.Stage
			}
			state.identities[id.Fingerprint] = old
			continue
		}
		id.Uses = nil
		id.Flags = nil
		state.identities[id.Fingerprint] = id
	}
	return nil
}

func (m *Memory) CDCTestIdentities(context.Context) ([]CDCTestIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CDCTestIdentity
	for _, id := range m.repairsLocked().identities {
		id.Uses = append([]CDCIdentityUse(nil), id.Uses...)
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

func (m *Memory) RecordCDCTestIdentityUse(_ context.Context, fingerprint string, use CDCIdentityUse, signup bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	id, ok := state.identities[fingerprint]
	if !ok {
		return ErrNotFound
	}
	if signup {
		if id.SignupUsed || id.Stage != StageFresh {
			return ErrConflict
		}
		id.SignupUsed = true
		id.Stage = StageRegistered
	}
	id.Uses = append(id.Uses, use)
	state.identities[fingerprint] = id
	return nil
}

func (m *Memory) RecordCDCWalkFlags(_ context.Context, fingerprint, version, page string, flags map[string]string, expected ...string) ([]cdcmap.Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	id, ok := state.identities[fingerprint]
	if !ok {
		return nil, ErrNotFound
	}
	changes := unexpectedFlags(cdcmap.CompareFlags(id.Flags, flags), expected)
	id.Flags = map[string]string{}
	for k, v := range flags {
		id.Flags[k] = v
	}
	state.identities[fingerprint] = id
	if len(changes) > 0 {
		watch := m.cdcWatchLocked()
		watch.changes[cdcmap.ChangeID(version, page, changes)] = cdcChangeRecord{version: version, page: page, list: changes, blocking: false, created: m.now().UTC()}
	}
	return changes, nil
}

func stageIndex(s string) int {
	for i, v := range stageOrder {
		if v == s {
			return i
		}
	}
	return -1
}
