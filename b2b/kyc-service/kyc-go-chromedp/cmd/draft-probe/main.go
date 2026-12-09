// Command draft-probe runs the supervised draft probe (steps/draft_probe.go) on one of
// the owner's two probe accounts and writes a masked report. Off unless
// KYC_CDC_DRAFT_PROBE=on. It runs no migrations (F28); -migrate is for a local database.
// -mode weekly-status and weekly-resume read and clear the pause of kyc-worker's weekly
// run (steps/draft_probe_weekly.go) without contacting CDC.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "draft-probe:", err)
		os.Exit(1)
	}
}

func run() error {
	ids := flag.String("ids", os.Getenv("TEST_IDS_FILE"), "ignored test-account fixture")
	account := flag.String("account", "", "last four digits: 2009 or 9899")
	mode := flag.String("mode", "read", "read, peek, probe or restore; weekly-status or weekly-resume (the weekly run's record, no CDC contact)")
	triggers := flag.String("triggers", "", "comma list: occupation:P013,zakat:6,fatca:Y,nominee:BROTHER")
	out := flag.String("out", "", "report file (masked)")
	migrate := flag.Bool("migrate", false, "apply the schema first; refused unless the database is on this machine")
	flag.Parse()
	if !steps.ProbeEnabled() {
		return fmt.Errorf("off: set KYC_CDC_DRAFT_PROBE=on")
	}
	var list []steps.ProbeTrigger
	for _, raw := range strings.Split(*triggers, ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		t, err := steps.ParseProbeTrigger(raw)
		if err != nil {
			return err
		}
		list = append(list, t)
	}
	dsn := os.Getenv("DATABASE_URL")
	u, err := url.Parse(dsn)
	if err != nil || dsn == "" {
		return fmt.Errorf("DATABASE_URL missing")
	}
	kms, err := vault.NewLocalKMS(os.Getenv("KYC_VAULT_KEY"))
	if err != nil {
		return fmt.Errorf("vault key invalid")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 40*time.Minute)
	defer cancel()
	open := store.OpenPostgres
	if *migrate {
		if h := u.Hostname(); h != "127.0.0.1" && h != "localhost" {
			return fmt.Errorf("-migrate is for a local database only")
		}
		open = store.NewPostgres
	}
	st, err := open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("storage unavailable")
	}
	defer st.Close()
	// The weekly run's record (steps/draft_probe_weekly.go): read it, or clear its pause
	// (the owner's, once 2009 is checked by hand). The database only, no CDC contact.
	switch *mode {
	case "weekly-status", "weekly-resume":
		rc := steps.RuntimeConfig{Store: st, TestAccountSealer: vault.NewBlobSealer(kms)}
		state, err := steps.WeeklyProbeStatus(ctx, rc)
		if *mode == "weekly-resume" {
			state, err = steps.ResumeWeeklyProbe(ctx, rc, *ids)
		}
		raw, _ := json.MarshalIndent(state, "", " ")
		fmt.Println(string(raw))
		return err
	}
	endpoints, err := cgp.EndpointsFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	pool := browser.NewPool(1, browser.Config{Headless: true, UserAgent: os.Getenv("CGP_UA")})
	defer pool.Close()
	limiter := ratelimit.NewMemory()
	defer limiter.Close()
	rc := steps.RuntimeConfig{Store: st, Pool: pool, Endpoints: endpoints,
		Pace:              steps.LimiterPacer(limiter, []ratelimit.Bucket{{Key: "global", RatePerMin: 20, Burst: 1}}),
		TestAccountSealer: vault.NewBlobSealer(kms)}
	rep, err := steps.DraftProbe(ctx, rc, *ids, *account, *mode, list)
	raw, _ := json.MarshalIndent(rep, "", " ")
	if *out != "" {
		if e := os.WriteFile(*out, raw, 0o600); e != nil {
			return e
		}
	} else {
		fmt.Println(string(raw))
	}
	return err
}
