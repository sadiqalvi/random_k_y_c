package api

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Live, 2026-12-09 (test3: a7941a06 resolved to b4931fa1, an application started sealed on
// 2026-12-02): GET and /journey by the id the partner made before the CNIC answered the
// earlier application's masked view without resolved_application_id. A sealed application is
// answered by ownAppRetired (retiredRead), not getApplication, and only getApplication added
// it. The docs promise it on GET, as the plain view has it (TestUnboundCNICOfAnEarlier...).
func TestResolvedIDOnTheSealedView(t *testing.T) {
	f, a := sealedApplication(t)
	ctx := context.Background()
	us := f.s.st.(store.UnboundStore)
	u, err := us.CreateUnbound(ctx, store.UnboundApplication{ID: "a7941a06aaaaaaaaaaaaaaaaaaaaaaaa", Tenant: a.Tenant, BrokerCode: a.BrokerCode, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := us.ResolveUnbound(ctx, a.Tenant, u.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/journey"} {
		rec := do(t, f.h, "GET", "/v1/kyc/applications/"+u.ID+path, "", "good", "s3cret")
		got := decodeBody(t, rec)
		if rec.Code != 200 || got["resolved_application_id"] != a.ID {
			t.Fatalf("GET %q by the earlier id: %d %v", path, rec.Code, got)
		}
		if path == "" && (got["id"] != a.ID || got["partner_ui"] != true) {
			t.Fatalf("not the masked view of the earlier application: %v", got)
		}
	}
	// Asked by its own id: no resolved_application_id.
	if got := decodeBody(t, do(t, f.h, "GET", "/v1/kyc/applications/"+a.ID, "", "good", "s3cret")); got["resolved_application_id"] != nil {
		t.Fatalf("its own id: %v", got)
	}
}
