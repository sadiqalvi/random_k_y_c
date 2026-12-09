package steps

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Partner report H42 (2026-11-21, application 10bcfca1): the NADRA read queued
// right after the IBAN moved "identity:complete" back to "personal:prefilled:ASN",
// and the journey then said sign_in. A position past identity is kept; an earlier
// one still gets the read's value.
func TestPrefillNeverMovesProgressBack(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ before, want string }{
		{"identity:complete", "identity:complete"},
		{"personal:complete", "personal:complete"},
		{"profession:complete", "profession:complete"},
		{"", "personal:prefilled:ASN"},
		{"signup:complete", "personal:prefilled:ASN"},
		{"awaiting_issue_date", "personal:prefilled:ASN"},
	} {
		st := newIDStore(t)
		if tc.before != "" {
			_ = st.UpdateProgress(ctx, "t1", "app1", tc.before)
		}
		if err := updatePrefillProgress(ctx, st, "t1", "app1", cgp.PersonalPrefill{AccountType: "ASN"}); err != nil {
			t.Fatal(err)
		}
		if a, _ := st.GetApplication(ctx, "t1", "app1"); a.CurrentPage != tc.want {
			t.Fatalf("from %q: %q, want %q", tc.before, a.CurrentPage, tc.want)
		}
	}
}
