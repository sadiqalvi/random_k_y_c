package api

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Shadow parity (KYC overhaul 2.4). After journeyFor has built its answer
// (journey_parity.go), kycstate.Evaluate is run on the canonical state and one line is
// logged with every field where the two differ. (safeJourney fed it too until Step 2b,
// 2026-12-08: it is Evaluate's own projection now, so there is nothing to compare.) The answer is only read, never changed:
// the partner and the hosted page get exactly what they got before. The API reads
// the state; it never writes it (only kyc-worker writes cdc_truth).
// KYC_STATE_PARITY=off stops it.

func stateParityOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_STATE_PARITY")), "off")
}

// The signals Evaluate reads are built by feed.Signals from the database, the same
// way in kyc-worker (F14, closed at Gate 5). Until then the API added its own here
// (the email code, the sign-in path, a kept sign-in) and the worker had none.
// WithCredentialVault hands feed the same retained-sign-in reader (feed.SetSources).

// legacyView reads the old paths' answer (safeJourney's out and safeApp's view).
func legacyView(source string, out, view map[string]any) kycstate.Legacy {
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	l := kycstate.Legacy{Source: source, Next: str(out, "next"), Status: str(out, "status"), StageKey: str(view, "stage_key"), Submission: str(out, "submission")}
	if checks, ok := out["cdc_checks"].(map[string]string); ok {
		l.CDCChecks = map[string]string{"email": checks["email"], "mobile": checks["mobile"], "iban": checks["iban"]}
	}
	if p, ok := out["cdc_profile"].(map[string]any); ok {
		l.CDCProfile = str(p, "state")
	}
	return l
}

// parityResult is one comparison, not logged yet.
type parityResult struct {
	diffs   []kycstate.Diff
	agree   bool
	words   string
	unknown int
	stage   string
	version int64
	ok      bool
}

func (c parityResult) log(app, source string) {
	log.Printf("[state] parity application=%s source=%s agree=%v unexplained=%d stage=%s state_version=%d diffs=%s", app, source, c.agree, c.unknown, c.stage, c.version, c.words)
}

func (s *Server) compareParity(ctx context.Context, a store.Application, source string, out, view map[string]any) parityResult {
	l := legacyView(source, out, view)
	j, row, ok := feed.Evaluate(ctx, s.st, a, kycstate.Signals{}, time.Now())
	if !ok {
		return parityResult{}
	}
	diffs := kycstate.Compare(l, j, kycstate.ParseTruth(row.CDCTruth))
	agree, words, unknown := kycstate.Summary(diffs)
	return parityResult{diffs: diffs, agree: agree, words: words, unknown: unknown, stage: j.Stage, version: int64(row.StateVersion), ok: true}
}
