package store

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/legal"
	"sort"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

// Memory is an in-process Store for tests and local dev. It mirrors the Postgres
// semantics: tenant isolation, atomic single-claim, backoff on retry, stale reaper.
type Memory struct {
	cdcMaps    *memoryCDCMaps
	cdcWatch   *memoryCDCWatch
	cdcRepairs *memoryRepairs
	managed    map[string]json.RawMessage
	// custody: custody's per-person rows (custody_shards.go, migration 0029).
	custody *memCustody
	// partner: partner settings and webhooks (partner_settings.go, migration 0030).
	partner *memSettings
	// unbound: applications started without a CNIC (unbound.go, migration 0032).
	unbound *memUnbound
	// opsHolds: each held submission's hold record, by job id (ops_hold.go, migration 0033).
	opsHolds      map[string]*OpsHold
	opsAudit      []OpsAudit
	agentSchedule *AgentSchedule
	agentRuns     map[string]AgentRun
	mu            sync.Mutex
	legalDocs     map[string][]legal.Document
	legalSynced   time.Time
	legalForms    map[string][]legal.Form
	runLog        []JobEvent
	responses     []CDCResponse
	codeRuns      []*memCodeRun
	errLog        []ErrorEntry
	apps          map[string]Application
	jobs          map[string]Job
	keys          map[string]APIKey // by prefix
	now           func() time.Time
	// drafts: saved form answers + document files per application (draft.go).
	drafts map[string]*memDraft
	// The canonical state (application_state.go): rows, document proofs, event ids.
	states   map[string]*memState
	proofs   map[string]map[string][]DocumentProof
	eventSeq int64
	// jobSeq is each job's enqueue order: the claim tie-break when two jobs share
	// a CreatedAt (the Windows clock ticks in ~0.5 ms), so jobs always run in
	// the order they arrived.
	jobSeq  map[string]uint64
	nextSeq uint64
}

// WithClock supplies a clock for deterministic queue and scheduler tests. Set before use.
func (m *Memory) WithClock(now func() time.Time) *Memory { m.now = now; return m }

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{apps: map[string]Application{}, jobs: map[string]Job{}, keys: map[string]APIKey{}, now: time.Now}
}

// SetClock replaces the store's clock (tests only). A test that passes its own "now" to code
// using this store must move the store's clock with it, or every time comparison the store
// makes against the wall clock depends on the day the test runs.
func (m *Memory) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

func (m *Memory) CreateAPIKey(_ context.Context, k APIKey) (APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k.ID == "" {
		k.ID = NewID()
	}
	if _, exists := m.keys[k.Prefix]; exists {
		return APIKey{}, ErrConflict
	}
	if k.CreatedAt.IsZero() {
		k.CreatedAt = m.now().UTC()
	}
	m.keys[k.Prefix] = k
	return k, nil
}

func (m *Memory) GetAPIKeyByPrefix(_ context.Context, prefix string) (*APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[prefix]
	if !ok || !k.IsActive {
		return nil, nil
	}
	kc := k
	return &kc, nil
}

func (m *Memory) TouchAPIKey(context.Context, string) {}

func (m *Memory) CreateApplication(_ context.Context, a Application) (Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.ID == "" {
		a.ID = NewID()
	}
	if _, taken := m.apps[a.ID]; taken { // the primary key (an id given by the caller, unbound.go)
		return Application{}, ErrConflict
	}
	// UNIQUE (tenant, cnic, normalized broker) — parity with the Postgres schema.
	for _, other := range m.apps {
		if other.Tenant == a.Tenant && other.CNIC == a.CNIC && normalizedBroker(other.BrokerCode) == normalizedBroker(a.BrokerCode) && a.CNIC != "" {
			return Application{}, ErrConflict
		}
	}
	if a.Status == "" {
		a.Status = "IN_PROGRESS"
	}
	t := m.now().UTC()
	a.CreatedAt, a.UpdatedAt = t, t
	if a.TradingKeyID != "" {
		a.TradingKeyAt = &t
	}
	m.apps[a.ID] = a
	return a, nil
}

func (m *Memory) GetApplication(_ context.Context, tenant, id string) (Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant { // cross-tenant => not found
		return Application{}, ErrNotFound
	}
	return a, nil
}

