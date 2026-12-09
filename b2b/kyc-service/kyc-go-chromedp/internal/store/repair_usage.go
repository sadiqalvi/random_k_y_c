package store

import (
	"context"
	_ "embed"
	"errors"
	"sort"
	"time"
)

//go:embed migrations/0020_repair_usage_and_change_log.sql
var repairUsageSQL string

// RepairUsage is one model request by a repair agent. Cost is pyPSX's estimate
// from the provider's price list (DeepSeek); Gemini's free tier records 0.
type RepairUsage struct {
	At              time.Time `json:"at"`
	Provider        string    `json:"provider"`
	Model           string    `json:"model"`
	Purpose         string    `json:"purpose"` // assess, escalate, benchmark
	RepairID        string    `json:"repair_id,omitempty"`
	InputTokens     int       `json:"input_tokens"`
	OutputTokens    int       `json:"output_tokens"`
	CacheHitTokens  int       `json:"cache_hit_tokens"`
	CacheMissTokens int       `json:"cache_miss_tokens"`
	CostUSD         float64   `json:"cost_usd"`
	Peak            bool      `json:"peak"`
	Outcome         string    `json:"outcome"` // ok, refused, http_429, error
}

// RepairUsageDay sums one provider's requests on one Karachi day.
type RepairUsageDay struct {
	Day             string  `json:"day"`
	Provider        string  `json:"provider"`
	Requests        int     `json:"requests"`
	InputTokens     int     `json:"input_tokens"`
	OutputTokens    int     `json:"output_tokens"`
	CacheHitTokens  int     `json:"cache_hit_tokens"`
	CacheMissTokens int     `json:"cache_miss_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	PeakRequests    int     `json:"peak_requests"`
	Refused         int     `json:"refused"`
}

// ChangeLogEntry is one line of the CDC change log: on SeenOn, on Page/Step,
// CDC made a Category change to Control; Decision is what pyPSX does now.
type ChangeLogEntry struct {
	SeenOn   string `json:"seen_on"`
	Page     string `json:"page"`
	Step     string `json:"step,omitempty"`
	Category string `json:"category"`
	Control  string `json:"control,omitempty"`
	Required bool   `json:"required"`
	Label    string `json:"label,omitempty"`
	Decision string `json:"decision"`
	Detail   string `json:"detail"`
	RepairID string `json:"repair_id,omitempty"`
	// RepairStatus is the repair's status now (set by the API): a line keeps the
	// decision of the day it was seen, this says whether it still stands (2026-11-12).
	RepairStatus string    `json:"repair_status,omitempty"`
	Created      time.Time `json:"created_at"`
}

type RepairUsageStore interface {
	RecordRepairUsage(context.Context, RepairUsage) error
	RepairUsageSince(context.Context, time.Time) ([]RepairUsageDay, error)
	RepairCostOn(context.Context, string, time.Time) (float64, error)
	AppendCDCChangeLog(context.Context, []ChangeLogEntry) error
	CDCChangeLog(context.Context, int) ([]ChangeLogEntry, error)
}

func validUsage(u RepairUsage) error {
	if u.Provider == "" || u.Purpose == "" || u.InputTokens < 0 || u.OutputTokens < 0 || u.CostUSD < 0 {
		return errors.New("invalid repair usage")
	}
	return nil
}

func addDay(days map[string]*RepairUsageDay, u RepairUsage) {
	key := karachiDay(u.At) + "|" + u.Provider
	d := days[key]
	if d == nil {
		d = &RepairUsageDay{Day: karachiDay(u.At), Provider: u.Provider}
		days[key] = d
	}
	d.Requests++
	d.InputTokens += u.InputTokens
	d.OutputTokens += u.OutputTokens
	d.CacheHitTokens += u.CacheHitTokens
	d.CacheMissTokens += u.CacheMissTokens
	d.CostUSD += u.CostUSD
	if u.Peak {
		d.PeakRequests++
	}
	if u.Outcome != "ok" {
		d.Refused++
	}
}

func sortedDays(days map[string]*RepairUsageDay) []RepairUsageDay {
	out := make([]RepairUsageDay, 0, len(days))
	for _, d := range days {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day == out[j].Day {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Day > out[j].Day
	})
	return out
}

// ---- memory ----

func (m *Memory) RecordRepairUsage(_ context.Context, u RepairUsage) error {
	if err := validUsage(u); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u.At.IsZero() {
		u.At = m.now().UTC()
	}
	state := m.repairsLocked()
	state.usage = append(state.usage, u)
	return nil
}

func (m *Memory) RepairUsageSince(_ context.Context, since time.Time) ([]RepairUsageDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	days := map[string]*RepairUsageDay{}
	for _, u := range m.repairsLocked().usage {
		if !u.At.Before(since) {
			addDay(days, u)
		}
	}
	return sortedDays(days), nil
}

func (m *Memory) RepairCostOn(_ context.Context, provider string, day time.Time) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0.0
	for _, u := range m.repairsLocked().usage {
		if u.Provider == provider && karachiDay(u.At) == karachiDay(day) {
			total += u.CostUSD
		}
	}
	return total, nil
}

func (m *Memory) AppendCDCChangeLog(_ context.Context, entries []ChangeLogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	for _, e := range entries {
		dup := false
		for _, old := range state.changeLog {
			if old.RepairID == e.RepairID && old.Page == e.Page && old.Category == e.Category && old.Control == e.Control {
				dup = true
			}
		}
		if !dup {
			e.Created = m.now().UTC()
			state.changeLog = append(state.changeLog, e)
		}
	}
	return nil
}

func (m *Memory) CDCChangeLog(_ context.Context, limit int) ([]ChangeLogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	log := m.repairsLocked().changeLog
	out := make([]ChangeLogEntry, 0, len(log))
	for i := len(log) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, log[i])
	}
	return out, nil
}

// ---- postgres ----

func (p *Postgres) RecordRepairUsage(ctx context.Context, u RepairUsage) error {
	if err := validUsage(u); err != nil {
		return err
	}
	if u.At.IsZero() {
		u.At = time.Now().UTC()
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO kyc_agent_repair_usage(at,provider,model,purpose,repair_id,input_tokens,output_tokens,cache_hit_tokens,cache_miss_tokens,cost_usd,peak,outcome) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		u.At, u.Provider, u.Model, u.Purpose, u.RepairID, u.InputTokens, u.OutputTokens, u.CacheHitTokens, u.CacheMissTokens, u.CostUSD, u.Peak, u.Outcome)
	return err
}

func (p *Postgres) RepairUsageSince(ctx context.Context, since time.Time) ([]RepairUsageDay, error) {
	rows, err := p.pool.Query(ctx, `SELECT at,provider,input_tokens,output_tokens,cache_hit_tokens,cache_miss_tokens,cost_usd::float8,peak,outcome FROM kyc_agent_repair_usage WHERE at >= $1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := map[string]*RepairUsageDay{}
	for rows.Next() {
		var u RepairUsage
		if err := rows.Scan(&u.At, &u.Provider, &u.InputTokens, &u.OutputTokens, &u.CacheHitTokens, &u.CacheMissTokens, &u.CostUSD, &u.Peak, &u.Outcome); err != nil {
			return nil, err
		}
		addDay(days, u)
	}
	return sortedDays(days), rows.Err()
}

