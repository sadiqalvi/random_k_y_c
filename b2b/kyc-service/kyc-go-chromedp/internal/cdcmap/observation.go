package cdcmap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
)

// Observation is the only CDC page evidence that may be persisted by the
// watcher. Never add HTML, URLs, labels, input values or free-form messages.
type Observation struct {
	Version         string            `json:"version"`
	Page            string            `json:"page"`
	Step            string            `json:"step,omitempty"`
	Controls        []ObservedControl `json:"controls"`
	Buttons         []string          `json:"buttons,omitempty"`
	ExpectedRequest string            `json:"expected_request,omitempty"`
	Flags           map[string]string `json:"flags,omitempty"`
	Outcome         string            `json:"outcome,omitempty"`
	RedirectPage    string            `json:"redirect_page,omitempty"`
	// Complete means the page's whole control set was inspected. Partial probes
	// must never produce removed-field events.
	Complete bool `json:"complete"`
	// Path is the page's address as read (CDC's route, no query). An address
	// the map does not know is an endpoint change.
	Path string `json:"path,omitempty"`
	// Details describe controls the map does not know yet: CDC's label and list,
	// so the agent can tell a personal question from a generic one (owner,
	// 2026-10-30). CDC's text only, digits and emails masked, never a value.
	Details []ControlDetail `json:"details,omitempty"`
	// After marks a render taken right after CDC refused a Proceed (or after a
	// draft save) for a missing tick (AfterProceed, AfterSave). A tick on it
	// that the map does not record as appearing after one is a change (owner,
	// 2026-10-30: pages without a tick show one once Proceed is pressed).
	After string `json:"after,omitempty"`
	// From is the known page a dialog was opened from (the walk's dialog
	// discovery, owner 2026-11-08): a new dialog's parent, from CDC itself.
	From string `json:"from,omitempty"`
	// AccountType is the type CDC showed for this session: "" or ASN for Sahulat,
	// NOR for Normal (normal.go). Set by the read-only walk and a proof.
	AccountType string `json:"account_type,omitempty"`
	// Documents is the hub's document list (page 56 only).
	Documents []ObservedDocument `json:"documents,omitempty"`
	// Submitted: CDC's home showed a submitted application for this session. CDC
	// then draws the form read-only, so a difference is that drawing, not a change
	// on the page an applicant fills in. Set by the read-only walk and a proof.
	Submitted bool `json:"submitted,omitempty"`
}

type ControlDetail struct {
	ID      string         `json:"id"`
	Label   string         `json:"label,omitempty"`
	Options []OptionDetail `json:"options,omitempty"`
}
type OptionDetail struct {
	Code  string `json:"code"`
	Label string `json:"label,omitempty"`
}

var maskDigits = regexp.MustCompile(`\d{4,}`)
var maskEmail = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)

// MaskText keeps CDC's wording but never a number long enough to be an
// identity, a phone or an account, nor an email address.
func MaskText(s string) string {
	s = maskEmail.ReplaceAllString(s, "<email>")
	s = maskDigits.ReplaceAllString(s, "<n>")
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

type ObservedControl struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Required      bool   `json:"required"`
	Readonly      bool   `json:"readonly"`
	Visible       bool   `json:"visible"`
	OptionsDigest string `json:"options_digest,omitempty"`
}
type Change struct {
	Kind    string `json:"kind"`
	Control string `json:"control,omitempty"`
	// Account is NOR for a change seen on a Normal account's reading. It holds
	// nobody (AnyBlocking): pyPSX opens Sahulat accounts only.
	Account string `json:"account,omitempty"`
	// Submitted marks a change only a submitted application's reading showed. It is
	// recorded and holds nobody (AnyBlocking; owner, 2026-11-24): on 2026-11-24 the
	// first walk of a test account after its submission held pages 52 and 55 for
	// everyone (known-issues #465).
	Submitted bool `json:"submitted,omitempty"`
}