func (m *Memory) GetApplicationByCNIC(_ context.Context, tenant, cnic string) (Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		if a.Tenant == tenant && a.CNIC == cnic {
			return a, nil
		}
	}
	return Application{}, ErrNotFound
}

func (m *Memory) ListApplicationsDueForStatusScan(_ context.Context, statuses []string, olderThan time.Duration, limit int) ([]Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]bool{}
	for _, s := range statuses {
		want[s] = true
	}
	cutoff := m.now().UTC().Add(-olderThan)
	var out []Application
	for _, a := range m.apps {
		if !want[a.Status] {
			continue
		}
		if a.LastStatusScanAt != nil && a.LastStatusScanAt.After(cutoff) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := time.Time{}, time.Time{}
		if out[i].LastStatusScanAt != nil {
			ti = *out[i].LastStatusScanAt
		}
		if out[j].LastStatusScanAt != nil {
			tj = *out[j].LastStatusScanAt
		}
		return ti.Before(tj)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) SetCredentialLinked(_ context.Context, tenant, id string, linked bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	switch {
	case !linked:
		a.CredentialLinkedAt = nil
	case a.CredentialLinkedAt == nil:
		t := time.Now().UTC()
		a.CredentialLinkedAt = &t
	}
	a.UpdatedAt = time.Now().UTC()
	m.apps[id] = a
	return nil
}

func (m *Memory) MarkStatusScanned(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok {
		return ErrNotFound
	}
	t := at.UTC()
	a.LastStatusScanAt = &t
	m.apps[id] = a
	return nil
}

func (m *Memory) ClaimStatusCheck(_ context.Context, id string, now time.Time, every time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok {
		return false, ErrNotFound
	}
	cutoff := now.UTC().Add(-every)
	if a.Status != "SUBMITTED" ||
		(a.LastStatusScanAt != nil && !a.LastStatusScanAt.Before(cutoff)) ||
		(a.CDCCheckedAt != nil && !a.CDCCheckedAt.Before(cutoff)) {
		return false, nil
	}
	t := now.UTC()
	a.LastStatusScanAt = &t
	m.apps[id] = a
	return true, nil
}

func (m *Memory) ListApplications(_ context.Context, tenant string, f ApplicationFilter) ([]Application, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Application
	for _, a := range m.apps {
		if tenant != "" && a.Tenant != tenant {
			continue
		}
		if f.Status != "" && a.Status != f.Status {
			continue
		}
		all = append(all, a)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].UpdatedAt.After(all[j].UpdatedAt) })
	total := len(all)
	if f.Offset > 0 {
		if f.Offset >= len(all) {
			return nil, total, nil
		}
		all = all[f.Offset:]
	}
	if f.Limit > 0 && f.Limit < len(all) {
		all = all[:f.Limit]
	}
	return all, total, nil
}

func (m *Memory) EnqueueJob(_ context.Context, j Job) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.ID == "" {
		j.ID = NewID()
	}
	if j.Status == "" {
		j.Status = JobPending
	}
	t := m.now().UTC()
	if j.AvailableAt.IsZero() {
		j.AvailableAt = t
	}
	j.CreatedAt, j.UpdatedAt = t, t
	m.jobs[j.ID] = j
	if m.jobSeq == nil {
		m.jobSeq = map[string]uint64{}
	}
	m.nextSeq++
	m.jobSeq[j.ID] = m.nextSeq
	// Coalesce: supersede any older PENDING/RETRY job for the same (application,
	// step, sub_step, kind) so a re-edited step's newest snapshot is the only one
	// that runs. See CoalesceKey: a different sub-step is a different job.
	if j.Step != "" {
		key := CoalesceKey(j.Payload)
		for id, other := range m.jobs {
			if id == j.ID || other.ApplicationID != j.ApplicationID || other.Step != j.Step || CoalesceKey(other.Payload) != key {
				continue
			}
			if other.Status == JobPending || other.Status == JobRetry || other.Status == JobWaitingCDC {
				other.Status = JobSuperseded
				other.UpdatedAt = t
				if other.LastError == "" {
					other.LastError = "superseded by a newer submission of this step"
				}
				m.jobs[id] = other
			}
		}
	}
	return j, nil
}

