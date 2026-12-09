package store

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

//go:embed migrations/0027_canonical_state.sql
var canonicalStateSQL string

// The canonical state record (KYC overhaul Phase 2, migration 0027). In Gate 3 it
// runs in shadow: it is written and evaluated, and nothing a partner or the hosted
// page receives is built from it yet.

// Who writes. cdc_truth has one writer, the worker (canonical-state spec §1.1).
const (
	ActorWorker   = "worker"
	ActorAPI      = "api"
	ActorBackfill = "backfill"
)

// ErrNotWorker: something other than kyc-worker tried to write cdc_truth.
var ErrNotWorker = errors.New("only kyc-worker writes cdc_truth")

// ApplicationState is one application's row. CDCTruth and Evaluated are
// kycstate's JSON; the store does not read them.
type ApplicationState struct {
	ApplicationID    string          `json:"application_id"`
	Tenant           string          `json:"tenant"`
	RequestedType    string          `json:"requested_type,omitempty"`
	StateVersion     int64           `json:"state_version"`
	CDCTruth         json.RawMessage `json:"cdc_truth"`
	CDCTruthAt       *time.Time      `json:"cdc_truth_at,omitempty"`
	Evaluated        json.RawMessage `json:"evaluated_snapshot"`
	EvaluatedVersion int64           `json:"evaluated_version"`
	Evaluator        string          `json:"evaluator,omitempty"`
	CurrentStage     string          `json:"current_stage"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// StateEvent is one append-only audit row. Payload is masked by its writer.
type StateEvent struct {
	ID           int64           `json:"id"`
	Actor        string          `json:"actor"`
	Type         string          `json:"type"`
	Page         string          `json:"page,omitempty"`
	Request      string          `json:"request,omitempty"`
	Verdict      string          `json:"verdict,omitempty"`
	StateVersion int64           `json:"state_version,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

// Document slot statuses on CDC (kyc_document_proofs.cdc_slot_status).
const (
	SlotNotSent  = "not_sent"
	SlotSent     = "sent"
	SlotListed   = "listed"
	SlotRejected = "rejected"
	SlotDeleted  = "deleted"
)

// DocumentProof is one version of one uploaded file: what was saved and what CDC
// holds, kept after the bytes are deleted (ERRATA E15).
type DocumentProof struct {
	Kind          string     `json:"kind"`
	Version       int        `json:"version"`
	SlotPage      string     `json:"slot_page,omitempty"`
	SHA256        string     `json:"sha256,omitempty"`
	Size          int        `json:"size"`
	ContentType   string     `json:"content_type"`
	UploadedAt    time.Time  `json:"uploaded_at"`
	Active        bool       `json:"active"`
	SupersededAt  *time.Time `json:"superseded_at,omitempty"`
	CDCSlotStatus string     `json:"cdc_slot_status"`
	CDCUploadedAt *time.Time `json:"cdc_uploaded_at,omitempty"`
	BytesExpireAt *time.Time `json:"bytes_expire_at,omitempty"`
	BytesPurgedAt *time.Time `json:"bytes_purged_at,omitempty"`
}

// BytesGone: the file's own bytes are deleted (or past their week); the proof stays.
func (d DocumentProof) BytesGone(now time.Time) bool {
	return d.BytesPurgedAt != nil || d.BytesExpireAt != nil && !d.BytesExpireAt.After(now)
}

// ApplicationStates is the canonical state store. Every method is tenant-scoped.
type ApplicationStates interface {
	// GetApplicationState returns the row, or ErrNotFound.
	GetApplicationState(ctx context.Context, tenant, appID string) (ApplicationState, error)
	// EnsureApplicationState creates the row if there is none (a backfill, or the
	// first write). It never changes an existing row; created says which.
	EnsureApplicationState(ctx context.Context, tenant, appID, requestedType, actor string) (created bool, err error)
	// UpdateCDCTruth applies fn to the truth under a row lock, as the worker only
	// (ErrNotWorker otherwise). fn returns the new truth and its event; a nil truth
	// writes nothing. state_version goes up by one per write.
	UpdateCDCTruth(ctx context.Context, tenant, appID, actor string, fn func(old json.RawMessage) (json.RawMessage, StateEvent, error)) (ApplicationState, error)
	// SaveEvaluation stores an evaluation computed from fromVersion; ErrConflict
	// when the truth has moved on since (a stale evaluation is never kept).
	SaveEvaluation(ctx context.Context, tenant, appID string, fromVersion int64, stage, evaluator string, snapshot json.RawMessage) error
	// ListStateEvents is the newest first, at most limit.
	ListStateEvents(ctx context.Context, tenant, appID string, limit int) ([]StateEvent, error)
	// ListDocumentProofs lists the active versions, or every version with all.
	ListDocumentProofs(ctx context.Context, tenant, appID string, all bool) ([]DocumentProof, error)
	// RecordDocumentAtCDC sets what CDC holds for the active version of a kind (worker).
	RecordDocumentAtCDC(ctx context.Context, tenant, appID, kind, slotPage, status string, at time.Time) error
	// BackfillDocumentProof writes a first proof for a file saved before 0027, only
	// when the kind has no proof yet; added says whether it did.
	BackfillDocumentProof(ctx context.Context, tenant, appID string, d DraftDocument, digest string, expires *time.Time) (added bool, err error)
	// BackfillCandidates lists, oldest first, applications with no state row or with
	// a saved document that has no proof (files saved before 0027). Reads only.
	BackfillCandidates(ctx context.Context, limit int) ([]Application, error)
}

var slotStatuses = map[string]bool{SlotNotSent: true, SlotSent: true, SlotListed: true, SlotRejected: true, SlotDeleted: true}

// FileDigest is a file's SHA-256, hex. Non-reversible; the file is never stored here.
func FileDigest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func validRequestedType(t string) string {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "NOR":
		return "NOR"
	case "ASN":
		return "ASN"
	}
	return ""
}

