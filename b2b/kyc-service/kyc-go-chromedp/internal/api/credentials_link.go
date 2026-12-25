package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// CredentialRetainer is the optional half of the vault that keeps a person's CGP
// credential after submit (vault/retained.go). A CredentialStasher that also
// implements it enables linking: a later application for the same CNIC — with
// this broker or another — may use the retained credential once its applicant
// proves the password. Explicit same-tenant reuse may instead reference an
// already linked application for this person; the partner backend authorizes
// that source against its signed-in user.
//
// Linking needs that proof, never the CNIC alone: a CNIC is printed on the card
// and shared freely, so matching on it would let any broker drive anyone's CDC
// account with a password they never saw.
type CredentialRetainer interface {
	// MatchRetainedCredential reports whether password is the retained password
	// for cnic. false (nil error) when nothing is retained.
	MatchRetainedCredential(ctx context.Context, cnic, password string) (bool, error)
	// ForgetRetainedCredential erases the retained credential for cnic.
	ForgetRetainedCredential(ctx context.Context, cnic string) error
}

// Failed link proofs per application before linking is refused for linkLockout.
// The retained password is checked locally (not against CDC), so without this a
// caller could guess it at API speed.
const (
	linkMaxFailures = 5
	linkLockout     = 15 * time.Minute
)

// linkGuard counts failed link proofs per application (in-process; each API
// replica keeps its own count, which only tightens the effective limit per node).
type linkGuard struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func (g *linkGuard) locked(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.recent(key, now)) >= linkMaxFailures
}

func (g *linkGuard) fail(key string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fails == nil {
		g.fails = map[string][]time.Time{}
	}
	g.fails[key] = append(g.recent(key, now), now)
}

func (g *linkGuard) clear(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.fails, key)
}

