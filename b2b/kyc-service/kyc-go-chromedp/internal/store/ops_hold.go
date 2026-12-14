package store

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// The silent ops hold (owner, 2026-12-14; internal/opshold, migration 0033): a submission
// whose stop is pyPSX's to fix is parked as WAITING_PYPSX, the person and the partner read
// it as being sent, and pyPSX's team replays it after the fix. These are the store's
// halves of it; internal/opshold decides what is held and runs the alerts and replays.

// OpsHoldSpec is what the worker records when it holds a claimed job.
type OpsHoldSpec struct {
	Fault     string // opshold's fixed fault word
	Signature string // fault|page|field: the lane breaker counts holds of one signature
	Page      string // CDC's page, or the submission's section, where it stopped
	Field     string // pyPSX's key of the question, when CDC named one
	Reason    string // the job's own error: kept in last_error, internal only
	Build     string // the worker build that held it
	// AutoRetry (CDC did not answer after every try, D1): the job is tried again every
	// RetryEvery while its first hold is younger than RetryFor; after that it stays held.
	AutoRetry  bool
	RetryEvery time.Duration
	RetryFor   time.Duration
}

// OpsHold is a held submission as pyPSX's team reads it (never a partner).
type OpsHold struct {
	JobID             string     `json:"job_id"`
	ApplicationID     string     `json:"application_id"`
	Tenant            string     `json:"tenant"`
	BrokerCode        string     `json:"broker_code,omitempty"`
	Step              string     `json:"step"`
	Status            string     `json:"status"`
	Fault             string     `json:"fault"`
	Signature         string     `json:"signature"`
	Page              string     `json:"page,omitempty"`
	Field             string     `json:"field,omitempty"`
	Reason            string     `json:"reason,omitempty"`
	Attempts          int        `json:"attempts"`
	HeldAt            time.Time  `json:"held_at"`
	RetryAt           *time.Time `json:"retry_at,omitempty"`
	Build             string     `json:"build,omitempty"`
	ReplayRequestedAt *time.Time `json:"replay_requested_at,omitempty"`
	ReplayBy          string     `json:"replay_by,omitempty"`
	ReplayNote        string     `json:"replay_note,omitempty"`
	ReplayCheckJob    string     `json:"replay_check_job,omitempty"`
	Result            string     `json:"-"`
	Payload           []byte     `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
}

// OpsAudit is one line of the ops audit (kyc_ops_audit): who did what to which hold.
type OpsAudit struct {
	ID                string    `json:"id"`
	At                time.Time `json:"at"`
	Operator          string    `json:"operator,omitempty"`
	Action            string    `json:"action"`
	JobID             string    `json:"job_id,omitempty"`
	ContinuationJobID string    `json:"continuation_job_id,omitempty"`
	ApplicationID     string    `json:"application_id,omitempty"`
	Tenant            string    `json:"tenant,omitempty"`
	Fault             string    `json:"fault,omitempty"`
	Build             string    `json:"build,omitempty"`
	Note              string    `json:"note,omitempty"`
}

// OpsHolds is the store of held submissions. Postgres and Memory have it.
type OpsHolds interface {
	// HoldClaimedOpsJob parks a job this claim still holds (worker id and attempt, as the
	// other fenced writes). false: the claim was lost, nothing changed.
	HoldClaimedOpsJob(ctx context.Context, id, worker string, attempt int, h OpsHoldSpec) (bool, error)
	// HoldStaleSubmissions holds, instead of re-queueing, every stale CLAIMED submission
	// already tried tries times: a worker that dies on it each time would otherwise run it
	// for ever (the reaper's RETRY never meets the attempt limit). Returns those held.
	HoldStaleSubmissions(ctx context.Context, staleAfter time.Duration, tries int, h OpsHoldSpec) ([]OpsHold, error)
	// ListOpsHolds lists the jobs held now (WAITING_PYPSX), oldest hold first.
	ListOpsHolds(ctx context.Context) ([]OpsHold, error)
	// GetOpsHold reads one job that was ever held, whatever its status now.
	GetOpsHold(ctx context.Context, jobID string) (OpsHold, error)
	// CountOpsHolds counts the holds of signature since since, whatever became of them.
	CountOpsHolds(ctx context.Context, signature string, since time.Time) (int, error)
	// ReleaseOpsRetry makes a held job whose automatic retry is due runnable again (RETRY,
	// now). false: not held, or not due.
	ReleaseOpsRetry(ctx context.Context, jobID string, now time.Time) (bool, error)
	// RequestOpsReplay records a replay asked for: who, why, and the CDC read that must
	// finish first. false: the job is not held, or a replay is already asked for.
	RequestOpsReplay(ctx context.Context, jobID, by, note, checkJob string) (bool, error)
	// ClearOpsReplay forgets a replay asked for (its CDC read failed): the job stays held.
	ClearOpsReplay(ctx context.Context, jobID string) error
	// ContinueOpsHold replaces a held job with a new PENDING job of the same payload that
	// continues it (cdc_continuation_of, as a CDC continuation: a partner polling the old job
	// id reads the new one), its CDC map pin cleared so it runs on the map live now. A newer
	// submission of the application wins: the hold is superseded and newer is its id.
	ContinueOpsHold(ctx context.Context, jobID string) (continuation string, newer bool, err error)
	// CloseOpsHold completes a held job with result (CDC's home showed it sent already).
	CloseOpsHold(ctx context.Context, jobID, result string) (bool, error)
	// ReleaseOpsHold fails a held job, as it would have failed without the hold: the
	// person's normal "not sent" path (a team decision, never automatic).
	ReleaseOpsHold(ctx context.Context, jobID, result, lastError string) (bool, error)
	RecordOpsAudit(ctx context.Context, a OpsAudit) error
	// ListOpsAudit lists a job's audit lines ("" = every job), newest first.
	ListOpsAudit(ctx context.Context, jobID string, limit int) ([]OpsAudit, error)
	// OldestWaitingSubmission is the oldest submission runnable since before before and
	// still not claimed (nil when none): the kyc-api watchdog's question.
	OldestWaitingSubmission(ctx context.Context, before time.Time) (*Job, error)
}

var (
	_ OpsHolds = (*Memory)(nil)
	_ OpsHolds = (*Postgres)(nil)
)

// ---- Memory ------------------------------------------------------------------------------

func (m *Memory) opsHold(id string) *OpsHold {
	if m.opsHolds == nil {
		m.opsHolds = map[string]*OpsHold{}
	}
	h := m.opsHolds[id]
	if h == nil {
		h = &OpsHold{JobID: id}
		m.opsHolds[id] = h
	}
	return h
}

// opsView is a hold as read: the job's own fields with the hold's. Caller holds m.mu.
func (m *Memory) opsView(h *OpsHold) OpsHold {
	out := *h
	j := m.jobs[h.JobID]
	out.ApplicationID, out.Tenant, out.Step, out.Status, out.Attempts = j.ApplicationID, j.Tenant, j.Step, j.Status, j.Attempts
	out.Reason, out.Result, out.Payload, out.CreatedAt = j.LastError, j.Result, j.Payload, j.CreatedAt
	out.BrokerCode = m.apps[j.ApplicationID].BrokerCode
	return out
}

func (m *Memory) holdLocked(j *Job, h OpsHoldSpec, now time.Time) {
	r := m.opsHold(j.ID)
	if r.HeldAt.IsZero() {
		r.HeldAt = now
	}
	r.Fault, r.Signature, r.Page, r.Field, r.Build = h.Fault, h.Signature, h.Page, h.Field, h.Build
	r.RetryAt = nil
	if h.AutoRetry && now.Sub(r.HeldAt) < h.RetryFor {
		at := now.Add(h.RetryEvery)
		r.RetryAt = &at
	}
	r.ReplayRequestedAt, r.ReplayBy, r.ReplayNote, r.ReplayCheckJob = nil, "", "", ""
	j.Status, j.UpdatedAt = JobWaitingPyPSX, now
	if h.Reason != "" {
		j.LastError = h.Reason
	}
}

func (m *Memory) HoldClaimedOpsJob(_ context.Context, id, worker string, attempt int, h OpsHoldSpec) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.claimedBy(id, worker, attempt)
	if !ok {
		return false, nil
	}
	m.holdLocked(&j, h, m.now().UTC())
	m.jobs[id] = j
	return true, nil
}

func (m *Memory) HoldStaleSubmissions(_ context.Context, staleAfter time.Duration, tries int, h OpsHoldSpec) ([]OpsHold, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	var out []OpsHold
	for id := range m.jobs {
		j := m.jobs[id]
		if j.Status != JobClaimed || j.Step != "submission" || j.Attempts < tries || now.Sub(j.UpdatedAt) < staleAfter {
			continue
		}
		m.holdLocked(&j, h, now)
		m.jobs[id] = j
		out = append(out, m.opsView(m.opsHolds[id]))
	}
	return out, nil
}

func (m *Memory) ListOpsHolds(_ context.Context) ([]OpsHold, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OpsHold
	for id, h := range m.opsHolds {
		if m.jobs[id].Status == JobWaitingPyPSX {
			out = append(out, m.opsView(h))
		}
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].HeldAt.Equal(out[k].HeldAt) {
			return m.jobSeq[out[i].JobID] < m.jobSeq[out[k].JobID]
		}
		return out[i].HeldAt.Before(out[k].HeldAt)
	})
	return out, nil
}

func (m *Memory) GetOpsHold(_ context.Context, jobID string) (OpsHold, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.opsHolds[jobID]
	if !ok {
		return OpsHold{}, ErrNotFound
	}
	return m.opsView(h), nil
}

func (m *Memory) CountOpsHolds(_ context.Context, signature string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, h := range m.opsHolds {
		if h.Signature == signature && !h.HeldAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (m *Memory) ReleaseOpsRetry(_ context.Context, jobID string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	h := m.opsHolds[jobID]
	if !ok || h == nil || j.Status != JobWaitingPyPSX || h.RetryAt == nil || h.RetryAt.After(now) || h.ReplayRequestedAt != nil {
		return false, nil
	}
	h.RetryAt = nil
	t := m.now().UTC()
	j.Status, j.AvailableAt, j.UpdatedAt = JobRetry, t, t
	m.jobs[jobID] = j
	return true, nil
}

func (m *Memory) RequestOpsReplay(_ context.Context, jobID, by, note, checkJob string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.opsHolds[jobID]
	if h == nil || m.jobs[jobID].Status != JobWaitingPyPSX || h.ReplayRequestedAt != nil {
		return false, nil
	}
	t := m.now().UTC()
	h.ReplayRequestedAt, h.ReplayBy, h.ReplayNote, h.ReplayCheckJob = &t, by, note, checkJob
	h.RetryAt = nil // a replay asked for replaces the automatic retries
	return true, nil
}

func (m *Memory) ClearOpsReplay(_ context.Context, jobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.opsHolds[jobID]; h != nil {
		h.ReplayRequestedAt, h.ReplayBy, h.ReplayNote, h.ReplayCheckJob = nil, "", "", ""
	}
	return nil
}

func (m *Memory) ContinueOpsHold(_ context.Context, jobID string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.jobs[jobID]
	if !ok || old.Status != JobWaitingPyPSX {
		return "", false, ErrConflict
	}
	now := m.now().UTC()
	for id, n := range m.jobs {
		if id != jobID && n.ApplicationID == old.ApplicationID && n.Step == old.Step &&
			(n.Status == JobPending || n.Status == JobRetry || n.Status == JobClaimed) {
			old.Status, old.UpdatedAt = JobSuperseded, now
			old.LastError = "superseded by a newer submission of this step"
			m.jobs[jobID] = old
			return id, true, nil
		}
	}
	next := Job{ID: NewID(), ApplicationID: old.ApplicationID, Tenant: old.Tenant, Step: old.Step, Status: JobPending,
		Payload: old.Payload, CDCContinuationOf: old.ID, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
	m.jobs[next.ID] = next
	if m.jobSeq == nil {
		m.jobSeq = map[string]uint64{}
	}
	m.nextSeq++
	m.jobSeq[next.ID] = m.nextSeq
	res, _ := json.Marshal(map[string]string{"next": "continuing", "continuation_job_id": next.ID})
	old.Status, old.Result, old.UpdatedAt = JobSuperseded, string(res), now
	m.jobs[jobID] = old
	return next.ID, false, nil
}

func (m *Memory) CloseOpsHold(_ context.Context, jobID, result string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.Status != JobWaitingPyPSX {
		return false, nil
	}
	j.Status, j.Result, j.LastError, j.UpdatedAt = JobCompleted, result, "", m.now().UTC()
	m.jobs[jobID] = j
	return true, nil
}

func (m *Memory) ReleaseOpsHold(_ context.Context, jobID, result, lastError string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.Status != JobWaitingPyPSX {
		return false, nil
	}
	j.Status, j.Result, j.LastError, j.UpdatedAt = JobFailed, result, lastError, m.now().UTC()
	m.jobs[jobID] = j
	if h := m.opsHolds[jobID]; h != nil {
		h.RetryAt = nil
	}
	return true, nil
}

func (m *Memory) RecordOpsAudit(_ context.Context, a OpsAudit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.ID == "" {
		a.ID = NewID()
	}
	if a.At.IsZero() {
		a.At = m.now().UTC()
	}
	m.opsAudit = append(m.opsAudit, a)
	return nil
}

func (m *Memory) ListOpsAudit(_ context.Context, jobID string, limit int) ([]OpsAudit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OpsAudit
	for i := len(m.opsAudit) - 1; i >= 0; i-- {
		if a := m.opsAudit[i]; jobID == "" || a.JobID == jobID || a.ContinuationJobID == jobID {
			out = append(out, a)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *Memory) OldestWaitingSubmission(_ context.Context, before time.Time) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var pick *Job
	for _, j := range m.jobs {
		if j.Step != "submission" || (j.Status != JobPending && j.Status != JobRetry) || j.AvailableAt.After(before) {
			continue
		}
		if pick == nil || j.AvailableAt.Before(pick.AvailableAt) {
			jc := j
			pick = &jc
		}
	}
	return pick, nil
}
