package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Page 50 flags pyPSX itself is about to move on a test account (owner,
// 2026-11-24; kyc-nightly-runs.md gap 4). The walk changes nothing, so a flag that
// differs from the night before was taken for a CDC rule change (flag_changed).
// Since 2026-11-23 that is no longer so: the response checks send IBANs and the
// admin's code runs verify channels. Each writes its mark before it sends.
//
// Kept in kyc_managed_state, so no migration: {fingerprint: {flag: expires}}.

// ExpectedFlagTTL covers the next 04:00 walk and not the one after it: a flag that
// moves again a day later is CDC's doing.
const ExpectedFlagTTL = 36 * time.Hour

const expectedFlagsKey = "cdc:expected-flags"

// The flags of cgp.IdentityFlags.
var identityFlagNames = map[string]bool{"email": true, "mobile": true, "biometric": true, "iban": true}

type expectedFlags map[string]map[string]time.Time

func (e expectedFlags) prune(now time.Time) {
	for fp, flags := range e {
		for flag, until := range flags {
			if !now.Before(until) {
				delete(flags, flag)
			}
		}
		if len(flags) == 0 {
			delete(e, fp)
		}
	}
}

// ExpectCDCFlags marks flags that pyPSX is about to move on this test account.
func ExpectCDCFlags(ctx context.Context, repo ManagedRepository, fingerprint string, now time.Time, flags ...string) error {
	if fingerprint == "" {
		return errors.New("expected CDC flags need a test account")
	}
	for _, f := range flags {
		if !identityFlagNames[f] {
			return errors.New("unknown CDC flag")
		}
	}
	return repo.ManagedUpdate(ctx, expectedFlagsKey, func(raw *json.RawMessage) error {
		e := expectedFlags{}
		if err := json.Unmarshal(*raw, &e); err != nil {
			return errors.New("invalid expected CDC flags")
		}
		e.prune(now)
		if e[fingerprint] == nil {
			e[fingerprint] = map[string]time.Time{}
		}
		for _, f := range flags {
			e[fingerprint][f] = now.Add(ExpectedFlagTTL).UTC()
		}
		b, _ := json.Marshal(e)
		*raw = b
		return nil
	})
}

// ExpectedCDCFlags are the flags marked for this account and not expired.
func ExpectedCDCFlags(ctx context.Context, repo ManagedRepository, fingerprint string, now time.Time) ([]string, error) {
	var out []string
	err := repo.ManagedUpdate(ctx, expectedFlagsKey, func(raw *json.RawMessage) error {
		e := expectedFlags{}
		if err := json.Unmarshal(*raw, &e); err != nil {
			return errors.New("invalid expected CDC flags")
		}
		for flag, until := range e[fingerprint] {
			if now.Before(until) {
				out = append(out, flag)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// unexpectedFlags drops the changes of flags pyPSX expected to move.
func unexpectedFlags(changes []cdcmap.Change, expected []string) []cdcmap.Change {
	var out []cdcmap.Change
	for _, c := range changes {
		known := false
		for _, flag := range expected {
			known = known || flag == c.Control
		}
		if !known {
			out = append(out, c)
		}
	}
	return out
}
