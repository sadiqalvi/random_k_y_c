// Package contracts holds the reviewed v2 contract of every CDC action pyPSX
// presses (KYC overhaul Phase 1): what must hold before the press, and what CDC
// must show afterwards for the press to count. A redirect is never proof on its
// own (known-issues #453; kyc-nightly-runs.md gap 1).
//
// One JSON file a page, in this folder, beside the map's pages/*.json and never
// inside them (overhaul ERRATA D6): cdcmap.Decode refuses unknown keys, also for
// maps read from the database, so a new key in a page file would leave a rollback
// to the previous image unable to read the active map (ERRATA E8). The contracts
// have their own version, are embedded in the binary only and are never stored.
//
// The contracts are machine-readable on purpose (owner, 2026-11-26, ERRATA D11):
// the partner API, Elements and the hosted page are all driven by the server, so
// a CDC change reaches them as data, not as new screen code.
package contracts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Account types a proof is keyed by. "" on a reading is Sahulat, as in cdcmap.
const (
	Sahulat = "ASN"
	Normal  = cdcmap.AccountNormal
)

// Where an action is defined: in the map's page file (its key, request and
// alternatives must match), or only in reviewed Go code (the eight actions the
// map does not hold, and page 87).
const (
	SourceMap = "map"
	SourceGo  = "go"
)

// Proof modes.
const (
	// ModeStepAdvanced: CDC sent the press to a later sub-step of the same page.
	ModeStepAdvanced = "step_advanced"
	// ModeItemValue: an item read after the press has one of the expected values.
	ModeItemValue = "item_value"
	// ModePageOpened: the page opened, with the required items and without the
	// forbidden ones.
	ModePageOpened = "page_opened"
	// ModeLoginProbe: a sign-in afterwards opens home (page 1) and not the login.
	ModeLoginProbe = "login_probe"
	// ModeReadbackMatch: every editable item sent reads back unchanged (items CDC
	// locked are not compared).
	ModeReadbackMatch = "readback_match"
	// ModeHubSlotPresent / ModeHubSlotAbsent: the document hub (page 56) lists a
	// file on the slot, or none.
	ModeHubSlotPresent = "hub_slot_present"
	ModeHubSlotAbsent  = "hub_slot_absent"
	// ModeHomeRowStatus: home shows an application row in one of the statuses.
	ModeHomeRowStatus = "home_row_status"
	// ModeSuccessMessage: CDC's own success message (as the map's Action.Success).
	ModeSuccessMessage = "success_message"
	// ModeNoRefusal: CDC answered the press without an error (the upload attach).
	ModeNoRefusal = "no_refusal"
)

var modes = map[string]bool{ModeStepAdvanced: true, ModeItemValue: true, ModePageOpened: true, ModeLoginProbe: true, ModeReadbackMatch: true, ModeHubSlotPresent: true, ModeHubSlotAbsent: true, ModeHomeRowStatus: true, ModeSuccessMessage: true, ModeNoRefusal: true}

// Precondition types.
const (
	PreStateEq      = "state_eq"
	PreItemNonEmpty = "item_non_empty"
	PreItemValue    = "item_value"
)

var methods = map[string]bool{"POST": true, "GET": true, "POST_MULTIPART": true}

// File is one page's contracts.
type File struct {
	Page     string `json:"page"`
	Reviewed string `json:"reviewed"`
	// OffMap: a page the map does not hold (87, CDC's congratulation dialog).
	OffMap bool `json:"off_map,omitempty"`
	// Path is CDC's route for an off-map page.
	Path    string            `json:"path,omitempty"`
	Note    string            `json:"note,omitempty"`
	Actions map[string]Action `json:"actions"`
}

