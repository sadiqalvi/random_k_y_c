package contracts

import (
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Verdicts. Evaluate is pure: it reads only the evidence it is given and never
// talks to CDC, so a missing reading is "unread", never a guess.
const (
	// VerdictProven: every check of the account type's proof held.
	VerdictProven = "proven"
	// VerdictPending: only the async check is not there yet (CDC answers late).
	VerdictPending = "pending"
	// VerdictFailed: a check was read and does not hold.
	VerdictFailed = "failed"
	// VerdictUnread: something the proof needs was not read (or not drawn).
	VerdictUnread = "unread"
	// VerdictRefused: CDC answered the press with an error.
	VerdictRefused = "refused"
	// VerdictPreconditionFailed: the press must not be made.
	VerdictPreconditionFailed = "precondition_failed"
)

// Check statuses. Missing: the page was read and the item is not on it (the
// nightly walk's proof_item_missing).
const (
	StatusProven  = "proven"
	StatusPending = "pending"
	StatusFailed  = "failed"
	StatusUnread  = "unread"
	StatusMissing = "missing"
	StatusUnknown = "unknown" // a precondition the caller could not say
)

// Evidence is what pyPSX read around one press. Nothing in it is sent anywhere.
type Evidence struct {
	// AccountType as CDC showed it ("" is Sahulat); for 113 the type being saved.
	AccountType string
	// State: facts the caller knows (cdc_profile_exists, signed_in, ...).
	State map[string]bool
	// Before: readings taken before the press (preconditions).
	Before []Reading
	// Answered: CDC answered the press. Refused: with an error.
	Answered bool
	Refused  bool
	// Message is CDC's success message.
	Message string
	// Redirect is where CDC sent the press.
	Redirect *Location
	// After: readings taken after the press (proofs).
	After []Reading
	// Home: CDC's home rows read after the press.
	Home []HomeRow
	// Hub: the document hub's rows by slot page: true when a file is listed.
	Hub map[string]bool
	// Slot: the upload dialog the action ran on.
	Slot string
	// Sent: the editable items sent (readback_match).
	Sent map[string]string
}

// Reading is one page render: the items drawn and their values. Locked items
// (CDC's own read-only values) are not compared by readback_match.
type Reading struct {
	Page   string
	Step   string // "50.4"; "" for a page without sub-steps
	Items  map[string]string
	Locked map[string]bool
}

type Location struct{ Page, Step string }

type HomeRow struct {
	Status           string
	HasTransactionID bool
}

// Result is a masked verdict: names, modes and CDC's flag codes, never a value a
// person typed.
type Result struct {
	Page          string        `json:"page"`
	Action        string        `json:"action"`
	Account       string        `json:"account"`
	Verdict       string        `json:"verdict"`
	PendingState  string        `json:"pending_state,omitempty"`
	BlocksSubmit  bool          `json:"blocks_submit"`
	Checks        []CheckResult `json:"checks,omitempty"`
	Preconditions []CheckResult `json:"preconditions,omitempty"`
	Next          []string      `json:"next,omitempty"`
	Version       string        `json:"version"`
}

type CheckResult struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Status string `json:"status"`
	Item   string `json:"item,omitempty"`
	// Got is CDC's value for a flag item, masked (cdcmap.MaskText) and short.
	Got string `json:"got,omitempty"`
	// HardFailure: a hard-failure pattern matched.
	HardFailure bool `json:"hard_failure,omitempty"`
}

// AccountOf is the proof key for a reading's account type.
func AccountOf(t string) string {
	if strings.EqualFold(strings.TrimSpace(t), Normal) {
		return Normal
	}
	return Sahulat
}

