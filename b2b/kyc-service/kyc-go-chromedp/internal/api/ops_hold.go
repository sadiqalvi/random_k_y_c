package api

// The ops hold's internal routes (owner, 2026-12-14, D5): pyPSX's team's view of the
// submissions held for pyPSX (internal/opshold) and what it does with them. Service to
// service only (PYPSX-KYC-INTERNAL-TOKEN; nginx never proxies /v1/internal/), for the admin
// console's page to come. cmd/ops-hold does the same from the worker container, through the
// same opshold.Service.
//
//	GET  /v1/internal/kyc/ops/holds                    every submission held now, oldest first
//	GET  /v1/internal/kyc/ops/holds/{job_id}           one job ever held, with its audit
//	POST /v1/internal/kyc/ops/holds/{job_id}/replay    {"by","why","same_build"}: read CDC's home, then send again
//	POST /v1/internal/kyc/ops/holds/replay             {"signature","by","why","same_build"}: every hold of one cause
//	POST /v1/internal/kyc/ops/holds/{job_id}/release   {"by","why"}: hand it back to the person as a failure
//	GET  /v1/internal/kyc/ops/breaker                  the submission lane breaker
//	POST /v1/internal/kyc/ops/breaker/clear            {"by","why"}

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func (s *Server) registerOpsHold(r chi.Router) {
	r.Get("/v1/internal/kyc/ops/holds", s.opsHolds)
	r.Post("/v1/internal/kyc/ops/holds/replay", s.opsReplaySignature)
	r.Get("/v1/internal/kyc/ops/holds/{job_id}", s.opsHold)
	r.Post("/v1/internal/kyc/ops/holds/{job_id}/replay", s.opsReplay)
	r.Post("/v1/internal/kyc/ops/holds/{job_id}/release", s.opsRelease)
	r.Get("/v1/internal/kyc/ops/breaker", s.opsBreaker)
	r.Post("/v1/internal/kyc/ops/breaker/clear", s.opsBreakerClear)
}

func (s *Server) opsService() opshold.Service { return opshold.Service{Store: s.st} }

type opsBody struct {
	Signature string `json:"signature"`
	By        string `json:"by"`
	Why       string `json:"why"`
	SameBuild bool   `json:"same_build"`
}

func readOpsBody(w http.ResponseWriter, r *http.Request) (opsBody, bool) {
	var b opsBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "invalid request")
		return b, false
	}
	return b, true
}

// opsErr answers an opshold refusal: not found 404 (PYPSX-2202), a state that refuses it
// 409 (PYPSX-2303), a missing name or reason 422 (PYPSX-2413).
func opsErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "PYPSX-2202", "no held job with that id")
	case errors.Is(err, opshold.ErrWho):
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", err.Error())
	case errors.Is(err, opshold.ErrNotHeld), errors.Is(err, opshold.ErrReplayPending), errors.Is(err, opshold.ErrSameBuild),
		errors.Is(err, opshold.ErrBreakerTripped), strings.Contains(err.Error(), "not tripped"):
		writeErr(w, http.StatusConflict, "PYPSX-2303", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "ops hold unavailable")
	}
}

func (s *Server) opsHolds(w http.ResponseWriter, r *http.Request) {
	list, err := s.opsService().List(r.Context())
	if err != nil {
		opsErr(w, err)
		return
	}
	b, _ := opshold.Breaker(r.Context(), s.st)
	if list == nil {
		list = []opshold.View{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"holds": list, "breaker": b})
}

func (s *Server) opsHold(w http.ResponseWriter, r *http.Request) {
	v, audit, err := s.opsService().Show(r.Context(), chi.URLParam(r, "job_id"))
	if err != nil {
		opsErr(w, err)
		return
	}
	if audit == nil {
		audit = []store.OpsAudit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"hold": v, "audit": audit})
}

func (s *Server) opsReplay(w http.ResponseWriter, r *http.Request) {
	b, ok := readOpsBody(w, r)
	if !ok {
		return
	}
	res, err := s.opsService().Replay(r.Context(), chi.URLParam(r, "job_id"), b.By, b.Why, b.SameBuild)
	if err != nil {
		opsErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) opsReplaySignature(w http.ResponseWriter, r *http.Request) {
	b, ok := readOpsBody(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(b.Signature) == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "signature required")
		return
	}
	res, err := s.opsService().ReplaySignature(r.Context(), b.Signature, b.By, b.Why, b.SameBuild)
	if err != nil {
		opsErr(w, err)
		return
	}
	if res == nil {
		res = []opshold.ReplayResult{}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"replays": res})
}

func (s *Server) opsRelease(w http.ResponseWriter, r *http.Request) {
	b, ok := readOpsBody(w, r)
	if !ok {
		return
	}
	if err := s.opsService().Release(r.Context(), chi.URLParam(r, "job_id"), b.By, b.Why); err != nil {
		opsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) opsBreaker(w http.ResponseWriter, r *http.Request) {
	b, err := opshold.Breaker(r.Context(), s.st)
	if err != nil {
		opsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) opsBreakerClear(w http.ResponseWriter, r *http.Request) {
	b, ok := readOpsBody(w, r)
	if !ok {
		return
	}
	out, err := s.opsService().ClearBreaker(r.Context(), b.By, b.Why)
	if err != nil {
		opsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
