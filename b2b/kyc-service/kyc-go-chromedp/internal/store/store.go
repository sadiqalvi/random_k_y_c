// Package store is the persistence layer for the KYC service: applications and a
// durable job queue (the "workers we have" from SOP-12 §6). The Store interface
// lets the API run against an in-memory fake in tests and Postgres in production.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

// ErrNotFound is returned for a missing row OR a cross-tenant access (tenant
// isolation surfaces as not-found, matching the Broker API's 404-across-tenants).
var ErrNotFound = errors.New("not found")

// ErrConflict is a uniqueness violation (e.g. a duplicate key prefix).
var ErrConflict = errors.New("conflict")

// Application is one end-user's KYC application, scoped to a partner tenant.
type Application struct {
	ID          string `json:"id"`
	Tenant      string `json:"-"` // partner_id; never leaked in responses
	CNIC        string `json:"cnic"`
	Status      string `json:"status"` // ledger.Status values
	CurrentPage string `json:"current_page,omitempty"`
	AccountType string `json:"account_type,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	// PortalFacts is the write-once NADRA / account-type snapshot blob (not always
	// loaded on every GetApplication — use GetPortalFacts when needed).
	PortalFacts     json.RawMessage `json:"portal_facts,omitempty"`
	ScansTodayCount int             `json:"scans_today_count"`
	ScansTodayDate  *time.Time      `json:"scans_today_date,omitempty"`
	// LastStatusScanAt is when the post-submit status lane last read this
	// application's CDC status (the 30-minute cadence; Python last_scan_timestamp).
	LastStatusScanAt *time.Time `json:"last_status_scan_at,omitempty"`
	// CredentialLinkedAt is set once this application may use the person's
	// RETAINED CGP credential (vault.Retained): the application whose declaration
	// CDC accepted, or a later one (any broker) whose applicant proved the password.
	CredentialLinkedAt *time.Time `json:"credential_linked_at,omitempty"`
	// BrokerCode / BrokerName: the stock broker (CDC intermediary) the account is
	// opened with; page 62 tags the CDC profile to it (reference.Brokers).
	BrokerCode string `json:"broker_code,omitempty"`
	BrokerName string `json:"broker_name,omitempty"`
	// CDC's own reading, from the submission runner and the post-submit check.
	CDCStatus      string          `json:"cdc_status,omitempty"`
	CDCReference   string          `json:"cdc_reference,omitempty"`
	Discrepancies  json.RawMessage `json:"discrepancies,omitempty"`
	CDCCheckedAt   *time.Time      `json:"cdc_checked_at,omitempty"`
	LastActivityAt *time.Time      `json:"last_activity_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	// The trading key the applicant joined through (migration 0014): the KYC
	// key's, set at creation and never moved (owner, 2026-10-25).
	TradingKeyID    string     `json:"trading_key_id,omitempty"`
	TradingKeyLabel string     `json:"trading_key_label,omitempty"`
	TradingKeyAt    *time.Time `json:"trading_key_at,omitempty"`
	// CDC's home row: its remarks and status date (migration 0021).
	CDCRemarks    string `json:"cdc_remarks,omitempty"`
	CDCStatusDate string `json:"cdc_status_date,omitempty"`
	// OnboardingMode: plain, sealed or hosted ("" before migration 0028), F21. Not
	// in any partner answer (the canonical descriptor carries what it changes).
	OnboardingMode string `json:"-"`
	// Page 62's view of the broker request CDC has recorded (migration 0021,
	// owner 2026-10-30): its status, every remark, the status date and the
	// request reference, from the post-submit status check.
	BrokerRequestStatus     string     `json:"broker_request_status,omitempty"`
	BrokerRequestRemarks    string     `json:"broker_request_remarks,omitempty"`
	BrokerRequestStatusDate string     `json:"broker_request_status_date,omitempty"`
	BrokerRequestReference  string     `json:"broker_request_reference,omitempty"`
	BrokerRequestCheckedAt  *time.Time `json:"broker_request_checked_at,omitempty"`
}

// CDCAccountExists reports whether this applicant already has a CDC account:
// registration finished here, a later stage was reached (an existing CDC user
// who signed in skips registration), or the person's retained credential was
// linked. Registering again is then refused; the applicant signs in instead.
func (a Application) CDCAccountExists() bool {
	if a.CredentialLinkedAt != nil || a.CurrentPage == "signup:complete" {
		return true
	}
	return a.CurrentPage != "" && !strings.HasPrefix(a.CurrentPage, "signup:")
}

