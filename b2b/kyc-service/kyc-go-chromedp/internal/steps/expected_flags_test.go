package steps

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// markCheckCDC fails the test when an IBAN reaches CDC before its mark is kept.
type markCheckCDC struct {
	*fakeResponseCDC
	t  *testing.T
	st *store.Memory
	fp string
}

func (m markCheckCDC) IBAN(ctx context.Context, iban string) (string, error) {
	if got, _ := store.ExpectedCDCFlags(ctx, m.st, m.fp, time.Now()); !reflect.DeepEqual(got, []string{"iban"}) {
		m.t.Errorf("an IBAN was sent with marks %v", got)
	}
	return m.fakeResponseCDC.IBAN(ctx, iban)
}

// Gap 4: the response checks mark the IBAN before they send one, and mark nothing
// when they send none (a verified IBAN, an opened account).
func TestResponseChecksMarkTheIBANTheyMove(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	runResponseChecks(ctx, st, markCheckCDC{unsubmitted(), t, st, "fp-2009"}, responseAccount{Fingerprint: "fp-2009", Label: "iban-pending", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, &responseNight{})
	if got, _ := store.ExpectedCDCFlags(ctx, st, "fp-2009", time.Now()); !reflect.DeepEqual(got, []string{"iban"}) {
		t.Fatalf("marks after the checks: %v", got)
	}
	verified := unsubmitted()
	yes := true
	verified.state.IBAN = &yes
	opened := unsubmitted()
	opened.home.Applications = []cgp.ApplicationRow{{Status: "Account Opened"}}
	for name, cdc := range map[string]*fakeResponseCDC{"verified": verified, "opened": opened} {
		st := store.NewMemory()
		runResponseChecks(ctx, st, cdc, responseAccount{Fingerprint: "fp-x", Label: name, OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, &responseNight{})
		if got, _ := store.ExpectedCDCFlags(ctx, st, "fp-x", time.Now()); len(got) != 0 {
			t.Errorf("%s: marks %v, want none", name, got)
		}
	}
}

// A code run marks its channel before anything is sent, also when CDC refuses it.
func TestCodeRunMarksItsChannel(t *testing.T) {
	for _, channel := range []string{"email", "mobile"} {
		st := store.NewMemory()
		ctx := context.Background()
		_, _ = codeRun(ctx, st, refusingCodeRun{t: t, st: st, want: channel}, responseAccount{Fingerprint: "fp-run", Label: "a"}, channel, "value", "Self", func() (string, error) { return "", errors.New("no code") })
		if got, _ := store.ExpectedCDCFlags(ctx, st, "fp-run", time.Now()); !reflect.DeepEqual(got, []string{channel}) {
			t.Errorf("%s: marks %v", channel, got)
		}
	}
}

// refusingCodeRun refuses every send and checks the mark is there first.
type refusingCodeRun struct {
	t    *testing.T
	st   *store.Memory
	want string
}

func (r refusingCodeRun) sent(ctx context.Context) error {
	if got, _ := store.ExpectedCDCFlags(ctx, r.st, "fp-run", time.Now()); !reflect.DeepEqual(got, []string{r.want}) {
		r.t.Errorf("%s sent with marks %v", r.want, got)
	}
	return errors.New("refused")
}
func (r refusingCodeRun) State(context.Context) (cgp.VerificationState, error) {
	return cgp.VerificationState{}, nil
}
func (r refusingCodeRun) SendEmail(ctx context.Context, _ string) error   { return r.sent(ctx) }
func (r refusingCodeRun) VerifyEmail(ctx context.Context, _ string) error { return r.sent(ctx) }
func (r refusingCodeRun) SubmitMobile(ctx context.Context, _ string) error {
	return r.sent(ctx)
}
func (r refusingCodeRun) VerifyMobileNoCode(ctx context.Context, _, _ string) error {
	return r.sent(ctx)
}
func (r refusingCodeRun) SendSMS(ctx context.Context, _, _ string) error { return r.sent(ctx) }
func (r refusingCodeRun) VerifySMS(ctx context.Context, _, _, _ string) error {
	return r.sent(ctx)
}
