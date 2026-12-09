// Command cdc-walk runs only the read-only CDC observer, never worker lanes.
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
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

type identity struct {
	CNIC     string `json:"cnic"`
	Password string `json:"password"`
}
type fixture struct {
	IDs []identity `json:"test_ids"`
}

// prepareFixture is explicitly for a source whose password-bearing entries the
// operator has identified as registered. It never registers or checks an ID.
func prepareFixture(source, target string) (int, error) {
	raw, err := os.ReadFile(source)
	if err != nil {
		return 0, errors.New("source fixture unavailable")
	}
	var input fixture
	if json.Unmarshal(raw, &input) != nil {
		return 0, errors.New("invalid source fixture")
	}
	output := fixture{}
	seen := map[string]bool{}
	for _, id := range input.IDs {
		if id.Password == "" {
			continue
		}
		id.CNIC = cgp.Digits(id.CNIC)
		if len(id.CNIC) != 13 || seen[id.CNIC] {
			return 0, errors.New("invalid registered identity")
		}
		seen[id.CNIC] = true
		output.IDs = append(output.IDs, id)
	}
	if len(output.IDs) < 1 || len(output.IDs) > 5 {
		return 0, errors.New("expected one to five registered identities")
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, errors.New("target fixture exists or is unavailable")
	}
	err = json.NewEncoder(f).Encode(output)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(target)
		return 0, errors.New("fixture write failed")
	}
	return len(output.IDs), nil
}

