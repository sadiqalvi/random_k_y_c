package cdcmap

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Op is one reviewed-shape edit an agent may propose. The set is closed: there
// is no op that adds or removes a page, a success message or a prerequisite, or
// touches a protected entry (AUTONOMOUS_REPAIR_PLAN 3.10, CDC_PROTECTED.md
// section 7). Anything else is a code change for a person.
//
// Every op adds; none deletes (owner, 2026-10-30: "we just keep adding to the
// list"). CDC can go back to an old name, list, address or layout, so the map
// keeps all of them and the flow handles whichever CDC shows that day.
type Op struct {
	Op      string   `json:"op"`
	Page    string   `json:"page"`
	Key     string   `json:"key,omitempty"`
	Name    string   `json:"name,omitempty"`
	Step    string   `json:"step,omitempty"`
	Control *Control `json:"control,omitempty"`
	Next    []string `json:"next,omitempty"`
	Answer  *Answer  `json:"answer,omitempty"`
	Digest  string   `json:"digest,omitempty"`
	Path    string   `json:"path,omitempty"`
	Since   string   `json:"since,omitempty"`
	// After is what makes CDC render the tick (AfterProceed, AfterSave), for
	// OpAppearsAfter and for an OpAddField of a tick CDC shows only after it.
	After string `json:"after,omitempty"`
	// Agent and Forward describe a page OpAddPage creates.
	Agent   *AgentPage `json:"agent,omitempty"`
	Forward string     `json:"forward,omitempty"`
	// Outside: OpAddPage records a page off the account-opening path
	// (Page.Outside): no parent, no forward action, no fields.
	Outside bool `json:"outside,omitempty"`
}

const (
	// OpRenameField: the logical field Key is now called Name on CDC's page; the
	// old name becomes an alias (still recognised and still sent if rendered).
	OpRenameField = "rename_field"
	// OpAddPage: a page CDC added, mapped by the agent from CDC's reading (Page
	// id, Path, Agent, Forward). Its controls follow as OpAddField ops. Owner,
	// 2026-11-08: new pages are mapped by DeepSeek, not held for a person.
	OpAddPage = "add_page"
	// OpAddAlternative: CDC shows action Key under Name too (CDC_PROTECTED I1:
	// one action, several names by state). The old name stays valid.
	OpAddAlternative = "add_alternative"
	// OpSetVariant: field Key at Step now has CDC's captured structure Control;
	// the list it had before is kept in KnownDigests.
	OpSetVariant = "set_variant"
	// OpAddDigest: CDC showed another list for field Key at Step (an option
	// added or removed). Kept beside the current one.
	OpAddDigest = "add_options_digest"
	// OpAddField: record a control CDC added (Key is its CDC name), with what
	// pyPSX does with it (Answer: ask, empty, or one default for everyone).
	OpAddField = "add_field"
	// OpSetAnswer: what pyPSX does with a question the map already holds.
	OpSetAnswer = "set_answer"
	// OpMayBeAbsent: CDC stopped showing field Key. Kept; sent only when rendered.
	OpMayBeAbsent = "mark_may_be_absent"
	// OpSetPath: CDC moved the page to Path; the old address is kept.
	OpSetPath = "set_path"
	// OpSetNext: pages CDC may redirect this page's forward submit to (added to
	// the ones already recorded).
	OpSetNext = "set_next"
	// OpAppearsAfter: CDC renders tick Key only after a Proceed (or a draft
	// save) is refused for it (owner, 2026-10-30). Add-only: never cleared.
	OpAppearsAfter = "mark_appears_after"
)

type Patch struct {
	Base string `json:"base"`
	Ops  []Op   `json:"ops"`
}

