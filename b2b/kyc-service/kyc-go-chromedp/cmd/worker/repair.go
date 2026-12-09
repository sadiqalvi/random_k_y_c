package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// buildRepairRunner needs Postgres: the API (admin summaries), every worker and
// the release state must share one ledger, budget and repair table.
func buildRepairRunner(st store.Store, rc steps.RuntimeConfig, v *vault.Vault) (*autorepair.Runner, error) {
	pg, ok := st.(*store.Postgres)
	if !ok {
		return nil, errors.New("KYC_REPAIR_ENABLED requires DATABASE_URL")
	}
	runner, err := autorepair.RunnerFromEnv(pg)
	if err != nil {
		return nil, err
	}
	var ids []autorepair.Identity
	if path := os.Getenv("TEST_IDS_FILE"); path != "" {
		fromFile, err := steps.LoadRepairIdentities(path)
		if err != nil {
			return nil, err
		}
		ids = append(ids, fromFile...)
	}
	// Test accounts whose password pyPSX keeps encrypted (no file, 2026-10-30).
	if spec := os.Getenv("KYC_REPAIR_VAULT_IDS"); spec != "" {
		if v == nil || v.Retained == nil {
			return nil, errors.New("KYC_REPAIR_VAULT_IDS needs the vault with retained credentials (KYC_VAULT_KEY)")
		}
		fromVault, err := steps.VaultRepairIdentities(spec, v)
		if err != nil {
			return nil, err
		}
		ids = append(ids, fromVault...)
	}
	// The owner's accounts from the admin dashboard, read again every tick.
	if rc.TestAccountSealer != nil {
		runner.IdentitySource = func(ctx context.Context) ([]autorepair.Identity, error) {
			return steps.ManagedRepairIdentities(ctx, st, rc.TestAccountSealer)
		}
		runner.Reader = steps.ProofReader{RC: rc}
		log.Println("CDC repair: test accounts from the admin dashboard are read every tick")
	}
	if len(ids) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := pg.SyncCDCTestIdentities(ctx, steps.RepairLedgerEntries(ids)); err != nil {
			return nil, err
		}
		runner.Identities = ids
		runner.Reader = steps.ProofReader{RC: rc}
		log.Printf("CDC repair: %d test account(s) for read-only proofs", len(ids))
	} else {
		log.Println("CDC repair: no TEST_IDS_FILE or KYC_REPAIR_VAULT_IDS; fixes wait for a live read-only proof")
	}
	return runner, nil
}
