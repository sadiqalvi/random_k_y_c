package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// AgentSchedule deliberately controls synthetic repairs only. No live activation.
type AgentSchedule struct {
	LastPollAt      time.Time            `json:"last_poll_at"`
	Provider        string               `json:"provider"`
	Model           string               `json:"model"`
	Paused          bool                 `json:"paused"`
	NextRun         time.Time            `json:"next_run"`
	LeaseUntil      time.Time            `json:"lease_until"`
	Active          *AgentRun            `json:"active"`
	Last            *AgentRun            `json:"last"`
	Requests        []AgentReservation   `json:"requests"`
	BlockedUntil    map[string]time.Time `json:"blocked_until"`
	VerifiedVersion string               `json:"verified_version"`
	LastAction      string               `json:"last_action"`
	LastActionAt    time.Time            `json:"last_action_at"`
}
type AgentReservation struct {
	Provider string    `json:"provider"`
	At       time.Time `json:"at"`
}
type AgentSchedulerStore interface {
	AgentSchedule(context.Context) (AgentSchedule, error)
	ControlAgentSchedule(context.Context, string) (AgentSchedule, error)
	ClaimAgentSchedule(context.Context, string, string) (*AgentRun, error)
	FinishAgentSchedule(context.Context, AgentRun, string) error
}

var ErrScheduleAction = errors.New("invalid schedule action")

