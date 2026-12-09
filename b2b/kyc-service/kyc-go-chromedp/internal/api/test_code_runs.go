package api

// The response checks' answers and the owner's code runs, for the admin
// dashboard and the agents (owner, 2026-11-23). Internal token only.
//
//	GET  /v1/internal/kyc/cdc-responses                         CDC's answers since ?since= (default 7 days); ?check=, ?wording=
//	POST /v1/internal/kyc/test-accounts/{fingerprint}/code-runs  {channel: email|mobile, value, belongs_to, added_by}: start one
//	POST /v1/internal/kyc/test-code-runs/{id}/code               {code}: the code CDC sent, for the waiting run
//
// The value is sealed with the vault key and the code too; neither is logged or
// sent back. The worker runs it (steps.RunTestCodeRuns).

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// testAccountActivity is each account's latest night of checks (the last 36
// hours) and its five latest code runs, for the admin list.
func (s *Server) testAccountActivity(r *http.Request) (map[string][]store.CDCResponse, map[string][]store.TestCodeRun) {
	checks, runs := map[string][]store.CDCResponse{}, map[string][]store.TestCodeRun{}
	if rs, ok := s.st.(store.CDCResponseStore); ok {
		if list, err := rs.CDCResponsesSince(r.Context(), time.Now().Add(-36*time.Hour), 2000); err == nil {
			for _, c := range list {
				checks[c.Fingerprint] = append(checks[c.Fingerprint], c)
			}
		}
	}
	if cs, ok := s.st.(store.TestCodeRunStore); ok {
		if list, err := cs.TestCodeRuns(r.Context(), "", 200); err == nil {
			for _, c := range list {
				if len(runs[c.Fingerprint]) < 5 {
					runs[c.Fingerprint] = append(runs[c.Fingerprint], c)
				}
			}
		}
	}
	return checks, runs
}

func (s *Server) cdcResponses(w http.ResponseWriter, r *http.Request) {
	rs, ok := s.st.(store.CDCResponseStore)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "CDC responses unavailable")
		return
	}
	since := time.Now().Add(-7 * 24 * time.Hour)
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
	list, err := rs.CDCResponsesSince(r.Context(), since, 10000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "CDC responses unavailable")
		return
	}
	check, wording := r.URL.Query().Get("check"), r.URL.Query().Get("wording")
	out := []store.CDCResponse{}
	for _, c := range list {
		if (check == "" || c.Check == check) && (wording == "" || c.Wording == wording) {
			out = append(out, c)
			if len(out) == limit {
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"since": since, "responses": out})
}

var reMobile = regexp.MustCompile(`^\+?[0-9]{7,15}$`)

func (s *Server) startTestCodeRun(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.testAccounts(w)
	if !ok {
		return
	}
	cs, ok := s.st.(store.TestCodeRunStore)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "code runs need the database")
		return
	}
	var b struct {
		Channel   string `json:"channel"`
		Value     string `json:"value"`
		BelongsTo string `json:"belongs_to"`
		AddedBy   string `json:"added_by"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&b) != nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "invalid request")
		return
	}
	b.Value = strings.TrimSpace(b.Value)
	switch b.Channel {
	case "email":
		if len(b.Value) > 254 || !strings.Contains(b.Value, "@") {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "email: the address CDC sends its code to")
			return
		}
		b.BelongsTo = ""
	case "mobile":
		b.Value = strings.NewReplacer(" ", "", "-", "").Replace(b.Value)
		if !reMobile.MatchString(b.Value) {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "mobile: digits only, e.g. 03001234567")
			return
		}
		if b.BelongsTo == "" {
			b.BelongsTo = cgp.OwnerSelf
		}
		if !validOwner(b.BelongsTo) {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "belongs_to: Self, Father, Mother, Husband, Son, Daughter or Business")
			return
		}
	default:
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "channel: email or mobile")
		return
	}
	fp := chi.URLParam(r, "fingerprint")
	all, err := ts.CDCTestAccounts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test accounts unavailable")
		return
	}
	var account *store.CDCTestAccount
	for i := range all {
		if all[i].Fingerprint == fp {
			account = &all[i]
		}
	}
	if account == nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "test account not found")
		return
	}
	if _, d, sealed, err := store.OpenTestAccountDetails(r.Context(), s.testSealer, *account); err != nil || !sealed || d.Password == "" || account.Stage == store.StageFresh {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "a code run needs a test account that has signed up on CDC, with its password saved")
		return
	}
	sealedValue, err := store.SealCodeRunValue(r.Context(), s.testSealer, fp, b.Channel, b.Value)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "could not seal the value")
		return
	}
	run, err := cs.CreateTestCodeRun(r.Context(), store.TestCodeRun{Fingerprint: fp, Channel: b.Channel, Sealed: sealedValue, BelongsTo: b.BelongsTo, AddedBy: strings.TrimSpace(b.AddedBy)})
	switch {
	case errors.Is(err, store.ErrCodeRunBusy):
		writeErr(w, http.StatusConflict, "PYPSX-2302", "A code run is already open on this test account. Finish it or wait 15 minutes.")
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "code run not started")
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func validOwner(v string) bool {
	switch v {
	case cgp.OwnerSelf, "Father", "Mother", "Husband", "Son", "Daughter", "Business":
		return true
	}
	return false
}

var reCode = regexp.MustCompile(`^[0-9A-Za-z]{4,10}$`)

func (s *Server) giveTestCodeRunCode(w http.ResponseWriter, r *http.Request) {
	cs, ok := s.st.(store.TestCodeRunStore)
	if !ok || s.testSealer == nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "code runs need the database and the vault key")
		return
	}
	var b struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&b) != nil || !reCode.MatchString(strings.TrimSpace(b.Code)) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "code: the 4 to 10 characters CDC sent")
		return
	}
	id := chi.URLParam(r, "id")
	runs, err := cs.TestCodeRuns(r.Context(), "", 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "code runs unavailable")
		return
	}
	var run *store.TestCodeRun
	for i := range runs {
		if runs[i].ID == id {
			run = &runs[i]
		}
	}
	if run == nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "code run not found")
		return
	}
	sealed, err := store.SealCodeRunCode(r.Context(), s.testSealer, *run, strings.TrimSpace(b.Code))
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "could not seal the code")
		return
	}
	switch err := cs.SetTestCodeRunCode(r.Context(), id, sealed); {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "code run not found")
	case errors.Is(err, store.ErrCodeRunNotWaiting):
		writeErr(w, http.StatusConflict, "PYPSX-2302", "This run is not waiting for a code (not sent yet, or over).")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "code not saved")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "code_received": true})
	}
}