// recent drops failures older than linkLockout; callers hold mu.
func (g *linkGuard) recent(key string, now time.Time) []time.Time {
	var keep []time.Time
	for _, t := range g.fails[key] {
		if now.Sub(t) < linkLockout {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(g.fails, key)
	} else if g.fails != nil {
		g.fails[key] = keep
	}
	return keep
}

func (s *Server) retainer() (CredentialRetainer, bool) {
	r, ok := s.creds.(CredentialRetainer)
	return r, ok
}

// linkResult is the outcome of one proof attempt.
type linkResult int

const (
	linkMatched linkResult = iota
	linkNoMatch
	linkLocked
)

// tryLink checks password against the person's retained credential and links the
// application on a match. "No match" and "nothing retained" are the same answer.
func (s *Server) tryLink(ctx context.Context, tenant, appID, cnic, password string) (linkResult, error) {
	rt, ok := s.retainer()
	if !ok {
		return linkNoMatch, nil
	}
	key := tenant + "/" + appID
	now := time.Now()
	if s.links.locked(key, now) {
		return linkLocked, nil
	}
	match, err := rt.MatchRetainedCredential(ctx, cnic, password)
	if err != nil {
		return linkNoMatch, err
	}
	if !match {
		s.links.fail(key, now)
		return linkNoMatch, nil
	}
	s.links.clear(key)
	if err := s.st.SetCredentialLinked(ctx, tenant, appID, true); err != nil {
		return linkNoMatch, err
	}
	return linkMatched, nil
}

type linkCredentialReq struct {
	Password string `json:"password"`
}

// linkCredential is the applicant's sign-in: it checks the CDC password against
// the person's retained credential and links this application to it. From then
// on every step of this application (and its post-submit status scans) runs on
// the retained credential with nothing parked. The password is checked on every
// call, also when the application is already linked, so a wrong password is
// never answered with "signed in".
//
// A match also starts the sign-in check (startSignIn): "next" says where the
// applicant goes, and when CDC has to be asked, sign_in_job_id is the one job the
// sign-in loader waits for — there is no second loader for the identity page.
//
//	200 {"linked":true,"next":"checking","sign_in_job_id":"…","application":{...},...}
//	403 PYPSX-2903           no matching retained credential (also: none retained)
//	429 PYPSX-2904           too many failed proofs; retry after the lockout
func (s *Server) linkCredential(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	app, err := s.st.GetApplication(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	var req linkCredentialReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, smallBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	if req.Password == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "password required")
		return
	}
	res, err := s.tryLink(r.Context(), p.Tenant, id, app.CNIC, req.Password)
	switch {
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not check credential")
	case res == linkLocked:
		w.Header().Set("Retry-After", "900")
		writeErr(w, http.StatusTooManyRequests, "PYPSX-2904", "too many failed sign-in attempts; try again later")
	case res == linkNoMatch:
		writeErr(w, http.StatusForbidden, "PYPSX-2903", "could not sign in: the password does not match the CDC password on file for this CNIC")
	default:
		app, _ = s.st.GetApplication(r.Context(), p.Tenant, id)
		resp := map[string]any{
			"application_id":       id,
			"linked":               true,
			"credential_linked_at": app.CredentialLinkedAt,
			"current_page":         app.CurrentPage,
			"status":               app.Status,
			"application":          publicApp(app),
		}
		if next, jobID := s.startSignIn(r.Context(), p.Tenant, app); next != "" {
			resp["next"] = next
			if jobID != "" {
				resp["sign_in_job_id"] = jobID
			}
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// startSignIn is the second half of a sign-in (Python: whether identity is done
// is decided during the login, never by a second loader on the identity page).
// Our own record first: an applicant who finished identity with us goes straight
// on, with no CDC login. Otherwise one identity "sign_in" job logs in once, reads
// home + page 50, and answers next = account_type | biometric | identity | form |
// submitted; it keeps the CDC session warm only when identity work is left.
//
//	"submitted" / "form"  no job: route now
//	"checking"            await jobID; its result.next routes
func (s *Server) startSignIn(ctx context.Context, tenant string, app store.Application) (next, jobID string) {
	switch ledger.Status(app.Status) {
	case ledger.Submitted, ledger.Completed, ledger.Rejected:
		return "submitted", ""
	}
	if app.IdentityDone() {
		return "form", ""
	}
	// A sign-in already queued (double tap, refresh) is reused, not superseded:
	// the loader that is waiting on it keeps its job id.
	if jobs, err := s.st.ListJobs(ctx, tenant, app.ID); err == nil {
		for i := len(jobs) - 1; i >= 0; i-- {
			j := jobs[i]
			if j.Step == "identity" && activeJob(j.Status) && subStepOf(j.Payload) == "sign_in" {
				return "checking", j.ID
			}
		}
	}
	j, err := s.st.EnqueueJob(ctx, store.Job{
		ApplicationID: app.ID, Tenant: tenant, Step: "identity", Payload: []byte(`{"sub_step":"sign_in"}`),
	})
	if err != nil {
		return "", ""
	}
	return "checking", j.ID
}

func activeJob(status string) bool {
	return status == store.JobPending || status == store.JobClaimed || status == store.JobRetry
}

func subStepOf(payload []byte) string {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.SubStep
}

// Reuse requires an already linked source application in this authenticated
// partner. A new partner cannot present another partner's source ID or learn
// whether a retained credential exists. The partner must authorize its end-user.
func (s *Server) reuseCredential(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	var body struct {
		Source string `json:"source_application_id"`
	}
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	if json.Unmarshal(raw, &body) != nil || body.Source == "" {
		writeErr(w, 422, "PYPSX-2413", "source_application_id required")
		return
	}
	target, e := s.st.GetApplication(r.Context(), p.Tenant, id)
	source, se := s.st.GetApplication(r.Context(), p.Tenant, body.Source)
	available, capable := s.creds.(interface {
		RetainedCredentialAvailable(context.Context, string) (bool, error)
	})
	if e != nil || se != nil || source.CNIC != target.CNIC || source.CredentialLinkedAt == nil || !capable {
		writeErr(w, 403, "PYPSX-2903", "password proof required")
		return
	}
	yes, e := available.RetainedCredentialAvailable(r.Context(), target.CNIC)
	if e != nil {
		writeErr(w, 503, "PYPSX-2901", "credential service unavailable")
		return
	}
	if !yes {
		writeErr(w, 403, "PYPSX-2903", "password proof required")
		return
	}
	if e = s.st.SetCredentialLinked(r.Context(), p.Tenant, id, true); e != nil {
		writeErr(w, 500, "PYPSX-2901", "could not reuse credential")
		return
	}
	target, _ = s.st.GetApplication(r.Context(), p.Tenant, id)
	next, job := s.startSignIn(r.Context(), p.Tenant, target)
	writeJSON(w, 200, map[string]any{"linked": true, "next": next, "sign_in_job_id": job})
}

// verificationDone: page 50 is behind the person (our record, or CDC's last
// reading shows every check verified), or the application is already submitted.
func verificationDone(app store.Application, c map[string]string) bool {
	switch ledger.Status(app.Status) {
	case ledger.Submitted, ledger.Completed, ledger.Rejected:
		return true
	}
	if app.IdentityDone() {
		return true
	}
	return c != nil && c["issue_date"] == "verified" && c["email"] == "verified" && c["mobile"] == "verified" && c["iban"] == "verified" && c["liveness"] != "needed"
}

// warmOnReturn starts the CDC sign-in as soon as a returning person proves
// their email, on both the hosted page and the partner's secure fields
// (owner, 2026-10-28: the warm session and page 50's status should be ready
// when they arrive, not after they press a CDC step). Only when pyPSX holds the
// password for this application, nothing else runs, and verification is not
// finished. startSignIn reuses a sign-in already queued.
func (s *Server) warmOnReturn(ctx context.Context, tenant, appID string) {
	app, err := s.st.GetApplication(ctx, tenant, appID)
	if err != nil || app.CredentialLinkedAt == nil || !app.CDCAccountExists() {
		return
	}
	// Only while verification is open (owner, 2026-10-28): once the IBAN is
	// confirmed the person is on the forms, which need no CDC session.
	if verificationDone(app, s.cdcChecks(ctx, app)) {
		return
	}
	if jobs, err := s.st.ListJobs(ctx, tenant, appID); err != nil {
		return
	} else {
		for _, j := range jobs {
			if activeJob(j.Status) {
				return
			}
		}
	}
	_, _ = s.startSignIn(ctx, tenant, app)
}
