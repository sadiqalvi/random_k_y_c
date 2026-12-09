// Package auth is the Broker-API-key Authenticator for the KYC service
// (SOP-12 §5, KYC_SERVICE.md §14.1).
//
// The KYC service owns its OWN keys, minted into its OWN database (kyc_api_keys)
// — partners generate a KYC key in the dashboard exactly as they generate a
// sandbox/live trading key. This keeps KYC a self-contained function: no reach
// into the Broker API's partner_api_keys table, and no need to grant trading keys
// a kyc scope (a KYC key carries kyc:* intrinsically).
//
// The scheme is identical on the wire to the trading API so partner code is
// unchanged: PYPSX-ORG-API-KEY-ID is the public key *prefix* (uppercased/
// trimmed), looked up in kyc_api_keys; PYPSX-ORG-API-SECRET-KEY is the plaintext
// secret, bcrypt-verified against the stored key_hash (bcrypt is language-
// agnostic, matching broker-api-go/internal/auth.VerifyAPISecret).
package auth

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// KeyLookup resolves a public key prefix to its active kyc_api_keys row, or
// (nil, nil) when none matches. store.Store satisfies this directly.
type KeyLookup interface {
	GetAPIKeyByPrefix(ctx context.Context, prefix string) (*store.APIKey, error)
}

// KeyToucher optionally records last-used on a successful auth (best-effort).
type KeyToucher interface {
	TouchAPIKey(ctx context.Context, id string)
}

// Authenticator validates KYC org keys against the service's own key store.
type Authenticator struct {
	lookup  KeyLookup
	toucher KeyToucher // optional
	timeout time.Duration
}

// New builds an Authenticator over a key lookup (typically the store). If the
// lookup also implements KeyToucher, last-used is updated on each success.
func New(lookup KeyLookup) *Authenticator {
	a := &Authenticator{lookup: lookup, timeout: 5 * time.Second}
	if t, ok := lookup.(KeyToucher); ok {
		a.toucher = t
	}
	return a
}

// Authenticate implements api.Authenticator. It bcrypt-verifies the secret and
// maps the key to a tenant-scoped Principal. Any credential failure returns
// api.ErrUnauthorized without distinguishing unknown-key from bad-secret.
func (a *Authenticator) Authenticate(keyID, secret string) (api.Principal, error) {
	prefix := strings.ToUpper(strings.TrimSpace(keyID))
	secret = strings.TrimSpace(secret)
	if prefix == "" || secret == "" {
		return api.Principal{}, api.ErrUnauthorized
	}

	ctx, cancel := context.WithTimeout(context.Background(), a.timeout)
	defer cancel()

	row, err := a.lookup.GetAPIKeyByPrefix(ctx, prefix)
	if err != nil {
		return api.Principal{}, err // infrastructure error, logged upstream
	}
	if row == nil || row.KeyHash == "" {
		return api.Principal{}, api.ErrUnauthorized
	}
	if !verifySecret(secret, row.KeyHash) {
		return api.Principal{}, api.ErrUnauthorized
	}

	tenant := strings.ToUpper(strings.TrimSpace(row.PartnerID))
	if tenant == "" {
		return api.Principal{}, api.ErrUnauthorized
	}
	scopes := MapScopes(row.Scopes)
	if len(scopes) == 0 {
		return api.Principal{}, api.ErrUnauthorized // key with no KYC entitlement
	}

	if a.toucher != nil {
		a.toucher.TouchAPIKey(ctx, row.ID)
	}
	return api.Principal{Tenant: tenant, Scopes: scopes, PartnerUI: row.PartnerUI,
		TradingKeyID: row.TradingKeyID, TradingKeyLabel: row.TradingKeyLabel, BrokerCode: row.BrokerCode}, nil
}

// verifySecret checks a presented secret against a stored bcrypt hash.
func verifySecret(presented, storedHash string) bool {
	if presented == "" || storedHash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(presented)) == nil
}

// HashSecret bcrypt-hashes a new secret at the default cost (matches the Python
// backend's bcrypt.gensalt()).
func HashSecret(secret string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	return string(h), err
}

// MapScopes translates a key's raw scopes into the kyc:* set the API gates on. It
// mirrors broker-api-go's scopesSatisfy superuser semantics: "*" or "admin"
// grants everything. Explicit kyc scopes pass through (write/admin imply read); a
// bare "kyc"/"kyc:*" grants all three. A key with no kyc scope gets no access.
func MapScopes(raw []string) []string {
	has := make(map[string]bool, len(raw))
	for _, s := range raw {
		has[strings.ToLower(strings.TrimSpace(s))] = true
	}
	all := []string{"kyc:read", "kyc:write", "kyc:admin"}
	if has["*"] || has["admin"] || has["kyc"] || has["kyc:*"] {
		return all
	}
	var out []string
	for _, s := range all {
		if has[s] {
			out = append(out, s)
		}
	}
	if (contains(out, "kyc:write") || contains(out, "kyc:admin")) && !contains(out, "kyc:read") {
		out = append(out, "kyc:read") // write/admin imply read
	}
	return out
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// GenerateKey mints a new public prefix + plaintext secret. The prefix is
// returned as PYPSX-ORG-API-KEY-ID; the secret is shown to the partner ONCE and
// only its bcrypt hash is stored. Both are URL/header-safe base32 (no padding).
func GenerateKey() (prefix, secret string, err error) {
	p, err := randToken(10) // ~16 chars
	if err != nil {
		return "", "", err
	}
	s, err := randToken(24) // ~40 chars
	if err != nil {
		return "", "", err
	}
	return "KYC_" + p, s, nil
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func randToken(nbytes int) (string, error) {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}
