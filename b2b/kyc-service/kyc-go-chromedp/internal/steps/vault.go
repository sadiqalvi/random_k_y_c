package steps

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// VaultPayloadPreparer bridges the credential vault to the worker's Prepare hook.
// It injects the parked CGP credential into a claimed job's payload just before
// dispatch, so the plaintext password never lives in kyc_jobs.payload — the whole
// point of the two-stage hybrid (SOP-12 §14.2). Every step handler keeps reading
// `password` from its payload; it is simply populated from the vault at execution
// time instead of persisted with the job.
//
// If the payload already carries a non-empty password (dev / direct enqueue), it is
// left untouched — the vault is an addition, not a hard requirement. A missing or
// expired credential leaves the job unchanged: the handler can still run on the
// applicant's live or parked CDC session, and when there is none it fails with
// "no CGP credential available and no live or parked CDC session to reuse"
// (sessionOpenError). A transient store/KMS error is returned as-is so the job
// retries with backoff. Signup jobs are never touched (see noInjectSteps).
func VaultPayloadPreparer(v *vault.Vault) func(context.Context, store.Job) (store.Job, error) {
	return CredentialPreparer(v, nil)
}

// newPasswordSteps carry the NEW password being chosen on CDC. They get a vault
// password only when their own request carried it (the API parked it and marked
// the payload password_parked) — never an older stored one, which could set it —
// and never the retained credential.
var newPasswordSteps = map[string]bool{"signup": true, PasswordResetStep: true}

// CredentialPreparer is VaultPayloadPreparer plus the RETAINED credential: when
// the application has no parked (TTL) credential but is linked to the person's
// retained one (vault.Retained; the application whose declaration CDC accepted,
// or a later one — any broker — whose applicant proved the password), that is
// injected instead. Lookup order: payload, parked, retained. st may be nil
// (retained lookup off).
func CredentialPreparer(v *vault.Vault, st store.Store) func(context.Context, store.Job) (store.Job, error) {
	return func(ctx context.Context, job store.Job) (store.Job, error) {
		if st != nil {
			if repo, ok := st.(store.ManagedRepository); ok {
				app, e := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
				if e != nil {
					return job, e
				}
				person, e := (&custody.Manager{Repo: repo}).Person(ctx, app.CNIC)
				if e != nil {
					return job, e
				}
				var meta struct {
					Version *int `json:"credential_version"`
					Fresh   bool `json:"force_fresh"`
				}
				json.Unmarshal(job.Payload, &meta)
				reconnect := job.Step == PasswordResetStep || (job.Step == "identity" && meta.Fresh)
				outdated := (meta.Version != nil && *meta.Version != person.Version) || (!person.RevokedAt.IsZero() && job.CreatedAt.Before(person.RevokedAt))
				if outdated || (person.Stale && !reconnect) {
					return job, worker.Terminal("CDC credential needs reconnection; queued work stopped")
				}
			}
		}
		// Decode the payload as a generic object so we can merge without knowing the
		// per-step shape.
		var obj map[string]json.RawMessage
		if len(job.Payload) > 0 {
			if err := json.Unmarshal(job.Payload, &obj); err != nil {
				if newPasswordSteps[job.Step] {
					return job, nil
				}
				return job, worker.Terminal("vault: job payload is not a JSON object")
			}
		}
		if obj == nil {
			obj = map[string]json.RawMessage{}
		}
		parked := string(obj["password_parked"]) == "true"
		delete(obj, "password_parked")
		if newPasswordSteps[job.Step] && !parked {
			return job, nil
		}
		if hasNonEmptyString(obj["password"]) {
			return job, nil // already supplied — leave it
		}

		secret, err := v.Get(ctx, job.Tenant, job.ApplicationID)
		if (errors.Is(err, vault.ErrNotFound) || errors.Is(err, vault.ErrExpired)) && st != nil && !newPasswordSteps[job.Step] {
			if retained, ok, rerr := retainedFor(ctx, v, st, job); rerr != nil {
				return job, rerr // transient (store/KMS) — retry
			} else if ok {
				secret, err = retained, nil
			}
		}
		switch {
		case errors.Is(err, vault.ErrNotFound) || errors.Is(err, vault.ErrExpired):
			return job, nil // runs on a live/parked session, or reports why it can't
		case err != nil:
			return job, err // transient (store/KMS) — retry
		}

		if err := setString(obj, "password", secret.Password); err != nil {
			return job, err
		}
		if secret.SessionState != "" {
			if err := setString(obj, "session_state", secret.SessionState); err != nil {
				return job, err
			}
		}
		merged, err := json.Marshal(obj)
		if err != nil {
			return job, err
		}
		job.Payload = merged
		return job, nil
	}
}

