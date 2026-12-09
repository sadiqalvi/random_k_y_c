package store

import (
	"context"
	"sort"
	"time"
)

// CDCPageCoverage is when a CDC page was last read, by the daily read-only
// walk and by a live job (owner, 2026-10-30: every path in the map is tested
// regularly). A map page no walk reads is a gap the dashboard shows.
type CDCPageCoverage struct {
	Page     string     `json:"page"`
	LastWalk *time.Time `json:"last_walk,omitempty"`
	LastLive *time.Time `json:"last_live,omitempty"`
}

type CDCCoverageStore interface {
	CDCPageCoverage(context.Context) ([]CDCPageCoverage, error)
}

func (m *Memory) CDCPageCoverage(_ context.Context) ([]CDCPageCoverage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	by := map[string]*CDCPageCoverage{}
	for _, r := range m.cdcWatchLocked().records {
		c := by[r.o.Page]
		if c == nil {
			c = &CDCPageCoverage{Page: r.o.Page}
			by[r.o.Page] = c
		}
		at := r.at
		last := &c.LastLive
		if r.job == "" {
			last = &c.LastWalk
		}
		if *last == nil || at.After(**last) {
			*last = &at
		}
	}
	out := make([]CDCPageCoverage, 0, len(by))
	for _, c := range by {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Page < out[j].Page })
	return out, nil
}

func (p *Postgres) CDCPageCoverage(ctx context.Context) ([]CDCPageCoverage, error) {
	rows, err := p.pool.Query(ctx, `SELECT page, max(observed_at) FILTER (WHERE job_id IS NULL), max(observed_at) FILTER (WHERE job_id IS NOT NULL)
		FROM kyc_cdc_observations GROUP BY page ORDER BY page`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CDCPageCoverage
	for rows.Next() {
		var c CDCPageCoverage
		if err := rows.Scan(&c.Page, &c.LastWalk, &c.LastLive); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