var variantStep = regexp.MustCompile(`^(?:NOR:)?[1-9][0-9]{0,3}\.[0-9]+$`)
var digestHex = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Apply returns a new immutable snapshot and the pages it changed. It never
// modifies base. A candidate is not proven or active; see store.CDCMaps.
func Apply(base *Snapshot, p Patch) (*Snapshot, []string, error) {
	if base == nil || p.Base != base.Version() {
		return nil, nil, errors.New("stale CDC map patch base")
	}
	if len(p.Ops) == 0 || len(p.Ops) > 50 {
		return nil, nil, errors.New("a CDC map patch needs 1 to 50 operations")
	}
	pages := map[string]Page{}
	for _, id := range base.PageIDs() {
		pages[id], _ = base.Page(id)
	}
	changed := map[string]bool{}
	for i, op := range p.Ops {
		if op.Op == OpAddPage {
			if err := addPage(pages, op); err != nil {
				return nil, nil, fmt.Errorf("op %d (%s): %w", i, op.Op, err)
			}
			changed[op.Page] = true
			continue
		}
		page, ok := pages[op.Page]
		if !ok {
			return nil, nil, fmt.Errorf("op %d: page %s is not in the map (a new page is a code change)", i, op.Page)
		}
		// A tick is the one thing the agent may add on a protected page (owner,
		// 2026-10-30: every CDC tick is automatic); add_field and
		// mark_appears_after check it themselves. Never the account-type pages.
		tickOp := op.Op == OpAddField && TickAnswer(op.Page, op.Name, op.Answer) || op.Op == OpAppearsAfter && !AccountTypePage(op.Page)
		if ProtectedPage(op.Page) && !tickOp && page.Agent == nil {
			return nil, nil, fmt.Errorf("op %d: page %s is protected", i, op.Page)
		}
		if err := applyOp(&page, op); err != nil {
			return nil, nil, fmt.Errorf("op %d (%s): %w", i, op.Op, err)
		}
		if err := validate(page); err != nil {
			return nil, nil, fmt.Errorf("op %d (%s): %w", i, op.Op, err)
		}
		pages[op.Page] = page
		changed[op.Page] = true
	}
	files := make([][]byte, 0, len(pages))
	ids := make([]string, 0, len(pages))
	for id := range pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		b, _ := json.Marshal(pages[id])
		files = append(files, b)
	}
	s, err := Decode(files...)
	if err != nil {
		return nil, nil, err
	}
	if s.Version() == base.Version() {
		return nil, nil, errors.New("CDC map patch changes nothing")
	}
	out := make([]string, 0, len(changed))
	for id := range changed {
		out = append(out, id)
	}
	sort.Strings(out)
	return s, out, nil
}

// addPage creates a page the agent mapped. It never replaces a page, never
// takes a protected page id, and its parent must be a known, unprotected page.
// A dialog may press a button named Submit (its own, like page 146's); a step
// never may: on a step it could be the application's final submit.
func addPage(pages map[string]Page, op Op) error {
	if _, exists := pages[op.Page]; exists {
		return errors.New("the page is already in the map")
	}
	if ProtectedPage(op.Page) || AccountTypePage(op.Page) {
		return errors.New("a protected page id")
	}
	for _, p := range pages {
		if op.Path != "" && (p.Path == op.Path || containsString(p.PreviousPaths, op.Path)) {
			return errors.New("the address belongs to page " + p.ID)
		}
	}
	if op.Outside {
		page := Page{ID: op.Page, Path: op.Path, Fields: map[string]Field{}, Actions: map[string]Action{}, DynamicURL: true, Outside: true}
		if err := validate(page); err != nil {
			return err
		}
		pages[op.Page] = page
		return nil
	}
	a := op.Agent
	if a == nil {
		return errors.New("no agent page description")
	}
	parent, ok := pages[a.Parent]
	if !ok || ProtectedPage(a.Parent) || AccountTypePage(a.Parent) || parent.Agent != nil && parent.Agent.Kind == AgentDialog {
		return errors.New("the parent page is unknown or protected")
	}
	if ProtectedName(op.Forward) || a.Kind == AgentStep && (strings.EqualFold(op.Forward, "Submit") || strings.Contains(strings.ToUpper(op.Forward), "SUBMIT")) {
		return errors.New("a protected forward action")
	}
	for _, p := range pages {
		if p.Path == op.Path || containsString(p.PreviousPaths, op.Path) {
			return errors.New("the address belongs to page " + p.ID)
		}
	}
	page := Page{ID: op.Page, Path: op.Path, Fields: map[string]Field{}, Actions: map[string]Action{AgentForward: {Request: op.Forward, Redirect: true}}, Agent: &AgentPage{Kind: a.Kind, Parent: a.Parent, Repair: a.Repair, Since: a.Since}}
	if a.Kind == AgentDialog {
		page.DynamicURL = true // CDC signs a dialog's address per render: read from Parent, never built
	}
	if err := validate(page); err != nil {
		return err
	}
	pages[op.Page] = page
	return nil
}