// retainedFor returns the person's retained credential when job's application is
// linked to it. ok=false (nil error) when unlinked or nothing is retained.
func retainedFor(ctx context.Context, v *vault.Vault, st store.Store, job store.Job) (vault.Secret, bool, error) {
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if errors.Is(err, store.ErrNotFound) {
		return vault.Secret{}, false, nil
	}
	if err != nil {
		return vault.Secret{}, false, err
	}
	if app.CredentialLinkedAt == nil {
		return vault.Secret{}, false, nil
	}
	s, err := v.GetRetained(ctx, app.CNIC)
	if errors.Is(err, vault.ErrNotFound) {
		return vault.Secret{}, false, nil
	}
	if err != nil {
		return vault.Secret{}, false, err
	}
	return s, true, nil
}

// RetainCredentialOnSteps is the OnSuccess hook that KEEPS the credential: once
// one of the named steps completes (the declaration — CDC accepted the submit, so
// the password is proven), the password the job ran with is sealed as the
// person's retained credential, the application is linked to it, and the
// short-lived parked copy is dropped (the retained one now serves this
// application's post-submit status scans and any later broker's onboarding).
//
// Without a retained store (v.Retained == nil) it purges exactly like
// PurgeCredentialOnSteps. If retaining fails, the parked copy is left to its TTL
// rather than deleted, and the failure is logged.
func RetainCredentialOnSteps(v *vault.Vault, st store.Store, steps ...string) func(context.Context, store.Job) {
	want := make(map[string]bool, len(steps))
	for _, s := range steps {
		want[s] = true
	}
	return func(ctx context.Context, job store.Job) {
		if !want[job.Step] {
			return
		}
		if v.Retained == nil || st == nil {
			_ = v.Purge(ctx, job.Tenant, job.ApplicationID)
			return
		}
		if err := retainFromJob(ctx, v, st, job); err != nil {
			log.Printf("[kyc-vault] app %s: could not retain credential after %s: %v", job.ApplicationID, job.Step, err)
			return
		}
		_ = v.Purge(ctx, job.Tenant, job.ApplicationID)
	}
}

func retainFromJob(ctx context.Context, v *vault.Vault, st store.Store, job store.Job) error {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(job.Payload, &obj)
	var pw string
	if raw, ok := obj["password"]; ok {
		_ = json.Unmarshal(raw, &pw)
	}
	if pw == "" {
		// The payload is the prepared one, so this only happens when the job ran
		// without any credential; fall back to whatever is parked.
		if s, err := v.Get(ctx, job.Tenant, job.ApplicationID); err == nil {
			pw = s.Password
		}
	}
	if pw == "" {
		return errors.New("no password to retain")
	}
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return err
	}
	if err := v.Retain(ctx, app.CNIC, job.Tenant, job.ApplicationID, vault.Secret{Password: pw}); err != nil {
		return err
	}
	return st.SetCredentialLinked(ctx, job.Tenant, job.ApplicationID, true)
}

