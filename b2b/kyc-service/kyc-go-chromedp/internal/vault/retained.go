package vault

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The RETAINED credential is the person's CGP login kept after onboarding.
//
// A CDC (CGP) account belongs to the person — one per CNIC — not to the broker
// that opened it. When the same person later onboards with another broker through
// us, that onboarding logs in to the SAME CGP account with the SAME password. So
// once CDC accepts an application's declaration, the application-scoped vault copy
// (TTL, dropped at submit) is promoted to a person-scoped record that is kept,
// sealed under the same envelope encryption, until it is explicitly revoked.
//
// Who may use it is decided outside the vault (kyc_applications.credential_linked_at):
// the application whose submit proved it, and any later application whose
// applicant proves the password once (MatchRetained). A CNIC alone is never
// enough — it is printed on the card and shared freely, so keying reuse on it
// would let any broker log in to anyone's CDC account.

// ErrNoRetainedStore is returned when the vault has no RetainedStore configured.
var ErrNoRetainedStore = errors.New("vault: retained credentials are not configured")

// RetainedRecord is one person's sealed credential at rest.
type RetainedRecord struct {
	CNIC                string // 13 digits
	KeyID               string
	WrappedDataKey      []byte
	Nonce               []byte
	Ciphertext          []byte
	OriginTenant        string // the broker whose accepted submit (or proof) stored it
	OriginApplicationID string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// RetainedStore persists person-scoped sealed credentials. It never sees plaintext.
type RetainedStore interface {
	// PutRetained upserts the person's record (a newer proven password replaces
	// the old one; CreatedAt is kept).
	PutRetained(ctx context.Context, r RetainedRecord) error
	// GetRetained returns the record, or ErrNotFound.
	GetRetained(ctx context.Context, cnic string) (RetainedRecord, error)
	// DeleteRetained removes it; deleting a missing one is not an error.
	DeleteRetained(ctx context.Context, cnic string) error
}

// NormalizeCNIC keeps only the digits ("42101-0000001-1" -> "4210100000011").
// Returns "" unless exactly 13 digits remain.
func NormalizeCNIC(cnic string) string {
	var b strings.Builder
	for _, r := range cnic {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() != 13 {
		return ""
	}
	return b.String()
}

// retainedAAD binds a retained ciphertext to its CNIC, in a namespace distinct
// from application records, so neither can be swapped for the other.
func retainedAAD(cnic string) []byte { return []byte("retained\x00" + cnic) }

// Retain seals s as the person's retained credential. Only the password (and
// Extra) are kept — a browser session blob is short-lived and bound to one run.
func (v *Vault) Retain(ctx context.Context, cnic, originTenant, originAppID string, s Secret) error {
	if v.Retained == nil {
		return ErrNoRetainedStore
	}
	key := NormalizeCNIC(cnic)
	if key == "" {
		return errors.New("vault: a 13-digit CNIC is required to retain a credential")
	}
	if s.Password == "" {
		return errors.New("vault: nothing to retain (empty password)")
	}
	s.SessionState = ""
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
	nonce, ct, err := aesGCMSeal(dk, plain, retainedAAD(key))
	if err != nil {
		return err
	}
	now := v.now()
	return v.Retained.PutRetained(ctx, RetainedRecord{
		CNIC: key, KeyID: v.KMS.KeyID(), WrappedDataKey: wrapped, Nonce: nonce, Ciphertext: ct,
		OriginTenant: originTenant, OriginApplicationID: originAppID,
		CreatedAt: now, UpdatedAt: now,
	})
}

// GetRetained opens the person's retained credential (ErrNotFound if none).
// Callers must have checked that the asking application is linked.
func (v *Vault) GetRetained(ctx context.Context, cnic string) (Secret, error) {
	if v.Retained == nil {
		return Secret{}, ErrNotFound
	}
	key := NormalizeCNIC(cnic)
	if key == "" {
		return Secret{}, ErrNotFound
	}
	rec, err := v.Retained.GetRetained(ctx, key)
	if err != nil {
		return Secret{}, err
	}
	dk, err := v.KMS.Unwrap(ctx, rec.WrappedDataKey)
	if err != nil {
		return Secret{}, err
	}
	defer zero(dk)
	plain, err := aesGCMOpen(dk, rec.Nonce, rec.Ciphertext, retainedAAD(key))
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

// MatchRetained reports whether password equals the person's retained password
// (constant-time). It returns false with a nil error when nothing is retained:
// callers must answer "no match" and "nothing retained" identically, so a broker
// cannot probe which CNICs already have an account with us.
func (v *Vault) MatchRetained(ctx context.Context, cnic, password string) (bool, error) {
	if password == "" {
		return false, nil
	}
	s, err := v.GetRetained(ctx, cnic)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(s.Password), []byte(password)) == 1, nil
}

// ForgetRetained erases the person's retained credential (revocation / erasure).
func (v *Vault) ForgetRetained(ctx context.Context, cnic string) error {
	if v.Retained == nil {
		return nil
	}
	key := NormalizeCNIC(cnic)
	if key == "" {
		return nil
	}
	return v.Retained.DeleteRetained(ctx, key)
}