// ---- Memory ----

type memState struct {
	row    ApplicationState
	events []StateEvent
}

func (m *Memory) memStates() map[string]*memState {
	if m.states == nil {
		m.states = map[string]*memState{}
	}
	return m.states
}

func (m *Memory) memProofs() map[string]map[string][]DocumentProof {
	if m.proofs == nil {
		m.proofs = map[string]map[string][]DocumentProof{}
	}
	return m.proofs
}

func (m *Memory) ownedLocked(tenant, appID string) (Application, error) {
	a, ok := m.apps[appID]
	if !ok || a.Tenant != tenant || tenant == "" {
		return Application{}, ErrNotFound
	}
	return a, nil
}

func (m *Memory) GetApplicationState(_ context.Context, tenant, appID string) (ApplicationState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return ApplicationState{}, err
	}
	s, ok := m.memStates()[appID]
	if !ok {
		return ApplicationState{}, ErrNotFound
	}
	return copyState(s.row), nil
}

func copyState(r ApplicationState) ApplicationState {
	r.CDCTruth = append(json.RawMessage(nil), r.CDCTruth...)
	r.Evaluated = append(json.RawMessage(nil), r.Evaluated...)
	return r
}

func (m *Memory) ensureLocked(tenant, appID, requestedType string) (*memState, bool) {
	if s, ok := m.memStates()[appID]; ok {
		return s, false
	}
	now := m.now().UTC()
	s := &memState{row: ApplicationState{ApplicationID: appID, Tenant: tenant, RequestedType: validRequestedType(requestedType), StateVersion: 1,
		CDCTruth: json.RawMessage(`{}`), Evaluated: json.RawMessage(`{}`), CurrentStage: "unknown", CreatedAt: now, UpdatedAt: now}}
	m.memStates()[appID] = s
	return s, true
}

func (m *Memory) EnsureApplicationState(_ context.Context, tenant, appID, requestedType, actor string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, err := m.ownedLocked(tenant, appID)
	if err != nil {
		return false, err
	}
	if requestedType == "" {
		requestedType = a.AccountType
	}
	s, created := m.ensureLocked(tenant, appID, requestedType)
	if created {
		s.events = append(s.events, StateEvent{ID: m.nextEventID(), Actor: actor, Type: "state_created", StateVersion: 1, Payload: json.RawMessage(`{}`), CreatedAt: m.now().UTC()})
	}
	return created, nil
}

func (m *Memory) nextEventID() int64 {
	m.eventSeq++
	return m.eventSeq
}