// Action is one press (or one GET a press stands for) and its proof.
type Action struct {
	Request      string   `json:"request,omitempty"`
	Alternatives []string `json:"alternatives,omitempty"`
	// Label: a button pressed by its words, with no request of its own (the hub's
	// "Submit Asset Class", a delete dialog's confirm).
	Label string `json:"label,omitempty"`
	// RequestPattern: a request CDC names per render, read from the page (139's
	// Start_*), or a button the dialog names (a delete's confirm).
	RequestPattern string `json:"request_pattern,omitempty"`
	Source         string `json:"source"`
	// GoRef names the reviewed Go that presses it, or says why nothing does.
	GoRef        string   `json:"go_ref,omitempty"`
	Method       string   `json:"method"`
	AccountTypes []string `json:"account_types"`
	// RequiresFreshRender: pressed on a page rendered for this press.
	RequiresFreshRender bool `json:"requires_fresh_render,omitempty"`
	// NeverRerender: pressed on the page the browser is already on; a fresh render
	// can strand the codes (66 Register, CDC_PROTECTED P6, ERRATA E6).
	NeverRerender bool `json:"never_rerender,omitempty"`
	// SameSessionAs: must run in the same APEX session as that action (a code is
	// refused from another sign-in).
	SameSessionAs string `json:"same_session_as,omitempty"`
	// Protected: never pressed by pyPSX (CDC_PROTECTED; Submit_Update, ERRATA E5).
	Protected bool `json:"protected,omitempty"`
	// FinalSubmit: the press that sends the application to CDC.
	FinalSubmit bool `json:"is_final_submit,omitempty"`
	Draft       bool `json:"draft,omitempty"`
	// Pages are the dialog pages the action runs on when it is not the file's own
	// page (an upload on 67 to 120).
	Pages         []string         `json:"pages,omitempty"`
	Preconditions []Precondition   `json:"preconditions,omitempty"`
	Proof         map[string]Proof `json:"proof"`
	Next          *NextPages       `json:"next_pages,omitempty"`
	// Why: the evidence for this contract (a live read, a code path, an owner rule).
	Why string `json:"why"`
}

type Precondition struct {
	Type     string   `json:"type"`
	Key      string   `json:"key,omitempty"`
	Value    *bool    `json:"value,omitempty"`
	Item     string   `json:"item,omitempty"`
	ReadPage string   `json:"read_page,omitempty"`
	ReadStep string   `json:"read_step,omitempty"`
	Values   []string `json:"values,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// Proof: every check must hold. Async, when set, turns the named check's
// "not yet" value into pending instead of failed.
type Proof struct {
	AllOf []Check      `json:"all_of"`
	Async *AsyncPolicy `json:"async_policy,omitempty"`
}

type Check struct {
	Name     string `json:"name"`
	Mode     string `json:"mode"`
	ReadPage string `json:"read_page,omitempty"`
	// ReadStep is a map sub-step ("50.4"), never the account-type prefix.
	ReadStep string `json:"read_step,omitempty"`
	FromStep string `json:"from_step,omitempty"`

	Item                string   `json:"item,omitempty"`
	ExpectedValues      []string `json:"expected_values,omitempty"`
	DiagnosticItems     []string `json:"diagnostic_items,omitempty"`
	HardFailureItems    []string `json:"hard_failure_items,omitempty"`
	HardFailurePatterns []string `json:"hard_failure_patterns,omitempty"`

	Page                 string   `json:"page,omitempty"`
	RequiredItemsPresent []string `json:"required_items_present,omitempty"`
	ForbiddenItemsAbsent []string `json:"forbidden_items_absent,omitempty"`

	Message string `json:"message,omitempty"`
	// Slot for the hub modes; empty means the dialog the action ran on.
	Slot string `json:"slot,omitempty"`

	ExpectedStatuses     []string `json:"expected_statuses,omitempty"`
	RequireTransactionID bool     `json:"require_transaction_id,omitempty"`
}

// AsyncPolicy: CDC answers some checks late (the IBAN, #458).
type AsyncPolicy struct {
	Check string `json:"check"`
	// PendingWhen is the checked item's value that means CDC has not said yes.
	PendingWhen  string `json:"pending_when"`
	PendingState string `json:"pending_state"`
	// BlocksSubmit: false lets the application go on with a warning (D4).
	BlocksSubmit       bool  `json:"blocks_submit"`
	PollBackoffSeconds []int `json:"poll_backoff_seconds,omitempty"`
	MaxWaitHours       int   `json:"max_wait_hours,omitempty"`
}

// NextPages are sub-steps ("52.1"), not page ids: the sidecar is not bound by
// cdcmap's Page.Next (ERRATA E9).
type NextPages struct {
	OnProven  []string `json:"on_proven,omitempty"`
	OnPending []string `json:"on_pending,omitempty"`
	OnFailure []string `json:"on_failure,omitempty"`
}

// Set is a decoded, validated set of contract files. Accessors return copies.
type Set struct {
	files   map[string]File
	version string
}

var (
	pageID   = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
	stepID   = regexp.MustCompile(`^[1-9][0-9]{0,3}(?:\.[0-9]+)?$`)
	ident    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,95}$`)
	itemName = regexp.MustCompile(`^P[0-9]{1,4}_[A-Z0-9_]+$`)
	date     = regexp.MustCompile(`^20[0-9]{2}-[01][0-9]-[0-3][0-9]$`)
	cdcPath  = regexp.MustCompile(`^/cdc/cgp/r/centralized-gateway-portal/[a-z0-9-]+$`)
)