// PurgeCredentialOnSteps bridges the vault to the worker's OnSuccess hook: once one
// of the named steps completes, the parked credential is purged (the moment CDC
// accepts the submission — the TTL is only a backstop for when this never runs).
// Purge is idempotent, so a re-run or a step that had no credential is harmless.
func PurgeCredentialOnSteps(v *vault.Vault, steps ...string) func(context.Context, store.Job) {
	want := make(map[string]bool, len(steps))
	for _, s := range steps {
		want[s] = true
	}
	return func(ctx context.Context, job store.Job) {
		if want[job.Step] {
			_ = v.Purge(ctx, job.Tenant, job.ApplicationID)
		}
	}
}

func hasNonEmptyString(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false
	}
	return s != ""
}

func setString(obj map[string]json.RawMessage, key, val string) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	obj[key] = b
	return nil
}

// VaultCredentials adapts a *vault.Vault to the API's credential routes
// (api.CredentialStasher, plus api.CredentialRetainer when the vault retains).
type VaultCredentials struct{ V *vault.Vault }

func (c VaultCredentials) StashCredential(ctx context.Context, tenant, appID, password, sessionState string) error {
	return c.V.Put(ctx, tenant, appID, vault.Secret{Password: password, SessionState: sessionState})
}

func (c VaultCredentials) PurgeCredential(ctx context.Context, tenant, appID string) error {
	return c.V.Purge(ctx, tenant, appID)
}

func (c VaultCredentials) MatchRetainedCredential(ctx context.Context, cnic, password string) (bool, error) {
	return c.V.MatchRetained(ctx, cnic, password)
}

func (c VaultCredentials) ForgetRetainedCredential(ctx context.Context, cnic string) error {
	return c.V.ForgetRetained(ctx, cnic)
}

// RetainNow retains the application's parked password as if its declaration had
// just been accepted — the dev engine's "simulate submit" shortcut, so linking can
// be tried locally without a real final submit to CDC. Never wired in production.
func RetainNow(ctx context.Context, v *vault.Vault, st store.Store, tenant, appID string) error {
	return retainFromJob(ctx, v, st, store.Job{Tenant: tenant, ApplicationID: appID, Step: "declaration"})
}

// signupProofSubSteps are the registration sub-steps after which the password
// exists on CDC: the registration OTP was accepted, so the account was created
// with exactly the password we parked at the password step.
var signupProofSubSteps = map[string]bool{"register": true, "verify": true, "complete": true, "submit_otp": true, "otp": true}

// resetProofSubSteps: a Forgot Password reset succeeds only once signing in with
// the new password worked (steps.PasswordReset), so it proves that password.
var resetProofSubSteps = map[string]bool{"reset": true, "complete": true, "submit": true, "verify": true}

// identityNoLoginSubSteps succeed without logging in to CDC, so they prove nothing.
var identityNoLoginSubSteps = map[string]bool{"release": true, "close": true, "done": true, "leave": true, "next": true}

// provesPassword reports whether a COMPLETED job shows that CDC accepted the
// password it ran with.
func provesPassword(job store.Job) bool {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	switch job.Step {
	case "signup":
		return signupProofSubSteps[p.SubStep]
	case PasswordResetStep:
		return resetProofSubSteps[p.SubStep]
	case "identity":
		return !identityNoLoginSubSteps[p.SubStep]
	}
	return true
}