// IdentityDone reports whether our own record already has this applicant past
// page 50 (biometric, email, mobile and IBAN all verified), so a sign-in can go
// straight to the form without asking CDC. Conservative: only positions that are
// written after identity count. "personal:prefilled" (the NADRA fetch) and
// "documents:*" (a live list) can happen earlier, so they do not.
func (a Application) IdentityDone() bool {
	switch ledger.Status(a.Status) {
	case ledger.BiometricPending:
		return false
	case ledger.Submitted, ledger.Completed, ledger.Rejected:
		return true
	}
	p := a.CurrentPage
	if p == "identity:complete" || p == "submitted" || p == "62" ||
		p == "personal:complete" || p == "personal:address" {
		return true
	}
	for _, prefix := range []string{"profession:", "nominee:", "zakat:", "fatca:", "sdd:",
		"review:", "declaration:", "submission:", "status:"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// Job is a durable unit of onboarding work (a step to drive). Enqueued in the
// same transaction that accepts the request (write-before-execute), claimed by a
// worker with FOR UPDATE SKIP LOCKED, and never lost across a crash.
type Job struct {
	CDCMapVersion     string `json:"cdc_map_version,omitempty"`
	CDCWaitPage       string `json:"cdc_wait_page,omitempty"`
	CDCContinuationOf string `json:"cdc_continuation_of,omitempty"`
	ID                string `json:"id"`
	ApplicationID     string `json:"application_id"`
	Tenant            string `json:"-"`
	Step              string `json:"step"`
	Status            string `json:"status"` // PENDING|CLAIMED|COMPLETED|FAILED|RETRY|SUPERSEDED|WAITING_CDC|WAITING_PYPSX
	Payload           []byte `json:"-"`
	Attempts          int    `json:"attempts"`
	WorkerID          string `json:"worker_id,omitempty"`
	LastError         string `json:"last_error,omitempty"`
	// Result is a handler-written, human/machine-readable outcome of a COMPLETED
	// job (e.g. "email OTP sent", or a JSON snapshot of the identity state) — the
	// success counterpart to LastError, so a partner polling a job can tell WHAT
	// succeeded, not just that it did.
	Result      string    `json:"result,omitempty"`
	AvailableAt time.Time `json:"available_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Job statuses.
const (
	JobPending    = "PENDING"
	JobWaitingCDC = "WAITING_CDC"
	JobClaimed    = "CLAIMED"
	JobCompleted  = "COMPLETED"
	JobFailed     = "FAILED"
	JobRetry      = "RETRY"
	JobSuperseded = "SUPERSEDED" // a newer job for the same (application, step) replaced this one
	// JobWaitingPyPSX: a submission held for pyPSX's team (internal/opshold, owner 2026-12-14):
	// its stop was pyPSX's to fix, so the person and the partner read it as being sent while the
	// team fixes the cause and replays it. Never claimed, never reaped, never coalesced away.
	JobWaitingPyPSX = "WAITING_PYPSX"
)

// JobHeld: a job parked until something outside it changes, CDC's form mapped
// (WAITING_CDC) or pyPSX's fault fixed (WAITING_PYPSX). Every reader that counts a
// waiting job as one still going reads both.
func JobHeld(status string) bool { return status == JobWaitingCDC || status == JobWaitingPyPSX }

// APIKey is a KYC API credential, minted in and validated against the KYC
// service's own database (the service owns its keys — it does not read the Broker
// API's partner_api_keys). The secret is never stored; only its bcrypt hash.
type APIKey struct {
	PartnerUI   bool       `json:"partner_ui"`
	ID          string     `json:"id"`
	Prefix      string     `json:"prefix"`
	PartnerID   string     `json:"partner_id"`
	KeyHash     string     `json:"-"`
	Label       string     `json:"label,omitempty"`
	Scopes      []string   `json:"scopes"`
	Environment string     `json:"environment"`
	IsActive    bool       `json:"is_active"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	// The trading key (Broker API partner_api_keys) this KYC key belongs to, with
	// its label and broker code as the Broker API sent them at minting (migration
	// 0014, owner 2026-10-25). Empty on keys made before.
	TradingKeyID    string `json:"trading_key_id,omitempty"`
	TradingKeyLabel string `json:"trading_key_label,omitempty"`
	BrokerCode      string `json:"broker_code,omitempty"`
}

// ApplicationFilter narrows an admin list query.
type ApplicationFilter struct {
	Status string
	Limit  int
	Offset int
}

// Store is the persistence contract. Every method that reads/writes an
// application or job is tenant-scoped; a mismatched tenant yields ErrNotFound.
type Store interface {
	GetApplicationByBroker(context.Context, string, string, string) (Application, error)
	// CreateApplication inserts a new application. (tenant, cnic) is unique — one
	// application per applicant per partner — so a duplicate returns ErrConflict
	// (Postgres enforced this; the in-memory store did not, which let the demo mint a
	// fresh application per page load and run two job lanes against ONE CNIC's
	// browser at once).
	CreateApplication(ctx context.Context, a Application) (Application, error)
	GetApplication(ctx context.Context, tenant, id string) (Application, error)
	// GetApplicationByCNIC returns the tenant's application for cnic (ErrNotFound if none).
	GetApplicationByCNIC(ctx context.Context, tenant, cnic string) (Application, error)
	ListApplications(ctx context.Context, tenant string, f ApplicationFilter) ([]Application, int, error)
	// ListApplicationsDueForStatusScan is the post-submit status lane's feed: across
	// ALL tenants (it is the worker's own schedule, never a partner query), the
	// applications in one of statuses whose last status scan is older than olderThan
	// (or never), oldest first.
	ListApplicationsDueForStatusScan(ctx context.Context, statuses []string, olderThan time.Duration, limit int) ([]Application, error)
	// MarkStatusScanned stamps last_status_scan_at (success or failure — the cadence
	// applies to failures too, so a broken row is not retried every tick).
	MarkStatusScanned(ctx context.Context, id string, at time.Time) error
	// ClaimStatusCheck stamps last_status_scan_at with now for a SUBMITTED
	// application whose last status scan and last stored CDC read are both older
	// than every (or never happened), and reports whether it did. Only the caller
	// that gets true queues the read, so two reads of the application at once
	// queue one (the status check on view, api/status_check.go, owner 2026-12-13).
	ClaimStatusCheck(ctx context.Context, id string, now time.Time, every time.Duration) (bool, error)
	// SetCredentialLinked sets (linked=true; keeps the first timestamp) or clears
	// credential_linked_at. ErrNotFound for a missing or other-tenant application.
	SetCredentialLinked(ctx context.Context, tenant, id string, linked bool) error

	// Ledger operations (throttle + status graph).
	GetLedgerRow(ctx context.Context, tenant, id string) (ledger.Row, error)
	// ConsumeScan is the increment-before-boot throttle: it atomically checks the
	// application is BIOMETRIC_PENDING and under the daily cap and, if so, bumps the
	// day's scan count (resetting by date) — so a crash after this still consumes the
	// attempt. Returns the same decision ledger.DecideScan would give.
	ConsumeScan(ctx context.Context, tenant, id string, today time.Time, maxPerDay int) (ledger.ScanDecision, error)
	// TransitionStatus applies to only if ledger.CanTransition(current, to); returns
	// whether it moved. Guarded against a concurrent change.
	TransitionStatus(ctx context.Context, tenant, id string, to ledger.Status) (bool, error)
	// UpdateProgress records the current onboarding page/section for resume + admin.
	UpdateProgress(ctx context.Context, tenant, id, currentPage string) error
	// SetAccountType records the applicant's Sahulat/Normal choice (Wave 5 —
	// "ask once"). Empty accountType is a no-op.
	SetAccountType(ctx context.Context, tenant, id, accountType string) error
	// GetPortalFacts / MergeAndStorePortalFacts persist write-once NADRA autofill and
	// related portal snapshots (SOP-12 Wave 3). Empty blob is {}.
	GetPortalFacts(ctx context.Context, tenant, id string) (json.RawMessage, error)
	MergeAndStorePortalFacts(ctx context.Context, tenant, id string, incoming map[string]any) (json.RawMessage, error)

	// API keys (the KYC service's own credential store).
	CreateAPIKey(ctx context.Context, k APIKey) (APIKey, error)
	// GetAPIKeyByPrefix returns the active key for a public prefix, or (nil, nil)
	// when none matches. Signature matches auth.KeyLookup so the store satisfies it.
	GetAPIKeyByPrefix(ctx context.Context, prefix string) (*APIKey, error)
	TouchAPIKey(ctx context.Context, id string)

	// EnqueueJob writes a job durably (write-before-execute). It also COALESCES:
	// any older PENDING/RETRY job for the same (application, step) is marked
	// SUPERSEDED so only the newest snapshot of a re-edited step ever runs — a
	// stale snapshot can never be applied over a fresher one (port of the Python
	// StepSyncQueue's latest-wins rule).
	EnqueueJob(ctx context.Context, j Job) (Job, error)
	// ClaimJob leases the oldest runnable job, but NEVER one whose application
	// already has a job in flight (CLAIMED): a CGP draft is a single APEX session
	// that tolerates one submit at a time, so work for one application is strictly
	// serial across the whole worker fleet (port of the Python queue's serial
	// per-session drain).
	ClaimJob(ctx context.Context, workerID string) (*Job, error)
	// ClaimJobFor is ClaimJob restricted to a worker LANE's steps (empty = any):
	// each CDC page has its own lane of workers, so a hung job on one page can never
	// starve another page's workers. The serial-per-application rule still spans all
	// lanes (an application's CLAIMED job blocks its jobs in every lane).
	ClaimJobFor(ctx context.Context, workerID string, steps []string) (*Job, error)
	CompleteJob(ctx context.Context, id string) error
	FailJob(ctx context.Context, id, errMsg string, terminal bool, retryAfter time.Duration) error

	// Fenced variants used by the worker: they only apply while the job is still
	// CLAIMED by the same claim (worker id + attempt number). Without the fence, a
	// job reaped as stale and re-claimed kept running in its first worker too — two
	// workers driving the same step on the same applicant's browser — and the first
	// one's late Complete/Fail overwrote the second's outcome. They return false
	// when the claim was lost; the worker then abandons the job instead of recording.
	RenewJobLease(ctx context.Context, id, workerID string, attempt int) (bool, error)
	CompleteClaimedJob(ctx context.Context, id, workerID string, attempt int) (bool, error)
	FailClaimedJob(ctx context.Context, id, workerID string, attempt int, errMsg string, terminal bool, retryAfter time.Duration) (bool, error)
	// TouchClaimedJob refreshes updated_at on a CLAIMED job so RecoverStaleJobs
	// does not treat an actively-running handler as a crashed worker. No-op (and
	// nil error) when the job is missing or no longer CLAIMED.
	TouchClaimedJob(ctx context.Context, id string) error
	// SetJobResult records a handler's success detail on a job (see Job.Result). It
	// is written by the handler just before it returns nil, so a subsequent
	// CompleteJob preserves it. Not tenant-scoped: the worker owns the job id.
	SetJobResult(ctx context.Context, id, result string) error
	RecoverStaleJobs(ctx context.Context, staleAfter time.Duration) (int, error)
	ListJobs(ctx context.Context, tenant, applicationID string) ([]Job, error)
	// GetJob returns one job scoped to (tenant, application) — the partner-facing
	// "checker" a client polls to learn a step's outcome (status + result / error).
	GetJob(ctx context.Context, tenant, applicationID, jobID string) (Job, error)

	// Drafts: saved form answers + documents the submission runner sends to CDC.
	DraftStore
	// Broker + CDC tracking + key listing (Broker API dashboard / admin portal).
	TrackingStore

	Ping(ctx context.Context) error
	Close()
}

// NewID returns a random 16-byte hex id (no external uuid dep needed).
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// CoalesceKey is what makes two queued jobs of one step "the same submission":
// the step's sub_step and (for documents) kind. Only a newer job with the same
// key supersedes an older one. Steps like signup (warm -> details -> password)
// and identity (email_send -> email_verify) are SEQUENCES of different
// sub-steps under one step name; coalescing on the step alone cancelled the
// earlier sub-step still in the queue (live: page 63 superseded by the password
// sent a second later, "signup not initialised").
func CoalesceKey(payload []byte) string {
	var p struct {
		SubStep string `json:"sub_step"`
		Kind    string `json:"kind"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.SubStep + "|" + p.Kind
}

// NewestJobs orders ListJobs' chronological results by completion/update time.
// A stable tie preserves newest enqueue order on clocks with coarse resolution.
func NewestJobs(jobs []Job) {
	for i, j := 0, len(jobs)-1; i < j; i, j = i+1, j-1 {
		jobs[i], jobs[j] = jobs[j], jobs[i]
	}
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].UpdatedAt.After(jobs[j].UpdatedAt) })
}