// Decode validates contract files. It never consults the map: CheckAgainst does.
func Decode(files ...[]byte) (*Set, error) {
	if len(files) == 0 || len(files) > 100 {
		return nil, errors.New("invalid CDC contract file count")
	}
	s := &Set{files: map[string]File{}}
	for _, raw := range files {
		var f File
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&f); err != nil {
			return nil, fmt.Errorf("invalid CDC contract JSON: %v", err)
		}
		if d.Decode(new(any)) != io.EOF {
			return nil, errors.New("trailing CDC contract data")
		}
		if err := validateFile(f); err != nil {
			return nil, fmt.Errorf("contract page %s: %w", f.Page, err)
		}
		if _, dup := s.files[f.Page]; dup {
			return nil, fmt.Errorf("duplicate contract page %s", f.Page)
		}
		s.files[f.Page] = f
	}
	b, err := json.Marshal(s.files)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	s.version = hex.EncodeToString(h[:])
	return s, nil
}

func validateFile(f File) error {
	if !pageID.MatchString(f.Page) {
		return errors.New("bad page id")
	}
	if !date.MatchString(f.Reviewed) {
		return errors.New("reviewed must be a date")
	}
	if f.OffMap != (f.Path != "") || f.Path != "" && !cdcPath.MatchString(f.Path) {
		return errors.New("an off-map page needs CDC's path, and only it")
	}
	if len(f.Actions) == 0 || len(f.Actions) > 50 {
		return errors.New("a contract file needs its actions")
	}
	for key, a := range f.Actions {
		if err := validateAction(f, key, a); err != nil {
			return fmt.Errorf("action %s: %w", key, err)
		}
	}
	return nil
}

func validateAction(f File, key string, a Action) error {
	if !ident.MatchString(key) {
		return errors.New("bad action key")
	}
	if a.Request != "" && !ident.MatchString(a.Request) {
		return errors.New("bad request")
	}
	if a.Request == "" && a.Label == "" && a.RequestPattern == "" && a.Method == "POST" {
		return errors.New("a POST needs a request, a label or a request pattern")
	}
	if len(a.Label) > 64 || strings.ContainsAny(a.Label, "<>") || len(a.RequestPattern) > 64 || strings.ContainsAny(a.RequestPattern, "<>") {
		return errors.New("bad label")
	}
	for _, alt := range a.Alternatives {
		if !ident.MatchString(alt) || alt == a.Request {
			return errors.New("bad alternative")
		}
	}
	if a.Source != SourceMap && a.Source != SourceGo {
		return errors.New("source must be map or go")
	}
	if a.Source == SourceGo && strings.TrimSpace(a.GoRef) == "" {
		return errors.New("an action defined in Go must name it (go_ref)")
	}
	if !methods[a.Method] {
		return errors.New("bad method")
	}
	if strings.TrimSpace(a.Why) == "" || len(a.Why) > 1200 || len(a.GoRef) > 300 {
		return errors.New("every contract says why, briefly")
	}
	if a.NeverRerender && a.RequiresFreshRender {
		return errors.New("never_rerender and requires_fresh_render contradict")
	}
	if a.SameSessionAs != "" {
		if _, ok := f.Actions[a.SameSessionAs]; !ok || a.SameSessionAs == key {
			return errors.New("same_session_as names no other action of this page")
		}
	}
	for _, p := range a.Pages {
		if !pageID.MatchString(p) {
			return errors.New("bad dialog page")
		}
	}
	if len(a.AccountTypes) == 0 {
		return errors.New("account_types is empty")
	}
	types := map[string]bool{}
	for _, t := range a.AccountTypes {
		if t != Sahulat && t != Normal || types[t] {
			return errors.New("bad account type")
		}
		types[t] = true
	}
	// Zero actions without a proof (cdc-map-v2-state-contract.md §6.2): one per
	// account type it runs on, and none for a type it does not.
	if len(a.Proof) != len(types) {
		return errors.New("one proof per account type")
	}
	for t, p := range a.Proof {
		if !types[t] {
			return fmt.Errorf("proof for %s, which the action does not run on", t)
		}
		if err := validateProof(f, p); err != nil {
			return fmt.Errorf("%s proof: %w", t, err)
		}
	}
	for _, pre := range a.Preconditions {
		if err := validatePrecondition(pre); err != nil {
			return err
		}
	}
	if n := a.Next; n != nil {
		for _, list := range [][]string{n.OnProven, n.OnPending, n.OnFailure} {
			for _, s := range list {
				if !stepID.MatchString(s) {
					return errors.New("bad next page")
				}
			}
		}
	}
	return nil
}