func (p *Postgres) RepairCostOn(ctx context.Context, provider string, day time.Time) (float64, error) {
	var total float64
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(SUM(cost_usd),0)::float8 FROM kyc_agent_repair_usage WHERE provider=$1 AND (at AT TIME ZONE 'Asia/Karachi')::date = $2::date`, provider, karachiDay(day)).Scan(&total)
	return total, err
}

func (p *Postgres) AppendCDCChangeLog(ctx context.Context, entries []ChangeLogEntry) error {
	for _, e := range entries {
		if _, err := p.pool.Exec(ctx, `INSERT INTO kyc_cdc_change_log(seen_on,page,step,category,control,required,label,decision,detail,repair_id) VALUES($1::date,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT (repair_id,page,category,control) DO NOTHING`,
			e.SeenOn, e.Page, e.Step, e.Category, e.Control, e.Required, e.Label, e.Decision, e.Detail, e.RepairID); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) CDCChangeLog(ctx context.Context, limit int) ([]ChangeLogEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT seen_on::text,page,step,category,control,required,label,decision,detail,repair_id,created_at FROM kyc_cdc_change_log ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChangeLogEntry
	for rows.Next() {
		var e ChangeLogEntry
		if err := rows.Scan(&e.SeenOn, &e.Page, &e.Step, &e.Category, &e.Control, &e.Required, &e.Label, &e.Decision, &e.Detail, &e.RepairID, &e.Created); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
