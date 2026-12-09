// Package vault is the KYC service's transient credential vault (SOP-12 §14.2).
//
// The two-stage hybrid onboarding parks a CGP credential (the applicant's portal
// password, and optionally a short-lived session blob) between Stage 1 (live
// verification) and Stage 2 (the async background submit). While parked it is held
// under **envelope encryption with a strict TTL** and **purged the moment CDC
// accepts the submission** — so a plaintext password never lives in a job payload
// or at rest in the queue.
//
// Envelope encryption (the shape a cloud KMS uses): each secret is sealed under a
// fresh random *data key*; the data key itself is sealed ("wrapped") by a master
// key held by the KMS. Only the wrapped data key + ciphertext are stored — the
// plaintext data key exists only in memory for the moment of a seal/open and is
// zeroed straight after. The master key never touches the database, and rotating
// it (or swapping LocalKMS for a real cloud KMS) never re-encrypts stored rows.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"io"
)

// aesKeyLen is 32 bytes → AES-256-GCM.
const aesKeyLen = 32

// ErrDecrypt is returned for any failed open (wrong key, tampered ciphertext, or a
// mismatched AAD). It deliberately carries no detail — a padding/tag oracle leaks.
var ErrDecrypt = errors.New("vault: decryption failed (wrong key or tampered)")

// aesGCMSeal encrypts plaintext under key with a fresh random nonce, binding aad
// (additional authenticated data) into the tag. Returns nonce and ciphertext+tag.
func aesGCMSeal(key, plaintext, aad []byte) (nonce, ciphertext []byte, err error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return nonce, gcm.Seal(nil, nonce, plaintext, aad), nil
}

// aesGCMOpen reverses aesGCMSeal. It maps every failure to ErrDecrypt so callers
// cannot distinguish a wrong key from a tampered message from a wrong AAD.
func aesGCMOpen(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, ErrDecrypt
	}
	pt, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != aesKeyLen {
		return nil, errors.New("vault: key must be 32 bytes (AES-256)")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// zero wipes a key/plaintext buffer once it is no longer needed. Best-effort: Go's
// GC can still have moved a copy, but it shrinks the window a live key is readable.
func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// randomKey returns a fresh 32-byte AES key.
func randomKey() ([]byte, error) {
	k := make([]byte, aesKeyLen)
	if _, err := io.ReadFull(rand.Reader, k); err != nil {
		return nil, err
	}
	return k, nil
}