// RetainCredentialOnProof keeps the person's CDC password from the first moment
// CDC proves it, not only after submission: the registration OTP being accepted
// (new CDC accounts) or any step that logged in to CDC with it (existing ones).
// The password is sealed as the person's retained credential (per CNIC, no TTL),
// the application is linked to it, and the 30-minute parked copy is dropped, so
// the applicant can stop and come back days later without re-entering it.
//
// A retained password is replaced only by a strong proof (the named steps, e.g.
// the declaration / submission, or a registration): an ordinary step may have run
// on an already-open CDC session and so does not prove a different password.
func RetainCredentialOnProof(v *vault.Vault, st store.Store, strongSteps ...string) func(context.Context, store.Job) {
	strong := make(map[string]bool, len(strongSteps))
	for _, s := range strongSteps {
		strong[s] = true
	}
	return func(ctx context.Context, job store.Job) {
		if v.Retained != nil && st != nil && registrationHoldsPassword(ctx, st, job) {
			if err := keepPendingRegistrationPassword(ctx, v, st, job); err != nil {
				log.Printf("[kyc-vault] app %s: could not keep the pending registration's password: %v", job.ApplicationID, err)
			}
			return
		}
		if !provesPassword(job) {
			return
		}
		// A registration or a password reset sets the password on CDC: it replaces
		// whatever was kept before.
		var meta struct {
			Fresh bool `json:"force_fresh"`
		}
		json.Unmarshal(job.Payload, &meta)
		isStrong := strong[job.Step] || job.Step == "signup" || job.Step == PasswordResetStep || (job.Step == "identity" && meta.Fresh)
		if v.Retained == nil || st == nil {
			if isStrong {
				_ = v.Purge(ctx, job.Tenant, job.ApplicationID)
			}
			return
		}
		if err := retainOnProof(ctx, v, st, job, isStrong); err != nil {
			log.Printf("[kyc-vault] app %s: could not retain credential after %s: %v", job.ApplicationID, job.Step, err)
		}
	}
}

func retainOnProof(ctx context.Context, v *vault.Vault, st store.Store, job store.Job, strong bool) error {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(job.Payload, &obj)
	var pw string
	if raw, ok := obj["password"]; ok {
		_ = json.Unmarshal(raw, &pw)
	}
	if pw == "" {
		if s, err := v.Get(ctx, job.Tenant, job.ApplicationID); err == nil {
			pw = s.Password
		}
	}
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return err
	}
	if pw == "" && job.Step == "signup" {
		// Register carries only the codes. Its password was kept when CDC accepted
		// page 65 (keepPendingRegistrationPassword); the parked copy may be long gone.
		if rec, e := v.Retained.GetRetained(ctx, app.CNIC); e == nil && rec.OriginApplicationID == job.ApplicationID && rec.OriginTenant == job.Tenant {
			if s, e := v.GetRetained(ctx, app.CNIC); e == nil {
				pw = s.Password
			}
		}
	}
	if pw == "" {
		return nil // ran on the retained credential (or a live session): nothing new
	}
	cur, err := v.GetRetained(ctx, app.CNIC)
	switch {
	case errors.Is(err, vault.ErrNotFound):
		if err := v.Retain(ctx, app.CNIC, job.Tenant, job.ApplicationID, vault.Secret{Password: pw}); err != nil {
			return err
		}
	case err != nil:
		return err
	case subtle.ConstantTimeCompare([]byte(cur.Password), []byte(pw)) == 1:
		// already kept; just make sure this application is linked
	case strong:
		if repo, ok := st.(store.ManagedRepository); ok {
			if e := (&custody.Manager{Repo: repo}).ReplaceProven(ctx, app.CNIC, job.Tenant, job.ApplicationID); e != nil {
				return e
			}
		}
		if err := v.Retain(ctx, app.CNIC, job.Tenant, job.ApplicationID, vault.Secret{Password: pw}); err != nil {
			return err
		}
	default:
		return nil // a different password on a weak proof: keep the parked copy, change nothing
	}
	if app.CredentialLinkedAt == nil {
		if err := st.SetCredentialLinked(ctx, job.Tenant, job.ApplicationID, true); err != nil {
			return err
		}
	}
	var unproven error
	if repo, ok := st.(store.ManagedRepository); ok {
		if e := (&custody.Manager{Repo: repo}).Prove(ctx, app); errors.Is(e, custody.ErrNothingProven) {
			unproven = e // said in the log (#518); the password is kept, so the parked copy still goes
		} else if e != nil {
			return e
		}
	}
	if e := v.Purge(ctx, job.Tenant, job.ApplicationID); e != nil {
		return e
	}
	return unproven
}

