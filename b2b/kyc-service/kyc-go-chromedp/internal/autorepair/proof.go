package autorepair

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Identity is one entry of the local TEST_IDS_FILE. The password never leaves
// the process: the ledger stores only Fingerprint, Label and Stage.
type Identity struct {
	Label       string
	Stage       string
	CNIC        string
	Password    string
	Fingerprint string
	// PasswordFrom opens the password only when a proof signs in, for a test
	// account whose CDC password pyPSX already keeps encrypted (2026-10-30: the
	// owner does not know it, and a plain file would expose it). Password wins.
	PasswordFrom func(context.Context) (string, error) `json:"-"`
}

// LiveReader signs in as a test identity and reads pages without writing
// (plan 3.6 step 2). The snapshot is the candidate: readings carry its version.
type LiveReader interface {
	ReadPages(ctx context.Context, id Identity, candidate *cdcmap.Snapshot, pages []string) ([]cdcmap.Observation, error)
}

// WriteProver completes the changed step on a test identity and checks CDC's
// own answer (plan 3.6 step 3). It writes to CDC, so it is off unless the owner
// enables it (KYC_REPAIR_WRITE_PROOF). No implementation ships yet.
type WriteProver interface {
	ProveWrite(ctx context.Context, id Identity, candidate *cdcmap.Snapshot, page string) error
}

// Stage results, stored on the repair.
type StageResult struct {
	Stage    int    `json:"stage"`
	Passed   bool   `json:"passed"`
	Skipped  bool   `json:"skipped,omitempty"`
	Identity string `json:"identity,omitempty"`
	Detail   string `json:"detail"`
}

// PageStages says which identity stages still show each page in a state a
// reading means something for (CDC_PROTECTED I10: a verified page-50 channel
// loses its button; D7: page 62 opens only after approval; D8: page 86 only
// after the answers are saved). "unknown" identities are tried for reads only.
var PageStages = map[string][]string{
	"50": {store.StageRegistered},
	"52": {store.StageIdentityVerified, store.StageFormSaved},
	"54": {store.StageIdentityVerified, store.StageFormSaved},
	"55": {store.StageIdentityVerified, store.StageFormSaved},
	"56": {store.StageIdentityVerified, store.StageFormSaved},
	// 2026-10-30 live: CDC opens 62 from the document hub ("Submit Asset Class")
	// once the form is saved, before any approval (known-issues #252).
	"62":  {store.StageApproved, store.StageFormSaved},
	"86":  {store.StageFormSaved},
	"63":  {store.StageFresh},
	"65":  {store.StageFresh},
	"66":  {store.StageFresh},
	"113": {store.StageRegistered},
	"139": {store.StageRegistered},
}

// StagesFor falls back to the document stages for upload dialogs and to any
// signed-in stage for the rest.
func StagesFor(page string) []string {
	if s, ok := PageStages[page]; ok {
		return s
	}
	if page >= "67" && page <= "82" || page >= "116" && page <= "120" {
		return PageStages["56"]
	}
	return []string{store.StageRegistered, store.StageIdentityVerified, store.StageFormSaved, store.StageSubmitted, store.StageApproved, store.StageBrokerDone}
}

// pickIdentities orders the identities that can show page: exact stage first,
// then "unknown" ones (read proofs only). Fresh identities are never used for
// reads: a sign-up page proof spends one, and only a write proof does that.
func pickIdentities(ids []Identity, page string, write bool) []Identity {
	var exact, unknown []Identity
	for _, id := range ids {
		if id.Password == "" && id.Stage != store.StageFresh {
			continue
		}
		if contains(StagesFor(page), id.Stage) && (id.Stage != store.StageFresh || write) {
			exact = append(exact, id)
		} else if id.Stage == store.StageUnknown && !write {
			unknown = append(unknown, id)
		}
	}
	return append(exact, unknown...)
}

