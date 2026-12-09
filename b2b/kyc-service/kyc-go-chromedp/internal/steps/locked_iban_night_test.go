package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// pageSession answers page 50's steps with fixed pages, as the live session does;
// anything else is a failure of the test.
type pageSession struct {
	cgp.IdentitySession
	t     *testing.T
	pages map[string]string
}

func (s pageSession) Get(_ context.Context, rawURL string) (string, error) {
	for step, page := range s.pages {
		if strings.Contains(rawURL, "p50_current_step="+step) {
			return page, nil
		}
	}
	s.t.Fatalf("unexpected read %s", rawURL)
	return "", nil
}

// The checks' own read of page 50 (four steps, merged), not a hand-made state:
// the hand-made one had the signals and passed while production sent the IBAN
// (2026-11-24, known-issues #467).
func TestNightReadsTheLockedIBANBoxAcrossSteps(t *testing.T) {
	other := `<form><input type="hidden" id="pFlowStepId" value="50"><input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="disabled"><input type="hidden" id="P50_RAAST_CHECK" value="Y"><input type="hidden" id="P50_EMAIL_VERIFIED" value="Y"></form>`
	iban := `<form><input type="hidden" id="pFlowStepId" value="50"><input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="disabled"><input type="hidden" id="P50_RAAST_CHECK" value="Y">` +
		`<input type="hidden" id="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/tick_green.png"><input type="text" id="P50_IBAN" value="PK00BAHL0000000000000001">` +
		`<textarea id="P50_IBAN_STATUS" disabled="">Your IBAN has been verified successfully.</textarea></form>`
	s := pageSession{t: t, pages: map[string]string{"1": other, "2": other, "3": other, "4": iban}}
	live := liveResponseCDC{f: cgp.IdentityFlow{S: s}, c: cgp.IdentityContext{CNIC: "0000000000001", Instance: "1"}}
	got, err := live.State(context.Background())
	if err != nil || !ibanLocked(got) || ibanWords(got) != "flag=Y image=tick_green.png words=verified box=locked. Your IBAN has been verified successfully." {
		t.Fatalf("read across steps: %v %q", err, ibanWords(got))
	}
}

// A verified IBAN is never replaced, whatever the box says: its signals missing
// (as in production until 2026-11-24) must not read as "open".
func TestNightNeverSendsAnIBANOverAVerifiedOne(t *testing.T) {
	for _, signals := range []string{"", "flag=Y image=- words=- box=-", "flag=Y image=tick_green.png words=verified box=open"} {
		cdc := unsubmitted()
		yes := true
		cdc.state.IBAN, cdc.state.IBANSignals = &yes, signals
		st := store.NewMemory()
		runResponseChecks(context.Background(), st, cdc, responseAccount{Fingerprint: "fp-9899", Label: "form-saved", OwnIBAN: ownIBAN, OtherIBAN: otherIBAN}, &responseNight{})
		for _, s := range cdc.sent {
			if strings.HasPrefix(s, "iban:") {
				t.Fatalf("signals %q: sent %v", signals, cdc.sent)
			}
		}
		rows, _ := st.CDCResponsesSince(context.Background(), timeZero, 0)
		kept := 0
		for _, r := range rows {
			if strings.HasPrefix(r.Check, "iban_") && r.Check != checkIBANHeld && r.Outcome == store.ResponseNotOffered {
				kept++
			}
		}
		if kept != 4 {
			t.Fatalf("signals %q: %d IBAN checks not offered, want 4", signals, kept)
		}
	}
}
