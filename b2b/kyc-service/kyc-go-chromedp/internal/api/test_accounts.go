package api

// The owner's CDC test accounts, for the admin dashboard only (owner,
// 2026-10-31: "see the current test list of CNICs (their complete CNICs and
// their testing use), and add the IDs in the future through there: CNIC and
// password ... we then test it with the agents that night and return the
// results"). Internal token only (pyPSX's admin backend); never proxied.
//
//	GET  /v1/internal/kyc/test-accounts                      every account, full CNIC, no password
//	POST /v1/internal/kyc/test-accounts                      add or update {cnic, password, label, stage, purpose, added_by, active}
//	POST /v1/internal/kyc/test-accounts/{fingerprint}/active {active}: pause or walk again
//
// The CNIC and password are sealed with the vault key; neither is logged. The
// nightly walk (steps.ReadOnlyCDCWalk) signs in with each active account that
// has a password and writes its result back (last_walk).

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

var testAccountLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,39}$`)

// formatCNIC is how CDC and the owner write a CNIC: 42101-1234567-1.
func formatCNIC(d string) string {
	if len(d) != 13 {
		return d
	}
	return d[:5] + "-" + d[5:12] + "-" + d[12:]
}

func (s *Server) testAccounts(w http.ResponseWriter) (store.CDCTestAccountStore, bool) {
	ts, ok := s.st.(store.CDCTestAccountStore)
	if !ok || s.testSealer == nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "test accounts need the database and the vault key (KYC_VAULT_KEY)")
		return nil, false
	}
	return ts, true
}

func (s *Server) listTestAccounts(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.testAccounts(w)
	if !ok {
		return
	}
	accounts, err := ts.CDCTestAccounts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test accounts unavailable")
		return
	}
	checks, runs := s.testAccountActivity(r)
	out := make([]map[string]any, 0, len(accounts))
	walked := 0
	for _, a := range accounts {
		cnic, details, sealed, err := store.OpenTestAccountDetails(r.Context(), s.testSealer, a)
		password := details.Password
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test accounts unreadable (vault key changed?)")
			return
		}
		row := map[string]any{
			"fingerprint": a.Fingerprint, "label": a.Label, "stage": a.Stage, "purpose": a.Purpose,
			"active": a.Active, "added_by": a.AddedBy, "signup_used": a.SignupUsed, "uses": a.Uses,
			"created_at": a.CreatedAt, "updated_at": a.UpdatedAt, "last_walk_at": a.LastWalkAt,
			// Saved in the admin: the CNIC is shown in full to the owner; the
			// password is never sent back, only whether one is saved.
			"managed": sealed, "password_saved": password != "",
			"iban_pair_saved": details.OwnIBAN != "" && details.OtherIBAN != "",
			"last_checks": checks[a.Fingerprint], "code_runs": runs[a.Fingerprint],
		}
		if sealed {
			row["cnic"] = formatCNIC(cnic)
		}
		if len(a.LastWalk) > 0 {
			row["last_walk"] = a.LastWalk
		}
		if a.Active && sealed && password != "" && a.Stage != store.StageFresh {
			walked++
		}
		if a.Stage == store.StageFresh && sealed {
			// The sign-up walk needs them; whether they are saved, never them.
			email, mobile, err := store.OpenTestAccountContact(r.Context(), s.testSealer, a)
			row["contact_saved"] = err == nil && email != "" && mobile != ""
		}
		out = append(out, row)
	}
	stages := []string{store.StageFresh, store.StageRegistered, store.StageIdentityVerified, store.StageFormSaved, store.StageSubmitted, store.StageApproved, store.StageBrokerDone}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out, "walked": walked, "limit": store.MaxActiveTestAccounts, "stages": stages})
}

func (s *Server) saveTestAccount(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.testAccounts(w)
	if !ok {
		return
	}
	var b struct {
		CNIC     string `json:"cnic"`
		Password string `json:"password"`
		Label    string `json:"label"`
		Stage    string `json:"stage"`
		Purpose  string `json:"purpose"`
		AddedBy  string `json:"added_by"`
		Active   *bool  `json:"active"`
		// A fresh account's own email and the SIM registered to it, which page 63
		// of the sign-up walk sends (owner, 2026-11-06).
		Email  string `json:"email"`
		Mobile string `json:"mobile"`
		// The IBAN pair the nightly response checks send on page 50.4 (owner,
		// 2026-11-23): one that belongs to the CNIC, one that does not.
		OwnIBAN    string `json:"own_iban"`
		OtherIBAN  string `json:"other_iban"`
		ClearIBANs bool   `json:"clear_ibans"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b) != nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "invalid request")
		return
	}
	digits := strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, b.CNIC)
	if len(digits) != 13 {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2412", "cnic must be 13 digits")
		return
	}
	b.Label = strings.ToLower(strings.TrimSpace(b.Label))
	b.Purpose = strings.TrimSpace(b.Purpose)
	if !testAccountLabel.MatchString(b.Label) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "label: 2 to 40 lowercase letters, digits or dashes")
		return
	}
	if !store.ValidStage(b.Stage) || b.Stage == store.StageUnknown {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "stage: one of fresh, registered, identity_verified, form_saved, submitted, approved, broker_done")
		return
	}
	if len(b.Purpose) > 500 || len(b.AddedBy) > 200 || len(b.Password) > 128 {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "purpose up to 500 characters, password up to 128")
		return
	}
	b.Email, b.Mobile = strings.TrimSpace(b.Email), strings.TrimSpace(b.Mobile)
	if len(b.Email) > 254 || len(b.Mobile) > 20 || (b.Email != "" && !strings.Contains(b.Email, "@")) || ((b.Email != "" || b.Mobile != "") && b.Stage != store.StageFresh) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "email and mobile are for an ID that has not signed up on CDC (stage fresh)")
		return
	}
	fp := store.TestIdentityFingerprint(digits)
	existing := store.CDCTestAccount{}
	all, err := ts.CDCTestAccounts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test accounts unavailable")
		return
	}
	for _, a := range all {
		if a.Fingerprint == fp {
			existing = a
		}
	}
	for _, iban := range []*string{&b.OwnIBAN, &b.OtherIBAN} {
		if *iban == "" {
			continue
		}
		n, ierr := cgp.CheckPakistanIBAN(*iban)
		if ierr != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "IBAN: "+ierr.Error())
			return
		}
		*iban = n
	}
	if b.OwnIBAN != "" && b.OwnIBAN == b.OtherIBAN {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "the two IBANs must differ: one belongs to this CNIC, the other does not")
		return
	}
	// What was sealed before is kept unless replaced (owner, 2026-11-23): saving a
	// password used to drop a fresh account's email and mobile.
	var previous *store.TestAccountDetails
	if len(existing.Sealed) > 0 {
		_, d, ok, oerr := store.OpenTestAccountDetails(r.Context(), s.testSealer, existing)
		if oerr != nil {
			writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "test account unreadable (vault key changed?)")
			return
		}
		if ok {
			previous = &d
		}
	}
	if b.Password == "" && (previous == nil || previous.Password == "") && b.Stage != store.StageFresh {
		// Only an account that has not signed up on CDC has no password (owner,
		// 2026-10-31). Its CNIC is still kept, for the admin list.
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "password required: only an ID that has not signed up on CDC (stage fresh) has none")
		return
	}
	if b.Purpose == "" {
		b.Purpose = existing.Purpose
	}
	var sealed []byte
	_, sealed, err = store.SealTestAccountDetails(r.Context(), s.testSealer, digits,
		store.TestAccountDetails{Password: b.Password, Email: b.Email, Mobile: b.Mobile, OwnIBAN: b.OwnIBAN, OtherIBAN: b.OtherIBAN},
		previous, map[string]bool{"own_iban": b.ClearIBANs, "other_iban": b.ClearIBANs})
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "could not seal the test account")
		return
	}
	active := true
	if b.Active != nil {
		active = *b.Active
	} else if existing.Fingerprint != "" {
		active = existing.Active
	}
	a := store.CDCTestAccount{Fingerprint: fp, Label: b.Label, Stage: b.Stage, Purpose: b.Purpose, AddedBy: strings.TrimSpace(b.AddedBy), Sealed: sealed, Active: active}
	if err := ts.SaveCDCTestAccount(r.Context(), a); errors.Is(err, store.ErrTooManyTestAccounts) {
		writeErr(w, http.StatusConflict, "PYPSX-2302", "Ten test accounts are already tested each night. Pause one first.")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test account not saved")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"fingerprint": fp, "label": a.Label, "stage": a.Stage, "active": a.Active, "created": existing.Fingerprint == ""})
}

func (s *Server) setTestAccountActive(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.testAccounts(w)
	if !ok {
		return
	}
	var b struct {
		Active *bool `json:"active"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&b) != nil || b.Active == nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2401", "send {\"active\": true or false}")
		return
	}
	switch err := ts.SetCDCTestAccountActive(r.Context(), chi.URLParam(r, "fingerprint"), *b.Active); {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "test account not found")
	case errors.Is(err, store.ErrTooManyTestAccounts):
		writeErr(w, http.StatusConflict, "PYPSX-2302", "Ten test accounts are already tested each night. Pause one first.")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "test account not changed")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"fingerprint": chi.URLParam(r, "fingerprint"), "active": *b.Active})
	}
}