// Replay is stage 1: the candidate must show no difference against CDC's
// recorded readings of the changed page that showed the change, and every
// newer reading. It never contacts CDC.
func Replay(base, candidate *cdcmap.Snapshot, page string, evidence []Evidence, readings []cdcmap.Observation, mapFor func(string) *cdcmap.Snapshot) StageResult {
	r := StageResult{Stage: 1}
	if len(evidence) == 0 {
		r.Detail = "no change evidence"
		return r
	}
	checked := 0
	for _, ev := range evidence {
		if !ev.Found {
			r.Detail = "a change has no recorded reading"
			return r
		}
		o := ev.Reading
		o = retarget(o, base, candidate)
		changes, err := cdcmap.Detect(candidate, o)
		if err != nil {
			r.Detail = err.Error()
			return r
		}
		if len(changes) > 0 {
			r.Detail = fmt.Sprintf("the reading of page %s still differs: %s", page, describe(changes))
			return r
		}
		checked++
	}
	// Newer readings of the same page must not differ either: the candidate
	// must not trade one difference for another.
	for _, reading := range readings {
		if reading.Page != page || !reading.Complete {
			continue
		}
		o := retarget(reading, mapFor(reading.Version), candidate)
		before, _ := cdcmap.Detect(base, retarget(reading, mapFor(reading.Version), base))
		after, err := cdcmap.Detect(candidate, o)
		if err != nil {
			continue
		}
		for _, c := range after {
			if !hasChange(before, c) {
				r.Detail = fmt.Sprintf("the candidate adds a difference on page %s: %s", page, describe([]cdcmap.Change{c}))
				return r
			}
		}
		checked++
	}
	r.Passed = true
	r.Detail = fmt.Sprintf("%d recorded readings of page %s match the candidate", checked, page)
	return r
}

func hasChange(list []cdcmap.Change, c cdcmap.Change) bool {
	for _, x := range list {
		if x == c {
			return true
		}
	}
	return false
}

func describe(changes []cdcmap.Change) string {
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		parts = append(parts, strings.TrimSpace(c.Kind+" "+c.Control))
	}
	return strings.Join(parts, ", ")
}

var errNoIdentity = errors.New("no test identity at the needed stage")

// LiveRead is stage 2: sign in as a test identity that still shows the page and
// read it with the candidate. Only readings that reached the page count.
//
// The test account is walked in full with the candidate map (owner, 2026-11-08:
// "after the new map is added it must run the id's again to check if the whole
// process has been correctly done"). Besides the changed page, every other page
// the walk reads must not differ from the candidate in any way it did not
// already differ from base: a fix that breaks another page fails here.
func LiveRead(ctx context.Context, reader LiveReader, ids []Identity, base, candidate *cdcmap.Snapshot, page string, evidence []Evidence) (StageResult, *Identity, error) {
	r := StageResult{Stage: 2}
	tried := 0
	for _, id := range pickIdentities(ids, page, false) {
		tried++
		readings, err := reader.ReadPages(ctx, id, candidate, nil)
		if err != nil {
			r.Detail = "live read failed for " + id.Label + ": " + err.Error()
			continue
		}
		var match *cdcmap.Observation
		for i := range readings {
			o := readings[i]
			if o.Page != page || !o.Complete {
				continue
			}
			if needsStep(evidence) != "" && o.Step != needsStep(evidence) {
				continue
			}
			// A Normal account's change is proved on a Normal account, and a
			// Sahulat change on a Sahulat one: the two draw the page differently.
			if (needsAccount(evidence) == cdcmap.AccountNormal) != (o.AccountType == cdcmap.AccountNormal) {
				continue
			}
			// A submitted application's read-only drawing proves nothing about the
			// page an applicant fills in (2026-11-24: phone-6301, stage form_saved in
			// the ledger but submitted on CDC, would have "proved" page 52's fix).
			if o.Submitted {
				continue
			}
			match = &o
			break
		}
		if match == nil {
			r.Detail = "page " + page + " was not reachable for " + id.Label + " (stage " + id.Stage + ")"
			continue
		}
		o := *match
		o.ExpectedRequest = expectedFor(evidence, candidate, page)
		if o.ExpectedRequest != "" && len(o.Buttons) == 0 {
			r.Detail = "the page showed no buttons for " + id.Label
			continue
		}
		changes, err := cdcmap.Detect(candidate, o)
		if err != nil {
			return r, nil, err
		}
		r.Identity = id.Label
		if len(changes) > 0 {
			r.Detail = "CDC's live page still differs from the candidate: " + describe(changes)
			return r, &id, nil
		}
		if broken := regressions(base, candidate, page, readings); broken != "" {
			r.Detail = "the candidate changes how another page reads: " + broken
			return r, &id, nil
		}
		r.Passed = true
		r.Detail = fmt.Sprintf("CDC's live page %s matches the candidate, and the whole walk of %s (%d pages) reads no new difference (read only)", page, id.Label, len(readings))
		return r, &id, nil
	}
	if tried == 0 {
		return r, nil, errNoIdentity
	}
	if r.Detail == "" {
		r.Detail = "no identity reached the page"
	}
	return r, nil, errNoIdentity
}

