// Command cdc-repair runs the autonomous CDC repair agent by hand
// (AUTONOMOUS_REPAIR_PLAN phases 4-7; AI_AGENT_OPERATIONS.md).
//
//	go run ./cmd/cdc-repair -assess-walk testdata/cdc-walk-observations.local.json -provider gemini
//	    The agent assesses the changes in a saved read-only walk report against
//	    the shipped map, in memory. No database, no CDC request, nothing released.
//	    Each run spends one to three free model requests outside the ledger.
//	DATABASE_URL=... go run ./cmd/cdc-repair -once [-ids TEST_IDS_FILE]
//	    One pass of the worker's repair lane on that database: assess, prove,
//	    release, monitor. -ids adds the live read-only proof (signs in to CDC).
//	go run ./cmd/cdc-repair -benchmark -provider gemini   (or deepseek)
//	    Scores one agent on every kind of change (renamed button or field, the
//	    owner's added/removed questions, tickbox, list, address, required mark,
//	    new page, protected page): accuracy, tokens, estimated cost, time.
//	DATABASE_URL=... go run ./cmd/cdc-repair -status
//	    Repairs and the test-identity ledger (labels and stages only).
//
// Keys come from the environment (KYC_GEMINI_API_KEY, KYC_OPENROUTER_API_KEY);
// never pass them as arguments. Output has no credential or applicant value.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func main() {
	walk := flag.String("assess-walk", "", "saved read-only walk report (structure only) to assess in memory")
	provider := flag.String("provider", "", "gemini or openrouter (default KYC_REPAIR_PROVIDER, then gemini)")
	once := flag.Bool("once", false, "one pass of the repair lane on DATABASE_URL")
	status := flag.Bool("status", false, "print repairs and the identity ledger from DATABASE_URL")
	bench := flag.Bool("benchmark", false, "score one agent (-provider) on the change-type scenarios, in memory")
	ids := flag.String("ids", "", "TEST_IDS_FILE for the live read-only proof (with -once)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case *bench:
		model, merr := autorepair.ModelFromEnv(*provider)
		if merr != nil {
			err = merr
			break
		}
		err = runBenchmark(ctx, model)
	case *walk != "":
		err = assessWalk(ctx, *walk, *provider)
	case *once:
		err = runOnce(ctx, *provider, *ids)
	case *status:
		err = printStatus(ctx)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cdc-repair:", err)
		os.Exit(1)
	}
}

func assessWalk(ctx context.Context, path, provider string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("walk report unavailable")
	}
	var report struct {
		Observations []cdcmap.Observation `json:"observations"`
	}
	if json.Unmarshal(raw, &report) != nil || len(report.Observations) == 0 {
		return errors.New("invalid walk report")
	}
	model, err := autorepair.ModelFromEnv(provider)
	if err != nil {
		return err
	}
	st := store.NewMemory()
	base := cdcmap.Baseline()
	for _, o := range report.Observations {
		o.Version = base.Version()
		if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
			return fmt.Errorf("page %s: %w", o.Page, err)
		}
	}
	open, _ := st.OpenCDCChanges(ctx)
	fmt.Printf("map %.12s; %d readings; %d open change event(s)\n", base.Version(), len(report.Observations), len(open))
	r := &autorepair.Runner{Store: st, Model: model, Logf: func(string, ...any) {}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := r.Tick(ctx); err != nil {
		return err
	}
	list, _ := st.ListCDCRepairs(ctx, 100)
	for _, rep := range list {
		fmt.Printf("\n=== page %s: %s\n%s", rep.Page, rep.Status, rep.Summary)
	}
	return nil
}

func runOnce(ctx context.Context, provider, ids string) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	if provider != "" {
		os.Setenv("KYC_REPAIR_PROVIDER", provider)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	// F28: an operator tool runs no migrations (they deadlocked the live worker); kyc-api migrates.
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		return errors.New("storage unavailable")
	}
	defer pg.Close()
	r, err := autorepair.RunnerFromEnv(pg)
	if err != nil {
		return err
	}
	if ids != "" {
		identities, err := steps.LoadRepairIdentities(ids)
		if err != nil {
			return err
		}
		if err := pg.SyncCDCTestIdentities(ctx, steps.RepairLedgerEntries(identities)); err != nil {
			return err
		}
		pool := browser.NewPool(1, browser.Config{Headless: true, UserAgent: os.Getenv("CGP_UA")})
		defer pool.Close()
		var limiter ratelimit.Limiter = ratelimit.NewMemory()
		if address := os.Getenv("REDIS_URL"); address != "" {
			if limiter, err = ratelimit.NewRedisFromURL(address, "kyc:rl:"); err != nil {
				return errors.New("pacing unavailable")
			}
		}
		defer limiter.Close()
		buckets, err := buckets()
		if err != nil {
			return err
		}
		r.Identities = identities
		r.Reader = steps.ProofReader{RC: steps.RuntimeConfig{Store: pg, Pool: pool, Endpoints: cgp.DefaultEndpoints(), Pace: steps.LimiterPacer(limiter, buckets)}}
	}
	log.SetOutput(io.Discard) // browser diagnostics stay out of the operator's terminal
	if err := r.Tick(ctx); err != nil {
		return err
	}
	return printStatus(ctx)
}

func printStatus(ctx context.Context) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	// F28: an operator tool runs no migrations (they deadlocked the live worker); kyc-api migrates.
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		return errors.New("storage unavailable")
	}
	defer pg.Close()
	list, err := pg.ListCDCRepairs(ctx, 50)
	if err != nil {
		return err
	}
	for _, rep := range list {
		fmt.Printf("=== %s page %s: %s (updated %s)\n%s\n", rep.ID, rep.Page, rep.Status, rep.UpdatedAt.Format(time.RFC3339), rep.Summary)
	}
	ids, err := pg.CDCTestIdentities(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		fmt.Printf("identity %s: stage %s, sign-up used %v, %d proof use(s)\n", id.Label, id.Stage, id.SignupUsed, len(id.Uses))
	}
	return nil
}

// buckets mirrors cmd/cdc-walk: the worker's pacing keys with a burst of one.
func buckets() ([]ratelimit.Bucket, error) {
	account, egress := os.Getenv("CGP_ACCESS_ACCOUNT"), os.Getenv("KYC_EGRESS_ID")
	if account == "" {
		account = "default"
	}
	if egress == "" {
		egress, _ = os.Hostname()
	}
	var out []ratelimit.Bucket
	for _, s := range []struct {
		env, key string
		fallback int
	}{{"CGP_MAX_PER_MINUTE", "acct:" + account, 20}, {"CGP_IP_MAX_PER_MINUTE", "ip:" + egress, 20}, {"CGP_GLOBAL_MAX_PER_MINUTE", "global", 0}} {
		rate := s.fallback
		if raw := os.Getenv(s.env); raw != "" {
			var err error
			if rate, err = strconv.Atoi(raw); err != nil {
				return nil, errors.New("invalid pacing configuration")
			}
		}
		if rate > 0 {
			out = append(out, ratelimit.Bucket{Key: s.key, RatePerMin: rate, Burst: 1})
		}
	}
	return out, nil
}
