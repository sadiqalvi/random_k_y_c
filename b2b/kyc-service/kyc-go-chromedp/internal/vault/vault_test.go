package vault

import (
	"context"
	"testing"
	"time"
)

func newTestVault(t *testing.T, ttl time.Duration) *Vault {
	t.Helper()
	kms, err := NewLocalKMS("test-master-secret-high-entropy")
	if err != nil {
		t.Fatal(err)
	}
	return New(kms, NewMemoryStore(), ttl)
}

func TestVault_PutGetRoundtrip(t *testing.T) {
	v := newTestVault(t, time.Hour)
	ctx := context.Background()
	in := Secret{Password: "s3cr3t-cgp-pw", SessionState: "cookies", Extra: map[string]string{"k": "v"}}
	if err := v.Put(ctx, "t1", "app1", in); err != nil {
		t.Fatal(err)
	}
	got, err := v.Get(ctx, "t1", "app1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != in.Password || got.SessionState != in.SessionState || got.Extra["k"] != "v" {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
}

func TestVault_CiphertextIsNotPlaintext(t *testing.T) {
	v := newTestVault(t, time.Hour)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "NEEDLE-pw"})
	rec, err := v.Store.GetRecord(ctx, "t1", "app1")
	if err != nil {
		t.Fatal(err)
	}
	if bytesContains(rec.Ciphertext, []byte("NEEDLE-pw")) {
		t.Error("plaintext password leaked into the stored ciphertext")
	}
	if len(rec.WrappedDataKey) == 0 || len(rec.Nonce) == 0 {
		t.Error("record must carry a wrapped data key and a nonce")
	}
	if rec.KeyID == "" {
		t.Error("record must stamp the KMS KeyID")
	}
}

func TestVault_Expired(t *testing.T) {
	v := newTestVault(t, time.Minute)
	ctx := context.Background()
	base := time.Now()
	v.Now = func() time.Time { return base }
	if err := v.Put(ctx, "t1", "app1", Secret{Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	// Advance past the TTL.
	v.Now = func() time.Time { return base.Add(2 * time.Minute) }
	if _, err := v.Get(ctx, "t1", "app1"); err != ErrExpired {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	// An expired Get must also have deleted the row (fail closed + clean up).
	if _, err := v.Store.GetRecord(ctx, "t1", "app1"); err != ErrNotFound {
		t.Errorf("expired record must be deleted, got %v", err)
	}
}

func TestVault_Purge(t *testing.T) {
	v := newTestVault(t, time.Hour)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "pw"})
	if err := v.Purge(ctx, "t1", "app1"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(ctx, "t1", "app1"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound after purge, got %v", err)
	}
	// Idempotent.
	if err := v.Purge(ctx, "t1", "app1"); err != nil {
		t.Errorf("purge of a gone credential should be a no-op, got %v", err)
	}
}

func TestVault_GetMissing(t *testing.T) {
	v := newTestVault(t, time.Hour)
	if _, err := v.Get(context.Background(), "t1", "nope"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestVault_TenantIsolationViaAAD(t *testing.T) {
	// A record moved to another application's row must fail to open (AAD binding).
	v := newTestVault(t, time.Hour)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "pw"})
	rec, _ := v.Store.GetRecord(ctx, "t1", "app1")
	// Re-file the same ciphertext under a different application id.
	moved := rec
	moved.ApplicationID = "app2"
	_ = v.Store.PutRecord(ctx, moved)
	if _, err := v.Get(ctx, "t1", "app2"); err != ErrDecrypt {
		t.Fatalf("moved ciphertext must fail the AAD check with ErrDecrypt, got %v", err)
	}
}

func TestVault_WrongMasterKeyFails(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	k1, _ := NewLocalKMS("master-one")
	v1 := New(k1, store, time.Hour)
	_ = v1.Put(ctx, "t1", "app1", Secret{Password: "pw"})
	// A vault with a different master over the same store cannot open the record.
	k2, _ := NewLocalKMS("master-two")
	v2 := New(k2, store, time.Hour)
	if _, err := v2.Get(ctx, "t1", "app1"); err != ErrDecrypt {
		t.Fatalf("wrong master key must yield ErrDecrypt, got %v", err)
	}
}

func TestVault_PurgeExpiredSweep(t *testing.T) {
	v := newTestVault(t, time.Minute)
	ctx := context.Background()
	base := time.Now()
	v.Now = func() time.Time { return base }
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "a"})
	_ = v.Put(ctx, "t1", "app2", Secret{Password: "b"})
	v.Now = func() time.Time { return base.Add(2 * time.Minute) }
	n, err := v.PurgeExpired(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("want 2 swept, got %d", n)
	}
}

func TestVault_ReStashReplaces(t *testing.T) {
	v := newTestVault(t, time.Hour)
	ctx := context.Background()
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "old"})
	_ = v.Put(ctx, "t1", "app1", Secret{Password: "new"})
	got, _ := v.Get(ctx, "t1", "app1")
	if got.Password != "new" {
		t.Errorf("re-stash should replace, got %q", got.Password)
	}
}

func bytesContains(haystack, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
