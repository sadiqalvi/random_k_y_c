package autorepair

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/pypsx/kyc-go-chromedp/internal/repair"
)

// ModelFromEnv picks the repair agent's one free model. It follows the drill's
// keys and free-only rules (AI_AGENT_OPERATIONS.md); a second provider is not an
// automatic fallback, and a 429 waits for the next day.
func ModelFromEnv(provider string) (repair.Client, error) {
	if provider == "" {
		provider = os.Getenv("KYC_REPAIR_PROVIDER")
	}
	if provider == "" {
		provider = "gemini"
	}
	c := repair.Client{Provider: provider, GeminiFreeTierConfirmed: os.Getenv("KYC_GEMINI_FREE_TIER_CONFIRMED") == "true"}
	switch provider {
	case "gemini":
		c.Key, c.Model = os.Getenv("KYC_GEMINI_API_KEY"), "gemini-3.5-flash-lite"
	case "openrouter":
		c.Key, c.Model = os.Getenv("KYC_OPENROUTER_API_KEY"), "openrouter/free"
	case "deepseek":
		// Paid (owner, 2026-10-30). Normally the escalation agent, not the first.
		c.Key, c.Model = os.Getenv("KYC_DEEPSEEK_API_KEY"), "deepseek-flash"
		c.DeepSeekPaidApproved = os.Getenv("KYC_DEEPSEEK_PAID_APPROVED") == "true"
		if m := os.Getenv("KYC_DEEPSEEK_MODEL"); m != "" {
			c.Model = m
		}
		c.DeepSeekThinking = os.Getenv("KYC_DEEPSEEK_THINKING")
		switch c.DeepSeekThinking {
		case "", "off", "low", "high":
		default:
			return c, errors.New("KYC_DEEPSEEK_THINKING must be off, low or high")
		}
		if c.Key == "" {
			return c, errors.New("KYC_DEEPSEEK_API_KEY is not set")
		}
		return c, c.CheckFreeOnly()
	default:
		return c, errors.New("KYC_REPAIR_PROVIDER must be gemini, openrouter or deepseek")
	}
	if m := os.Getenv("KYC_REPAIR_MODEL"); m != "" {
		c.Model = m
	}
	if c.Key == "" {
		return c, errors.New("the repair provider's API key is not set")
	}
	return c, c.CheckFreeOnly()
}

// RunnerFromEnv builds everything but the live reader, which needs the
// worker's browser pool (steps.ProofReader).
func RunnerFromEnv(st Store) (*Runner, error) {
	model, err := ModelFromEnv("")
	if err != nil {
		return nil, err
	}
	// Gemini: the owner's figure, about 250 a day (2026-10-27). OpenRouter: this
	// key is a free-tier key, 50 free-model requests a day (read 2026-10-29),
	// shared with the drill's five.
	daily := 200
	if model.Provider == "openrouter" {
		daily = 40
	}
	r := &Runner{Store: st, Model: model, DailyRequests: daily}
	if v := os.Getenv("KYC_REPAIR_DAILY_REQUESTS"); v != "" {
		n, err := strconv.Atoi(v)
		// Owner's figure is about 250 a day per provider (2026-10-27); keep a
		// reserve for the drill and anything else sharing the key.
		if err != nil || n < 1 || n > 240 {
			return nil, errors.New("KYC_REPAIR_DAILY_REQUESTS must be 1 to 240")
		}
		r.DailyRequests = n
	}
	// F29 caps (budget.go); unset keeps 6, 2 and 10.
	for _, c := range []struct {
		name string
		max  int
		dst  *int
	}{{"KYC_REPAIR_PER_REPAIR_DAILY", 50, &r.RepairDailyRequests}, {"KYC_DEEPSEEK_PER_REPAIR_DAILY", 20, &r.DeepSeekPerRepair}, {"KYC_DEEPSEEK_DAILY_REQUESTS", 240, &r.DeepSeekDailyRequests}} {
		if v := os.Getenv(c.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > c.max {
				return nil, fmt.Errorf("%s must be 1 to %d", c.name, c.max)
			}
			*c.dst = n
		}
	}
	pr, err := PRWriterFromEnv()
	if err != nil {
		return nil, err
	}
	r.PR = pr
	if to := os.Getenv("KYC_REPAIR_OWNER_EMAIL"); to != "" {
		r.Notify = Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: to}
	}
	// DeepSeek: the escalation agent, paid, used only when Gemini cannot settle
	// a case (owner, 2026-10-30). Off without its key or the owner's approval.
	if os.Getenv("KYC_DEEPSEEK_API_KEY") != "" && model.Provider != "deepseek" {
		esc, err := ModelFromEnv("deepseek")
		if err != nil {
			return nil, err
		}
		if err := LoadDeepSeekPrices(); err != nil {
			return nil, err
		}
		r.Escalation = &esc
		// Owner, 2026-11-06: major changes go to DeepSeek first. "gemini" keeps
		// Gemini first for everything, as it was from 2026-10-30.
		switch os.Getenv("KYC_REPAIR_MAJOR_AGENT") {
		case "", "deepseek":
			r.MajorFirst = true
			r.MajorThinking = "high"
			switch v := os.Getenv("KYC_DEEPSEEK_MAJOR_THINKING"); v {
			case "":
			case "off", "low", "high":
				r.MajorThinking = v
			default:
				return nil, errors.New("KYC_DEEPSEEK_MAJOR_THINKING must be off, low or high")
			}
		case "gemini":
		default:
			return nil, errors.New("KYC_REPAIR_MAJOR_AGENT must be deepseek or gemini")
		}
		r.DeepSeekDailyUSD = 0.50
		if v := os.Getenv("KYC_DEEPSEEK_DAILY_USD"); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 || f > 20 {
				return nil, errors.New("KYC_DEEPSEEK_DAILY_USD must be 0 to 20")
			}
			r.DeepSeekDailyUSD = f
		}
		r.DeepSeekPeak = os.Getenv("KYC_DEEPSEEK_PEAK")
		switch r.DeepSeekPeak {
		case "", "blocking", "never", "always":
		default:
			return nil, errors.New("KYC_DEEPSEEK_PEAK must be blocking, never or always")
		}
	}
	if os.Getenv("KYC_REPAIR_WRITE_PROOF") == "true" {
		// Stage 3 writes to CDC on a test account. No implementation ships yet;
		// changes that need it are held for the owner (AUTONOMOUS_REPAIR_PLAN 3.6).
		return nil, errors.New("KYC_REPAIR_WRITE_PROOF is not available yet; leave it unset")
	}
	return r, nil
}

// PRWriterFromEnv is where agent records go: in the code on the server (owner,
// 2026-10-30: the server's code is saved to GitHub daily by the owner's own
// job), else a pull request; nil when neither is set. The repair agent and the
// nightly page audit (steps/cdc_page_audit.go) share it.
func PRWriterFromEnv() (PRWriter, error) {
	if dir := os.Getenv("KYC_REPAIR_RECORDS_DIR"); dir != "" {
		d := Disk{Root: dir}
		if err := d.check(); err != nil {
			return nil, errors.New("KYC_REPAIR_RECORDS_DIR: " + err.Error())
		}
		return d, nil
	}
	if token := os.Getenv("KYC_REPAIR_GITHUB_TOKEN"); token != "" {
		repo := os.Getenv("KYC_REPAIR_GITHUB_REPO")
		if repo == "" {
			repo = "pypsx/pypsx-cleaned"
		}
		return GitHub{Token: token, Repo: repo}, nil
	}
	return nil, nil
}
