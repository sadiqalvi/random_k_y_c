package store

import (
	"context"
	_ "embed"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

//go:embed migrations/0024_run_log.sql
var runLogSQL string

// The run log: every job's outcome, for every person, kept (owner, 2026-11-07:
// "make it so that all logs for all users are stored so that we can keep track and
// find errors later on ... because the form keeps changing no amount of beta testing
// will help, so we will use every users to keep measuring and to keep testing").
// kyc_jobs keeps only a job's latest error and is rewritten on each try; this keeps
// each try. An entry is the step, the outcome, the try, the CDC page a held job waits
// on, the map version and the error with digits, emails, ids and addresses masked
// (MaskRunError). Never the payload, a CNIC, a name, a password or a session.

// JobEvent is one try of one job.
type JobEvent struct {
	At            time.Time `json:"at"`
	JobID         string    `json:"job_id"`
	ApplicationID string    `json:"application_id"`
	Tenant        string    `json:"tenant"`
	Step          string    `json:"step"`
	Outcome       string    `json:"outcome"` // completed, retry, failed, held
	Attempt       int       `json:"attempt"`
	Seconds       float64   `json:"seconds"`
	WaitPage      string    `json:"wait_page,omitempty"`
	MapVersion    string    `json:"map_version,omitempty"`
	Error         string    `json:"error,omitempty"`
}

// Run log outcomes.
const (
	OutcomeCompleted = "completed"
	OutcomeRetry     = "retry"
	OutcomeFailed    = "failed"
	OutcomeHeld      = "held"
)

// RunLog keeps the entries. Nothing is deleted.
type RunLog interface {
	RecordJobEvent(ctx context.Context, e JobEvent) error
	JobEventsSince(ctx context.Context, since time.Time, limit int) ([]JobEvent, error)
}

var (
	runHex   = regexp.MustCompile(`\b[0-9a-f]{16,}\b`)
	runQuery = regexp.MustCompile(`\?[^\s"']*`)
	runURL   = regexp.MustCompile(`https?://[^\s"']+`)
)

// MaskRunError keeps an error's words and drops what could identify a person or a
// session: an address becomes its last path part, ids and digits go, emails go.
// CDC's own wording stays: it is what tells a CDC change from a typing mistake.
func MaskRunError(s string) string {
	s = runURL.ReplaceAllStringFunc(s, func(u string) string {
		u = runQuery.ReplaceAllString(u, "")
		if i := strings.LastIndex(strings.TrimRight(u, "/"), "/"); i >= 0 {
			return "<" + strings.TrimRight(u, "/")[i+1:] + ">"
		}
		return "<address>"
	})
	s = runHex.ReplaceAllString(s, "<id>")
	s = cdcmap.MaskText(strings.Join(strings.Fields(s), " "))
	return s
}

func validEvent(e JobEvent) error {
	switch e.Outcome {
	case OutcomeCompleted, OutcomeRetry, OutcomeFailed, OutcomeHeld:
	default:
		return errors.New("invalid run log outcome")
	}
	if e.JobID == "" || e.Step == "" {
		return errors.New("invalid run log entry")
	}
	return nil
}

func (m *Memory) RecordJobEvent(_ context.Context, e JobEvent) error {
	if err := validEvent(e); err != nil {
		return err
	}
	e.Error = MaskRunError(e.Error)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runLog = append(m.runLog, e)
	return nil
}

func (m *Memory) JobEventsSince(_ context.Context, since time.Time, limit int) ([]JobEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []JobEvent
	for _, e := range m.runLog {
		if e.At.After(since) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (p *Postgres) RecordJobEvent(ctx context.Context, e JobEvent) error {
	if err := validEvent(e); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_run_log(at,job_id,application_id,tenant,step,outcome,attempt,seconds,wait_page,map_version,error) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		e.At, e.JobID, e.ApplicationID, e.Tenant, e.Step, e.Outcome, e.Attempt, e.Seconds, e.WaitPage, e.MapVersion, MaskRunError(e.Error))
	return err
}

func (p *Postgres) JobEventsSince(ctx context.Context, since time.Time, limit int) ([]JobEvent, error) {
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	rows, err := p.pool.Query(ctx, `SELECT at,job_id,application_id,tenant,step,outcome,attempt,seconds,wait_page,map_version,error FROM kyc_run_log WHERE at > $1 ORDER BY at LIMIT $2`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobEvent
	for rows.Next() {
		var e JobEvent
		if err := rows.Scan(&e.At, &e.JobID, &e.ApplicationID, &e.Tenant, &e.Step, &e.Outcome, &e.Attempt, &e.Seconds, &e.WaitPage, &e.MapVersion, &e.Error); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
