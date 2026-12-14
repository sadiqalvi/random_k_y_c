package api

// Draft + submit: the applicant's answers are saved here section by section
// (nothing is sent to CDC), then POST .../submit sends the whole application to CDC
// in one job (steps.Submission, the port of Python's onboarding_submission_runner).
//
//	GET    /v1/kyc/applications/{id}/draft                     saved sections + document list
//	PUT    /v1/kyc/applications/{id}/draft/{section}           save one section
//	DELETE /v1/kyc/applications/{id}/draft/{section}           forget one section
//	PUT    /v1/kyc/applications/{id}/draft/documents/{kind}    save a document file
//	DELETE /v1/kyc/applications/{id}/draft/documents/{kind}    forget a document file
//	POST   /v1/kyc/applications/{id}/submit                    check, then enqueue the runner

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	d, err := s.st.GetDraft(r.Context(), p.Tenant, id)
	if err != nil {
		writeDraftErr(w, err)
		return
	}
	docs, err := s.st.ListDraftDocuments(r.Context(), p.Tenant, id, false)
	if err != nil {
		writeDraftErr(w, err)
		return
	}
	if docs == nil {
		docs = []store.DraftDocument{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sections": d.Sections, "documents": docs, "updated_at": d.UpdatedAt,
		"section_names": steps.DraftSections,
	})
}

func (s *Server) putDraftSection(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id, section := chi.URLParam(r, "id"), chi.URLParam(r, "section")
	if !steps.IsDraftSection(section) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2415",
			"unknown draft section "+section+"; expected one of "+strings.Join(steps.DraftSections, ", "))
		return
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "body must be a JSON object: the same body POST .../steps/"+section+" takes")
		return
	}
	// The draft holds answers only. The password is passed at submit (or parked).
	delete(body, "password")
	delete(body, "sub_step")
	clean, _ := json.Marshal(body)
	if err := s.st.SaveDraftSection(r.Context(), p.Tenant, id, section, clean); err != nil {
		writeDraftErr(w, err)
		return
	}
	s.touch(r.Context(), p.Tenant, id)
	s.refreshEvaluation(r.Context(), p.Tenant, id) // current_stage stays fresh (canonical.go)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "section": section})
}

func (s *Server) deleteDraftSection(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id, section := chi.URLParam(r, "id"), chi.URLParam(r, "section")
	if !steps.IsDraftSection(section) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2415", "unknown draft section "+section)
		return
	}
	if err := s.st.SaveDraftSection(r.Context(), p.Tenant, id, section, nil); err != nil {
		writeDraftErr(w, err)
		return
	}
	s.refreshEvaluation(r.Context(), p.Tenant, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "section": section})
}

type draftDocReq struct {
	FileBase64  string `json:"file_base64"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

func (s *Server) putDraftDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id, kind := chi.URLParam(r, "id"), chi.URLParam(r, "kind")
	if _, ok := cgp.DocumentPages[kind]; !ok {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2416", "unknown document kind "+kind)
		return
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var req draftDocReq
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.FileBase64)
	if err != nil || len(data) == 0 {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2417", "file_base64 missing or invalid")
		return
	}
	if req.Filename == "" {
		req.Filename = kind
	}
	if req.ContentType == "" {
		req.ContentType = http.DetectContentType(data)
	}
	// CDC's own type and size rules for this kind, on every path (the partner API,
	// the hosted page and the secure fields): a file CDC refuses is never saved
	// (partner report H50, 2026-11-22: up to 15 MB was taken, CDC's cap is 2.5 MB).
	if why := cgp.DocumentProblem(kind, http.DetectContentType(data), len(data)); why != "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2417", why)
		return
	}
	if err := s.st.SaveDraftDocument(r.Context(), p.Tenant, id, store.DraftDocument{
		Kind: kind, Filename: req.Filename, ContentType: req.ContentType, Data: data,
	}); err != nil {
		writeDraftErr(w, err)
		return
	}
	s.touch(r.Context(), p.Tenant, id)
	s.refreshEvaluation(r.Context(), p.Tenant, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": kind, "size": len(data)})
}

func (s *Server) deleteDraftDocument(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.st.DeleteDraftDocument(r.Context(), p.Tenant, chi.URLParam(r, "id"), chi.URLParam(r, "kind")); err != nil {
		writeDraftErr(w, err)
		return
	}
	s.refreshEvaluation(r.Context(), p.Tenant, chi.URLParam(r, "id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// submitApplication checks the draft (422 with every problem, so the applicant can
// fix them in one go) and enqueues the submission runner.
func (s *Server) submitApplication(w http.ResponseWriter, r *http.Request) {
	principal, _ := principalFrom(r)
	applicationID := chi.URLParam(r, "id")
	// A submission held for pyPSX's team (internal/opshold, owner 2026-12-14) is still being
	// sent: a second Submit gets it back, whatever the draft says now, as a second press
	// while it runs would. Nothing new is queued.
	if held := s.heldSubmission(r.Context(), principal.Tenant, applicationID); held != nil {
		writeJSON(w, http.StatusAccepted, enqueueResp{JobID: held.ID, Step: held.Step, Status: publicJobStatus(held.Status)})
		return
	}
	if err := journey.Gate(cdcmap.WithSnapshot(r.Context(), s.activeCDCMap(r.Context())), s.st, principal.Tenant, applicationID); err != nil {
		if errors.Is(err, journey.ErrMappingRequired) || errors.Is(err, journey.ErrUnanswered) {
			writeErr(w, 422, "PYPSX-2423", err.Error())
		} else {
			writeErr(w, 503, "PYPSX-2901", "could not confirm portal requirements")
		}
		return
	}
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	probs, err := steps.CheckSubmission(r.Context(), s.st, p.Tenant, id, raw)
	if err != nil {
		writeDraftErr(w, err)
		return
	}
	if len(probs) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"code": "PYPSX-2418", "detail": "the application is not complete", "problems": probs,
		})
		return
	}
	s.enqueueNamedStep(w, r, steps.SubmissionStep, raw)
}

func writeDraftErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application or document not found")
		return
	}
	writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "draft store error")
}
