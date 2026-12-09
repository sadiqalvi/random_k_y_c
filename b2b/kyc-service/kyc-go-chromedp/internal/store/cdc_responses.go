package store

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/0026_cdc_responses.sql
var cdcResponsesSQL string

// CDC's answers to the response checks (owner, 2026-11-23: "we need to include
// the response check in our daily autonomous reads regardless of which account
// or what it tests, we add it to all ids"). Each night every signed-up test
// account sends CDC values it must refuse, and CDC's words are kept here, so a
// changed rejection message (issue date, mobile, email, IBAN, an application's
// status) is seen the night it changes. The admin's code runs land here too.

// CDCResponse is one answer. Sent is the kind of value sent ("wrong date",
// "non-Pakistani number"), never the value. Words are CDC's, masked
// (MaskRunError). Wording is set by the store: first, same or changed, against
// the last answer to the same check with the same outcome on the same account type.
type CDCResponse struct {
	At          time.Time `json:"at"`
	Fingerprint string    `json:"fingerprint"`
	Label       string    `json:"label"`
	AccountType string    `json:"account_type,omitempty"`
	Check       string    `json:"check"`
	Sent        string    `json:"sent,omitempty"`
	Outcome     string    `json:"outcome"`
	Words       string    `json:"words,omitempty"`
	Verdict     string    `json:"verdict,omitempty"`
	Wording     string    `json:"wording"`
	Source      string    `json:"source"`
}

// Response outcomes: CDC refused the value (with words), took it, did not offer
// the action on this account, or the check could not run.
const (
	ResponseRefused    = "refused"
	ResponseAccepted   = "accepted"
	ResponseNotOffered = "not_offered"
	ResponseError      = "error"
	// ResponseFinding: the page audit's finding (Gemini read the page and pyPSX's
	// reading disagrees; steps/cdc_page_audit.go).
	ResponseFinding = "finding"
)

// Wording against CDC's earlier answers.
const (
	WordingFirst   = "first"
	WordingSame    = "same"
	WordingChanged = "changed"
)

// CDCResponseStore keeps the answers. RecordCDCResponse sets Wording and returns
// the row as stored. Nothing is deleted.
type CDCResponseStore interface {
	RecordCDCResponse(ctx context.Context, r CDCResponse) (CDCResponse, error)
	CDCResponsesSince(ctx context.Context, since time.Time, limit int) ([]CDCResponse, error)
}

func validResponse(r CDCResponse) (CDCResponse, error) {
	switch r.Outcome {
	case ResponseRefused, ResponseAccepted, ResponseNotOffered, ResponseError, ResponseFinding:
	default:
		return r, errors.New("invalid CDC response outcome")
	}
	if r.Fingerprint == "" || r.Check == "" {
		return r, errors.New("invalid CDC response")
	}
	if r.Source == "" {
		r.Source = "nightly"
	}
	if r.At.IsZero() {
		r.At = time.Now()
	}
	r.Words = MaskRunError(r.Words)
	return r, nil
}

// wordingOf compares an answer with the last one to the same question.
func wordingOf(r CDCResponse, last *CDCResponse) string {
	switch {
	case last == nil:
		return WordingFirst
	case normalWords(last.Words) == normalWords(r.Words):
		return WordingSame
	default:
		return WordingChanged
	}
}