func applyOp(page *Page, op Op) error {
	switch op.Op {
	case OpRenameField:
		f, ok := page.Fields[op.Key]
		if !ok {
			return errors.New("no such field")
		}
		if ProtectedField(page.ID, f.Name) || ProtectedField(page.ID, op.Name) {
			return errors.New("protected field")
		}
		if op.Name == f.Name {
			return errors.New("same name")
		}
		for key, other := range page.Fields {
			if key != op.Key && (other.Name == op.Name || containsString(other.Aliases, op.Name)) {
				return errors.New("name already used on this page")
			}
		}
		// The old name is kept; a name CDC used before comes back from the aliases.
		aliases := []string{f.Name}
		for _, a := range f.Aliases {
			if a != op.Name && a != f.Name {
				aliases = append(aliases, a)
			}
		}
		f.Name, f.Aliases = op.Name, aliases
		page.Fields[op.Key] = f
	case OpAddAlternative:
		a, ok := page.Actions[op.Key]
		if !ok {
			return errors.New("no such action")
		}
		if ProtectedAction(page.ID, op.Key, a) || ProtectedName(op.Name) {
			return errors.New("protected action")
		}
		if a.Request == op.Name || containsString(a.Alternatives, op.Name) {
			return errors.New("alternative already listed")
		}
		for key, other := range page.Actions {
			if key != op.Key && (other.Request == op.Name || containsString(other.Alternatives, op.Name)) {
				return errors.New("name belongs to another action")
			}
		}
		a.Alternatives = append(a.Alternatives, op.Name)
		page.Actions[op.Key] = a
	case OpSetVariant, OpAddDigest:
		f, ok := page.Fields[op.Key]
		if !ok {
			return errors.New("no such field")
		}
		if ProtectedField(page.ID, f.Name) {
			return errors.New("protected field")
		}
		if !variantStep.MatchString(op.Step) || !strings.HasPrefix(PlainStep(op.Step), page.ID+".") {
			return errors.New("invalid step")
		}
		before, had := f.Variants[op.Step]
		if op.Op == OpAddDigest {
			if !had || !digestHex.MatchString(op.Digest) || before.OptionsDigest == op.Digest || containsString(before.KnownDigests, op.Digest) {
				return errors.New("no list to add to, or this list is already known")
			}
			before.KnownDigests = append(before.KnownDigests, op.Digest)
			f.Variants[op.Step] = before
		} else {
			c, err := checkControl(f.Name, op.Control)
			if err != nil {
				return err
			}
			// The list CDC showed before stays known (it may come back).
			c.KnownDigests = append([]string(nil), before.KnownDigests...)
			if had && before.OptionsDigest != "" && before.OptionsDigest != c.OptionsDigest && !containsString(c.KnownDigests, before.OptionsDigest) {
				c.KnownDigests = append(c.KnownDigests, before.OptionsDigest)
			}
			if f.Variants == nil {
				f.Variants = map[string]Control{}
			}
			f.Variants[op.Step] = c
		}
		page.Fields[op.Key] = f
	case OpAddField:
		if _, exists := page.Fields[op.Name]; exists || op.Key != op.Name {
			return errors.New("an added field is keyed by its CDC name, once")
		}
		for _, other := range page.Fields {
			if other.Name == op.Name || containsString(other.Aliases, op.Name) {
				return errors.New("name already used on this page")
			}
		}
		if ProtectedField(page.ID, op.Name) && !TickAnswer(page.ID, op.Name, op.Answer) {
			return errors.New("protected field")
		}
		if op.After != "" && op.After != AfterProceed && op.After != AfterSave {
			return errors.New("invalid appears_after")
		}
		f := Field{Name: op.Name, Kind: "input", Answer: op.Answer, AppearsAfter: op.After, NormalOnly: IsNormalStep(op.Step)}
		if op.Step != "" || op.Control != nil {
			if !variantStep.MatchString(op.Step) || !strings.HasPrefix(PlainStep(op.Step), page.ID+".") {
				return errors.New("invalid step")
			}
			c, err := checkControl(op.Name, op.Control)
			if err != nil {
				return err
			}
			f.Variants = map[string]Control{op.Step: c}
		}
		if page.Fields == nil {
			page.Fields = map[string]Field{}
		}
		page.Fields[op.Name] = f
	case OpSetAnswer:
		f, ok := page.Fields[op.Key]
		if !ok || op.Answer == nil {
			return errors.New("no such field or no answer")
		}
		if ProtectedField(page.ID, f.Name) {
			return errors.New("protected field")
		}
		f.Answer = op.Answer
		page.Fields[op.Key] = f
	case OpMayBeAbsent:
		f, ok := page.Fields[op.Key]
		if !ok {
			return errors.New("no such field")
		}
		if ProtectedField(page.ID, f.Name) {
			return errors.New("protected field")
		}
		for _, c := range page.Conditions {
			if c.Controller == MayBeAbsent && containsString(c.Reveals, f.Name) {
				return errors.New("already marked")
			}
		}
		page.Conditions = append(page.Conditions, Condition{Controller: MayBeAbsent, Choice: op.Since, Reveals: []string{f.Name}})
	case OpSetPath:
		if page.DynamicURL && page.Path == "" || !pagePath.MatchString(op.Path) || op.Path == page.Path {
			return errors.New("invalid page address")
		}
		if page.Path != "" && !containsString(page.PreviousPaths, page.Path) {
			page.PreviousPaths = append(page.PreviousPaths, page.Path)
		}
		kept := page.PreviousPaths[:0:0]
		for _, old := range page.PreviousPaths {
			if old != op.Path {
				kept = append(kept, old)
			}
		}
		page.Path, page.PreviousPaths = op.Path, kept
	case OpAppearsAfter:
		f, ok := page.Fields[op.Key]
		if !ok {
			return errors.New("no such field")
		}
		// When CDC renders a tick changes when it is sent, never whether. Every
		// tick is automatic (owner, 2026-10-30), so an agreement name and a
		// protected page are allowed; the account-type pages, codes and
		// passwords are not.
		if AccountTypePage(page.ID) || ProtectedName(f.Name) && !AgreementName(f.Name) {
			return errors.New("protected field")
		}
		// On a protected page only a tick (or an agreement name) may be marked.
		if ProtectedPage(page.ID) && !isTickField(f) && !ProtectedName(f.Name) {
			return errors.New("protected field")
		}
		if op.After != AfterProceed && op.After != AfterSave {
			return errors.New("invalid appears_after")
		}
		if f.AppearsAfter != "" {
			return errors.New("already marked")
		}
		f.AppearsAfter = op.After
		page.Fields[op.Key] = f
	case OpSetNext:
		next := append([]string(nil), page.Next...)
		for _, n := range op.Next {
			if !containsString(next, n) {
				next = append(next, n)
			}
		}
		if len(next) > 8 {
			return errors.New("too many next pages")
		}
		sort.Strings(next)
		page.Next = next
	default:
		return errors.New("unknown CDC map operation")
	}
	return nil
}