func validateProof(f File, p Proof) error {
	if len(p.AllOf) == 0 || len(p.AllOf) > 8 {
		return errors.New("empty proof")
	}
	names := map[string]Check{}
	for _, c := range p.AllOf {
		if !ident.MatchString(c.Name) {
			return errors.New("bad check name")
		}
		if _, dup := names[c.Name]; dup {
			return errors.New("duplicate check name")
		}
		names[c.Name] = c
		if err := validateCheck(c); err != nil {
			return fmt.Errorf("check %s: %w", c.Name, err)
		}
	}
	if a := p.Async; a != nil {
		c, ok := names[a.Check]
		if !ok || c.Mode != ModeItemValue {
			return errors.New("async_policy must name an item_value check")
		}
		if a.PendingWhen == "" || !ident.MatchString(a.PendingState) || len(a.PollBackoffSeconds) > 8 || a.MaxWaitHours < 0 || a.MaxWaitHours > 168 {
			return errors.New("bad async_policy")
		}
		for _, v := range c.ExpectedValues {
			if v == a.PendingWhen {
				return errors.New("pending_when is an expected value")
			}
		}
	}
	return nil
}

func validateCheck(c Check) error {
	if !modes[c.Mode] {
		return errors.New("unknown mode")
	}
	if c.ReadPage != "" && !pageID.MatchString(c.ReadPage) {
		return errors.New("bad read_page")
	}
	for _, s := range []string{c.ReadStep, c.FromStep} {
		if s == "" {
			continue
		}
		if !stepID.MatchString(s) || !strings.Contains(s, ".") || strings.Split(s, ".")[0] != c.ReadPage {
			return errors.New("a step must be a sub-step of read_page")
		}
	}
	for _, list := range [][]string{{c.Item}, c.DiagnosticItems, c.HardFailureItems, c.RequiredItemsPresent, c.ForbiddenItemsAbsent} {
		for _, it := range list {
			if it != "" && !itemName.MatchString(it) {
				return fmt.Errorf("bad item %q", it)
			}
		}
	}
	for _, s := range append(append([]string{c.Message}, c.ExpectedStatuses...), c.HardFailurePatterns...) {
		if len(s) > 120 || strings.ContainsAny(s, "<>") {
			return errors.New("bad text")
		}
	}
	switch c.Mode {
	case ModeStepAdvanced:
		if c.ReadPage == "" || c.FromStep == "" {
			return errors.New("step_advanced needs read_page and from_step")
		}
	case ModeItemValue:
		if c.ReadPage == "" || c.Item == "" || len(c.ExpectedValues) == 0 {
			return errors.New("item_value needs read_page, item and expected_values")
		}
		if len(c.HardFailurePatterns) > 0 && len(c.HardFailureItems) == 0 {
			return errors.New("hard_failure_patterns need hard_failure_items")
		}
	case ModePageOpened:
		if !pageID.MatchString(c.Page) {
			return errors.New("page_opened needs page")
		}
	case ModeLoginProbe:
		if c.Page != "" && c.Page != "1" {
			return errors.New("login_probe opens home")
		}
	case ModeReadbackMatch:
		if c.ReadPage == "" {
			return errors.New("readback_match needs read_page")
		}
	case ModeHubSlotPresent, ModeHubSlotAbsent:
		if c.Slot != "" && !pageID.MatchString(c.Slot) {
			return errors.New("bad slot")
		}
	case ModeHomeRowStatus:
		if len(c.ExpectedStatuses) == 0 {
			return errors.New("home_row_status needs expected_statuses")
		}
		if c.Page != "" && !pageID.MatchString(c.Page) {
			return errors.New("bad page")
		}
	case ModeSuccessMessage:
		if strings.TrimSpace(c.Message) == "" {
			return errors.New("success_message needs message")
		}
	}
	return nil
}