// Evaluate judges one press of page/action on the evidence. An action without a
// contract is unread (and logged by the caller): never proven by default.
func (s *Set) Evaluate(page, action string, ev Evidence) Result {
	acct := AccountOf(ev.AccountType)
	r := Result{Page: page, Action: action, Account: acct, Version: s.Version(), BlocksSubmit: true}
	a, ok := s.Action(page, action)
	if !ok {
		r.Verdict = VerdictUnread
		return r
	}
	proof, ok := a.Proof[acct]
	if !ok {
		r.Verdict = VerdictUnread
		return r
	}
	failedPre := false
	for _, p := range a.Preconditions {
		res := evalPrecondition(p, ev)
		r.Preconditions = append(r.Preconditions, res)
		failedPre = failedPre || res.Status == StatusFailed
	}
	if failedPre {
		r.Verdict = VerdictPreconditionFailed
		return r
	}
	if ev.Refused {
		r.Verdict = VerdictRefused
		return r
	}
	worst := StatusProven
	for _, c := range proof.AllOf {
		res := evalCheck(c, page, ev)
		if proof.Async != nil && proof.Async.Check == c.Name && res.Status == StatusFailed && !res.HardFailure && res.Got == proof.Async.PendingWhen {
			res.Status = StatusPending
		}
		r.Checks = append(r.Checks, res)
		worst = worse(worst, res.Status)
	}
	switch worst {
	case StatusProven:
		r.Verdict = VerdictProven
	case StatusPending:
		r.Verdict = VerdictPending
		r.PendingState = proof.Async.PendingState
	case StatusFailed:
		r.Verdict = VerdictFailed
	default:
		r.Verdict = VerdictUnread
	}
	r.BlocksSubmit = r.Verdict != VerdictProven
	// D4: an action whose proof CDC may answer late lets the application go on
	// while CDC has not answered (pending) or the answer was not drawn (unread).
	// An explicit failure (a hard-failure pattern, another check failed) keeps
	// blocking: the async rule never softens it (cross-gate audit, owner 2026-11-27;
	// until then any verdict but proven took the async BlocksSubmit).
	if proof.Async != nil && (r.Verdict == VerdictPending || r.Verdict == VerdictUnread) {
		r.BlocksSubmit = proof.Async.BlocksSubmit
	}
	if a.Next != nil {
		switch r.Verdict {
		case VerdictProven:
			r.Next = a.Next.OnProven
		case VerdictPending:
			r.Next = a.Next.OnPending
		case VerdictFailed:
			r.Next = a.Next.OnFailure
		}
	}
	return r
}