// MayBeAbsentNames lists the page's fields CDC may or may not render.
func (p Page) MayBeAbsentNames() map[string]bool {
	out := map[string]bool{}
	for _, c := range p.Conditions {
		if c.Controller == MayBeAbsent {
			for _, n := range c.Reveals {
				out[n] = true
			}
		}
	}
	return out
}

func checkControl(name string, c *Control) (Control, error) {
	if c == nil {
		return Control{}, errors.New("control structure required")
	}
	out := *c
	if !controlKinds[out.Kind] && out.Kind != "display" {
		return Control{}, errors.New("invalid control kind")
	}
	if out.OptionsDigest != "" && !digestHex.MatchString(out.OptionsDigest) {
		return Control{}, errors.New("invalid options digest")
	}
	if out.OptionsDigest != "" && out.OptionsSource == "" {
		out.OptionsSource = name
	}
	if out.OptionsSource != "" && out.OptionsSource != name {
		return Control{}, errors.New("options source must be the field itself")
	}
	return out, nil
}

// Protected entries are the ones AUTONOMOUS_REPAIR_PLAN 3.10 keeps in reviewed
// code: CDC's and pyPSX's codes, passwords, consent and agreement acceptance,
// Sahulat-only, the submit and declaration guards. A CDC change to any of them
// is held for the owner, never patched by an agent (CDC_PROTECTED.md section 7).
var protectedPages = map[string]string{
	"1":    "home and profile start (Sahulat-only, CDC_PROTECTED I8)",
	"63":   "sign-up: CNIC, email, mobile (P1)",
	"65":   "sign-up: password; sends both codes (P2)",
	"66":   "sign-up: both codes and the agreement (P3-P10)",
	"86":   "declaration (D8, G5)",
	"146":  "zakat affidavit: the person's own statement (Z1)",
	"94":   "password reset codes (G3)",
	"113":  "account type: Sahulat only (I8)",
	"139":  "profile start: Sahulat only (I8)",
	"9999": "sign-in",
}