func validatePrecondition(p Precondition) error {
	switch p.Type {
	case PreStateEq:
		if !ident.MatchString(p.Key) || p.Value == nil {
			return errors.New("state_eq needs key and value")
		}
	case PreItemNonEmpty, PreItemValue:
		if !itemName.MatchString(p.Item) || !pageID.MatchString(p.ReadPage) {
			return errors.New("an item precondition needs item and read_page")
		}
		if p.ReadStep != "" && (!stepID.MatchString(p.ReadStep) || strings.Split(p.ReadStep, ".")[0] != p.ReadPage) {
			return errors.New("bad precondition read_step")
		}
		if p.Type == PreItemValue && len(p.Values) == 0 {
			return errors.New("item_value precondition needs values")
		}
	default:
		return errors.New("unknown precondition")
	}
	return nil
}

// Version is the SHA-256 of the contracts' canonical JSON, independent of the
// map's version.
func (s *Set) Version() string { return s.version }

// Pages lists the pages with contracts, in order.
func (s *Set) Pages() []string {
	ids := make([]string, 0, len(s.files))
	for id := range s.files {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// File returns a page's contracts (a copy).
func (s *Set) File(page string) (File, bool) {
	f, ok := s.files[page]
	if !ok {
		return File{}, false
	}
	b, _ := json.Marshal(f)
	var out File
	_ = json.Unmarshal(b, &out)
	return out, true
}

// Action returns one action's contract.
func (s *Set) Action(page, key string) (Action, bool) {
	f, ok := s.File(page)
	if !ok {
		return Action{}, false
	}
	a, ok := f.Actions[key]
	return a, ok
}

// Uncovered lists the map's actions ("page/key") that have no contract.
func (s *Set) Uncovered(snap *cdcmap.Snapshot) []string {
	var out []string
	for _, id := range snap.PageIDs() {
		p, _ := snap.Page(id)
		for key := range p.Actions {
			if a, ok := s.Action(id, key); !ok || a.Source != SourceMap {
				out = append(out, id+"/"+key)
			}
		}
	}
	sort.Strings(out)
	return out
}

// CheckAgainst cross-checks the contracts with a map: a map action's contract
// matches it, every item a contract reads is a field of its page, and an item read
// on a sub-step has a recorded shape there for every account type the proof is for.
func (s *Set) CheckAgainst(snap *cdcmap.Snapshot) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	for _, id := range s.Pages() {
		f := s.files[id]
		mp, inMap := snap.Page(id)
		if inMap == f.OffMap {
			add("page %s: off_map is %v but the map %s it", id, f.OffMap, map[bool]string{true: "has", false: "lacks"}[inMap])
			continue
		}
		for key, a := range f.Actions {
			if a.Source == SourceMap {
				m, ok := mp.Actions[key]
				if !ok {
					add("%s/%s: source map, but the map has no such action", id, key)
				} else if m.Request != a.Request || strings.Join(m.Alternatives, ",") != strings.Join(a.Alternatives, ",") {
					add("%s/%s: request or alternatives differ from the map", id, key)
				}
			} else if _, ok := mp.Actions[key]; ok && inMap {
				add("%s/%s: the map holds this action, so its source is map", id, key)
			}
			for _, pre := range a.Preconditions {
				if pre.Item != "" {
					checkItem(&problems, snap, pre.ReadPage, pre.ReadStep, pre.Item, a.AccountTypes)
				}
			}
			for acct, p := range a.Proof {
				for _, c := range p.AllOf {
					for _, it := range checkItems(c) {
						checkItem(&problems, snap, c.ReadPage, c.ReadStep, it, []string{acct})
					}
					for _, it := range append(append([]string{}, c.RequiredItemsPresent...), c.ForbiddenItemsAbsent...) {
						checkItem(&problems, snap, c.Page, "", it, []string{acct})
					}
				}
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// checkItems are the items a check reads on its read_page.
func checkItems(c Check) []string {
	var out []string
	if c.Item != "" {
		out = append(out, c.Item)
	}
	out = append(out, c.DiagnosticItems...)
	return append(out, c.HardFailureItems...)
}

// checkItem checks one item: a field of the page (by name or old name) and, read on a
// sub-step, a recorded shape there for each account type. An off-map page (87) or
// a page with no fields recorded (home) is not checked.
func checkItem(problems *[]string, snap *cdcmap.Snapshot, page, step, item string, accounts []string) {
	if page == "" {
		return
	}
	p, ok := snap.Page(page)
	if !ok || len(p.Fields) == 0 {
		return
	}
	var field *cdcmap.Field
	for _, f := range p.Fields {
		if f.Name == item || containsString(f.Aliases, item) {
			f := f
			field = &f
		}
	}
	if field == nil {
		*problems = append(*problems, fmt.Sprintf("%s is not a field of page %s", item, page))
		return
	}
	if step == "" {
		return
	}
	for _, acct := range accounts {
		key := VariantFor(p, acct, step)
		if _, ok := field.Variants[key]; !ok {
			*problems = append(*problems, fmt.Sprintf("%s: no recorded shape on %s", item, key))
		}
	}
}

// VariantFor is the map variant a reading of step on that account type is
// compared with: the Normal one where the map has read the step on a Normal
// account, else the plain step (cdcmap.Detect does the same).
func VariantFor(p cdcmap.Page, account, step string) string {
	if account == Normal {
		key := cdcmap.VariantKey(Normal, step)
		for _, f := range p.Fields {
			if _, ok := f.Variants[key]; ok {
				return key
			}
		}
	}
	return step
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ProofItems are the CDC items the contracts read, by page: every precondition
// item, every proof check's item, diagnostic and hard-failure items, and the
// items a check wants present or absent. Autorepair's gate 1 holds a candidate
// map that removes or reshapes any of them (Gate 6b, 5.6): a v2 proof item is
// changed only by a reviewed contract change, never by the agent.
func (s *Set) ProofItems() map[string][]string {
	seen := map[string]map[string]bool{}
	add := func(page, item string) {
		if page == "" || item == "" {
			return
		}
		if seen[page] == nil {
			seen[page] = map[string]bool{}
		}
		seen[page][item] = true
	}
	for _, f := range s.files {
		for _, a := range f.Actions {
			for _, pre := range a.Preconditions {
				add(pre.ReadPage, pre.Item)
			}
			for _, p := range a.Proof {
				for _, c := range p.AllOf {
					for _, it := range checkItems(c) {
						add(c.ReadPage, it)
					}
					for _, it := range append(append([]string{}, c.RequiredItemsPresent...), c.ForbiddenItemsAbsent...) {
						add(c.Page, it)
					}
				}
			}
		}
	}
	out := make(map[string][]string, len(seen))
	for page, items := range seen {
		for it := range items {
			out[page] = append(out[page], it)
		}
		sort.Strings(out[page])
	}
	return out
}

// Problems is CheckAgainst one problem a line (nil when the map agrees).
func (s *Set) Problems(snap *cdcmap.Snapshot) []string {
	err := s.CheckAgainst(snap)
	if err == nil {
		return nil
	}
	return strings.Split(err.Error(), "; ")
}
