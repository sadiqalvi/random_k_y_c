package store

import (
	"context"
	"errors"
	"math"
	"regexp"
	"sort"
	"time"
)

type AgentRun struct {
	HTTPStatus      int        `json:"http_status"`
	ID              string     `json:"id"`
	Provider        string     `json:"provider"`
	RequestedModel  string     `json:"requested_model"`
	ResolvedModel   string     `json:"resolved_model"`
	Status          string     `json:"status"`
	Scope           string     `json:"scope"`
	ErrorCode       string     `json:"error_code"`
	InputTokens     int        `json:"input_tokens"`
	OutputTokens    int        `json:"output_tokens"`
	TotalTokens     int        `json:"total_tokens"`
	ReportedCostUSD *float64   `json:"reported_cost_usd"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
}

var agentModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/._:-]{0,150}$`)
var agentID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var runStatuses = []string{"RUNNING", "CANDIDATE", "VERIFIED", "FAILED", "QUOTA_BLOCKED", "POLICY_BLOCKED"}

func (r AgentRun) Validate() error {
	good := false
	for _, s := range runStatuses {
		if s == r.Status {
			good = true
		}
	}
	code := r.ErrorCode == "" || r.ErrorCode == "quota" || r.ErrorCode == "policy" || r.ErrorCode == "provider" || r.ErrorCode == "invalid_patch" || r.ErrorCode == "transport"
	if (r.HTTPStatus != 0 && (r.HTTPStatus < 100 || r.HTTPStatus > 599)) || !agentID.MatchString(r.ID) || !good || !code || (r.Provider != "gemini" && r.Provider != "openrouter") || (r.Scope != "synthetic" && r.Scope != "shadow") || !agentModel.MatchString(r.RequestedModel) || (r.ResolvedModel != "" && !agentModel.MatchString(r.ResolvedModel)) || r.StartedAt.IsZero() || r.InputTokens < 0 || r.OutputTokens < 0 || r.TotalTokens < 0 {
		return errors.New("invalid agent run")
	}
	if r.Status != "RUNNING" && (r.FinishedAt == nil || r.FinishedAt.Before(r.StartedAt)) {
		return errors.New("invalid agent finish time")
	}
	if r.ReportedCostUSD != nil && (math.IsNaN(*r.ReportedCostUSD) || math.IsInf(*r.ReportedCostUSD, 0) || *r.ReportedCostUSD < 0) {
		return errors.New("invalid reported cost")
	}
	return nil
}

type AgentProgress struct {
	Date            string         `json:"date"`
	Timezone        string         `json:"timezone"`
	Counts          map[string]int `json:"counts"`
	Total           int            `json:"total"`
	TotalTokens     int            `json:"total_tokens"`
	ReportedCostUSD float64        `json:"reported_cost_usd"`
	CostUnknown     int            `json:"cost_unknown"`
	Runs            []AgentRun     `json:"runs"`
}
type AgentStore interface {
	SaveAgentRun(context.Context, AgentRun) error
	AgentProgress(context.Context, time.Time) (AgentProgress, error)
}

func AgentDay(day time.Time) (time.Time, time.Time) {
	loc := time.FixedZone("Asia/Karachi", 5*3600)
	t := day.In(loc)
	start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 0, 1)
}
func emptyProgress(day time.Time) AgentProgress {
	start, _ := AgentDay(day)
	p := AgentProgress{Date: start.Format("2006-01-02"), Timezone: "Asia/Karachi", Counts: map[string]int{}, Runs: []AgentRun{}}
	for _, s := range runStatuses {
		p.Counts[s] = 0
	}
	return p
}
func sumRun(p *AgentProgress, r AgentRun) {
	p.Total++
	p.Counts[r.Status]++
	p.TotalTokens += r.TotalTokens
	if r.ReportedCostUSD == nil {
		p.CostUnknown++
	} else {
		p.ReportedCostUSD += *r.ReportedCostUSD
	}
}
func (m *Memory) SaveAgentRun(_ context.Context, r AgentRun) error {
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agentRuns == nil {
		m.agentRuns = map[string]AgentRun{}
	}
	if old, ok := m.agentRuns[r.ID]; ok && (old.Status != "RUNNING" || old.Provider != r.Provider || old.RequestedModel != r.RequestedModel || old.Scope != r.Scope || !old.StartedAt.Equal(r.StartedAt)) {
		return ErrConflict
	}
	m.agentRuns[r.ID] = copyAgentRun(r)
	return nil
}
func (m *Memory) AgentProgress(_ context.Context, day time.Time) (AgentProgress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := emptyProgress(day)
	start, end := AgentDay(day)
	for _, r := range m.agentRuns {
		if !r.StartedAt.Before(start) && r.StartedAt.Before(end) {
			sumRun(&p, r)
			p.Runs = append(p.Runs, copyAgentRun(r))
		}
	}
	sort.Slice(p.Runs, func(i, j int) bool { return p.Runs[i].StartedAt.After(p.Runs[j].StartedAt) })
	if len(p.Runs) > 100 {
		p.Runs = p.Runs[:100]
	}
	return p, nil
}

