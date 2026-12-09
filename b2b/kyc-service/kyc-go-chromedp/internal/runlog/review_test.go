package runlog

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Every person's tries are kept, masked, and grouped for the review.
func TestRunLogKeepsEveryTryMasked(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	now := time.Now()
	for i, e := range []store.JobEvent{
		{JobID: "j1", ApplicationID: "a1", Step: "signup_otp", Outcome: store.OutcomeRetry, Attempt: 1, Error: "OTP doesn't match. Please input correct Email OTP. (CNIC 4210112345671, ali@example.pk)"},
		{JobID: "j1", ApplicationID: "a1", Step: "signup_otp", Outcome: store.OutcomeRetry, Attempt: 2, Error: "OTP doesn't match. Please input correct Email OTP. (CNIC 4210112345671, ali@example.pk)"},
		{JobID: "j2", ApplicationID: "a2", Step: "signup_otp", Outcome: store.OutcomeRetry, Attempt: 1, Error: "OTP doesn't match. Please input correct Email OTP. (CNIC 4210199999991, sara@example.pk)"},
		{JobID: "j3", ApplicationID: "a3", Step: "personal", Outcome: store.OutcomeHeld, WaitPage: "52"},
		{JobID: "j4", ApplicationID: "a4", Step: "identity", Outcome: store.OutcomeFailed, Attempt: 3, Error: "render https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/profile-validation?session=123456789&cs=abcdef: timeout"},
		{JobID: "j5", ApplicationID: "a5", Step: "personal", Outcome: store.OutcomeCompleted},
	} {
		e.At = now.Add(time.Duration(i) * time.Second)
		if err := st.RecordJobEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	events, _ := st.JobEventsSince(ctx, now.Add(-time.Minute), 0)
	if len(events) != 6 {
		t.Fatalf("every try is kept: %d", len(events))
	}
	problems, total := Collect(events)
	if total != 6 || len(problems) != 3 {
		t.Fatalf("%d %+v", total, problems)
	}
	if problems[0].Step != "signup_otp" || problems[0].Count != 3 || problems[0].People != 2 || problems[0].Attempts != 2 {
		t.Fatalf("first group %+v", problems[0])
	}
	all := ""
	for _, e := range events {
		all += e.Error + "|"
	}
	for _, leak := range []string{"4210", "@example", "session=", "123456789", "abcdef"} {
		if strings.Contains(all, leak) {
			t.Errorf("%q was kept: %s", leak, all)
		}
	}
	if !strings.Contains(all, "OTP doesn't match") || !strings.Contains(all, "<profile-validation>") {
		t.Errorf("the words that explain it were lost: %s", all)
	}
}

type quiet struct {
	*store.Memory
	calls int
}

func (q *quiet) ReserveRepairRequest(context.Context, string, time.Time, int) (bool, error) {
	q.calls++
	return true, nil
}

// A window with no problem spends no request and sends nothing.
func TestQuietWindowCostsNothing(t *testing.T) {
	q := &quiet{Memory: store.NewMemory()}
	q.RecordJobEvent(context.Background(), store.JobEvent{At: time.Now(), JobID: "j", Step: "personal", Outcome: store.OutcomeCompleted})
	d, err := Review(context.Background(), q, nil, time.Now().Add(-time.Hour), time.Now(), 200)
	if err != nil || len(d.Problems) != 0 || d.Tries != 1 || q.calls != 0 {
		t.Fatalf("%+v %v %d", d, err, q.calls)
	}
}

func TestDigestText(t *testing.T) {
	problems, total := Collect([]store.JobEvent{{ApplicationID: "a", Step: "zakat", Outcome: store.OutcomeFailed, Error: "Affidavit / Solemn Affirmation Form must be submitted to proceed"}})
	d := Digest{From: time.Now().Add(-6 * time.Hour), To: time.Now(), Tries: total, Problems: problems}
	subject, body := d.Text()
	if !strings.Contains(subject, "1 problem") || !strings.Contains(body, "zakat, failed") || !strings.Contains(body, "Affidavit") {
		t.Fatalf("%s\n%s", subject, body)
	}
}