// ClaimJob atomically claims the oldest available PENDING/RETRY job.
func (m *Memory) ClaimJob(ctx context.Context, workerID string) (*Job, error) {
	return m.ClaimJobFor(ctx, workerID, nil)
}

// ClaimJobFor claims the oldest available job whose step is in steps (nil = any).
func (m *Memory) ClaimJobFor(_ context.Context, workerID string, steps []string) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var lane map[string]bool
	if len(steps) > 0 {
		lane = make(map[string]bool, len(steps))
		for _, s := range steps {
			lane[s] = true
		}
	}
	now := m.now().UTC()
	// Applications already running a job: their next job must wait (one APEX
	// session, one submit at a time).
	inFlight := map[string]bool{}
	for id := range m.jobs {
		if m.jobs[id].Status == JobClaimed {
			inFlight[m.apps[m.jobs[id].ApplicationID].CNIC] = true
		}
	}
	var pick *Job
	for id := range m.jobs {
		j := m.jobs[id]
		if lane != nil && !lane[j.Step] {
			continue
		}
		if (j.Status == JobPending || j.Status == JobRetry) && !j.AvailableAt.After(now) && !inFlight[m.apps[j.ApplicationID].CNIC] {
			if pick == nil || j.CreatedAt.Before(pick.CreatedAt) ||
				(j.CreatedAt.Equal(pick.CreatedAt) && m.jobSeq[j.ID] < m.jobSeq[pick.ID]) {
				jc := j
				pick = &jc
			}
		}
	}
	if pick == nil {
		return nil, nil
	}
	pick.Status = JobClaimed
	pick.Attempts++
	pick.WorkerID = workerID
	pick.UpdatedAt = now
	m.jobs[pick.ID] = *pick
	return pick, nil
}

func (m *Memory) CompleteJob(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	j.Status = JobCompleted
	j.UpdatedAt = m.now().UTC()
	m.jobs[id] = j
	return nil
}

// claimedBy reports whether job id is still CLAIMED under this exact claim.
// Caller holds m.mu.
func (m *Memory) claimedBy(id, workerID string, attempt int) (Job, bool) {
	j, ok := m.jobs[id]
	if !ok || j.Status != JobClaimed || j.WorkerID != workerID || j.Attempts != attempt {
		return j, false
	}
	return j, true
}

func (m *Memory) RenewJobLease(_ context.Context, id, workerID string, attempt int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.claimedBy(id, workerID, attempt)
	if !ok {
		return false, nil
	}
	j.UpdatedAt = m.now().UTC()
	m.jobs[id] = j
	return true, nil
}

func (m *Memory) CompleteClaimedJob(_ context.Context, id, workerID string, attempt int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.claimedBy(id, workerID, attempt)
	if !ok {
		return false, nil
	}
	j.Status = JobCompleted
	j.UpdatedAt = m.now().UTC()
	m.jobs[id] = j
	return true, nil
}

func (m *Memory) FailClaimedJob(_ context.Context, id, workerID string, attempt int, errMsg string, terminal bool, retryAfter time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.claimedBy(id, workerID, attempt)
	if !ok {
		return false, nil
	}
	now := m.now().UTC()
	if terminal {
		j.Status = JobFailed
	} else {
		j.Status = JobRetry
		j.AvailableAt = now.Add(retryAfter)
	}
	j.LastError = errMsg
	j.UpdatedAt = now
	m.jobs[id] = j
	return true, nil
}

func (m *Memory) TouchClaimedJob(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || j.Status != JobClaimed {
		return nil
	}
	j.UpdatedAt = m.now().UTC()
	m.jobs[id] = j
	return nil
}

func (m *Memory) SetJobResult(_ context.Context, id, result string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	j.Result = result
	j.UpdatedAt = m.now().UTC()
	m.jobs[id] = j
	return nil
}

func (m *Memory) FailJob(_ context.Context, id, errMsg string, terminal bool, retryAfter time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	now := m.now().UTC()
	if terminal {
		j.Status = JobFailed
	} else {
		j.Status = JobRetry
		j.AvailableAt = now.Add(retryAfter)
	}
	j.LastError = errMsg
	j.UpdatedAt = now
	m.jobs[id] = j
	return nil
}