func normalWords(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func (m *Memory) RecordCDCResponse(_ context.Context, r CDCResponse) (CDCResponse, error) {
	r, err := validResponse(r)
	if err != nil {
		return r, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var last *CDCResponse
	for i := len(m.responses) - 1; i >= 0; i-- {
		p := m.responses[i]
		if p.Fingerprint == r.Fingerprint && p.Check == r.Check && p.AccountType == r.AccountType && p.Outcome == r.Outcome {
			last = &p
			break
		}
	}
	r.Wording = wordingOf(r, last)
	m.responses = append(m.responses, r)
	return r, nil
}

func (m *Memory) CDCResponsesSince(_ context.Context, since time.Time, limit int) ([]CDCResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CDCResponse
	for _, r := range m.responses {
		if r.At.After(since) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (p *Postgres) RecordCDCResponse(ctx context.Context, r CDCResponse) (CDCResponse, error) {
	r, err := validResponse(r)
	if err != nil {
		return r, err
	}
	var last CDCResponse
	// One test account's answer against its own last answer (F30, 2026-11-29): scoped
	// only by check, the night compared account A's words with account B's and called
	// identical home statuses "changed" (5 a night). Index kyc_cdc_responses_account.
	err = p.pool.QueryRow(ctx, `SELECT words FROM kyc_cdc_responses WHERE fingerprint=$1 AND check_name=$2 AND account_type=$3 AND outcome=$4 ORDER BY at DESC, id DESC LIMIT 1`,
		r.Fingerprint, r.Check, r.AccountType, r.Outcome).Scan(&last.Words)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		r.Wording = wordingOf(r, nil)
	case err != nil:
		return r, err
	default:
		r.Wording = wordingOf(r, &last)
	}
	_, err = p.pool.Exec(ctx, `INSERT INTO kyc_cdc_responses(at,fingerprint,label,account_type,check_name,sent,outcome,words,verdict,wording,source) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		r.At, r.Fingerprint, r.Label, r.AccountType, r.Check, r.Sent, r.Outcome, r.Words, r.Verdict, r.Wording, r.Source)
	return r, err
}

func (p *Postgres) CDCResponsesSince(ctx context.Context, since time.Time, limit int) ([]CDCResponse, error) {
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	rows, err := p.pool.Query(ctx, `SELECT at,fingerprint,label,account_type,check_name,sent,outcome,words,verdict,wording,source FROM kyc_cdc_responses WHERE at > $1 ORDER BY at, id LIMIT $2`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDCResponse
	for rows.Next() {
		var r CDCResponse
		if err := rows.Scan(&r.At, &r.Fingerprint, &r.Label, &r.AccountType, &r.Check, &r.Sent, &r.Outcome, &r.Words, &r.Verdict, &r.Wording, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TestCodeRun is an email or SMS code run the owner starts from the admin page
// (owner, 2026-11-23: "i can tap those runs on the admin page, and enter the otp
// on the admin page and submit it there"). The value is sealed with the vault
// key (SealCodeRunValue); the code is kept only until the worker reads it.
type TestCodeRun struct {
	ID          string    `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Channel     string    `json:"channel"` // email or mobile
	Sealed      []byte    `json:"-"`
	BelongsTo   string    `json:"belongs_to,omitempty"`
	Status      string    `json:"status"`
	Words       string    `json:"words,omitempty"`
	AddedBy     string    `json:"added_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Code run states, in order: queued (waiting for the worker), sending (signed in,
// sending the value), waiting_code (CDC sent a code; type it in the admin),
// verifying, then done or failed. A run waits 10 minutes for its code.
const (
	CodeRunQueued    = "queued"
	CodeRunSending   = "sending"
	CodeRunWaiting   = "waiting_code"
	CodeRunVerifying = "verifying"
	CodeRunDone      = "done"
	CodeRunFailed    = "failed"
)

// CodeRunWait is how long a run waits for the owner's code; CDC's own code
// lifetime is not known (known-issues #416), its email can take 4-5 minutes (P9).
const CodeRunWait = 10 * time.Minute

// ErrCodeRunBusy: one code run at a time per account (two would race in CDC).
var ErrCodeRunBusy = errors.New("a code run is already open on this test account")

// TestCodeRunStore keeps the runs.
type TestCodeRunStore interface {
	CreateTestCodeRun(ctx context.Context, r TestCodeRun) (TestCodeRun, error)
	ClaimTestCodeRun(ctx context.Context) (TestCodeRun, bool, error)
	UpdateTestCodeRun(ctx context.Context, id, status, words string) error
	SetTestCodeRunCode(ctx context.Context, id, code string) error
	TakeTestCodeRunCode(ctx context.Context, id string) (string, error)
	TestCodeRuns(ctx context.Context, fingerprint string, limit int) ([]TestCodeRun, error)
}

func openCodeRun(status string) bool {
	return status == CodeRunQueued || status == CodeRunSending || status == CodeRunWaiting || status == CodeRunVerifying
}

func (m *Memory) CreateTestCodeRun(_ context.Context, r TestCodeRun) (TestCodeRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.codeRuns {
		if o.run.Fingerprint == r.Fingerprint && openCodeRun(o.run.Status) {
			return r, ErrCodeRunBusy
		}
	}
	r.ID, r.Status = NewID(), CodeRunQueued
	r.CreatedAt, r.UpdatedAt = m.now(), m.now()
	m.codeRuns = append(m.codeRuns, &memCodeRun{run: r})
	return r, nil
}

type memCodeRun struct {
	run  TestCodeRun
	code string
}

func (m *Memory) ClaimTestCodeRun(context.Context) (TestCodeRun, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.codeRuns {
		if c.run.Status == CodeRunQueued {
			c.run.Status, c.run.UpdatedAt = CodeRunSending, m.now()
			return c.run, true, nil
		}
	}
	return TestCodeRun{}, false, nil
}

func (m *Memory) codeRunLocked(id string) (*memCodeRun, error) {
	for _, c := range m.codeRuns {
		if c.run.ID == id {
			return c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *Memory) UpdateTestCodeRun(_ context.Context, id, status, words string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.codeRunLocked(id)
	if err != nil {
		return err
	}
	c.run.Status, c.run.Words, c.run.UpdatedAt = status, MaskRunError(words), m.now()
	if !openCodeRun(status) {
		c.code = ""
	}
	return nil
}

func (m *Memory) SetTestCodeRunCode(_ context.Context, id, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.codeRunLocked(id)
	if err != nil {
		return err
	}
	if c.run.Status != CodeRunWaiting {
		return ErrCodeRunNotWaiting
	}
	c.code = code
	return nil
}

// ErrCodeRunNotWaiting: the run is not waiting for a code (not sent yet, or over).
var ErrCodeRunNotWaiting = errors.New("this code run is not waiting for a code")

func (m *Memory) TakeTestCodeRunCode(_ context.Context, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.codeRunLocked(id)
	if err != nil {
		return "", err
	}
	code := c.code
	c.code = ""
	return code, nil
}

func (m *Memory) TestCodeRuns(_ context.Context, fingerprint string, limit int) ([]TestCodeRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []TestCodeRun
	for i := len(m.codeRuns) - 1; i >= 0; i-- {
		if fingerprint == "" || m.codeRuns[i].run.Fingerprint == fingerprint {
			out = append(out, m.codeRuns[i].run)
		}
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, nil
}

func (p *Postgres) CreateTestCodeRun(ctx context.Context, r TestCodeRun) (TestCodeRun, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `LOCK TABLE kyc_test_code_runs IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return r, err
	}
	// A run left open by a stopped worker does not block the account for good.
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM kyc_test_code_runs WHERE fingerprint=$1 AND status IN ('queued','sending','waiting_code','verifying') AND updated_at > now() - interval '15 minutes'`, r.Fingerprint).Scan(&open); err != nil {
		return r, err
	}
	if open > 0 {
		return r, ErrCodeRunBusy
	}
	r.ID, r.Status = NewID(), CodeRunQueued
	if err := tx.QueryRow(ctx, `INSERT INTO kyc_test_code_runs(id,fingerprint,channel,sealed_value,belongs_to,status,added_by) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING created_at,updated_at`,
		r.ID, r.Fingerprint, r.Channel, r.Sealed, r.BelongsTo, r.Status, r.AddedBy).Scan(&r.CreatedAt, &r.UpdatedAt); err != nil {
		return r, err
	}
	return r, tx.Commit(ctx)
}

const codeRunCols = `id,fingerprint,channel,sealed_value,belongs_to,status,words,added_by,created_at,updated_at`

func scanCodeRun(row pgx.Row) (TestCodeRun, error) {
	var r TestCodeRun
	err := row.Scan(&r.ID, &r.Fingerprint, &r.Channel, &r.Sealed, &r.BelongsTo, &r.Status, &r.Words, &r.AddedBy, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (p *Postgres) ClaimTestCodeRun(ctx context.Context) (TestCodeRun, bool, error) {
	r, err := scanCodeRun(p.pool.QueryRow(ctx, `UPDATE kyc_test_code_runs SET status='sending', updated_at=now()
		WHERE id = (SELECT id FROM kyc_test_code_runs WHERE status='queued' ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+codeRunCols))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

func (p *Postgres) UpdateTestCodeRun(ctx context.Context, id, status, words string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_test_code_runs SET status=$2, words=$3, updated_at=now(), code=CASE WHEN $2 IN ('done','failed') THEN '' ELSE code END WHERE id=$1`, id, status, MaskRunError(words))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) SetTestCodeRunCode(ctx context.Context, id, code string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_test_code_runs SET code=$2, updated_at=now() WHERE id=$1 AND status='waiting_code'`, id, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if p.pool.QueryRow(ctx, `SELECT true FROM kyc_test_code_runs WHERE id=$1`, id).Scan(&exists) != nil {
			return ErrNotFound
		}
		return ErrCodeRunNotWaiting
	}
	return nil
}

func (p *Postgres) TakeTestCodeRunCode(ctx context.Context, id string) (string, error) {
	var code string
	err := p.pool.QueryRow(ctx, `UPDATE kyc_test_code_runs t SET code='' FROM (SELECT id, code FROM kyc_test_code_runs WHERE id=$1 FOR UPDATE) o WHERE t.id=o.id RETURNING o.code`, id).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return code, err
}

func (p *Postgres) TestCodeRuns(ctx context.Context, fingerprint string, limit int) ([]TestCodeRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT `+codeRunCols+` FROM kyc_test_code_runs WHERE ($1='' OR fingerprint=$1) ORDER BY created_at DESC LIMIT $2`, fingerprint, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TestCodeRun
	for rows.Next() {
		r, err := scanCodeRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// codeRunAAD binds a sealed value to its run's account and channel.
func codeRunAAD(fingerprint, channel string) []byte {
	return []byte("cdc-test-code-run\x00" + fingerprint + "\x00" + channel)
}

// SealCodeRunValue seals the email or mobile a code run sends.
func SealCodeRunValue(ctx context.Context, s DocumentSealer, fingerprint, channel, value string) ([]byte, error) {
	if s == nil {
		return nil, errors.New("code runs need the vault key (KYC_VAULT_KEY)")
	}
	return s.Seal(ctx, codeRunAAD(fingerprint, channel), []byte(value))
}

// OpenCodeRunValue reads it back (the worker only).
func OpenCodeRunValue(ctx context.Context, s DocumentSealer, r TestCodeRun) (string, error) {
	if s == nil {
		return "", errors.New("code runs need the vault key (KYC_VAULT_KEY)")
	}
	plain, err := s.Open(ctx, codeRunAAD(r.Fingerprint, r.Channel), r.Sealed)
	if err != nil {
		return "", err
	}
	v := string(plain)
	for i := range plain {
		plain[i] = 0
	}
	return v, nil
}

// SealCodeRunCode seals the code the owner types, so it is never in the
// database in clear (AGENTS.md: never log OTPs); stored as base64 until the
// worker takes it.
func SealCodeRunCode(ctx context.Context, s DocumentSealer, r TestCodeRun, code string) (string, error) {
	if s == nil {
		return "", errors.New("code runs need the vault key (KYC_VAULT_KEY)")
	}
	b, err := s.Seal(ctx, codeRunAAD(r.Fingerprint, "code\x00"+r.ID), []byte(code))
	return base64.StdEncoding.EncodeToString(b), err
}

// OpenCodeRunCode reads it back (the worker only).
func OpenCodeRunCode(ctx context.Context, s DocumentSealer, r TestCodeRun, stored string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || s == nil {
		return "", errors.New("code unreadable")
	}
	plain, err := s.Open(ctx, codeRunAAD(r.Fingerprint, "code\x00"+r.ID), b)
	if err != nil {
		return "", err
	}
	v := string(plain)
	for i := range plain {
		plain[i] = 0
	}
	return v, nil
}
