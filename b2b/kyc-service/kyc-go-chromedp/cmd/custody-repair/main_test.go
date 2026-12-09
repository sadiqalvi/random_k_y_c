package main

import (
	"strings"
	"testing"
)

// custody-repair stops before it reads anything when KYC_VAULT_KEY is unset (pre-deploy
// check, 2026-12-05): custody rows are named with it, so it would look in the wrong rows.
func TestCustodyRepairNeedsTheVaultKey(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if _, _, err := settings(env(map[string]string{"DATABASE_URL": "postgres://x"}), "t1", []string{"app"}); err == nil || !strings.Contains(err.Error(), "KYC_VAULT_KEY is not set") {
		t.Fatalf("no vault key: %v", err)
	}
	if _, _, err := settings(env(map[string]string{"KYC_VAULT_KEY": "k"}), "t1", []string{"app"}); err == nil {
		t.Fatal("no database")
	}
	if _, _, err := settings(env(map[string]string{"DATABASE_URL": "postgres://x", "KYC_VAULT_KEY": "k"}), "", []string{"app"}); err == nil {
		t.Fatal("no tenant")
	}
	if dsn, key, err := settings(env(map[string]string{"DATABASE_URL": "postgres://x", "KYC_VAULT_KEY": "k"}), "t1", []string{"app"}); err != nil || dsn == "" || key != "k" {
		t.Fatalf("complete: %v", err)
	}
}
