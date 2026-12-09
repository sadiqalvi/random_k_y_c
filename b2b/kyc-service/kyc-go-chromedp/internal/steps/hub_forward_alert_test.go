package steps

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Only a form-saved account CDC holds no application for is expected to have the
// button; every other stage, an application CDC holds, and the press switched off
// are no fault.
func TestHubForwardFaultIsAFormSavedAccountsOnly(t *testing.T) {
	disabled := walkResult{Forward: forwardResult{Kind: ForwardDisabled}}
	for _, c := range []struct {
		stage string
		res   walkResult
		want  string
	}{
		{store.StageFormSaved, disabled, ForwardDisabled},
		{store.StageFormSaved, walkResult{Forward: forwardResult{Kind: ForwardAbsent}}, ForwardAbsent},
		{store.StageFormSaved, walkResult{}, forwardNotReached},
		{store.StageFormSaved, walkResult{Forward: forwardResult{Kind: ForwardOpened62}}, ""},
		// forwardAlert already tells the owner about these.
		{store.StageFormSaved, walkResult{Forward: forwardResult{Kind: ForwardSentRequest}}, ""},
		{store.StageFormSaved, walkResult{Forward: forwardResult{Kind: ForwardNoEffect}}, ""},
		// phone-6301 on 2026-11-24: saved as form_saved, submitted on CDC (not pressed).
		{store.StageFormSaved, walkResult{SubmittedBefore: true, Locked: true}, ""},
		{store.StageFormSaved, walkResult{Locked: true, Forward: forwardResult{Kind: ForwardAbsent}}, ""},
		// iban-pending, issue-date-9977, other-broker and submitted-correction that night.
		{store.StageRegistered, disabled, ""},
		{store.StageBrokerDone, walkResult{Forward: forwardResult{Kind: ForwardAbsent}}, ""},
		{store.StageSubmitted, walkResult{Forward: forwardResult{Kind: ForwardAbsent}}, ""},
	} {
		if got := hubForwardFault(c.stage, c.res); got != c.want {
			t.Errorf("%s %+v: %q, want %q", c.stage, c.res, got, c.want)
		}
	}
	t.Setenv("KYC_CDC_WALK_FORWARD", "off")
	if got := hubForwardFault(store.StageFormSaved, walkResult{}); got != "" {
		t.Errorf("the press is switched off: %q", got)
	}
}

// The walk of a form-saved account with the button disabled tells the owner once,
// says what the hub shows as missing, keeps it in the run log every night, repeats
// after a week, and tells again when it breaks after working.
func TestDisabledHubButtonReachesTheOwner(t *testing.T) {
	n := newWalkNight(t, nil)
	raw, _ := json.Marshal(map[string]any{"test_ids": []walkIdentity{{CNIC: "0000000000001", Password: "x", Label: "form-saved", Stage: store.StageFormSaved}}})
	if err := os.WriteFile(n.file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var subjects, texts []string
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		subjects, texts = append(subjects, subject), append(texts, text)
		return nil
	})
	t.Cleanup(func() { SetOwnerAlert(nil) })
	res := walkResult{AccountType: "NOR", Forward: forwardResult{Kind: ForwardDisabled}, HubMissing: []string{"document 70 Signature"}}
	walkIdentityFn = func(context.Context, RuntimeConfig, walkIdentity, int) (walkResult, error) { return res, nil }
	night := func() {
		t.Helper()
		if _, out, err := walkAccounts(context.Background(), n.rc, n.file, n.all()); err != nil || len(out.Skipped) != 0 {
			t.Fatal(err, out)
		}
	}
	night()
	if len(subjects) != 1 || !strings.Contains(subjects[0], "cannot be pressed on form-saved") || !strings.Contains(texts[0], "document 70 Signature") || !strings.Contains(texts[0], "disabled") {
		t.Fatalf("first night: %v %v", subjects, texts)
	}
	night()
	if len(subjects) != 1 {
		t.Fatalf("the same fault was told again the next night: %v", subjects)
	}
	events, err := n.rc.Store.(store.RunLog).JobEventsSince(context.Background(), time.Now().Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	logged := 0
	for _, e := range events {
		if e.Step == "hub_forward" && strings.Contains(e.Error, "document 70 Signature") {
			logged++
		}
	}
	if logged != 2 {
		t.Fatalf("run log has %d hub lines, want one a night: %+v", logged, events)
	}
	// Another kind of fault is a new fault.
	res.Forward.Kind = ForwardAbsent
	night()
	if len(subjects) != 2 || !strings.Contains(texts[1], "not there") {
		t.Fatalf("disabled, then absent: %v", subjects)
	}
	// It works again, then breaks: told at once.
	res.Forward.Kind = ForwardOpened62
	night()
	res.Forward.Kind = ForwardAbsent
	night()
	if len(subjects) != 3 {
		t.Fatalf("broken again after working: %v", subjects)
	}
}

func TestHubAlertRepeatsWeekly(t *testing.T) {
	st := store.NewMemory()
	ctx, now := context.Background(), time.Date(2026, 11, 24, 23, 7, 0, 0, time.UTC)
	for _, c := range []struct {
		after time.Duration
		want  bool
	}{{0, true}, {24 * time.Hour, false}, {6 * 24 * time.Hour, false}, {hubAlertEvery, true}, {hubAlertEvery + 24*time.Hour, false}, {2 * hubAlertEvery, true}} {
		if due, err := hubAlertDue(ctx, st, "fp", ForwardDisabled, now.Add(c.after)); err != nil || due != c.want {
			t.Errorf("after %s: %v %v, want %v", c.after, due, err, c.want)
		}
	}
	// Each account by itself.
	if due, _ := hubAlertDue(ctx, st, "fp2", ForwardDisabled, now); !due {
		t.Error("another account's alert was covered")
	}
}

// What the hub shows as missing: required documents not uploaded and sections not
// open, in CDC's words, with no address, session or file name.
func TestHubMissing(t *testing.T) {
	hub := `<tr><td headers="DOCUMENT">CNIC/SNIC Front side *</td><td headers="MANDATORY">Required</td><td headers="STATUS">Not Uploaded</td><td headers="FILE_NAME"></td>` +
		`<td headers="UPLOAD_DOC"><button onclick="apex.navigation.dialog('https://x/upload-cnic-front?p67_operation=U&amp;session=987654',{})">Upload</button></td></tr>` +
		`<tr><td headers="DOCUMENT">Signature *</td><td headers="MANDATORY">Required</td><td headers="STATUS">Uploaded</td><td headers="FILE_NAME">mine.png</td>` +
		`<td headers="UPLOAD_DOC"><button onclick="apex.navigation.dialog('https://x/upload-signature?p70_operation=U&amp;session=987654',{})">Upload</button></td></tr>` +
		`<tr><td headers="DOCUMENT">Mailing address proof</td><td headers="MANDATORY">Not Required</td><td headers="STATUS">Not Uploaded</td><td headers="FILE_NAME"></td><td headers="UPLOAD_DOC"></td></tr>` +
		`<a class="x" href="/cdc/cgp/r/centralized-gateway-portal/risk-profiling?session=987654" aria-disabled="true">FATCA and Risk</a>` +
		`<a class="x" href="/cdc/cgp/r/centralized-gateway-portal/personal-info?session=987654">Personal</a>`
	got := hubMissing(hub)
	want := []string{"document 67 CNIC/SNIC Front side", "section not open: FATCA and Risk"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := hubMissing("<html></html>"); len(got) != 0 {
		t.Fatalf("an empty hub: %v", got)
	}
}
