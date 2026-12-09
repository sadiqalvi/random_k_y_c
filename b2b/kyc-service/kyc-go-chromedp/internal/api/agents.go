package api

import (
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"net/http"
	"strings"
	"time"
)

func (s *Server) agentProgress(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.(store.AgentStore)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "agent reporting unavailable")
		return
	}
	day := time.Now()
	if v := r.URL.Query().Get("date"); v != "" {
		var err error
		day, err = time.ParseInLocation("2006-01-02", v, time.FixedZone("Asia/Karachi", 5*3600))
		if err != nil {
			writeErr(w, 422, "PYPSX-2401", "date must be YYYY-MM-DD")
			return
		}
	}
	p, err := st.AgentProgress(r.Context(), day)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "agent reporting unavailable")
		return
	}
	writeJSON(w, 200, p)
}
func (s *Server) recordAgentRun(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.(store.AgentStore)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "agent reporting unavailable")
		return
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var run store.AgentRun
	if json.Unmarshal(raw, &run) != nil || run.Validate() != nil {
		writeErr(w, 422, "PYPSX-2401", "invalid agent run")
		return
	}
	if err := st.SaveAgentRun(r.Context(), run); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "PYPSX-2301", "agent run is already complete")
		} else {
			writeErr(w, 500, "PYPSX-2901", "could not record agent run")
		}
		return
	}
	writeJSON(w, 201, map[string]any{"id": run.ID})
}

func (s *Server) agentSchedule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.(store.AgentSchedulerStore)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "agent scheduling unavailable")
		return
	}
	state, err := st.AgentSchedule(r.Context())
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "agent scheduling unavailable")
		return
	}
	writeJSON(w, 200, state)
}
func (s *Server) controlAgentSchedule(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.(store.AgentSchedulerStore)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "agent scheduling unavailable")
		return
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &body) != nil {
		writeErr(w, 422, "PYPSX-2401", "invalid schedule action")
		return
	}
	state, err := st.ControlAgentSchedule(r.Context(), body.Action)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, 409, "PYPSX-2301", "resume first; a run may already be active")
		return
	}
	if errors.Is(err, store.ErrScheduleAction) {
		writeErr(w, 422, "PYPSX-2401", "action must be pause, resume or run_now")
		return
	}
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "could not update schedule")
		return
	}
	writeJSON(w, 200, state)
}

// cdcRepairs lists the repair agent's work for the admin dashboard: status,
// summary, PR link and the test-identity ledger (labels and stages only; no
// CNIC, password or applicant value is stored there).
func (s *Server) cdcRepairs(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.(store.CDCRepairStore)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "CDC repair reporting unavailable")
		return
	}
	repairs, err := st.ListCDCRepairs(r.Context(), 100)
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "CDC repair reporting unavailable")
		return
	}
	ids, err := st.CDCTestIdentities(r.Context())
	if err != nil {
		writeErr(w, 500, "PYPSX-2901", "CDC repair reporting unavailable")
		return
	}
	out := make([]map[string]any, 0, len(repairs))
	for _, rep := range repairs {
		out = append(out, map[string]any{"id": rep.ID, "page": rep.Page, "status": rep.Status, "summary": rep.Summary, "pr_url": rep.PRURL, "candidate_version": rep.CandidateVersion, "attempts": rep.Attempts, "released_at": rep.ReleasedAt, "updated_at": rep.UpdatedAt})
	}
	ledger := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		ledger = append(ledger, map[string]any{"label": id.Label, "stage": id.Stage, "signup_used": id.SignupUsed, "uses": len(id.Uses)})
	}
	resp := map[string]any{"repairs": out, "test_identities": ledger}
	// Both agents' token use and estimated cost, and the dated change log
	// (owner, 2026-10-30). Counts and CDC's wording only.
	if us, ok := s.st.(store.RepairUsageStore); ok {
		days, err := us.RepairUsageSince(r.Context(), time.Now().AddDate(0, 0, -30))
		if err != nil {
			writeErr(w, 500, "PYPSX-2901", "CDC repair reporting unavailable")
			return
		}
		if days == nil {
			days = []store.RepairUsageDay{}
		}
		log, err := us.CDCChangeLog(r.Context(), 100)
		if err != nil {
			writeErr(w, 500, "PYPSX-2901", "CDC repair reporting unavailable")
			return
		}
		if log == nil {
			log = []store.ChangeLogEntry{}
		}
		// What each line's repair is now: "held for the owner" on 2026-11-08 is closed
		// once the live map has the page and the walk reads it unchanged (2026-11-12).
		status := map[string]string{}
		for _, rep := range repairs {
			status[rep.ID] = rep.Status
		}
		for i := range log {
			log[i].RepairStatus = status[log[i].RepairID]
		}
		resp["usage"], resp["change_log"] = days, log
		resp["cost_note"] = "DeepSeek cost is pyPSX's estimate from its price list (peak hours double); check the DeepSeek invoice. Gemini runs on the free tier."
	}
	// Map coverage (owner, 2026-10-30: every path in the map is tested
	// regularly): each map page with when the daily read-only walk and a live
	// job last read it. A page no walk has read in two days is flagged.
	if cs, ok := s.st.(store.CDCCoverageStore); ok {
		seen, err := cs.CDCPageCoverage(r.Context())
		if err != nil {
			writeErr(w, 500, "PYPSX-2901", "CDC repair reporting unavailable")
			return
		}
		resp["coverage"] = mapCoverage(cdcmap.Baseline(), seen, time.Now())
	}
	writeJSON(w, 200, resp)
}

// mapCoverage lists every page of the map with its address and last reads.
func mapCoverage(m *cdcmap.Snapshot, seen []store.CDCPageCoverage, now time.Time) []map[string]any {
	by := map[string]store.CDCPageCoverage{}
	for _, c := range seen {
		by[c.Page] = c
	}
	out := make([]map[string]any, 0, len(m.PageIDs()))
	for _, id := range m.PageIDs() {
		p, _ := m.Page(id)
		c := by[id]
		path := p.Path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			path = path[i+1:]
		}
		stale := c.LastWalk == nil || now.Sub(*c.LastWalk) > 48*time.Hour
		row := map[string]any{"page": id, "address": path, "dialog": p.DynamicURL, "last_walk": c.LastWalk, "last_live": c.LastLive, "walk_stale": stale}
		if why, ok := cdcmap.WalkCannotRead[id]; ok {
			row["walk_note"] = why
		}
		out = append(out, row)
	}
	return out
}

