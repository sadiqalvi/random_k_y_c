package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// pressingSession is a session that can press CDC's Change Account Type button
// (liveBrowserSession's two methods, cdc_account_type_press.go).
type pressingSession struct {
	*fakeIDSession
	rendered []string
	dialog   string
}

func (p *pressingSession) navigateForPress(_ context.Context, u string) (struct{}, error) {
	p.rendered = append(p.rendered, u)
	return struct{}{}, nil
}

func (p *pressingSession) accountTypeDialogByPress(context.Context) (string, error) {
	return p.dialog, nil
}

// Phase B3 (#312): page 113's address on an existing account comes from the button's
// press on page 52.1, since CDC draws no link there; a link, when CDC draws one, is used
// without pressing anything.
func TestAccountTypeDialogPressesOnlyWithoutALink(t *testing.T) {
	ctx := context.Background()
	page := cgp.AdvanceURL("", cgp.PersonalPage, "p52", "4210100000001", "INST", "1")
	pressed := "/cdc/cgp/r/centralized-gateway-portal/cgp-account-type?session=INST&dialogCs=X"

	noLink := &pressingSession{fakeIDSession: &fakeIDSession{pages: map[string]string{page: `<html><button id="BChangeAccountType">Change Account Type</button></html>`}}, dialog: pressed}
	d, err := accountTypeDialog(ctx, noLink, "4210100000001", "INST")
	if err != nil || d != pressed || len(noLink.rendered) != 1 || noLink.rendered[0] != page {
		t.Fatalf("no link: %q %v, rendered %v", d, err, noLink.rendered)
	}

	linked := `<html><button onclick="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/cgp-account-type?session=INST&dialogCs=L',{title:'Account Type'})">Change Account Type</button></html>`
	withLink := &pressingSession{fakeIDSession: &fakeIDSession{pages: map[string]string{page: linked}}, dialog: "never"}
	d, err = accountTypeDialog(ctx, withLink, "4210100000001", "INST")
	if err != nil || !strings.Contains(d, "dialogCs=L") || len(withLink.rendered) != 0 {
		t.Fatalf("a link: %q %v, rendered %v", d, err, withLink.rendered)
	}

	cannot := &fakeIDSession{pages: map[string]string{page: `<html></html>`}}
	if _, err := accountTypeDialog(ctx, cannot, "4210100000001", "INST"); err == nil {
		t.Fatal("a session that cannot press must not guess an address")
	}

	nothing := &pressingSession{fakeIDSession: &fakeIDSession{pages: map[string]string{page: `<html></html>`}}}
	if _, err := accountTypeDialog(ctx, nothing, "4210100000001", "INST"); err == nil {
		t.Fatal("no button: refused")
	}
}

// "guarded by !HasSubmittedApplication()" (owner, 2026-12-04, Stage 2): CDC's home is
// checked again before page 113 is pressed.
func TestSwitchOnlyWhileNothingIsSubmitted(t *testing.T) {
	cases := []struct {
		name string
		home cgp.ResumeState
		ok   bool
	}{
		{"a draft", cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{Status: "Saved as Draft"}}}, true},
		{"nothing yet", cgp.ResumeState{}, true},
		{"submitted", cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Approval Pending at Intermediary"}}}, false},
		{"a discrepancy", cgp.ResumeState{DiscrepancyCheck: true}, false},
	}
	for _, c := range cases {
		if err := switchableOnCDC(c.home); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
