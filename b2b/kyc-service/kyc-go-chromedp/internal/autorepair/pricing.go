package autorepair

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/repair"
)

// Price is USD per million tokens, off-peak.
type Price struct {
	CacheHit, CacheMiss, Output float64
}

// DeepSeek list prices, off-peak, USD per 1M tokens. DeepSeek's own page could
// not be read on 2026-10-30; these are the most recent third-party figures
// after the August 2026 change (flash) and the post-promotion list (pro), so
// the cost shown is an estimate: check the DeepSeek invoice. Override with
// KYC_DEEPSEEK_PRICES="model=hit/miss/output;model=..." (owner's numbers).
var DeepSeekPrices = map[string]Price{
	"deepseek-flash":  {CacheHit: 0.003, CacheMiss: 0.15, Output: 0.60},
	"deepseek-v4-pro": {CacheHit: 0.0145, CacheMiss: 1.74, Output: 3.48},
}

// LoadDeepSeekPrices applies KYC_DEEPSEEK_PRICES.
func LoadDeepSeekPrices() error {
	raw := os.Getenv("KYC_DEEPSEEK_PRICES")
	if raw == "" {
		return nil
	}
	for _, entry := range strings.Split(raw, ";") {
		name, nums, ok := strings.Cut(strings.TrimSpace(entry), "=")
		parts := strings.Split(nums, "/")
		if !ok || len(parts) != 3 {
			return errors.New("KYC_DEEPSEEK_PRICES entries are model=hit/miss/output")
		}
		var p [3]float64
		for i, s := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil || v < 0 {
				return errors.New("KYC_DEEPSEEK_PRICES has a bad number")
			}
			p[i] = v
		}
		DeepSeekPrices[strings.TrimSpace(name)] = Price{CacheHit: p[0], CacheMiss: p[1], Output: p[2]}
	}
	return nil
}

// DeepSeekPeak: peak rates are double. Peak is 01:00-04:00 and 06:00-10:00 UTC,
// Monday to Friday (owner, 2026-10-30). Chinese public holidays are off-peak
// but are not listed here, so they count as peak (the estimate errs high).
func DeepSeekPeak(t time.Time) bool {
	u := t.UTC()
	if u.Weekday() == time.Saturday || u.Weekday() == time.Sunday {
		return false
	}
	h := u.Hour()
	return h >= 1 && h < 4 || h >= 6 && h < 10
}

// NextOffPeak is the first off-peak moment at or after t.
func NextOffPeak(t time.Time) time.Time {
	u := t.UTC()
	for i := 0; i < 24*4 && DeepSeekPeak(u); i++ {
		u = u.Truncate(15 * time.Minute).Add(15 * time.Minute)
	}
	return u
}

// Cost estimates one request in USD. Gemini (free tier, billing disabled) and
// OpenRouter free models cost nothing.
func Cost(provider, model string, u repair.Usage, at time.Time) float64 {
	if provider != "deepseek" {
		return 0
	}
	p, ok := DeepSeekPrices[model]
	if !ok {
		p = DeepSeekPrices["deepseek-v4-pro"] // the dearer one when unknown
	}
	hit, miss := u.CacheHitTokens, u.CacheMissTokens
	if hit+miss == 0 {
		miss = u.InputTokens
	}
	usd := (float64(hit)*p.CacheHit + float64(miss)*p.CacheMiss + float64(u.OutputTokens)*p.Output) / 1e6
	if DeepSeekPeak(at) {
		usd *= 2
	}
	return usd
}