func main() {
	if code := run(); code != "" {
		fail(code)
	}
}
func run() string {
	ids := flag.String("ids", os.Getenv("TEST_IDS_FILE"), "ignored registered-account fixture")
	source := flag.String("prepare-from", "", "create fixture from known registered entries with passwords; never overwrite")
	prepareOnly := flag.Bool("prepare-only", false, "create fixture without contacting CDC")
	importFrom := flag.String("import", "", "seal a test-account file (or - for stdin) into the database for the admin dashboard and the walk; never contacts CDC")
	probeMobile := flag.String("probe-mobile", "", "TENANT/APPLICATION: sign in to that application with its stored credential, read only, and print page 50.3's structure (items with values masked, buttons, Dynamic Actions); nothing is filled or sent")
	probeChange := flag.Bool("probe-change", false, "with -probe-mobile: also set the number box to the number CDC shows and let CDC's own change handler run (its server check and page reload), as a person typing does; records CDC's answers; presses no button")
	mobileTest := flag.String("mobile-test", "", "with -probe-mobile: run the worker's mobile step once on that application: send (submit the number, then Generate OTP; CDC sends one SMS) or verify (the code is read from stdin, never an argument)")
	walkOnly := flag.String("walk-only", "", "the read-only walk for one test account (by label), without the public pages and sign-up")
	page50 := flag.String("page50-check", "", "sign in to one test account (by label) read-only and print whether page 50 shows its email and mobile verified and drawn (yes/no, never the values); only this, no walk")
	flag.Parse()
	// Existing browser diagnostics may contain session URLs. This command emits
	// only fixed error codes and counts, even when the portal returns an error.
	log.SetOutput(io.Discard)
	if *source != "" {
		n, err := prepareFixture(*source, *ids)
		if err != nil {
			return "fixture_prepare_failed"
		}
		fmt.Printf("registered_accounts=%d\n", n)
	}
	if *prepareOnly {
		return ""
	}
	// The owner's test accounts kept in the database (admin dashboard) are
	// sealed with the vault key; without it only -ids is walked.
	var sealer store.DocumentSealer
	if key := os.Getenv("KYC_VAULT_KEY"); key != "" {
		kms, err := vault.NewLocalKMS(key)
		if err != nil {
			return "vault_key_invalid"
		}
		sealer = vault.NewBlobSealer(kms)
	}
	if os.Getenv("DATABASE_URL") == "" || (*ids == "" && sealer == nil) {
		return "configuration_missing"
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	// F28: an operator tool runs no migrations (they deadlocked the live worker); kyc-api migrates.
	st, err := store.OpenPostgres(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return "storage_unavailable"
	}
	defer st.Close()
	if *importFrom != "" {
		if sealer == nil {
			return "vault_key_missing"
		}
		added, updated, err := importAccounts(ctx, st, sealer, *importFrom)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return "import_failed"
		}
		fmt.Printf("test_accounts_added=%d updated=%d\n", added, updated)
		return ""
	}
	pool := browser.NewPool(1, browser.Config{Headless: true, UserAgent: os.Getenv("CGP_UA")})
	defer pool.Close()
	var limiter ratelimit.Limiter = ratelimit.NewMemory()
	if address := os.Getenv("REDIS_URL"); address != "" {
		limiter, err = ratelimit.NewRedisFromURL(address, "kyc:rl:")
		if err != nil {
			return "pacing_unavailable"
		}
	}
	defer limiter.Close()
	account, egress := os.Getenv("CGP_ACCESS_ACCOUNT"), os.Getenv("KYC_EGRESS_ID")
	if account == "" {
		account = "default"
	}
	if egress == "" {
		egress, _ = os.Hostname()
	}
	// Same shared worker keys, with a conservative burst of one: this one-shot
	// inspection needs no parallelism or burst traffic against the real portal.
	buckets, err := walkBuckets(account, egress)
	if err != nil {
		return "pacing_configuration_invalid"
	}
	pace := steps.LimiterPacer(limiter, buckets)
	if to := os.Getenv("KYC_REPAIR_OWNER_EMAIL"); to != "" {
		steps.SetOwnerAlert(autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: to}.Notify)
	}
	endpoints, err := cgp.EndpointsFromEnv(os.Getenv) // the worker's own rule (ERRATA E20)
	if err != nil {
		log.Fatalf("cdc address: %v", err)
	}
	rc := steps.RuntimeConfig{Store: st, Pool: pool, Endpoints: endpoints, Pace: pace, TestAccountSealer: sealer}
	if *probeMobile != "" {
		// Owner, 2026-11-13: the root cause of "Mobile Number Belongs To must be
		// selected" before any further fix. Read only (steps.ProbeMobileStep).
		parts := strings.SplitN(*probeMobile, "/", 2)
		if len(parts) != 2 || os.Getenv("KYC_VAULT_KEY") == "" {
			return "probe_mobile_arguments"
		}
		kms, err := vault.NewLocalKMS(os.Getenv("KYC_VAULT_KEY"))
		if err != nil {
			return "vault_key_invalid"
		}
		var ss vault.SecretStore = st.VaultStore()
		v := vault.New(kms, ss, 30*time.Minute)
		if rs, ok := ss.(vault.RetainedStore); ok {
			v.Retained = rs
		}
		if *mobileTest != "" {
			otp := ""
			if *mobileTest == "send-verify" {
				otp = os.Getenv("MOBILE_TEST_CODE_FILE")
			}
			if *mobileTest == "verify" {
				b, _ := io.ReadAll(io.LimitReader(os.Stdin, 32))
				otp = strings.TrimSpace(string(b))
			}
			out, err := steps.MobileStepTest(ctx, rc, v, parts[0], parts[1], *mobileTest, otp)
			if err != nil {
				fmt.Fprintln(os.Stderr, err.Error())
				return "mobile_test_failed"
			}
			fmt.Println(regexp.MustCompile(`d{4,}`).ReplaceAllString(out, "#"))
			return ""
		}
		probe := steps.ProbeMobileStep
		if *probeChange {
			probe = steps.ProbeMobileChange
		}
		// PROBE_HUB=1: the document hub's "Submit Asset Class" (or PROBE_HUB_LABEL, e.g.
		// "Submit Update" on a Discrepant profile, owner 2026-12-09) instead, read only
		// (known-issues #453, owner's permission for 10bcfca1, 2026-11-22).
		if os.Getenv("PROBE_HUB") == "1" {
			probe = steps.ProbeHub
		}
		out, err := probe(ctx, rc, v, parts[0], parts[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return "probe_mobile_failed"
		}
		fmt.Println(out)
		return ""
	}
	if *page50 != "" {
		// Owner, 2026-11-13: whether page 50 shows an existing account's registered
		// email and mobile, for the contact of record. Booleans only.
		c, err := steps.CheckPage50Contact(ctx, rc, *page50)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return "page50_check_failed"
		}
		fmt.Printf("account=%s email_verified=%v email_shown=%v mobile_verified=%v mobile_shown=%v\n", *page50, c.EmailVerified, c.EmailShown, c.MobileVerified, c.MobileShown)
		return ""
	}
	var reports []steps.WalkReport
	if *walkOnly != "" {
		reports, err = steps.ReadOnlyCDCWalkFor(ctx, rc, *walkOnly)
	} else {
		reports, err = steps.ReadOnlyCDCWalkReport(ctx, rc, *ids)
	}
	// Labels and fixed codes only (no CNIC, password or session).
	for _, r := range reports {
		fmt.Printf("account=%s submitted=%v hub_forward=%s landed=%s refused=%q page62_refused=%q submitted_after=%v\n", r.Label, r.SubmittedBefore, r.Forward, r.Landed, r.Refused, r.OpenedRefused, r.SubmittedAfter)
	}
	if err != nil {
		return "readonly_walk_failed"
	}
	fmt.Println("readonly_walk_completed")
	return ""
}