func (m *Memory) UpdateCDCTruth(_ context.Context, tenant, appID, actor string, fn func(json.RawMessage) (json.RawMessage, StateEvent, error)) (ApplicationState, error) {
	if actor != ActorWorker {
		return ApplicationState{}, ErrNotWorker
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, err := m.ownedLocked(tenant, appID)
	if err != nil {
		return ApplicationState{}, err
	}
	s, created := m.ensureLocked(tenant, appID, a.AccountType)
	if created { // as Postgres: the row's first event, kept even if fn fails
		s.events = append(s.events, StateEvent{ID: m.nextEventID(), Actor: actor, Type: "state_created", StateVersion: 1, Payload: json.RawMessage(`{}`), CreatedAt: m.now().UTC()})
	}
	next, ev, err := fn(append(json.RawMessage(nil), s.row.CDCTruth...))
	if err != nil {
		return ApplicationState{}, err
	}
	if next == nil {
		return copyState(s.row), nil
	}
	if !json.Valid(next) {
		return ApplicationState{}, errors.New("cdc_truth is not JSON")
	}
	now := m.now().UTC()
	s.row.CDCTruth, s.row.CDCTruthAt, s.row.UpdatedAt = append(json.RawMessage(nil), next...), &now, now
	s.row.StateVersion++
	ev.ID, ev.Actor, ev.StateVersion, ev.CreatedAt = m.nextEventID(), actor, s.row.StateVersion, now
	if ev.Payload == nil {
		ev.Payload = json.RawMessage(`{}`)
	}
	s.events = append(s.events, ev)
	return copyState(s.row), nil
}

func (m *Memory) SaveEvaluation(_ context.Context, tenant, appID string, fromVersion int64, stage, evaluator string, snapshot json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return err
	}
	s, ok := m.memStates()[appID]
	if !ok {
		return ErrNotFound
	}
	if s.row.StateVersion != fromVersion {
		return ErrConflict
	}
	s.row.Evaluated, s.row.EvaluatedVersion, s.row.CurrentStage, s.row.Evaluator = append(json.RawMessage(nil), snapshot...), fromVersion, stage, evaluator
	s.row.UpdatedAt = m.now().UTC()
	return nil
}

func (m *Memory) ListStateEvents(_ context.Context, tenant, appID string, limit int) ([]StateEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return nil, err
	}
	s, ok := m.memStates()[appID]
	if !ok {
		return nil, nil
	}
	out := make([]StateEvent, 0, len(s.events))
	for i := len(s.events) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, s.events[i])
	}
	return out, nil
}

// addProofLocked supersedes the active version of the kind and adds the next one.
func (m *Memory) addProofLocked(appID string, d DraftDocument, digest string, expires *time.Time) {
	now := m.now().UTC()
	byKind := m.memProofs()[appID]
	if byKind == nil {
		byKind = map[string][]DocumentProof{}
		m.memProofs()[appID] = byKind
	}
	list := byKind[d.Kind]
	for i := range list {
		if list[i].Active {
			list[i].Active, list[i].SupersededAt = false, &now
		}
	}
	list = append(list, DocumentProof{Kind: d.Kind, Version: len(list) + 1, SHA256: digest, Size: d.Size, ContentType: d.ContentType,
		UploadedAt: now, Active: true, CDCSlotStatus: SlotNotSent, BytesExpireAt: expires})
	byKind[d.Kind] = list
}

func (m *Memory) ListDocumentProofs(_ context.Context, tenant, appID string, all bool) ([]DocumentProof, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return nil, err
	}
	var out []DocumentProof
	for _, list := range m.memProofs()[appID] {
		for _, p := range list {
			if all || p.Active {
				out = append(out, p)
			}
		}
	}
	sortProofs(out)
	return out, nil
}

func sortProofs(out []DocumentProof) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind == out[j].Kind {
			return out[i].Version < out[j].Version
		}
		return out[i].Kind < out[j].Kind
	})
}

func (m *Memory) RecordDocumentAtCDC(_ context.Context, tenant, appID, kind, slotPage, status string, at time.Time) error {
	if !slotStatuses[status] {
		return errors.New("unknown document slot status")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return err
	}
	list := m.memProofs()[appID][kind]
	for i := range list {
		if list[i].Active {
			at := at.UTC()
			list[i].CDCSlotStatus, list[i].SlotPage = status, slotPage
			if status == SlotListed || status == SlotSent {
				list[i].CDCUploadedAt = &at
			}
			return nil
		}
	}
	return ErrNotFound
}

func (m *Memory) BackfillDocumentProof(_ context.Context, tenant, appID string, d DraftDocument, digest string, expires *time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownedLocked(tenant, appID); err != nil {
		return false, err
	}
	if len(m.memProofs()[appID][d.Kind]) > 0 {
		return false, nil
	}
	m.addProofLocked(appID, d, digest, expires)
	return true, nil
}

func (m *Memory) BackfillCandidates(_ context.Context, limit int) ([]Application, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Application
	for id, a := range m.apps {
		_, has := m.memStates()[id]
		missing := false
		if d := m.drafts[id]; d != nil {
			for kind := range d.docs {
				if len(m.memProofs()[id][kind]) == 0 {
					missing = true
				}
			}
		}
		if !has || missing {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

var (
	_ ApplicationStates = (*Memory)(nil)
	_ ApplicationStates = (*Postgres)(nil)
)

// retireProofLocked marks the active version of a deleted file gone from pyPSX.
func (m *Memory) retireProofLocked(appID, kind string) {
	now := m.now().UTC()
	list := m.memProofs()[appID][kind]
	for i := range list {
		if list[i].Active {
			list[i].Active, list[i].SupersededAt = false, &now
		}
	}
}