var stepID = regexp.MustCompile(`^(?:[1-9][0-9]{0,3})(?:\.[0-9]+)?$`)
var digestID = regexp.MustCompile(`^[a-f0-9]{64}$`)
var controlKinds = map[string]bool{"text": true, "hidden": true, "select": true, "select-one": true, "select-multiple": true, "textarea": true, "checkbox": true, "radio": true, "password": true, "email": true, "tel": true, "number": true, "date": true, "file": true, "input": true}

func (o Observation) Validate() error {
	if o.After != "" && o.After != AfterProceed && o.After != AfterSave {
		return errors.New("invalid CDC observation")
	}
	if !digestID.MatchString(o.Version) || !pageID.MatchString(o.Page) || (o.Step != "" && !stepID.MatchString(o.Step)) || len(o.Controls) > 250 || len(o.Buttons) > 50 {
		return errors.New("invalid CDC observation")
	}
	seen := map[string]bool{}
	for _, c := range o.Controls {
		if !identifier.MatchString(c.ID) || len(c.ID) > 96 || !controlKinds[c.Kind] || seen[c.ID] || (c.OptionsDigest != "" && !digestID.MatchString(c.OptionsDigest)) {
			return errors.New("invalid CDC observation control")
		}
		seen[c.ID] = true
	}
	for _, button := range o.Buttons {
		if !identifier.MatchString(button) {
			return errors.New("invalid CDC button")
		}
	}
	if o.ExpectedRequest != "" && !identifier.MatchString(o.ExpectedRequest) {
		return errors.New("invalid CDC expected request")
	}
	for flag, status := range o.Flags {
		if !identifier.MatchString(flag) || (status != "verified" && status != "needed" && status != "missing") {
			return errors.New("invalid CDC flag")
		}
	}
	switch o.Outcome {
	case "", "success", "validation", "challenge", "expired", "unknown":
	default:
		return errors.New("invalid CDC outcome")
	}
	if o.RedirectPage != "" && !pageID.MatchString(o.RedirectPage) {
		return errors.New("invalid CDC redirect page")
	}
	if o.Path != "" && !pagePath.MatchString(o.Path) {
		return errors.New("invalid CDC observed address")
	}
	if o.AccountType != "" && o.AccountType != "ASN" && o.AccountType != AccountNormal {
		return errors.New("invalid CDC account type")
	}
	if len(o.Documents) > 40 {
		return errors.New("invalid CDC document list")
	}
	for _, d := range o.Documents {
		if (d.Page != "" && !pageID.MatchString(d.Page)) || len(d.Label) > 200 || d.Label != MaskText(d.Label) {
			return errors.New("invalid CDC document row")
		}
	}
	if len(o.Details) > 60 {
		return errors.New("invalid CDC control details")
	}
	for _, d := range o.Details {
		if !identifier.MatchString(d.ID) || len(d.Label) > 200 || len(d.Options) > 300 || d.Label != MaskText(d.Label) {
			return errors.New("invalid CDC control detail")
		}
		for _, opt := range d.Options {
			if len(opt.Code) > 64 || len(opt.Label) > 200 || opt.Label != MaskText(opt.Label) || strings.ContainsAny(opt.Code, "<>\r\n") {
				return errors.New("invalid CDC option detail")
			}
		}
	}
	return nil
}

