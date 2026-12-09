package cgp

import (
	"context"
	"testing"
)

// Supplement the independent CDC_PROTECTED contract with map-driven coverage.
// A map change must still satisfy that separate, live-observed contract.
func TestIdentityMapContracts(t *testing.T) {
	ctx := context.Background()
	c := IdentityContext{CNIC: "4210100000011", Instance: "1", CurrentStep: StepEmail}
	calls := map[string]func(IdentityFlow){
		"Save_as_Draft":     func(f IdentityFlow) { _, _ = SaveDraft(ctx, f.S, c.URL(), "50", "", nil) },
		"next":              func(f IdentityFlow) { _, _ = f.ProceedStep1(ctx, c, "23/10/2020") },
		"send_email":        func(f IdentityFlow) { _, _ = f.SendEmailOTP(ctx, c, "person@example.test") },
		"verify_email":      func(f IdentityFlow) { _, _ = f.VerifyEmailOTP(ctx, c, "111111") },
		"send_mobile":       func(f IdentityFlow) { _, _ = f.SendSMSOTP(ctx, c, "03001234567", OwnerSelf, "", "", false) },
		"verify_mobile":     func(f IdentityFlow) { _, _ = f.VerifySMSOTP(ctx, c, "03001234567", "222222", OwnerSelf, "", "", false) },
		"verify_iban":       func(f IdentityFlow) { _, _ = f.VerifyIBAN(ctx, c, "PK36SCBL0000001123456702", "") },
		"verify_mobile_pmd": func(f IdentityFlow) { _, _ = f.VerifyMobileByPMD(ctx, c, "03001234567", OwnerSelf, "", "", false) },
	}
	for key, action := range identityPageMap.Actions {
		t.Run(key, func(t *testing.T) {
			call, ok := calls[key]
			if !ok {
				t.Fatal("mapped action lacks flow coverage")
			}
			s := &fakeSession{}
			call(IdentityFlow{S: s})
			if len(s.submits) != 1 {
				t.Fatalf("submits = %d", len(s.submits))
			}
			spec := s.submits[0]
			if spec.CDCMapVersion != identityMap.Version() || spec.PageID != identityPageMap.ID || spec.Request != action.Request || spec.Expect != action.Success || spec.ExpectRedirect != action.Redirect {
				t.Fatal("flow differs from mapped contract")
			}
			for item := range spec.Items {
				found := false
				for _, field := range identityPageMap.Fields {
					if field.Name == item {
						found = true
					}
				}
				if !found {
					t.Fatalf("unmapped submitted item %s", item)
				}
			}
			if key == "next" && (!spec.AwaitChangeRequests || len(spec.FireChangeFor) != 1) {
				t.Fatal("lost CDC issue-date wait")
			}
		})
	}
	if identityPageMap.Path != IdentityPage {
		t.Fatal("exported legacy page address differs from map")
	}
}

func TestIdentityMapRefusesUnmappedAction(t *testing.T) {
	s := &fakeSession{}
	_, err := (IdentityFlow{S: s}).submit(context.Background(), SubmitSpec{Request: "Unknown", ExpectRedirect: true})
	if err == nil || len(s.submits) != 0 {
		t.Fatal("unmapped action reached transport")
	}
}
