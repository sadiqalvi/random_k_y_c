package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The hub's "Submit Asset Class" on a form-saved test account (owner, 2026-11-24;
// known-issues #454, kyc-nightly-runs.md gap 5). With the whole form saved and the
// documents there, CDC must draw the button enabled; drawn disabled or not at all,
// a real applicant's submission stops at the same place. For two weeks nobody was
// told (2026-11-07 to 11-22), until a real submission failed on it (#453). Other
// stages are expected to have it disabled, so only form_saved alerts.
//
// The owner is told when it starts, and once a week while it lasts: the account's
// own drafts can disable it (#317), and an email every night would stop being read.

// hubAlertEvery is how often a lasting fault is repeated.
const hubAlertEvery = 7 * 24 * time.Hour

const hubAlertsKey = "cdc:hub-alerts"

// forwardNotReached: a form-saved account whose walk found no document hub at all.
const forwardNotReached = "not_reached"

// hubAlertState is what the owner was last told about an account.
type hubAlertState struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
}

// hubMissing says what the hub itself shows as missing: required documents that
// are not uploaded and sections it does not open. Page ids and CDC's labels,
// masked; never a file name or a value.
func hubMissing(hub string) []string {
	var out []string
	for _, r := range cgp.ParseDocumentRows(hub) {
		if r.Required && !r.Uploaded {
			out = append(out, strings.TrimSpace("document "+r.PageID+" "+cdcmap.MaskText(r.Label)))
		}
	}
	for _, s := range cgp.ParseHubSections(hub) {
		if s.Disabled {
			out = append(out, "section not open: "+cdcmap.MaskText(s.Label))
		}
	}
	return out
}

// hubForwardFault is why a form-saved account's hub cannot be passed ("" when it
// can, or when the walk had no business with the button: another stage, an
// application CDC holds, or the press switched off).
func hubForwardFault(stage string, res walkResult) string {
	if stage != store.StageFormSaved || res.SubmittedBefore || res.Locked || !walkForwardEnabled() {
		return ""
	}
	switch res.Forward.Kind {
	case ForwardDisabled, ForwardAbsent:
		return res.Forward.Kind
	case "":
		return forwardNotReached
	}
	return ""
}

// hubAlertDue reports whether the owner is told tonight, and keeps what they were
// told. A button that works again clears it, so the next fault is told at once.
func hubAlertDue(ctx context.Context, repo store.ManagedRepository, fingerprint, fault string, now time.Time) (bool, error) {
	return alertStateDue(ctx, repo, hubAlertsKey, fingerprint, fault, now)
}

// alertStateDue is hubAlertDue for any of the walk's lasting alerts, each kept under its
// own key (hubAlertsKey, correctionAlertsKey): told when a fault starts or changes, and
// once every hubAlertEvery while it lasts; a fault that ends is forgotten.
func alertStateDue(ctx context.Context, repo store.ManagedRepository, key, fingerprint, fault string, now time.Time) (bool, error) {
	due := false
	err := repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
		told := map[string]hubAlertState{}
		if len(*raw) > 0 && string(*raw) != "null" {
			if err := json.Unmarshal(*raw, &told); err != nil {
				return errors.New("invalid alert state")
			}
		}
		last, had := told[fingerprint]
		switch {
		case fault == "":
			delete(told, fingerprint)
		case !had || last.Kind != fault || !now.Before(last.At.Add(hubAlertEvery)):
			told[fingerprint], due = hubAlertState{Kind: fault, At: now.UTC()}, true
		}
		b, _ := json.Marshal(told)
		*raw = b
		return nil
	})
	return due, err
}

// alertHubForward tells the owner about a form-saved account whose hub cannot be
// passed, and puts what the hub showed into the run log.
func alertHubForward(ctx context.Context, st store.Store, id walkIdentity, label string, res walkResult, now time.Time) {
	fault := hubForwardFault(id.Stage, res)
	fp := store.TestIdentityFingerprint(id.CNIC)
	due := fault != ""
	if repo, ok := st.(store.ManagedRepository); ok {
		var err error
		if due, err = hubAlertDue(ctx, repo, fp, fault, now); err != nil {
			lvlog("CDC walk: hub alert state on %s: %v", label, err)
			due = fault != "" // told twice is better than not at all
		}
	}
	if fault == "" {
		return
	}
	missing := "nothing: every required document is there and every section opens"
	if fault == forwardNotReached {
		missing = "the walk found no document hub on CDC's home"
	} else if len(res.HubMissing) > 0 {
		missing = strings.Join(res.HubMissing, "; ")
	}
	if rl, ok := st.(store.RunLog); ok {
		_ = rl.RecordJobEvent(ctx, store.JobEvent{At: now, JobID: "hub-forward-" + fp[:8], Tenant: "cdc-test", Step: "hub_forward", Outcome: store.OutcomeCompleted,
			WaitPage: "56", Error: fmt.Sprintf("%q is %s on %s; the hub shows as missing: %s", cgp.HubForwardLabel, fault, label, missing)})
	}
	if !due {
		return
	}
	subject := "pyPSX KYC: CDC's \"" + cgp.HubForwardLabel + "\" cannot be pressed on " + label
	text := fmt.Sprintf("The nightly walk of test account %s (form and documents saved, not submitted) found CDC's document hub with its %q button %s. A real applicant at the same point could not send their application.\n\nWhat the hub shows as missing: %s.\n\nIf CDC is right about what is missing, put it back on that account. If nothing is missing, CDC has changed something: check one real application before the next one is sent (known-issues #454, #453).\n\nYou are told when this starts and once a week while it lasts.\n",
		label, cgp.HubForwardLabel, map[string]string{ForwardDisabled: "disabled", ForwardAbsent: "not there", forwardNotReached: "not reached"}[fault], missing)
	alertOwner(ctx, subject, text)
}
