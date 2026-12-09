package steps

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
	"strings"
	"testing"
)

type changedLoginProvider struct{}

func (changedLoginProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return nil, func() {}, &cgp.LoginRequirementsError{StructureChanged: true, Fields: []cgp.PageSchemaItem{{ID: "P9999_EMAIL_OTP", Label: "Email code", Kind: "text", Required: true, Visible: true}, {ID: "P9999_SMS_OTP", Label: "SMS code", Kind: "text", Required: true, Visible: true}}}
}
func TestIdentityExposesChangedLoginToUser(t *testing.T) {
	st := newIDStore(t)
	job := idJobIn(t, st, `{"password":"synthetic-test","sub_step":"sign_in"}`)
	err := Identity(changedLoginProvider{}, st)(context.Background(), job)
	if !worker.IsTerminal(err) {
		t.Fatal("verification would be retried", err)
	}
	saved, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	for _, part := range []string{`"next":"login_requirements"`, "P9999_EMAIL_OTP", "P9999_SMS_OTP", "review_required"} {
		if !strings.Contains(saved.Result, part) {
			t.Fatal("login requirement missing", part)
		}
	}
	if strings.Contains(err.Error(), "bad credentials") {
		t.Fatal("challenge misclassified as password failure")
	}
}