// Detect uses no model. Conditional/hidden controls are not treated as removed:
// absence is actionable only for a required visible control in the exact step.
func Detect(s *Snapshot, o Observation) ([]Change, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	if o.Version != s.Version() {
		return nil, errors.New("CDC observation version mismatch")
	}
	account := ""
	if o.AccountType == AccountNormal {
		account = AccountNormal
	}
	p, ok := s.Page(o.Page)
	if !ok {
		return []Change{{Kind: "new_page", Account: account}}, nil
	}
	if p.Outside {
		return []Change{}, nil // off the account-opening path (Page.Outside)
	}
	// The shape this reading is compared with: the Normal one where the map has
	// read that step on a Normal account, else the step's own. A Sahulat reading
	// only ever uses the step's own.
	step := VariantKey(account, o.Step)
	if !stepMapped(p, step) {
		step = o.Step
	}
	changes := []Change{}
	seen := map[string]bool{}
	known := map[string]Field{}
	conditional := map[string]bool{}
	for _, rule := range p.Conditions {
		for _, group := range [][]string{rule.Reveals, rule.Required, rule.Readonly} {
			for _, id := range group {
				conditional[id] = true
			}
		}
	}
	for _, f := range p.Fields {
		known[f.Name] = f
		// An old name CDC used for this field is the same field (never deleted).
		for _, alias := range f.Aliases {
			known[alias] = f
		}
	}
	// The page drawn read-only for a submitted application (ReadOnlyView):
	// the editable fields are not expected, so they are not compared.
	readOnly := false
	for _, rule := range p.Conditions {
		if rule.Controller != ReadOnlyView {
			continue
		}
		for _, c := range o.Controls {
			if containsString(rule.Reveals, c.ID) {
				readOnly = true
			}
		}
	}
	for _, c := range o.Controls {
		seen[c.ID] = true
		f, exists := known[c.ID]
		if exists {
			seen[f.Name] = true
			if conditional[f.Name] {
				conditional[c.ID] = true
			}
		}
		// A tick that CDC rendered only after refusing a Proceed (or a save).
		// New: tick_after_proceed. Known but not recorded as appearing after
		// one: known_tick_after_proceed (the box used to be there at once).
		if o.After != "" && c.Kind == "checkbox" && c.Visible {
			if !exists {
				changes = append(changes, Change{Kind: "tick_after_proceed", Control: c.ID})
				continue
			}
			if f.AppearsAfter == "" {
				changes = append(changes, Change{Kind: "known_tick_after_proceed", Control: f.Name})
				continue
			}
		}
		if !exists {
			if c.Visible && c.Kind != "hidden" {
				changes = append(changes, Change{Kind: "field_added", Control: c.ID})
			}
			continue
		}
		if readOnly {
			continue
		}
		// CDC now asks a Sahulat applicant what it asked only on a Normal account.
		// The save that sends it is reviewed code, so it holds like a moved question.
		if f.NormalOnly && account == "" && c.Visible && c.Kind != "hidden" {
			changes = append(changes, Change{Kind: "field_moved", Control: c.ID})
			continue
		}
		// A control the map knows only from Normal pages, drawn on a mapped Sahulat
		// step: the mobile's Belongs To and the relative's fields (known-issues #432;
		// owner, 2026-11-20: Sahulat has none today and CDC may bring it back). pyPSX
		// fills them on either account type where CDC draws them, so this is reported
		// to the owner, not held (Blocking).
		if account == "" && c.Visible && c.Kind != "hidden" && stepMapped(p, step) && onlyOnNormal(f) {
			changes = append(changes, Change{Kind: "normal_field_on_sahulat", Control: c.ID})
			continue
		}
		// A control the map records only on other sub-steps now on this one
		// (2026-10-30, form list). Checked only where the map records this
		// sub-step at all, so an unmapped step (known-issues #229) is not "moved".
		if _, here := f.Variants[step]; !here && o.Step != "" && recordedElsewhere(f, account) && c.Visible && c.Kind != "hidden" && !conditional[c.ID] && stepMapped(p, step) {
			changes = append(changes, Change{Kind: "field_moved", Control: c.ID})
			continue
		}
		if before, ok := f.Variants[step]; ok && c.Visible && before.Visible && !conditional[c.ID] {
			if before.Required != c.Required {
				changes = append(changes, Change{Kind: "required_changed", Control: c.ID})
			}
			if before.Kind != "" && before.Kind != c.Kind && !(before.Kind == "select" && c.Kind == "select-one") {
				changes = append(changes, Change{Kind: "kind_changed", Control: c.ID})
			}
			if before.OptionsDigest != "" && c.OptionsDigest != "" && before.OptionsDigest != c.OptionsDigest && !containsString(before.KnownDigests, c.OptionsDigest) {
				changes = append(changes, Change{Kind: "options_changed", Control: c.ID})
			}
		}
	}
	if o.Complete && !readOnly {
		for _, f := range p.Fields {
			// A tick CDC draws only after a refused Proceed is not on a first
			// render: missing there is how it works, not a removal.
			if f.AppearsAfter != "" && o.After == "" {
				continue
			}
			if before, ok := f.Variants[step]; ok && before.Required && before.Visible && !seen[f.Name] && !conditional[f.Name] {
				changes = append(changes, Change{Kind: "field_removed", Control: f.Name})
			}
		}
	}
	changes = append(changes, documentChanges(p, o)...)
	if o.Outcome == "unknown" {
		changes = append(changes, Change{Kind: "new_message"})
	}
	// Endpoint change: CDC served this page from an address the map does not
	// know (current or previous). A signed dialog's query is CDC's own, but its
	// route (the slug, e.g. upload-cnic-front) is in the map since 2026-10-30.
	if o.Path != "" && p.Path != "" && o.Path != p.Path && !containsString(p.PreviousPaths, o.Path) {
		changes = append(changes, Change{Kind: "address_changed", Control: o.Path[strings.LastIndex(o.Path, "/")+1:]})
	}
	// Page order (plan 3.2). Only checked where the map records where the page
	// leads; a redirect to the same page is its next sub-step.
	if o.RedirectPage != "" && o.RedirectPage != o.Page && len(p.Next) > 0 {
		expected := false
		for _, next := range p.Next {
			if next == o.RedirectPage {
				expected = true
			}
		}
		if !expected {
			changes = append(changes, Change{Kind: "redirect_changed", Control: o.RedirectPage})
		}
	}
	if o.ExpectedRequest != "" && len(o.Buttons) > 0 {
		names := map[string]bool{o.ExpectedRequest: true}
		for _, a := range p.Actions {
			if a.Request == o.ExpectedRequest {
				for _, alt := range a.Alternatives {
					names[alt] = true
				}
			}
		}
		found := false
		for _, button := range o.Buttons {
			if names[button] {
				found = true
			}
		}
		if !found {
			changes = append(changes, Change{Kind: "button_changed", Control: o.ExpectedRequest})
		}
	}
	// A page whose items the map has never recorded (139, a new account's profile
	// start, only reached by a finished sign-up): what it shows is a first reading,
	// recorded and assessed, and nobody is held on it. Otherwise the first beta
	// tester to create an account would wait there (2026-11-07).
	if len(p.Fields) == 0 {
		for i := range changes {
			if changes[i].Kind == "field_added" {
				changes[i].Kind = "first_reading"
			}
		}
	}
	for i := range changes {
		changes[i].Account, changes[i].Submitted = account, o.Submitted
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Kind == changes[j].Kind {
			return changes[i].Control < changes[j].Control
		}
		return changes[i].Kind < changes[j].Kind
	})
	return changes, nil
}