// worse orders statuses: failed, then not read, then pending, then proven.
func worse(a, b string) string {
	rank := map[string]int{StatusProven: 0, StatusPending: 1, StatusUnread: 2, StatusMissing: 2, StatusFailed: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func evalPrecondition(p Precondition, ev Evidence) CheckResult {
	res := CheckResult{Name: p.Type, Mode: p.Type, Item: p.Item, Status: StatusUnknown}
	switch p.Type {
	case PreStateEq:
		res.Name = p.Key
		if v, ok := ev.State[p.Key]; ok {
			res.Status = pass(v == *p.Value)
		}
	case PreItemNonEmpty, PreItemValue:
		rd, ok := find(ev.Before, p.ReadPage, p.ReadStep)
		if !ok {
			return res
		}
		v, drawn := rd.Items[p.Item]
		switch {
		case !drawn:
			res.Status = StatusMissing
		case p.Type == PreItemNonEmpty:
			res.Status = pass(strings.TrimSpace(v) != "")
		default:
			res.Status = pass(oneOf(v, p.Values))
			res.Got = mask(v)
		}
	}
	return res
}

func evalCheck(c Check, page string, ev Evidence) CheckResult {
	res := CheckResult{Name: c.Name, Mode: c.Mode, Item: c.Item, Status: StatusUnread}
	switch c.Mode {
	case ModeStepAdvanced:
		if ev.Redirect == nil || ev.Redirect.Page != c.ReadPage || ev.Redirect.Step == "" {
			return res // gone elsewhere, or no step named: CDC's answer did not say
		}
		res.Got = ev.Redirect.Step
		res.Status = pass(ev.Redirect.Step != c.FromStep)
	case ModeItemValue:
		rd, ok := find(ev.After, c.ReadPage, c.ReadStep)
		if !ok {
			return res
		}
		v, drawn := rd.Items[c.Item]
		if !drawn {
			res.Status = StatusMissing
			return res
		}
		res.Got = mask(v)
		res.Status = pass(oneOf(v, c.ExpectedValues))
		for _, it := range c.HardFailureItems {
			words := strings.ToLower(rd.Items[it])
			for _, pat := range c.HardFailurePatterns {
				if words != "" && strings.Contains(words, strings.ToLower(pat)) {
					res.Status, res.HardFailure = StatusFailed, true
				}
			}
		}
	case ModePageOpened, ModeLoginProbe:
		want, forbidden := c.Page, c.ForbiddenItemsAbsent
		if c.Mode == ModeLoginProbe {
			want, forbidden = "1", append([]string{"P9999_USERNAME"}, forbidden...)
		}
		rd, ok := find(ev.After, want, c.ReadStep)
		if !ok {
			switch {
			case ev.Redirect != nil && ev.Redirect.Page != "" && ev.Redirect.Page != want:
				res.Status, res.Got = StatusFailed, ev.Redirect.Page
			case ev.Redirect != nil && ev.Redirect.Page == want && len(c.RequiredItemsPresent) == 0 && len(forbidden) == 0:
				// CDC's redirect names the page and there is nothing on it to check.
				res.Status = StatusProven
			}
			return res
		}
		res.Status = StatusProven
		for _, it := range c.RequiredItemsPresent {
			if _, drawn := rd.Items[it]; !drawn {
				res.Status, res.Item = StatusFailed, it
			}
		}
		for _, it := range forbidden {
			if _, drawn := rd.Items[it]; drawn {
				res.Status, res.Item = StatusFailed, it
			}
		}
	case ModeReadbackMatch:
		rd, ok := find(ev.After, c.ReadPage, c.ReadStep)
		if !ok || len(ev.Sent) == 0 {
			return res
		}
		res.Status = StatusProven
		for _, it := range sortedKeys(ev.Sent) {
			if rd.Locked[it] {
				continue
			}
			got, drawn := rd.Items[it]
			switch {
			case !drawn:
				res.Status, res.Item = worse(res.Status, StatusMissing), it
			case strings.TrimSpace(got) != strings.TrimSpace(ev.Sent[it]):
				res.Status, res.Item = StatusFailed, it // never the values: they are the person's
			}
		}
	case ModeHubSlotPresent, ModeHubSlotAbsent:
		slot := c.Slot
		if slot == "" {
			slot = ev.Slot
		}
		listed, ok := ev.Hub[slot]
		if slot == "" || !ok {
			return res
		}
		res.Got = slot
		res.Status = pass(listed == (c.Mode == ModeHubSlotPresent))
	case ModeHomeRowStatus:
		if c.Page != "" && !openedPage(ev, c.Page) {
			if ev.Redirect != nil {
				res.Status = StatusFailed
			}
			return res
		}
		if ev.Home == nil {
			return res
		}
		res.Status = StatusFailed
		for _, row := range ev.Home {
			if containsAnyFold(row.Status, c.ExpectedStatuses) && (row.HasTransactionID || !c.RequireTransactionID) {
				res.Status, res.Got = StatusProven, mask(row.Status)
			}
		}
	case ModeSuccessMessage:
		if !ev.Answered && ev.Message == "" {
			return res
		}
		res.Status = pass(strings.Contains(strings.ToLower(ev.Message), strings.ToLower(c.Message)))
	case ModeNoRefusal:
		if ev.Answered {
			res.Status = pass(!ev.Refused)
		}
	}
	return res
}

// openedPage: the press landed on page (by CDC's redirect or a reading of it).
func openedPage(ev Evidence, page string) bool {
	if ev.Redirect != nil && ev.Redirect.Page == page {
		return true
	}
	_, ok := find(ev.After, page, "")
	return ok
}

// find returns the reading of page (and step, when given); with no step, the
// last reading of the page.
func find(list []Reading, page, step string) (Reading, bool) {
	var out Reading
	found := false
	for _, r := range list {
		if r.Page == page && (step == "" || r.Step == step) {
			out, found = r, true
		}
	}
	return out, found
}

func pass(ok bool) string {
	if ok {
		return StatusProven
	}
	return StatusFailed
}

func oneOf(v string, values []string) bool {
	v = strings.TrimSpace(v)
	for _, x := range values {
		if strings.EqualFold(v, x) {
			return true
		}
	}
	return false
}

func containsAnyFold(s string, subs []string) bool {
	s = strings.ToLower(s)
	for _, x := range subs {
		if strings.Contains(s, strings.ToLower(x)) {
			return true
		}
	}
	return false
}

// mask keeps a flag code readable (Y, N, disabled, tick_green.png) and nothing
// that could be a person's: digits and emails masked, the file name of an image
// only, 40 characters at most.
func mask(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.LastIndex(v, "/"); i >= 0 {
		v = v[i+1:]
	}
	v = cdcmap.MaskText(v)
	if len(v) > 40 {
		v = v[:40]
	}
	return v
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
