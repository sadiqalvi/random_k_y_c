package api

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The canonical safeJourney (overhaul 5.4): Evaluate's routing projected onto the
// keys and words partners read. (KYC_CANONICAL_JOURNEY=off, the instant fallback to
// the legacy routing, was removed in Step 2b.)
func TestCanonicalSafeJourney(t *testing.T) {
	ctx := context.Background()
	newApp := func(t *testing.T, mode string, truth *kycstate.CDCTruth) (*Server, *store.Memory, store.Application) {
		st := store.NewMemory()
		s := New(st, stubAuth{})
		a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208", AccountType: "ASN", OnboardingMode: mode})
		if truth != nil {
			asWorker(t, st, a, *truth)
		}
		a, _ = st.GetApplication(ctx, "t1", a.ID)
		return s, st, a
	}
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }

	t.Run("F21: a plain application is never sent to the email code", func(t *testing.T) {
		s, _, a := newApp(t, store.ModePlain, nil)
		if out := s.safeJourney(ctx, a); str(out, "next") != "register" {
			t.Fatalf("plain: %v", out["next"])
		}
		s, _, a = newApp(t, store.ModeSealed, nil)
		if out := s.safeJourney(ctx, a); str(out, "next") != "email_code" {
			t.Fatalf("sealed: %v", out["next"])
		}
		s, _, a = newApp(t, "", nil) // before 0028: Gate 5's rule
		if out := s.safeJourney(ctx, a); str(out, "next") != "email_code" {
			t.Fatalf("not recorded: %v", out["next"])
		}
	})
	t.Run("IBAN not verified: unconfirmed, and on to the form", func(t *testing.T) {
		tr := verifiedTruth()
		tr.Page50.IBAN, tr.Page50.IBANFlag = kycstate.GatePending, "N"
		tr.ReadAt = map[string]time.Time{kycstate.SourcePage50: nowUTC()}
		s, _, a := newApp(t, store.ModeSealed, &tr)
		out := s.safeJourney(ctx, a)
		checks, _ := out["cdc_checks"].(map[string]string)
		if str(out, "next") != "personal" || checks["iban"] != "unconfirmed" || checks["email"] != "verified" || checks["liveness"] != "not_required" {
			t.Fatalf("next %v checks %v", out["next"], checks)
		}
	})
	t.Run("submission running, then failed", func(t *testing.T) {
		tr := verifiedTruth()
		s, st, a := newApp(t, store.ModeSealed, &tr)
		j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: a.ID, Step: "submission"})
		if out := s.safeJourney(ctx, a); str(out, "next") != "submitting" || str(out, "action") != "wait" {
			t.Fatalf("running: %v %v", out["next"], out["action"])
		}
		c, _ := st.ClaimJob(ctx, "w")
		_ = c
		_ = st.FailJob(ctx, j.ID, "cdc down", true, 0)
		if out := s.safeJourney(ctx, a); str(out, "next") != "review" || str(out, "submission") != "failed" {
			t.Fatalf("failed: %v %v", out["next"], out["submission"])
		}
	})
	t.Run("account opened: review", func(t *testing.T) {
		tr := kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileOpened, ReadAt: map[string]time.Time{kycstate.SourceHome: nowUTC()}}
		s, _, a := newApp(t, store.ModeSealed, &tr)
		if out := s.safeJourney(ctx, a); str(out, "next") != "review" {
			t.Fatalf("opened: %v", out["next"])
		}
	})
	t.Run("Normal at the liveness check", func(t *testing.T) {
		yes := true
		tr := kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Normal,
			Page50: kycstate.Page50{Step1: kycstate.GateVerified, DateLocked: &yes, Liveness: kycstate.GateInProgress}, ReadAt: map[string]time.Time{kycstate.SourcePage50: nowUTC()}}
		s, _, a := newApp(t, store.ModeSealed, &tr)
		out := s.safeJourney(ctx, a)
		checks, _ := out["cdc_checks"].(map[string]string)
		if str(out, "next") != "biometric" || checks["liveness"] != "needed" {
			t.Fatalf("next %v checks %v", out["next"], checks)
		}
	})
	// The switch back to the legacy routing (KYC_CANONICAL_JOURNEY=off) was removed in
	// Step 2b (2026-12-08): setting it changes nothing, and the keys stay the ones
	// partners always read.
	t.Run("the keys partners read, and the removed switch", func(t *testing.T) {
		tr := verifiedTruth()
		tr.ReadAt = map[string]time.Time{kycstate.SourcePage50: nowUTC()}
		s, _, a := newApp(t, store.ModeSealed, &tr)
		on := s.safeJourney(ctx, a)
		t.Setenv("KYC_CANONICAL_JOURNEY", "off")
		off := s.safeJourney(ctx, a)
		x, _ := json.Marshal(off)
		y, _ := json.Marshal(on)
		if string(x) != string(y) {
			t.Fatalf("KYC_CANONICAL_JOURNEY=off still changes the answer:\n%s\n%s", y, x)
		}
		keys := func(m map[string]any) []string {
			var out []string
			for k := range m {
				out = append(out, k)
			}
			sort.Strings(out)
			return out
		}
		allowed := map[string]bool{"canonical": true}
		for _, k := range []string{"application_id", "next", "action", "steps", "status", "email_verified", "contact_of_record", "detail", "submission", "cdc_checks", "cdc_profile"} {
			allowed[k] = true
		}
		for _, k := range keys(on) {
			if !allowed[k] {
				t.Errorf("a key partners never had: %s", k)
			}
		}
		for _, k := range []string{"application_id", "next", "action", "steps", "status", "email_verified", "contact_of_record"} {
			if _, ok := on[k]; !ok {
				t.Errorf("the answer lacks the key %s that partners always had", k)
			}
		}
	})
}