// RealOptions drops the empty "choose one" entry of a list before its digest:
// CDC shows it or not by profile (2026-10-29: gender had it in the capture and not
// on a Sahulat profile whose gender NADRA had filled), and it is not a choice.
func RealOptions(options []string) []string {
	out := make([]string, 0, len(options))
	for _, o := range options {
		if strings.TrimSpace(o) != "" {
			out = append(out, o)
		}
	}
	return out
}

// Blocking reports whether a change must hold writes to its page (plan 3.3).
// A rule change (a CDC flag behaving differently) and a page-order change do
// not: the flow already follows CDC's own flags and redirects (cdc_checks), and
// page 50's flags differ by applicant (a SIM registered to someone else's CNIC
// is not verified by CDC), so holding on them would stop people for nothing.
// An address change does not either: CDC serves some pages under route
// aliases (the document hub is reached as 67 and renders 56), and a page that
// really moved fails its navigation anyway.
// They are recorded, assessed and reported to the owner. Structural changes keep
// holding, as they did before 2026-10-29.
//
// A known tick that CDC now shows only after Proceed does not hold either: the
// submit already presses again with the tick once (cgp.mappedSubmit), so the
// map only learns when the box appears. A new tick does hold: nobody has
// answered it yet.
//
// A document change does not hold either: the hub is not written, and a row with
// no upload mapping already goes to review (journey.Documents).
func Blocking(kind string) bool {
	return kind != "flag_changed" && kind != "redirect_changed" && kind != "address_changed" && kind != "known_tick_after_proceed" && kind != "document_added" && kind != "document_rule_changed" && kind != "first_reading" && kind != "normal_field_on_sahulat"
}

