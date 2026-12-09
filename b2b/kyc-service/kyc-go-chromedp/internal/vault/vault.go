package vault

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrNotFound is returned when no secret is parked for an application (never
// stashed, already purged, or expired-and-swept).
var ErrNotFound = errors.New("vault: no credential parked")

// ErrExpired is returned when a secret is found but its TTL has passed. Get treats
// it as gone: it deletes the row and returns ErrExpired (the applicant must
// re-verify to re-stash). Distinct from ErrNotFound so callers can tell the
// applicant "your session expired" versus "nothing was stored".
var ErrExpired = errors.New("vault: parked credential expired")

// Secret is the credential set parked for an application. Password is the CGP
// portal password; SessionState is an optional short-lived browser session blob
// (chromedp/Playwright storage_state — cookies incl. cf_clearance) so a re-run can
// skip a fresh Cloudflare clear. Extra carries any additional parked values.
type Secret struct {
	Password     string            `json:"password,omitempty"`
	SessionState string            `json:"session_state,omitempty"`
	Extra        map[string]string `json:"extra,omitempty"`
}

// Record is one encrypted secret at rest — only ever ciphertext + a wrapped data
// key. It is what a SecretStore persists; nothing here reveals the plaintext.
type Record struct {
	Tenant         string
	ApplicationID  string
	KeyID          string // KMS master KeyID at seal time (rotation marker)
	WrappedDataKey []byte // data key sealed by the KMS master
	Nonce          []byte // AES-GCM nonce for the ciphertext
	Ciphertext     []byte // AES-256-GCM(data key, JSON(Secret))
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// SecretStore persists encrypted records, keyed by (tenant, application). It never
// sees plaintext. In-memory (dev/tests) and Postgres implementations exist.
type SecretStore interface {
	// PutRecord upserts the record for its (tenant, application) — a re-stash
	// replaces the previous one (one live credential per application).
	PutRecord(ctx context.Context, r Record) error
	// GetRecord returns the record, or ErrNotFound.
	GetRecord(ctx context.Context, tenant, appID string) (Record, error)
	// DeleteRecord removes the record; deleting a missing one is not an error.
	DeleteRecord(ctx context.Context, tenant, appID string) error
	// DeleteExpired sweeps every record whose ExpiresAt <= now, returning the count.
	DeleteExpired(ctx context.Context, now time.Time) (int, error)
}

// Vault seals credentials under envelope encryption and enforces the TTL. It is
// the only type that ever holds a plaintext secret, and only for the moment of a
// Put/Get.
type Vault struct {
	KMS   KMS
	Store SecretStore
	TTL   time.Duration
	// Retained, when set, keeps each person's credential after submit (see
	// retained.go). nil disables retention: submit purges as before.
	Retained RetainedStore
	// Now is injectable for tests; defaults to time.Now.
	Now func() time.Time
}

// New builds a Vault with a default clock. ttl must be > 0.
func New(kms KMS, store SecretStore, ttl time.Duration) *Vault {
	return &Vault{KMS: kms, Store: store, TTL: ttl, Now: time.Now}
}

func (v *Vault) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// aad binds a ciphertext to its (tenant, application) so a record moved to another
// application's row fails to open — the envelope's own tamper check.
func aad(tenant, appID string) []byte { return []byte(tenant + "\x00" + appID) }

// Put seals s for (tenant, appID) and parks it with a fresh TTL. A re-stash
// replaces any previous credential. The plaintext data key and the marshalled
// secret are zeroed before returning.
func (v *Vault) Put(ctx context.Context, tenant, appID string, s Secret) error {
	if tenant == "" || appID == "" {
		return errors.New("vault: tenant and application id are required")
	}
	if v.TTL <= 0 {
		return errors.New("vault: TTL must be positive")
	}
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	defer zero(plain)

	dk, wrapped, err := v.KMS.GenerateDataKey(ctx)
	if err != nil {
		return err
	}
	defer zero(dk)

	nonce, ct, err := aesGCMSeal(dk, plain, aad(tenant, appID))
	if err != nil {
		return err
	}
	now := v.now()
	return v.Store.PutRecord(ctx, Record{
		Tenant: tenant, ApplicationID: appID, KeyID: v.KMS.KeyID(),
		WrappedDataKey: wrapped, Nonce: nonce, Ciphertext: ct,
		CreatedAt: now, ExpiresAt: now.Add(v.TTL),
	})
}

// Get opens the parked secret. An expired record is deleted and reported as
// ErrExpired; a missing one as ErrNotFound. The plaintext data key is zeroed
// before returning.
func (v *Vault) Get(ctx context.Context, tenant, appID string) (Secret, error) {
	rec, err := v.Store.GetRecord(ctx, tenant, appID)
	if err != nil {
		return Secret{}, err
	}
	if !rec.ExpiresAt.IsZero() && !v.now().Before(rec.ExpiresAt) {
		// Fail closed and clean up: an expired credential must never be usable.
		_ = v.Store.DeleteRecord(ctx, tenant, appID)
		return Secret{}, ErrExpired
	}
	dk, err := v.KMS.Unwrap(ctx, rec.WrappedDataKey)
	if err != nil {
		return Secret{}, err
	}
	defer zero(dk)

	plain, err := aesGCMOpen(dk, rec.Nonce, rec.Ciphertext, aad(tenant, appID))
	if err != nil {
		return Secret{}, err
	}
	defer zero(plain)

	var s Secret
	if err := json.Unmarshal(plain, &s); err != nil {
		return Secret{}, err
	}
	return s, nil
}

// Purge removes the parked credential — called the moment CDC accepts the
// submission (the whole point of the TTL is a backstop for when this never runs).
// Idempotent: purging an already-gone credential is a no-op.
func (v *Vault) Purge(ctx context.Context, tenant, appID string) error {
	return v.Store.DeleteRecord(ctx, tenant, appID)
}

// PurgeExpired sweeps every record past its TTL (defence-in-depth beside Get's own
// per-read expiry check — run it on a timer so a credential for an application that
// simply stalls is still erased on schedule).
func (v *Vault) PurgeExpired(ctx context.Context) (int, error) {
	return v.Store.DeleteExpired(ctx, v.now())
}

// scopeKey is the composite store key some backends use.
func scopeKey(tenant, appID string) string { return tenant + "/" + appID }
