package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// runLog is GET /v1/internal/kyc/run-log: every try of every job since ?since=
// (RFC 3339, default the last 24 hours), optionally one ?step= or ?outcome=, at most
// ?limit= (default 1000). Errors are masked when written (store.MaskRunError).
func (s *Server) runLog(w http.ResponseWriter, r *http.Request) {
	rl, ok := s.st.(store.RunLog)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "run log unavailable")
		return
	}
	since := time.Now().Add(-24 * time.Hour)
	if v := r.URL.Query().Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "since must be RFC 3339")
			return
		}
		since = t
	}
	limit := 1000
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 10000 {
		limit = v
	}
	events, err := rl.JobEventsSince(r.Context(), since, 10000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "run log unavailable")
		return
	}
	step, outcome := r.URL.Query().Get("step"), r.URL.Query().Get("outcome")
	out := []store.JobEvent{}
	for _, e := range events {
		if (step == "" || e.Step == step) && (outcome == "" || e.Outcome == outcome) {
			out = append(out, e)
			if len(out) == limit {
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"since": since, "events": out})
}
