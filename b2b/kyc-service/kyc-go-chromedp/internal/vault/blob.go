package vault

import (
	"context"
	"encoding/binary"
	"errors"
)

// BlobSealer encrypts files (uploaded KYC documents, owner 2026-10-28) with the
// same envelope as credentials: a fresh AES-256-GCM data key per file, wrapped by
// the KMS master key. The AAD binds a sealed file to where it belongs (tenant,
// application, document kind), so a copied row does not open.
//
// Sealed form: "KD1" | u16 len(keyID) | keyID | u16 len(wrapped) | wrapped | nonce | ciphertext.
type BlobSealer struct{ KMS KMS }

func NewBlobSealer(kms KMS) *BlobSealer { return &BlobSealer{KMS: kms} }

var errBlob = errors.New("vault: sealed file is malformed")

func (b *BlobSealer) Seal(ctx context.Context, aad, plain []byte) ([]byte, error) {
	dk, wrapped, err := b.KMS.GenerateDataKey(ctx)
	if err != nil {
		return nil, err
	}
	defer zero(dk)
	nonce, ct, err := aesGCMSeal(dk, plain, aad)
	if err != nil {
		return nil, err
	}
	id := []byte(b.KMS.KeyID())
	out := make([]byte, 0, 3+2+len(id)+2+len(wrapped)+len(nonce)+len(ct))
	out = append(out, "KD1"...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(id)))
	out = append(out, id...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(wrapped)))
	out = append(out, wrapped...)
	out = append(out, nonce...)
	return append(out, ct...), nil
}

func (b *BlobSealer) Open(ctx context.Context, aad, sealed []byte) ([]byte, error) {
	if len(sealed) < 3+2 || string(sealed[:3]) != "KD1" {
		return nil, errBlob
	}
	rest := sealed[3:]
	take := func() ([]byte, bool) {
		if len(rest) < 2 {
			return nil, false
		}
		n := int(binary.BigEndian.Uint16(rest))
		if len(rest) < 2+n {
			return nil, false
		}
		v := rest[2 : 2+n]
		rest = rest[2+n:]
		return v, true
	}
	id, ok := take()
	if !ok || string(id) != b.KMS.KeyID() {
		return nil, errBlob
	}
	wrapped, ok := take()
	if !ok || len(rest) < 12 {
		return nil, errBlob
	}
	dk, err := b.KMS.Unwrap(ctx, wrapped)
	if err != nil {
		return nil, err
	}
	defer zero(dk)
	return aesGCMOpen(dk, rest[:12], rest[12:], aad)
}