// cityLists are CDC's lists of about 400 cities. A change of one is recorded, assessed
// and reported, and holds nobody (owner, 2026-12-22, known-issues #556): CDC wrote one
// city's code (Tandlianwala) as 401, 0401 or both on 2026-12-08, 12-19 and 12-22, and
// each time every applicant's page 52 would have waited for a list that was right for
// them. A person whose own city CDC dropped is refused by CDC on their own save. Every
// other list still holds its page: its codes decide what the form asks next.
var cityLists = map[string]bool{"P52_CURRENT_MAILING_CITY": true, "P54_EMPLOYER_CITY": true}

func cityListChange(c Change) bool { return c.Kind == "options_changed" && cityLists[c.Control] }

// AnyBlocking reports whether one of the changes holds the page.
func AnyBlocking(changes []Change) bool {
	for _, c := range changes {
		// A change only a Normal account showed holds nobody: no job is on that
		// path (normal.go). Nor does one only a submitted application showed: that
		// page is read-only, so nobody is writing it.
		if c.Account == "" && !c.Submitted && Blocking(c.Kind) && !cityListChange(c) {
			return true
		}
	}
	return false
}

// CompareFlags compares one test identity's page-50 flags between two
// read-only walks. The walk changes nothing, so any difference was made by CDC:
// a rule change such as the 2026-10-27/28 email and mobile auto-verification.
// Only test identities are compared; applicants' flags differ by person.
func CompareFlags(previous, current map[string]string) []Change {
	var out []Change
	for flag, before := range previous {
		if now, ok := current[flag]; ok && now != before {
			out = append(out, Change{Kind: "flag_changed", Control: flag})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Control < out[j].Control })
	return out
}

func ChangeID(version, page string, changes []Change) string {
	b, _ := json.Marshal(struct {
		Version, Page string
		Changes       []Change
	}{version, page, changes})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// HoldError is deliberately distinct from a CDC rejection or a worker retry.
type HoldError struct{ Page string }

const WaitingDetail = "CDC has changed its page. We are updating; your application will continue automatically."

func (e *HoldError) Error() string { return WaitingDetail }

type Observer interface {
	Observe(context.Context, Observation) error
	BeforeWrite(context.Context, string) error
}
type observerKey struct{}

func WithObserver(ctx context.Context, o Observer) context.Context {
	return context.WithValue(ctx, observerKey{}, o)
}
func ObserverFrom(ctx context.Context) Observer {
	o, _ := ctx.Value(observerKey{}).(Observer)
	return o
}

// Walk reads only explicitly supplied reachable pages. There is no submit or
// fill capability in this interface. Login/session acquisition stays with the caller.
type PageReader interface {
	ObservePage(context.Context, string) (Observation, error)
}

func Walk(ctx context.Context, r PageReader, observer Observer, pages []string) error {
	for _, page := range pages {
		if !pageID.MatchString(page) {
			return errors.New("invalid CDC walk page")
		}
		o, err := r.ObservePage(ctx, page)
		if err != nil {
			return err
		}
		if o.Page != page {
			return errors.New("CDC walk landed on another page")
		}
		if err := observer.Observe(ctx, o); err != nil {
			return err
		}
	}
	return nil
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// stepMapped reports whether the map records any control on this sub-step.
// recordedElsewhere: the map records this field's shape on some sub-step that can
// apply to this reading. A shape only a Normal account has says nothing about
// where a Sahulat page draws the field.
func recordedElsewhere(f Field, account string) bool {
	for key := range f.Variants {
		if account == AccountNormal || !IsNormalStep(key) {
			return true
		}
	}
	return false
}

// onlyOnNormal: the map has read this control, and only on Normal pages.
func onlyOnNormal(f Field) bool {
	for key := range f.Variants {
		if !IsNormalStep(key) {
			return false
		}
	}
	return len(f.Variants) > 0
}

func stepMapped(p Page, step string) bool {
	for _, f := range p.Fields {
		if _, ok := f.Variants[step]; ok {
			return true
		}
	}
	return false
}