// importAccounts seals a test-account file into the database (owner,
// 2026-10-31: the CNICs and passwords go to the server, and the admin
// dashboard lists them). The file is the walk's format, {"test_ids": [{cnic,
// password, label, stage, purpose}]}; "-" reads it from stdin so it never has
// to be written on the server. An account already there is updated. Accounts
// beyond the five the walk uses are saved paused.
func importAccounts(ctx context.Context, st *store.Postgres, sealer store.DocumentSealer, from string) (added, updated int, err error) {
	var raw []byte
	if from == "-" {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	} else {
		raw, err = os.ReadFile(from)
	}
	if err != nil {
		return 0, 0, errors.New("test-account file unavailable")
	}
	var input struct {
		IDs []struct {
			CNIC     string `json:"cnic"`
			Password string `json:"password"`
			Label    string `json:"label"`
			Stage    string `json:"stage"`
			Purpose  string `json:"purpose"`
			Email    string `json:"email"`
			Mobile   string `json:"mobile"`
		} `json:"test_ids"`
	}
	if json.Unmarshal(raw, &input) != nil || len(input.IDs) == 0 {
		return 0, 0, errors.New("invalid test-account file")
	}
	existing, err := st.CDCTestAccounts(ctx)
	if err != nil {
		return 0, 0, errors.New("test accounts unavailable")
	}
	known := map[string]bool{}
	for _, a := range existing {
		known[a.Fingerprint] = len(a.Sealed) > 0
	}
	for i, id := range input.IDs {
		stage := id.Stage
		if !store.ValidStage(stage) || stage == store.StageUnknown {
			return added, updated, fmt.Errorf("entry %d: stage missing or unknown", i+1)
		}
		if id.Password == "" && stage != store.StageFresh {
			return added, updated, fmt.Errorf("entry %d: password missing", i+1)
		}
		label := strings.ToLower(strings.TrimSpace(id.Label))
		if label == "" {
			label = fmt.Sprintf("test-id-%d", i+1)
		}
		fp, sealed, err := store.SealFreshTestAccount(ctx, sealer, id.CNIC, id.Password, id.Email, id.Mobile)
		if err != nil {
			return added, updated, fmt.Errorf("entry %d: %v", i+1, err)
		}
		a := store.CDCTestAccount{Fingerprint: fp, Label: label, Stage: stage, Purpose: strings.TrimSpace(id.Purpose), AddedBy: "import", Sealed: sealed, Active: true}
		if err := st.SaveCDCTestAccount(ctx, a); errors.Is(err, store.ErrTooManyTestAccounts) {
			a.Active = false
			err = st.SaveCDCTestAccount(ctx, a)
			if err != nil {
				return added, updated, fmt.Errorf("entry %d: not saved", i+1)
			}
		} else if err != nil {
			return added, updated, fmt.Errorf("entry %d: not saved", i+1)
		}
		if _, ok := known[fp]; ok {
			updated++
		} else {
			added++
		}
		known[fp] = true
	}
	return added, updated, nil
}

func walkBuckets(account, egress string) ([]ratelimit.Bucket, error) {
	var buckets []ratelimit.Bucket
	for _, setting := range []struct {
		env, key string
		fallback int
	}{
		{"CGP_MAX_PER_MINUTE", "acct:" + account, 20},
		{"CGP_IP_MAX_PER_MINUTE", "ip:" + egress, 20},
		{"CGP_GLOBAL_MAX_PER_MINUTE", "global", 0},
	} {
		rate := setting.fallback
		if raw := os.Getenv(setting.env); raw != "" {
			var err error
			rate, err = strconv.Atoi(raw)
			if err != nil {
				return nil, errors.New("invalid pacing configuration")
			}
		}
		if rate > 0 {
			buckets = append(buckets, ratelimit.Bucket{Key: setting.key, RatePerMin: rate, Burst: 1})
		}
	}
	return buckets, nil
}
func fail(code string) { fmt.Fprintln(os.Stderr, code); os.Exit(1) }
