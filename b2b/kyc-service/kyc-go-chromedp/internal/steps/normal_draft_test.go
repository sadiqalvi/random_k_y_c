package steps

import (
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"testing"
)

func TestNormalDraftConversionBoundary(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    cgp.ResumeState
		want bool
	}{
		{"empty ambiguous", cgp.ResumeState{}, false},
		{"abandoned draft", cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{Status: "Saved as Draft"}}}, true},
		{"draft broker", cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Draft"}}}, true},
		{"submitted", cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{Status: "Submitted"}}}, false},
		{"approved elsewhere", cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Approved"}}, ProfileDrafts: []cgp.ProfileDraft{{Status: "Draft"}}}, false},
		{"correction request", cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "TBR"}}}, false},
		{"rejected", cgp.ResumeState{Applications: []cgp.ApplicationRow{{Status: "Rejected"}}}, false},
		{"discrepancy", cgp.ResumeState{DiscrepancyCheck: true, ProfileDrafts: []cgp.ProfileDraft{{Status: "Draft"}}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := canConvertNormalDraft(tt.s); got != tt.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}