// needsAccount is the account type the evidence was read on ("" for Sahulat).
func needsAccount(evidence []Evidence) string {
	for _, ev := range evidence {
		if ev.Found && ev.Change.Account != "" {
			return ev.Change.Account
		}
	}
	return ""
}

// needsStep is the sub-step the evidence was read on; a live reading of another
// sub-step proves nothing about it.
func needsStep(evidence []Evidence) string {
	for _, ev := range evidence {
		if ev.Found && ev.Reading.Step != "" {
			return ev.Reading.Step
		}
	}
	return ""
}

// expectedFor is the button the candidate expects, when the evidence named one.
func expectedFor(evidence []Evidence, candidate *cdcmap.Snapshot, page string) string {
	for _, ev := range evidence {
		if ev.Found && ev.Reading.ExpectedRequest != "" {
			return ev.Reading.ExpectedRequest
		}
	}
	return ""
}

// refreshIdentities adds the owner's current database accounts to the fixed
// ones, once per tick; a fingerprint already present is not added twice. A
// failed read keeps the last list.
func (r *Runner) refreshIdentities(ctx context.Context) {
	if r.IdentitySource == nil {
		return
	}
	if !r.fixedSet {
		r.fixedIdentities, r.fixedSet = append([]Identity(nil), r.Identities...), true
	}
	more, err := r.IdentitySource(ctx)
	if err != nil {
		r.logf("test accounts not read: %v", err)
		return
	}
	ids := append([]Identity(nil), r.fixedIdentities...)
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id.Fingerprint] = true
	}
	for _, id := range more {
		if !seen[id.Fingerprint] {
			seen[id.Fingerprint] = true
			ids = append(ids, id)
		}
	}
	r.Identities = ids
}

// regressions lists pages (other than page) where a reading differs from the
// candidate in a way it did not differ from base.
func regressions(base, candidate *cdcmap.Snapshot, page string, readings []cdcmap.Observation) string {
	if base == nil {
		return ""
	}
	var out []string
	for _, o := range readings {
		if o.Page == page || !o.Complete {
			continue
		}
		after, err := cdcmap.Detect(candidate, retarget(o, nil, candidate))
		if err != nil || len(after) == 0 {
			continue
		}
		before, _ := cdcmap.Detect(base, retarget(o, nil, base))
		known := map[cdcmap.Change]bool{}
		for _, c := range before {
			known[c] = true
		}
		for _, c := range after {
			if !known[c] {
				out = append(out, "page "+o.Page+" "+c.Kind+" "+c.Control)
			}
		}
	}
	if len(out) > 5 {
		out = append(out[:5], "...")
	}
	return strings.Join(out, ", ")
}
