// Command legal-sync reads the legal documents from the owner's GitHub repo once
// and stores them. The worker does the same weekly (legal.Run); this is for a first
// run after a deploy, or when the owner has just changed a document.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/legal"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func main() {
	f, ok := legal.FromEnv()
	if !ok {
		fmt.Fprintln(os.Stderr, "KYC_LEGAL_GITHUB_TOKEN is not set")
		os.Exit(1)
	}
	if os.Getenv("DATABASE_URL") == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL is not set")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// F28: an operator tool runs no migrations (they deadlocked the live worker); kyc-api migrates.
	st, err := store.OpenPostgres(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "storage unavailable")
		os.Exit(1)
	}
	defer st.Close()
	changed, err := legal.Sync(ctx, st, f, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	fmt.Printf("synced from %s, changed: %s\n", f.Repo, strings.Join(changed, ", "))
}
