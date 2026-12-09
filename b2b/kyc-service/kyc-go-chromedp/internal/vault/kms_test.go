package vault

import (
	"context"
	"testing"
)

func TestLocalKMS_RequiresSecret(t *testing.T) {
	if _, err := NewLocalKMS(""); err == nil {
		t.Fatal("empty secret must be rejected")
	}
}

func TestLocalKMS_WrapUnwrapRoundtrip(t *testing.T) {
	k, _ := NewLocalKMS("secret")
	ctx := context.Background()
	dk, wrapped, err := k.GenerateDataKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dk) != aesKeyLen {
		t.Errorf("data key must be %d bytes, got %d", aesKeyLen, len(dk))
	}
	if bytesContains(wrapped, dk) {
		t.Error("wrapped data key must not contain the plaintext data key")
	}
	got, err := k.Unwrap(ctx, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(dk) {
		t.Error("unwrap did not recover the data key")
	}
}

func TestLocalKMS_DataKeysAreUnique(t *testing.T) {
	k, _ := NewLocalKMS("secret")
	ctx := context.Background()
	dk1, _, _ := k.GenerateDataKey(ctx)
	dk2, _, _ := k.GenerateDataKey(ctx)
	if string(dk1) == string(dk2) {
		t.Error("each GenerateDataKey must return a fresh random data key")
	}
}

func TestLocalKMS_KeyIDStableAndNonRevealing(t *testing.T) {
	k1, _ := NewLocalKMS("secret")
	k2, _ := NewLocalKMS("secret")
	if k1.KeyID() != k2.KeyID() {
		t.Error("same secret must derive the same KeyID")
	}
	k3, _ := NewLocalKMS("different")
	if k1.KeyID() == k3.KeyID() {
		t.Error("different secrets must derive different KeyIDs")
	}
	if bytesContains([]byte(k1.KeyID()), k1.master) {
		t.Error("KeyID must not reveal master key bytes")
	}
}

func TestLocalKMS_UnwrapRejectsGarbage(t *testing.T) {
	k, _ := NewLocalKMS("secret")
	if _, err := k.Unwrap(context.Background(), []byte("too-short")); err != ErrDecrypt {
		t.Fatalf("want ErrDecrypt for garbage, got %v", err)
	}
}
