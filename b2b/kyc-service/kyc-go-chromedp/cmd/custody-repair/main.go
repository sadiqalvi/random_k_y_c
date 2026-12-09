// custody-repair proves named people whose new CDC account #518 left unproven: CDC took
// both codes and pyPSX kept the password, but the 24-hour enrollment had ended, so the
// person was asked for a password they never made (internal/proofrepair).
//
//	DATABASE_URL=... KYC_VAULT_KEY=... custody-repair -tenant <partner> <application id> ...          # preview: reads only
//	DATABASE_URL=... KYC_VAULT_KEY=... custody-repair -tenant <partner> -write <application id> ...   # repairs the eligible ones
//
// It runs no migration (F28), uses no SQL of its own, never contacts CDC and prints only
// yes or no. A write on production is the owner's call, after a backup
// (docs/kyc-overhaul/HOSTED_ROADMAP.md §6.3).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/proofrepair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func main() {
	write := flag.Bool("write", false, "repair the eligible applications (default: a preview that only reads)")
	tenant := flag.String("tenant", "", "the partner the applications belong to")
	flag.Parse()
	dsn, key, err := settings(os.Getenv, *tenant, flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		log.Fatal("custody-repair: the database could not be opened") // the error may name the DSN
	}
	defer pg.Close()
	kms, err := vault.NewLocalKMS(key)
	if err != nil {
		log.Fatal("custody-repair: KYC_VAULT_KEY is not usable")
	}
	ss := pg.VaultStore()
	v := vault.New(kms, ss, 30*time.Minute)
	rs, ok := any(ss).(vault.RetainedStore)
	if !ok {
		log.Fatal("custody-repair: no retained-credential store")
	}
	v.Retained = rs
	// Row names are keyed with KYC_VAULT_KEY (custody.RowKey, which also refuses to run without
	// it): the same rows kyc-api and kyc-worker use.
	reports, err := proofrepair.Run(ctx, pg, &custody.Manager{Repo: pg}, v, *tenant, flag.Args(), *write)
	if err != nil {
		log.Fatal(err)
	}
	mode := "preview: nothing written"
	if *write {
		mode = "write"
	}
	b, _ := json.MarshalIndent(map[string]any{"mode": mode, "applications": reports}, "", "  ")
	fmt.Println(string(b))
}

// settings is what custody-repair needs before it opens anything. It stops without
// KYC_VAULT_KEY (owner, pre-deploy check 2026-12-05): the custody rows are named with a key
// derived from it, so without it the repair would look in rows nobody uses and report
// "not found" for a person who is there.
func settings(getenv func(string) string, tenant string, ids []string) (dsn, key string, err error) {
	dsn, key = getenv("DATABASE_URL"), getenv("KYC_VAULT_KEY")
	switch {
	case key == "":
		return "", "", errors.New("custody-repair: KYC_VAULT_KEY is not set; custody rows are named with it (docs/SECRETS.md §5.1). Nothing was read")
	case dsn == "" || len(ids) == 0 || tenant == "":
		return "", "", errors.New("custody-repair needs DATABASE_URL, KYC_VAULT_KEY, -tenant and at least one application id")
	}
	return dsn, key, nil
}