const agentCols = `id,provider,requested_model,resolved_model,status,scope,error_code,input_tokens,output_tokens,total_tokens,reported_cost_usd,started_at,finished_at,http_status`

func (p *Postgres) SaveAgentRun(ctx context.Context, r AgentRun) error {
	if err := r.Validate(); err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO kyc_agent_runs (`+agentCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
 ON CONFLICT(id) DO UPDATE SET resolved_model=EXCLUDED.resolved_model,status=EXCLUDED.status,error_code=EXCLUDED.error_code,input_tokens=EXCLUDED.input_tokens,output_tokens=EXCLUDED.output_tokens,total_tokens=EXCLUDED.total_tokens,reported_cost_usd=EXCLUDED.reported_cost_usd,finished_at=EXCLUDED.finished_at,http_status=EXCLUDED.http_status
 WHERE kyc_agent_runs.status='RUNNING' AND kyc_agent_runs.provider=EXCLUDED.provider AND kyc_agent_runs.requested_model=EXCLUDED.requested_model AND kyc_agent_runs.scope=EXCLUDED.scope AND kyc_agent_runs.started_at=EXCLUDED.started_at`, r.ID, r.Provider, r.RequestedModel, r.ResolvedModel, r.Status, r.Scope, r.ErrorCode, r.InputTokens, r.OutputTokens, r.TotalTokens, r.ReportedCostUSD, r.StartedAt, r.FinishedAt, r.HTTPStatus)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}
func (p *Postgres) AgentProgress(ctx context.Context, day time.Time) (AgentProgress, error) {
	out := emptyProgress(day)
	start, end := AgentDay(day)
	rows, err := p.pool.Query(ctx, `SELECT status,count(*),COALESCE(sum(total_tokens),0),COALESCE(sum(reported_cost_usd),0),count(*) FILTER(WHERE reported_cost_usd IS NULL) FROM kyc_agent_runs WHERE started_at >= $1 AND started_at < $2 GROUP BY status`, start, end)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var status string
		var n, tokens, unknown int
		var cost float64
		if err := rows.Scan(&status, &n, &tokens, &cost, &unknown); err != nil {
			rows.Close()
			return out, err
		}
		out.Counts[status] = n
		out.Total += n
		out.TotalTokens += tokens
		out.CostUnknown += unknown
		out.ReportedCostUSD += cost
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = p.pool.Query(ctx, `SELECT `+agentCols+` FROM kyc_agent_runs WHERE started_at >= $1 AND started_at < $2 ORDER BY started_at DESC,id DESC LIMIT 100`, start, end)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r AgentRun
		if err := rows.Scan(&r.ID, &r.Provider, &r.RequestedModel, &r.ResolvedModel, &r.Status, &r.Scope, &r.ErrorCode, &r.InputTokens, &r.OutputTokens, &r.TotalTokens, &r.ReportedCostUSD, &r.StartedAt, &r.FinishedAt, &r.HTTPStatus); err != nil {
			return out, err
		}
		out.Runs = append(out.Runs, r)
	}
	return out, rows.Err()
}

func copyAgentRun(r AgentRun) AgentRun {
	if r.FinishedAt != nil {
		t := *r.FinishedAt
		r.FinishedAt = &t
	}
	if r.ReportedCostUSD != nil {
		v := *r.ReportedCostUSD
		r.ReportedCostUSD = &v
	}
	return r
}