var protectedWords = []string{"OTP", "PWD", "PASSWORD", "AGREEMENT", "CONSENT", "DECLARATION", "ACCEPTANCE", "ACCOUNT_TYPE"}

func ProtectedPage(page string) bool { _, ok := protectedPages[page]; return ok }

// ProtectedPages lists them with the reason, for owner summaries and docs tests.
func ProtectedPages() map[string]string {
	out := make(map[string]string, len(protectedPages))
	for k, v := range protectedPages {
		out[k] = v
	}
	return out
}

// ProtectedName reports a CDC name that carries a code, a password, consent or
// the account type, on any page.
func ProtectedName(name string) bool {
	upper := strings.ToUpper(name)
	for _, w := range protectedWords {
		if strings.Contains(upper, w) {
			return true
		}
	}
	return false
}

func ProtectedField(page, name string) bool { return ProtectedPage(page) || ProtectedName(name) }

// AgreementName: protected only because it is an agreement (consent,
// declaration, acceptance), not a code, password or the account type.
func AgreementName(name string) bool {
	upper := strings.ToUpper(name)
	for _, w := range []string{"OTP", "PWD", "PASSWORD", "ACCOUNT_TYPE"} {
		if strings.Contains(upper, w) {
			return false
		}
	}
	return true
}

// TickAnswer: a tick box added with the code it sends, ticked by the worker for
// everyone ("default", Value == Tick) or asked on our form first ("ask").
// Owner, 2026-10-30: "make all cdc ticks automatic" (earlier the same day a
// tick was asked). So an agreement name (CONSENT, DECLARATION, ACCEPTANCE,
// AGREEMENT) and a protected page are allowed for a tick; the account-type
// pages (Sahulat only, I8), codes, passwords and the account type never are
// (CDC_PROTECTED.md section 7).
func TickAnswer(page, name string, a *Answer) bool {
	return !AccountTypePage(page) && AgreementName(name) && a != nil && a.Tick != "" && (a.Mode == AnswerAsk || a.Mode == AnswerDefault && a.Value == a.Tick)
}

func isTickField(f Field) bool {
	for _, v := range f.Variants {
		if v.Kind == "checkbox" {
			return true
		}
	}
	return f.Answer != nil && f.Answer.Tick != ""
}

// AccountTypePage: home and profile start, where CDC sets the account type
// (Sahulat only, CDC_PROTECTED I8). No tick there is ever automatic.
func AccountTypePage(page string) bool { return page == "1" || page == "113" || page == "139" }

// ProtectedAction: page 50's code send/verify actions (I2, I3), every submit
// (the broker's page 62 Submit is a final write), and code/consent names.
func ProtectedAction(page, key string, a Action) bool {
	if ProtectedPage(page) || ProtectedName(key) || ProtectedName(a.Request) {
		return true
	}
	lower := strings.ToLower(key)
	if page == "50" && (strings.Contains(lower, "email") || strings.Contains(lower, "mobile") || strings.Contains(lower, "sms")) {
		return true
	}
	// Page 62's "Submit Update Request" changes a request already sent
	// (recorded 2026-10-30, never pressed by pyPSX).
	return strings.EqualFold(a.Request, "Submit") || strings.EqualFold(key, "Submit") || strings.EqualFold(a.Request, "Submit_Update") || strings.EqualFold(key, "Submit_Update")
}

// FormPages are the Sahulat form's pages (SAHULAT_FORM.md; plan 3.5): a changed
// list, a new or removed question or a changed condition there is a form change.
// It needs form_rules.go, SAHULAT_FORM.md and their tests together: a person.
var FormPages = map[string]bool{"52": true, "54": true, "55": true, "62": true}

// PageJSON is the page file exactly as internal/cdcmap/pages/<id>.json holds it.
func (s *Snapshot) PageJSON(id string) ([]byte, bool) {
	p, ok := s.pages[id]
	if !ok {
		return nil, false
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	return append(b, '\n'), true
}