// Fixed conservative caps are below the observed 50/day OpenRouter free-key
// limit (2026-10-22). A rolling day avoids provider timezone/reset assumptions.
const AgentDailyLimit = 5
const AgentLease = 3 * time.Minute // exceeds the 90s run deadline; bounds crash recovery.
func nextAgentRun(now time.Time) time.Time {
	start, _ := AgentDay(now)
	next := start.Add(4 * time.Hour)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
func initialSchedule(now time.Time) AgentSchedule {
	return AgentSchedule{Paused: true, NextRun: nextAgentRun(now), Requests: []AgentReservation{}, BlockedUntil: map[string]time.Time{}}
}

type scheduleMutation func(*AgentSchedule, time.Time) ([]AgentRun, error)

func controlSchedule(action string) scheduleMutation {
	return func(s *AgentSchedule, now time.Time) ([]AgentRun, error) {
		switch action {
		case "pause":
			s.Paused = true
		case "resume":
			s.Paused = false
		case "run_now":
			if s.Paused || (s.Active != nil && s.LeaseUntil.After(now)) {
				return nil, ErrConflict
			}
			s.NextRun = now
		default:
			return nil, ErrScheduleAction
		}
		s.LastAction = action
		s.LastActionAt = now
		return nil, nil
	}
}
func claimSchedule(provider, model string, out **AgentRun) scheduleMutation {
	return func(s *AgentSchedule, now time.Time) ([]AgentRun, error) {
		s.LastPollAt = now
		s.Provider = provider
		s.Model = model
		var changed []AgentRun
		if s.Active != nil {
			if s.LeaseUntil.After(now) {
				return nil, nil
			}
			r := *s.Active
			r.Status = "FAILED"
			r.ErrorCode = "transport"
			r.FinishedAt = &now
			changed = append(changed, r)
			s.Last = &r
			s.Active = nil
		}
		if s.Paused || now.Before(s.NextRun) {
			return changed, nil
		}
		// Reservations are made before dispatch, never refunded on error or crash.
		kept := []AgentReservation{}
		count := 0
		var last time.Time
		for _, r := range s.Requests {
			if r.At.After(now.Add(-24 * time.Hour)) {
				kept = append(kept, r)
				if r.Provider == provider {
					count++
					if r.At.After(last) {
						last = r.At
					}
				}
			}
		}
		s.Requests = kept
		if now.Before(s.BlockedUntil[provider]) || count >= AgentDailyLimit || now.Sub(last) < time.Minute {
			return changed, nil
		}
		r := AgentRun{ID: NewID(), Provider: provider, RequestedModel: model, Status: "RUNNING", Scope: "synthetic", StartedAt: now}
		if err := r.Validate(); err != nil {
			return nil, err
		}
		s.Requests = append(s.Requests, AgentReservation{provider, now})
		s.Active = &r
		s.LeaseUntil = now.Add(AgentLease)
		s.NextRun = nextAgentRun(now)
		claimed := copyAgentRun(r)
		*out = &claimed
		changed = append(changed, r)
		return changed, nil
	}
}
func finishSchedule(r AgentRun, version string) scheduleMutation {
	return func(s *AgentSchedule, now time.Time) ([]AgentRun, error) {
		if s.Active == nil || s.Active.ID != r.ID || !s.LeaseUntil.After(now) || s.Active.Provider != r.Provider || s.Active.RequestedModel != r.RequestedModel || !s.Active.StartedAt.Equal(r.StartedAt) {
			return nil, ErrConflict
		}
		_, versionErr := hex.DecodeString(version)
		if versionErr != nil {
			return nil, ErrScheduleAction
		}
		if r.Status == "RUNNING" || r.Validate() != nil || r.Scope != "synthetic" || (version != "" && (r.Status != "VERIFIED" || len(version) != 64)) {
			return nil, ErrScheduleAction
		}
		// Fencing prevents a late process from replacing a newer run or verified result.
		s.Active = nil
		s.LeaseUntil = time.Time{}
		s.Last = &r
		if r.Status == "QUOTA_BLOCKED" {
			s.BlockedUntil[r.Provider] = now.Add(24 * time.Hour)
		}
		if version != "" {
			s.VerifiedVersion = version
		}
		return []AgentRun{r}, nil
	}
}
func cloneSchedule(s AgentSchedule) AgentSchedule {
	b, _ := json.Marshal(s)
	var out AgentSchedule
	_ = json.Unmarshal(b, &out)
	return out
}
func (m *Memory) schedule(ctx context.Context, fn scheduleMutation) (AgentSchedule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	s := initialSchedule(now)
	if m.agentSchedule != nil {
		s = cloneSchedule(*m.agentSchedule)
	}
	if fn != nil {
		runs, err := fn(&s, now)
		if err != nil {
			return AgentSchedule{}, err
		}
		if m.agentRuns == nil {
			m.agentRuns = map[string]AgentRun{}
		}
		for _, r := range runs {
			if old, ok := m.agentRuns[r.ID]; ok && old.Status != "RUNNING" {
				return AgentSchedule{}, ErrConflict
			}
		}
		for _, r := range runs {
			m.agentRuns[r.ID] = copyAgentRun(r)
		}
	}
	committed := cloneSchedule(s)
	m.agentSchedule = &committed
	return cloneSchedule(s), nil
}
func (m *Memory) AgentSchedule(ctx context.Context) (AgentSchedule, error) {
	return m.schedule(ctx, nil)
}
func (m *Memory) ControlAgentSchedule(ctx context.Context, a string) (AgentSchedule, error) {
	return m.schedule(ctx, controlSchedule(a))
}
func (m *Memory) ClaimAgentSchedule(ctx context.Context, p, model string) (*AgentRun, error) {
	var r *AgentRun
	_, err := m.schedule(ctx, claimSchedule(p, model, &r))
	return r, err
}
func (m *Memory) FinishAgentSchedule(ctx context.Context, r AgentRun, v string) error {
	_, err := m.schedule(ctx, finishSchedule(r, v))
	return err
}
func (p *Postgres) schedule(ctx context.Context, fn scheduleMutation) (AgentSchedule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return AgentSchedule{}, err
	}
	defer tx.Rollback(ctx)
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return AgentSchedule{}, err
	}
	raw, _ := json.Marshal(initialSchedule(now))
	if _, err = tx.Exec(ctx, `INSERT INTO kyc_agent_schedule(id,state) VALUES(1,$1::jsonb) ON CONFLICT DO NOTHING`, raw); err != nil {
		return AgentSchedule{}, err
	}
	if err = tx.QueryRow(ctx, `SELECT state FROM kyc_agent_schedule WHERE id=1 FOR UPDATE`).Scan(&raw); err != nil {
		return AgentSchedule{}, err
	}
	// Read database time after acquiring the lock, not before a possible lock wait.
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return AgentSchedule{}, err
	}
	var s AgentSchedule
	if err = json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if fn != nil {
		runs, e := fn(&s, now)
		if e != nil {
			return s, e
		}
		for _, r := range runs {
			tag, writeErr := tx.Exec(ctx, `INSERT INTO kyc_agent_runs (`+agentCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
 ON CONFLICT(id) DO UPDATE SET resolved_model=EXCLUDED.resolved_model,status=EXCLUDED.status,error_code=EXCLUDED.error_code,input_tokens=EXCLUDED.input_tokens,output_tokens=EXCLUDED.output_tokens,total_tokens=EXCLUDED.total_tokens,reported_cost_usd=EXCLUDED.reported_cost_usd,finished_at=EXCLUDED.finished_at,http_status=EXCLUDED.http_status WHERE kyc_agent_runs.status='RUNNING' AND kyc_agent_runs.provider=EXCLUDED.provider AND kyc_agent_runs.requested_model=EXCLUDED.requested_model AND kyc_agent_runs.scope=EXCLUDED.scope AND kyc_agent_runs.started_at=EXCLUDED.started_at`, r.ID, r.Provider, r.RequestedModel, r.ResolvedModel, r.Status, r.Scope, r.ErrorCode, r.InputTokens, r.OutputTokens, r.TotalTokens, r.ReportedCostUSD, r.StartedAt, r.FinishedAt, r.HTTPStatus)
			if writeErr != nil {
				return s, writeErr
			}
			if tag.RowsAffected() == 0 {
				return s, ErrConflict
			}
		}
	}
	raw, err = json.Marshal(s)
	if err != nil {
		return s, err
	}
	if _, err = tx.Exec(ctx, `UPDATE kyc_agent_schedule SET state=$1::jsonb WHERE id=1`, raw); err != nil {
		return s, err
	}
	return s, tx.Commit(ctx)
}
func (p *Postgres) AgentSchedule(ctx context.Context) (AgentSchedule, error) {
	return p.schedule(ctx, nil)
}
func (p *Postgres) ControlAgentSchedule(ctx context.Context, a string) (AgentSchedule, error) {
	return p.schedule(ctx, controlSchedule(a))
}
func (p *Postgres) ClaimAgentSchedule(ctx context.Context, provider, model string) (*AgentRun, error) {
	var r *AgentRun
	_, err := p.schedule(ctx, claimSchedule(provider, model, &r))
	return r, err
}
func (p *Postgres) FinishAgentSchedule(ctx context.Context, r AgentRun, v string) error {
	_, err := p.schedule(ctx, finishSchedule(r, v))
	return err
}
