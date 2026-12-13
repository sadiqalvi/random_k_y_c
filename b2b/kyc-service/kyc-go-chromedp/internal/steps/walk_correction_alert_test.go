package steps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// 2026-12-11 to 12-13: test account formsaved (CDC lists corrections, "Submit Update"
// drawn disabled, the same every night) emailed the owner every night. The correction
// path's alert is now told when it starts or changes and once a week while it lasts, and
// names what the hub shows as missing.
func TestCorrectionAlertToldOnceThenWeekly(t *testing.T) {
	st := store.NewMemory()
	var subjects, texts []string
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		subjects, texts = append(subjects, subject), append(texts, text)
		return nil
	})
	t.Cleanup(func() { SetOwnerAlert(nil) })
	ctx, now := context.Background(), time.Date(2026, 12, 11, 23, 12, 0, 0, time.UTC)
	id := walkIdentity{CNIC: "4210100000099", Label: "formsaved", Stage: store.StageSubmitted}
	res := walkResult{SubmittedBefore: true, Discrepant: true, Correction: "button_disabled", CorrectionDetail: `opened "", requests the press tried to send: `,
		HubMissing: []string{"document 67 CNIC/SNIC Front side"}}
	night := func(after time.Duration) {
		alertCorrectionPath(ctx, st, id, "formsaved", res, now.Add(after))
	}
	night(0)
	night(24 * time.Hour)
	night(48 * time.Hour)
	if len(subjects) != 1 {
		t.Fatalf("three nights of the same disabled button: %d emails, want 1", len(subjects))
	}
	if !strings.Contains(subjects[0], "formsaved") || !strings.Contains(texts[0], "button_disabled") ||
		!strings.Contains(texts[0], "document 67 CNIC/SNIC Front side") || !strings.Contains(texts[0], "once a week") {
		t.Fatalf("the email: %q\n%s", subjects[0], texts[0])
	}
	// A week on, still disabled: told again.
	night(hubAlertEvery)
	if len(subjects) != 2 {
		t.Fatalf("not repeated after a week: %d", len(subjects))
	}
	// Something else happens instead: a new fault, told at once.
	res.Correction = "tried_to_send"
	night(hubAlertEvery + 24*time.Hour)
	if len(subjects) != 3 || !strings.Contains(texts[2], "may not reach CDC") {
		t.Fatalf("a changed outcome was not told: %v", subjects)
	}
	// The declaration opens again (7009's every night): nothing to tell; a later fault is told at once.
	res.Correction = CorrectionOpenedDeclaration
	night(hubAlertEvery + 48*time.Hour)
	res.Correction = "button_disabled"
	night(hubAlertEvery + 72*time.Hour)
	if len(subjects) != 4 {
		t.Fatalf("broken again after working: %v", subjects)
	}
	// Not run (no correction asked): nothing.
	res.Correction = ""
	night(hubAlertEvery + 96*time.Hour)
	if len(subjects) != 4 {
		t.Fatalf("an account with nothing to correct was told about: %v", subjects)
	}
}

// Owner, 2026-12-13: the status lane has two workers, so a read a person asks for by
// opening their status waits for at most one of the 30-minute scans.
func TestStatusLaneHasTwoWorkers(t *testing.T) {
	lane := StatusLane(Deps{})
	if lane.Workers != 2 || lane.Handlers[StatusScanStep] == nil {
		t.Fatalf("status lane: %d workers, handlers %v", lane.Workers, lane.Handlers)
	}
}
