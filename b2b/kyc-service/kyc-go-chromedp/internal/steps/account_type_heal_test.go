package steps

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Known-issues #432 (2026-11-20): a CDC account pyPSX registered had no account
// type, because CDC's own log-in after Register skipped sign-in's profile step;
// on Sahulat CDC then drew no mobile box. Before a page-50 step the type on
// record is given to CDC when page 50 shows none and home offers Create Profile.
func TestHealAccountTypeOnlyWhenCDCHasNone(t *testing.T) {
	t.Cleanup(func() { ensureProfileFn = ensureProfileOn; typeChecked = sync.Map{} })
	app := store.Application{Tenant: "t1", ID: "app1", CNIC: signInCNIC, AccountType: "ASN"}
	choices := homeWithIdentityLink() + `<button onclick="apex.submit({request:'Sahulat'})">Sahulat</button><button onclick="apex.submit({request:'Normal'})">Normal</button>`
	withType := page50Verified + `<input type="hidden" id="P50_ACC_TYPE_CODE" value="ASN">`
	for _, tc := range []struct {
		name, page50, home string
		create             bool
	}{
		{"CDC shows the type: nothing", withType, choices, false},
		{"no type, home offers Create Profile: created as ASN", page50Verified, choices, true},
		{"no type, home offers no choice: nothing", page50Verified, homeWithIdentityLink(), false},
		{"no type, home did not load: nothing, the step goes on", page50Verified, "<html>login</html>", false},
		{"not page 50 (signed out): nothing", "<html>login</html>", choices, false},
	} {
		typeChecked = sync.Map{}
		calls, asked := 0, ""
		ensureProfileFn = func(_ context.Context, _ cgp.IdentitySession, _ cgp.ResumeState, _ string, want string) error {
			calls++
			asked = want
			return nil
		}
		fs := signInSession(tc.page50, tc.home)
		c := cgp.IdentityContext{CNIC: app.CNIC, Instance: "INST", AccountType: "ASN"}
		healed, err := healAccountType(context.Background(), app, cgp.IdentityFlow{S: fs}, c)
		if err != nil || healed != tc.create || (calls == 1) != tc.create || (tc.create && asked != "ASN") {
			t.Fatalf("%s: healed=%v err=%v calls=%d type=%q", tc.name, healed, err, calls, asked)
		}
		if len(fs.submits) != 0 {
			t.Fatalf("%s: nothing else may be submitted: %+v", tc.name, fs.submits)
		}
		// Once per CNIC: a second step does not look again.
		if again, _ := healAccountType(context.Background(), app, cgp.IdentityFlow{S: fs}, c); again || calls > 1 {
			t.Fatalf("%s: looked again (healed=%v calls=%d)", tc.name, again, calls)
		}
	}
}

// The mobile step on such an account: the type is created before the mobile
// number goes to CDC.
func TestMobileStepCreatesTheMissingTypeFirst(t *testing.T) {
	t.Cleanup(func() { ensureProfileFn = ensureProfileOn; typeChecked = sync.Map{} })
	typeChecked = sync.Map{}
	st := newIDStore(t)
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	choices := homeWithIdentityLink() + `<button onclick="apex.submit({request:'Sahulat'})">Sahulat</button>`
	fs := signInSession(page50Verified, choices)
	fs.pages[cgp.HomePath] = choices // this job has no APEX instance yet
	order := []string{}
	ensureProfileFn = func(_ context.Context, _ cgp.IdentitySession, _ cgp.ResumeState, _ string, want string) error {
		order = append(order, "type:"+want+":submits="+strconv.Itoa(len(fs.submits)))
		return nil
	}
	_, _ = runIdentityJob(t, st, &fakeProvider{sess: fs}, `{"password":"pw","sub_step":"sms_send","mobile":"03001234567","belongs_to":"Self"}`)
	want := "type:" + policy.Of(app.AccountType) + ":submits=0"
	if len(order) != 1 || order[0] != want {
		t.Fatalf("the type must be created once, before anything is sent: %v (want %s)", order, want)
	}
}
