// state-backfill seeds the canonical state (migration 0027) for applications made
// before it: a state row with the type on record and an empty truth, and a first
// proof for each file saved before 0027. It reads and writes only the KYC
// database, never CDC, and never writes cdc_truth (only kyc-worker does).
//
//	DATABASE_URL=... KYC_VAULT_KEY=... go run ./cmd/state-backfill            # dry run: counts only
//	DATABASE_URL=... KYC_VAULT_KEY=... go run ./cmd/state-backfill -write     # writes
//
// Without KYC_VAULT_KEY the files' digests cannot be read; their proofs are added
// without one. A production run is the owner's call (overhaul PROGRESS.md).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/backfill"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func main() {
	write := flag.Bool("write", false, "write the rows (default: a dry run that only counts)")
	limit := flag.Int("limit", 500, "applications per run (run again while more_to_do is true)")
	flag.Parse()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("state-backfill needs DATABASE_URL")
	}
	ctx := context.Background()
	// F28: an operator tool runs no migrations (they deadlocked the live worker); kyc-api migrates.
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		log.Fatalf("open: %v", err)
	}
	defer pg.Close()
	if key := os.Getenv("KYC_VAULT_KEY"); key != "" {
		kms, err := vault.NewLocalKMS(key)
		if err != nil {
			log.Fatalf("vault: %v", err)
		}
		pg.SetDocumentSealer(vault.NewBlobSealer(kms), store.DefaultDocumentTTL)
	}
	r, err := backfill.Run(ctx, pg, *limit, !*write)
	if err != nil {
		log.Fatalf("backfill: %v", err)
	}
	b, _ := json.Marshal(r)
	fmt.Println(string(b))
}
