package steps

import (
	"context"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

type fakeRetained map[string]string

func (f fakeRetained) GetRetained(_ context.Context, cnic string) (vault.Secret, error) {
	if p, ok := f[cnic]; ok {
		return vault.Secret{Password: p}, nil
	}
	return vault.Secret{}, errors.New("not found")
}

// Test accounts from the vault (owner, 2026-10-30): no password in a file; it is
// opened only when a proof signs in.
func TestVaultRepairIdentities(t *testing.T) {
	ids, err := VaultRepairIdentities("owner:form_saved:42101-0000000-1, :bogus:4210100000002", fakeRetained{"4210100000001": "pw"})
	if err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	if ids[0].Password != "" || ids[0].Label != "owner" || ids[0].Stage != store.StageFormSaved || ids[0].Fingerprint != store.TestIdentityFingerprint("4210100000001") {
		t.Fatalf("identity: %+v", ids[0])
	}
	if p, err := ids[0].PasswordFrom(context.Background()); err != nil || p != "pw" {
		t.Fatal("password not opened from the vault", err)
	}
	if ids[1].Stage != store.StageUnknown || ids[1].Label == "" {
		t.Fatalf("defaults: %+v", ids[1])
	}
	if _, err := (ProofReader{}).ReadPages(context.Background(), ids[1], nil, nil); err == nil {
		t.Fatal("a proof ran without a pool or a password")
	}
	if _, err := VaultRepairIdentities("missing-parts", fakeRetained{}); err == nil {
		t.Fatal("bad entry accepted")
	}
}
