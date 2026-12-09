//go:build rehearsal

package rehearsal

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

var (
	pgOnce sync.Once
	pg     *store.Postgres
	pgErr  error
)

// canonStore is the rehearsal Postgres as the store package reads it (read
// only here: Evaluate and the proofs; the purge in journey 5 is the one write,
// the same statement the worker's sweeper runs).
func (s *stack) canonStore(t *testing.T) *store.Postgres {
	t.Helper()
	dsn := env("REHEARSAL_DB", "")
	if dsn == "" {
		t.Skip("REHEARSAL_DB not set")
	}
	pgOnce.Do(func() { pg, pgErr = store.NewPostgres(context.Background(), dsn) })
	if pgErr != nil {
		t.Fatalf("rehearsal Postgres: %v", pgErr)
	}
	return pg
}

func (s *stack) storeApp(t *testing.T, id string) store.Application {
	t.Helper()
	var tenant string
	if err := s.db.QueryRow(`SELECT tenant FROM kyc_applications WHERE id=$1`, id).Scan(&tenant); err != nil {
		t.Fatalf("application %s: %v", id[:8], err)
	}
	a, err := s.canonStore(t).GetApplication(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// appByCNIC finds an application an earlier run of the same journey created
// (journey 5 across the restart).
func (s *stack) appByCNIC(t *testing.T, cnic string) string {
	t.Helper()
	var id string
	if err := s.db.QueryRow(`SELECT id FROM kyc_applications WHERE cnic=$1 ORDER BY created_at DESC LIMIT 1`, cnic).Scan(&id); err != nil {
		t.Fatalf("no application for ..%s: %v", cnic[9:], err)
	}
	return id
}

// canon is kycstate.Evaluate on the canonical state, as kyc-api and kyc-worker
// compute it (feed.Evaluate), with the API's registration signals.
func (s *stack) canon(t *testing.T, id string) (kycstate.Journey, kycstate.CDCTruth, store.ApplicationState) {
	t.Helper()
	j, truth, row, ok := s.canonOK(t, id)
	if !ok {
		t.Fatalf("no canonical state row for %s", id[:8])
	}
	return j, truth, row
}

// canonOK: as canon; ok is false while no worker read has made the row.
func (s *stack) canonOK(t *testing.T, id string) (kycstate.Journey, kycstate.CDCTruth, store.ApplicationState, bool) {
	t.Helper()
	a := s.storeApp(t, id)
	sig := kycstate.Signals{CDCAccountExists: a.CDCAccountExists(), Registered: a.CurrentPage == "signup:complete", RegistrationCodesSent: a.CurrentPage == "signup:awaiting_otp"}
	j, row, ok := feed.Evaluate(context.Background(), s.canonStore(t), a, sig, time.Now())
	return j, kycstate.ParseTruth(row.CDCTruth), row, ok
}

// parity: the partner API's own /journey answer next to Evaluate, compared as
// the shadow does (kycstate.Compare). It returns the unexplained differences.
func (s *stack) parity(t *testing.T, id, at string) (unexplained int, words string) {
	t.Helper()
	r := s.call(t, "GET", "/v1/kyc/applications/"+id+"/journey", nil)
	if r.Code != 200 {
		t.Fatalf("journey: %d %s", r.Code, r.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(r.Body, &out)
	l := kycstate.Legacy{Source: "journey", Next: str(out, "next"), Status: str(out, "status"), Submission: str(out, "submission")}
	if checks, ok := out["cdc_checks"].(map[string]any); ok {
		l.CDCChecks = map[string]string{}
		for _, k := range []string{"email", "mobile", "iban"} {
			l.CDCChecks[k], _ = checks[k].(string)
		}
	}
	if p, ok := out["cdc_profile"].(map[string]any); ok {
		l.CDCProfile = str(p, "state")
	}
	j, truth, _, ok := s.canonOK(t, id)
	if !ok {
		t.Logf("parity at %s: no canonical state row yet (no worker read of CDC), not compared", at)
		return 0, ""
	}
	agree, words, unknown := kycstate.Summary(kycstate.Compare(l, j, truth))
	t.Logf("parity at %s: agree=%v unexplained=%d stage=%s next=%s legacy_next=%s diffs=%s", at, agree, unknown, j.Stage, j.Next, l.Next, words)
	if unknown > 0 && strings.Contains(words, "registration_inputs") {
		t.Logf("FINDING F11 at %s: %s (known: Evaluate lacks the sign-up jobs' timing, closed before Gate 6, F14)", at, words)
	}
	return unknown, words
}

// verifyStep is the verification due: since Phase B1 (owner, 2026-11-30) next is the
// form on the registration and identity stages and the verification is the drawer's
// step (the header Verify panel); elsewhere it is next, as before.
func verifyStep(j kycstate.Journey) string {
	if (j.Stage == kycstate.StageRegistration || j.Stage == kycstate.StageIdentity) && j.Drawer.Step != "" {
		return j.Drawer.Step
	}
	return j.Next
}

func gate(j kycstate.Journey, key string) kycstate.Gate {
	for _, g := range j.Gates {
		if g.Key == key {
			return g
		}
	}
	return kycstate.Gate{}
}

func doc(j kycstate.Journey, kind string) kycstate.DocumentReq {
	for _, d := range j.Documents {
		if d.Kind == kind {
			return d
		}
	}
	return kycstate.DocumentReq{}
}

func action(j kycstate.Journey, key string) (kycstate.Action, bool) {
	for _, a := range j.Actions {
		if a.Key == key {
			return a, true
		}
	}
	return kycstate.Action{}, false
}

// proofs are kyc_document_proofs' active rows: kind -> slot status, sha, purged.
func (s *stack) proofs(t *testing.T, id string) map[string]store.DocumentProof {
	t.Helper()
	a := s.storeApp(t, id)
	ps, err := s.canonStore(t).ListDocumentProofs(context.Background(), a.Tenant, id, false)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.DocumentProof{}
	for _, p := range ps {
		out[p.Kind] = p
	}
	return out
}
