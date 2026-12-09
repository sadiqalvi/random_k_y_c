package steps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"strings"
	"testing"
)

type consentFixture string

func (f consentFixture) ReadConsentText(context.Context, string, string) (string, error) {
	return string(f), nil
}
func TestConsentVersionChangesStopWrites(t *testing.T) {
	text := "CDC agreement displayed for deliberate applicant acceptance."
	hash := sha256.Sum256([]byte("86:" + text))
	v := hex.EncodeToString(hash[:])
	ctx := context.Background()
	if e := verifyConsentVersion(ctx, consentFixture(text), "", "86", v); e != nil {
		t.Fatal(e)
	}
	if e := verifyConsentVersion(ctx, consentFixture(text+" Changed"), "", "86", v); e == nil {
		t.Fatal("changed consent accepted")
	}
	if e := verifyConsentVersion(ctx, consentFixture("short"), "", "86", v); e == nil {
		t.Fatal("unread consent accepted")
	}
	var p brokerTagPayload
	json.Unmarshal([]byte(`{"password":"synthetic","consent_version":"version","answers":{}}`), &p)
	if p.ConsentVersion != "version" {
		t.Fatal("custom decoder dropped consent fence")
	}
}
func TestSubmissionHostedStagesDoNotInventAcceptance(t *testing.T) {
	for _, stage := range []string{"prepare_only", "profile_only"} {
		t.Run(stage, func(t *testing.T) {
			st := newIDStore(t)
			completeDraft(t, st)
			cdc := newFakeCDC("67", "69", "70", "73")
			body := map[string]any{"password": "pw", stage: true}
			if stage == "profile_only" {
				body["declaration_accepted"] = true
			}
			raw, _ := json.Marshal(body)
			j, e := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: raw})
			if e != nil {
				t.Fatal(e)
			}
			prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}
			if e = Submission(prov, st, cdc.handlers())(context.Background(), j); e != nil {
				t.Fatal(e)
			}
			calls := cdc.callOrder()
			if strings.Contains(calls, "broker_tag") {
				t.Fatal("broker tagged without later consent")
			}
			if stage == "prepare_only" && strings.Contains(calls, "declaration") {
				t.Fatal("declaration submitted without acceptance")
			}
			if stage == "profile_only" && !cdc.submitted {
				t.Fatal("profile was not submitted")
			}
			got, _ := st.GetJob(context.Background(), "t1", "app1", j.ID)
			if !strings.Contains(got.Result, "consent") {
				t.Fatal("next consent step absent")
			}
		})
	}
}

func TestHostedDownstreamSchemaTargets(t *testing.T) {
	for _, tc := range []struct{ page, step, path string }{{"54", "1", cgp.ProfessionPage}, {"54", "3", cgp.ProfessionPage}, {"54", "4", cgp.ProfessionPage}, {"55", "1", cgp.FatcaPage}, {"55", "2", cgp.FatcaPage}} {
		_, _, _, url := resolveSchemaTarget(schemaPayload{Page: tc.page, Step: tc.step}, "synthetic", "instance")
		if !strings.HasPrefix(url, tc.path) || !strings.Contains(url, "p"+tc.page+"_current_step="+tc.step) {
			t.Fatal("missing explicit downstream schema target")
		}
	}
}
