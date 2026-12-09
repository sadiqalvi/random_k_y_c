package vault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// KMS wraps and unwraps data keys — the master-key half of envelope encryption.
// The production shape mirrors a cloud KMS (AWS KMS GenerateDataKey / Decrypt):
// GenerateDataKey hands back a fresh plaintext data key AND its wrapped form, and
// Unwrap turns a wrapped data key back into plaintext. A real cloud KMS keeps the
// master key in an HSM and never returns it; LocalKMS holds the master key in
// process (dev / customer-hosted). Either satisfies this interface, so the Vault
// never changes when the master key does.
type KMS interface {
	// GenerateDataKey returns a fresh random data key: plaintext (used immediately,
	// then zeroed by the caller) and wrapped (encrypted, safe to persist).
	GenerateDataKey(ctx context.Context) (plaintext, wrapped []byte, err error)
	// Unwrap decrypts a wrapped data key produced by GenerateDataKey.
	Unwrap(ctx context.Context, wrapped []byte) (plaintext []byte, err error)
	// KeyID identifies the master key without revealing it — stamped on each record
	// so a rotation is detectable and an old record is decrypted by the right key.
	KeyID() string
}

// LocalKMS is an in-process KMS: the master key lives in this process's memory,
// derived from a configured high-entropy secret. It is the dev and customer-hosted
// default (no cloud dependency). The wrapped data key is nonce || AES-256-GCM(dk),
// with the master's KeyID bound in as AAD so a data key wrapped under one master
// cannot be unwrapped under another (it fails closed rather than silently).
type LocalKMS struct {
	master []byte
	keyID  string
}

// NewLocalKMS derives the master key from secret via SHA-256 (a fixed 32-byte key
// regardless of the secret's length — the KDF's final step; safe here because the
// secret is high-entropy and every wrap uses a unique nonce). The same idea as the
// Python worker's crypto.py, extended to the envelope scheme. secret must be set.
func NewLocalKMS(secret string) (*LocalKMS, error) {
	if secret == "" {
		return nil, errors.New("vault: LocalKMS needs a non-empty master secret (set KYC_VAULT_KEY)")
	}
	sum := sha256.Sum256([]byte(secret))
	master := make([]byte, aesKeyLen)
	copy(master, sum[:])
	// A short, non-reversible fingerprint of the master, for the KeyID. It is a
	// second hash so the id cannot be walked back toward the key material.
	fp := sha256.Sum256(append([]byte("kyc-vault-keyid:"), sum[:]...))
	return &LocalKMS{master: master, keyID: "local:" + hex.EncodeToString(fp[:6])}, nil
}

func (k *LocalKMS) KeyID() string { return k.keyID }

func (k *LocalKMS) GenerateDataKey(context.Context) (plaintext, wrapped []byte, err error) {
	dk, err := randomKey()
	if err != nil {
		return nil, nil, err
	}
	nonce, ct, err := aesGCMSeal(k.master, dk, []byte(k.keyID))
	if err != nil {
		zero(dk)
		return nil, nil, err
	}
	// wrapped = nonce || ciphertext(+tag).
	wrapped = append(append(make([]byte, 0, len(nonce)+len(ct)), nonce...), ct...)
	return dk, wrapped, nil
}

func (k *LocalKMS) Unwrap(_ context.Context, wrapped []byte) ([]byte, error) {
	const nonceLen = 12 // AES-GCM standard nonce
	if len(wrapped) < nonceLen+16 {
		return nil, ErrDecrypt
	}
	nonce, ct := wrapped[:nonceLen], wrapped[nonceLen:]
	return aesGCMOpen(k.master, nonce, ct, []byte(k.keyID))
}