// RecoverStaleJobs re-queues CLAIMED jobs older than staleAfter (crash recovery).
func (m *Memory) RecoverStaleJobs(_ context.Context, staleAfter time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	n := 0
	for id := range m.jobs {
		j := m.jobs[id]
		if j.Status == JobClaimed && now.Sub(j.UpdatedAt) >= staleAfter {
			j.Status = JobRetry
			j.AvailableAt = now
			j.UpdatedAt = now
			if j.LastError == "" {
				j.LastError = "recovered after worker interruption"
			}
			m.jobs[id] = j
			n++
		}
	}
	return n, nil
}

func (m *Memory) ListJobs(_ context.Context, tenant, applicationID string) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.Tenant == tenant && j.ApplicationID == applicationID {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(i, j2 int) bool {
		if out[i].CreatedAt.Equal(out[j2].CreatedAt) {
			return m.jobSeq[out[i].ID] < m.jobSeq[out[j2].ID]
		}
		return out[i].CreatedAt.Before(out[j2].CreatedAt)
	})
	return out, nil
}

func (m *Memory) GetJob(_ context.Context, tenant, applicationID, jobID string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.Tenant != tenant || j.ApplicationID != applicationID {
		return Job{}, ErrNotFound
	}
	return j, nil
}

func (m *Memory) rowLocked(a Application) ledger.Row {
	return ledger.Row{
		ApplicationID: a.ID, Status: ledger.Status(a.Status),
		ScansTodayCount: a.ScansTodayCount, ScansTodayDate: a.ScansTodayDate,
		CurrentPage: a.CurrentPage, AccountType: a.AccountType, CGPUsername: a.CNIC,
	}
}

func (m *Memory) GetLedgerRow(_ context.Context, tenant, id string) (ledger.Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ledger.Row{}, ErrNotFound
	}
	return m.rowLocked(a), nil
}

func (m *Memory) ConsumeScan(_ context.Context, tenant, id string, today time.Time, maxPerDay int) (ledger.ScanDecision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ledger.ScanDecision{}, ErrNotFound
	}
	dec := ledger.DecideScan(m.rowLocked(a), today, maxPerDay)
	if !dec.Allowed {
		return dec, nil
	}
	// Increment-before-boot: bump the day's count atomically under the lock.
	used := m.rowLocked(a).ScansUsedToday(today)
	a.ScansTodayCount = used + 1
	t := today
	a.ScansTodayDate = &t
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	return dec, nil
}

func (m *Memory) TransitionStatus(_ context.Context, tenant, id string, to ledger.Status) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return false, ErrNotFound
	}
	if !ledger.CanTransition(ledger.Status(a.Status), to) {
		return false, nil
	}
	a.Status = string(to)
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	return true, nil
}

func (m *Memory) UpdateProgress(_ context.Context, tenant, id, currentPage string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.CurrentPage = currentPage
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	return nil
}

func (m *Memory) SetAccountType(_ context.Context, tenant, id, accountType string) error {
	if accountType == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	a.AccountType = accountType
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	return nil
}

func (m *Memory) GetPortalFacts(_ context.Context, tenant, id string) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return nil, ErrNotFound
	}
	if len(a.PortalFacts) == 0 {
		return json.RawMessage(`{}`), nil
	}
	out := make(json.RawMessage, len(a.PortalFacts))
	copy(out, a.PortalFacts)
	return out, nil
}

func (m *Memory) MergeAndStorePortalFacts(_ context.Context, tenant, id string, incoming map[string]any) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return nil, ErrNotFound
	}
	merged := MergePortalFacts(FactsFromJSON(a.PortalFacts), incoming)
	raw := FactsToJSON(merged)
	a.PortalFacts = raw
	a.UpdatedAt = m.now().UTC()
	m.apps[id] = a
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out, nil
}

func (m *Memory) Ping(context.Context) error { return nil }
func (m *Memory) Close()                     {}

func normalizedBroker(b string) string {
	if b == "" {
		return "00208"
	}
	return b
}
func (m *Memory) GetApplicationByBroker(_ context.Context, tenant, cnic, broker string) (Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		if a.Tenant == tenant && a.CNIC == cnic && normalizedBroker(a.BrokerCode) == broker {
			return a, nil
		}
	}
	return Application{}, ErrNotFound
}