func (c VaultCredentials) RetainedCredentialAvailable(ctx context.Context, cnic string) (bool, error) {
	_, err := c.V.GetRetained(ctx, cnic)
	if errors.Is(err, vault.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (c VaultCredentials) ParkedPassword(ctx context.Context, tenant, id string) (string, error) {
	s, e := c.V.Get(ctx, tenant, id)
	if errors.Is(e, vault.ErrNotFound) || errors.Is(e, vault.ErrExpired) {
		return "", nil
	}
	return s.Password, e
}

// registrationHoldsPassword reports a signup job after which CDC holds the
// password it ran with: page 65 was accepted (CDC then sends the codes). A job
// that found CDC already holding an earlier registration (already_done) did not
// send its password, so it is not kept.
func registrationHoldsPassword(ctx context.Context, st store.Store, job store.Job) bool {
	if job.Step != "signup" {
		return false
	}
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	switch p.SubStep {
	case "submit_password", "start", "begin", "create":
	default:
		return false
	}
	j, err := st.GetJob(ctx, job.Tenant, job.ApplicationID, job.ID)
	if err != nil {
		return false
	}
	var r struct {
		OK      bool   `json:"ok"`
		SubStep string `json:"sub_step"`
		Already bool   `json:"already_done"`
	}
	if json.Unmarshal([]byte(j.Result), &r) != nil {
		return false
	}
	return r.OK && !r.Already && (r.SubStep == "signup_password" || r.SubStep == "signup_start")
}

// keepPendingRegistrationPassword keeps the password CDC now holds for a new
// registration as the person's retained credential, without the 30-minute
// parked copy's TTL (2026-10-27: a person who reached CDC's code page at 12:22
// and came back at 17:04 had lost it, so the new account could not be signed in
// to, its progress could not be read, and only CDC's forgot-password was left).
// The sign-up tick is the retention consent (owner, 2026-10-27). It does not link
// or prove the application: that waits for Register (retainOnProof). An existing
// different retained password is left alone: CDC accepting page 65 means CDC has
// no account for this CNIC; a copy proven by an account is still only replaced
// on a strong proof, while an earlier unfinished registration's copy is replaced.
func keepPendingRegistrationPassword(ctx context.Context, v *vault.Vault, st store.Store, job store.Job) error {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(job.Payload, &obj)
	var pw string
	if raw, ok := obj["password"]; ok {
		_ = json.Unmarshal(raw, &pw)
	}
	if pw == "" {
		if s, err := v.Get(ctx, job.Tenant, job.ApplicationID); err == nil {
			pw = s.Password
		}
	}
	if pw == "" {
		return errors.New("no password on the job or parked")
	}
	app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return err
	}
	cur, err := v.GetRetained(ctx, app.CNIC)
	switch {
	case errors.Is(err, vault.ErrNotFound):
	case err != nil:
		return err
	case subtle.ConstantTimeCompare([]byte(cur.Password), []byte(pw)) == 1:
		return nil
	default:
		// Replace only a copy kept the same way: from a registration that never
		// reached Register (its application is not linked and has no CDC account).
		// CDC now holds the new password, so the old copy is useless.
		rec, e := v.Retained.GetRetained(ctx, app.CNIC)
		if e != nil {
			return e
		}
		origin, e := st.GetApplication(ctx, rec.OriginTenant, rec.OriginApplicationID)
		if e != nil || origin.CredentialLinkedAt != nil || origin.CDCAccountExists() {
			return errors.New("a proven password is already retained for this CNIC; left unchanged")
		}
	}
	return v.Retain(ctx, app.CNIC, job.Tenant, job.ApplicationID, vault.Secret{Password: pw})
}
