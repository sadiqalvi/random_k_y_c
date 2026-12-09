// Package cdcmap holds reviewed CDC page metadata. It does not accept applicant
// values, execute actions, or authorize candidate maps for live use.
package cdcmap

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

//go:embed pages/*.json
var pages embed.FS

// Field.Kind is a coarse role (input, state or status image). Variants hold the
// captured DOM kind, requirements and option-source metadata for each sub-step.
type Field struct {
	Name     string             `json:"name"`
	Kind     string             `json:"kind"`
	Variants map[string]Control `json:"variants,omitempty"`
	// Aliases are names CDC has used for this field before. Nothing is deleted
	// (owner, 2026-10-30): CDC may go back to an old name, so a reading with any
	// of them is not a change and a submit sends the name the page renders.
	Aliases []string `json:"aliases,omitempty"`
	// Answer is what pyPSX does with a question CDC added (owner, 2026-10-30):
	// ask the person (required), leave it empty (optional), or give everyone the
	// same CDC code (an optional generic question, like the broker's questions).
	Answer *Answer `json:"answer,omitempty"`
	// AppearsAfter: CDC renders this tick only after a Proceed (or a draft save)
	// is refused for it, and then requires it (owner, 2026-10-30: "when you
	// press proceed the tick box appears and we are told ... we need to tick that
	// box"; page 54's undertaking did this after a save on 2026-10-29). The
	// submit then ticks it with the person's answer and presses again, once
	// (cgp.mappedSubmit). Once known it is never removed: if CDC shows the box
	// at once again, the first press simply sends it.
	AppearsAfter string `json:"appears_after,omitempty"`
	// NormalOnly: the map knows this control only from a Normal account's page
	// (normal.go). On a Sahulat page it is a change, not a known field.
	NormalOnly bool `json:"normal_only,omitempty"`
}

// AppearsAfter values: what makes CDC render the tick.
const (
	AfterProceed = "proceed"
	AfterSave    = "save"
)

// Answer modes. "ask" questions reach the person through the existing extra
// questions path (journey requirements); "default" is sent by the worker.
const (
	AnswerAsk     = "ask"
	AnswerEmpty   = "empty"
	AnswerDefault = "default"
)

type Answer struct {
	Mode  string `json:"mode"`
	Value string `json:"value,omitempty"`
	Step  string `json:"step,omitempty"`
	Since string `json:"since"`
	// Tick marks a tick box and is the code it sends when ticked. With
	// "default" (Value == Tick) the worker ticks it for everyone (owner,
	// 2026-10-30: "make all cdc ticks automatic"); with "ask" the person ticks it
	// on our form first.
	Tick string `json:"tick,omitempty"`
	// Label is CDC's own wording (digits and emails masked) for a question the
	// page does not show at first (a tick that appears after Proceed), so our
	// form can ask it before CDC renders it. CDC's text, never an answer.
	Label string `json:"label,omitempty"`
	// Kind and Choices let our form ask a question no form page knows (owner,
	// 2026-11-08: a personal question on a page the agent mapped is brought to
	// the applicant "via the api"): CDC's control kind and its option codes and
	// labels, never an answer.
	Kind    string         `json:"kind,omitempty"`
	Choices []OptionDetail `json:"choices,omitempty"`
}

// RequestView is the condition controller for page 62's read-only view of a
// broker request CDC has recorded (owner, 2026-10-30; known-issues #258, #268).
// Choice "recorded": after "Submit Profile", before the declaration; "Submit
// Profile" opens the declaration (info) and "Submit Update Request" is hidden.
// Choice "sent": the declaration was sent; only "Submit Update Request". Its
// controls are read (status, remarks) and never sent.
const RequestView = "CDC_REQUEST_VIEW"

// ReadOnlyView is the condition controller for a form page CDC draws read-only
// once the application is submitted and locked (read-only walk 2026-10-30, a
// submitted test account): a choice list becomes NAME_0, NAME_1 and
// NAME_HIDDENVALUE, a date or list NAME_1 / NAME_2, and other items are hidden.
// Its Reveals are those names. A reading with any of them is that view: it is
// not compared with the editable page's fields (cdcmap.Detect).
const ReadOnlyView = "CDC_READ_ONLY_VIEW"

// MayBeAbsent is the condition controller for a field CDC showed and later did
// not: kept in the map, sent only when the page renders it (owner, 2026-10-30).
const MayBeAbsent = "CDC_RENDERS_IT"

// Control describes captured structure only. Labels and applicant values are
// deliberately absent. Variants are keyed by CDC sub-step, not by an identity.
type Control struct {
	Kind          string `json:"kind"`
	Required      bool   `json:"required"`
	Readonly      bool   `json:"readonly"`
	Visible       bool   `json:"visible"`
	OptionsSource string `json:"options_source,omitempty"`
	OptionsDigest string `json:"options_digest,omitempty"`
	// KnownDigests are other lists CDC has shown for this control (an option
	// added, removed or back again). Kept, never replaced (owner, 2026-10-30).
	KnownDigests []string `json:"known_digests,omitempty"`
}

type Action struct {
	Request string `json:"request"`
	// Alternatives are other names CDC gives this same action depending on
	// state. 2026-10-28 live: page 50 step 1 shows Proceed_Biometric before the
	// CNIC is verified and BIO_Next after it. The submit uses whichever the page
	// shows; any other name is still a change.
	Alternatives []string `json:"alternatives,omitempty"`
	Success      string   `json:"success,omitempty"`
	Redirect     bool     `json:"redirect,omitempty"`
}

type Page struct {
	ID      string            `json:"id"`
	Path    string            `json:"path"`
	Fields  map[string]Field  `json:"fields"`
	Actions map[string]Action `json:"actions"`
	// Dialog URLs contain CDC's per-render signatures and must never be rebuilt.
	DynamicURL     bool        `json:"dynamic_url,omitempty"`
	DynamicActions bool        `json:"dynamic_actions,omitempty"`
	Prerequisites  []string    `json:"prerequisites,omitempty"`
	Conditions     []Condition `json:"conditions,omitempty"`
	// Next lists the pages CDC may send this page's forward submit to. Empty
	// means not recorded, and no page-order check is made (2026-10-29).
	Next []string `json:"next,omitempty"`
	// PreviousPaths are addresses CDC used for this page before (an endpoint
	// change). Kept so a revert is recognised (owner, 2026-10-30).
	PreviousPaths []string `json:"previous_paths,omitempty"`
	// Documents is CDC's document list by account type, on page 56 only
	// (owner, 2026-11-06). Keyed by the document's page id.
	Documents map[string]DocumentRule `json:"documents,omitempty"`
	// Agent marks a page the repair agent mapped from CDC's reading (owner,
	// 2026-11-08: "deepseek for new pages, so that the map stays unaffected").
	// No Go code names it: cgp runs it from the map (agent_pages.go).
	Agent *AgentPage `json:"agent,omitempty"`
	// Outside marks a CDC page off the account-opening path: an account utility
	// (change password, page 107) or a viewer (page 134), reached from a link on a
	// form page. It is recorded so a reading of it is not a new page; its controls
	// are not compared and pyPSX never presses anything on it. 2026-11-08: the
	// walk's dialog discovery read both from page 62 and the agents held them.
	Outside bool `json:"outside,omitempty"`
}

// AgentPage says how a page the agent mapped is reached and passed.
//   - AgentDialog: a dialog behind a link on Parent (like page 146 on 54.4).
//     CDC refuses Parent's forward press until it is submitted, so after such a
//     refusal pyPSX saves Parent as a draft, opens the dialog from Parent's
//     link, presses its forward action and presses Parent again, once.
//   - AgentStep: a page CDC now sends Parent's forward press to. pyPSX presses
//     its forward action and follows on to where CDC sends it next.
//
// Every control on it is answered from the map (Answer "default" or "empty");
// the forward action is Actions["forward"].
type AgentPage struct {
	Kind   string `json:"kind"`
	Parent string `json:"parent"`
	Repair string `json:"repair,omitempty"`
	Since  string `json:"since"`
}

const (
	AgentDialog = "dialog"
	AgentStep   = "step"
	// AgentForward is the action key of an agent page's forward press.
	AgentForward = "forward"
)

// Condition records captured structure. CDC still decides which controls render.
type Condition struct {
	Controller string   `json:"controller"`
	Choice     string   `json:"choice"`
	Reveals    []string `json:"reveals,omitempty"`
	Required   []string `json:"required,omitempty"`
	Readonly   []string `json:"readonly,omitempty"`
}

// Snapshot owns its data; every accessor returns a copy. Version is a SHA-256
// of canonical JSON, independent of file order and JSON whitespace.
type Snapshot struct {
	pages   map[string]Page
	version string
}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,95}$`)
var pageID = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
var pagePath = regexp.MustCompile(`^/cdc/cgp/r/centralized-gateway-portal/[a-z0-9-]+$`)

// Decode validates a candidate, without making it available to live flows.
func Decode(files ...[]byte) (*Snapshot, error) {
	if len(files) == 0 || len(files) > 100 {
		return nil, errors.New("invalid CDC map page count")
	}
	s := &Snapshot{pages: make(map[string]Page)}
	for _, raw := range files {
		var p Page
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&p); err != nil {
			return nil, errors.New("invalid CDC map JSON")
		}
		if d.Decode(new(any)) != io.EOF {
			return nil, errors.New("trailing CDC map data")
		}
		if err := validate(p); err != nil {
			return nil, err
		}
		if _, exists := s.pages[p.ID]; exists {
			return nil, errors.New("duplicate CDC page")
		}
		s.pages[p.ID] = p
	}
	b, err := json.Marshal(s.pages)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	s.version = hex.EncodeToString(h[:])
	return s, nil
}

func validate(p Page) error {
	u, err := url.Parse(p.Path)
	if err != nil || !pageID.MatchString(p.ID) || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.Path != p.Path || (!pagePath.MatchString(p.Path) && !(p.DynamicURL && p.Path == "")) {
		return errors.New("invalid CDC page address")
	}
	if len(p.Fields) > 250 || len(p.Actions) > 50 {
		return errors.New("invalid CDC page controls")
	}
	names := map[string]bool{}
	for key, f := range p.Fields {
		if !identifier.MatchString(key) || !identifier.MatchString(f.Name) || !strings.HasPrefix(f.Name, "P"+p.ID+"_") || len(f.Name) < len(p.ID)+3 || names[f.Name] {
			return errors.New("invalid or duplicate CDC field")
		}
		switch f.Kind {
		case "input", "state", "image":
		default:
			return errors.New("invalid CDC field kind")
		}
		names[f.Name] = true
		for _, alias := range f.Aliases {
			if !identifier.MatchString(alias) || alias == f.Name || !strings.HasPrefix(alias, "P"+p.ID+"_") {
				return errors.New("invalid CDC field alias")
			}
		}
		if len(f.Aliases) > 8 {
			return errors.New("too many CDC field aliases")
		}
		if a := f.Answer; a != nil {
			if a.Mode != AnswerAsk && a.Mode != AnswerEmpty && a.Mode != AnswerDefault || len(a.Value) > 64 || (a.Mode == AnswerDefault) == (a.Value == "") || len(a.Since) > 10 || a.Step != "" && (!strings.Contains(a.Step, ".") || !variantKeyFormat.MatchString(a.Step)) {
				return errors.New("invalid CDC field answer")
			}
			if len(a.Kind) > 32 || len(a.Choices) > 300 || len(a.Choices) > 0 && a.Mode != AnswerAsk {
				return errors.New("invalid CDC field answer")
			}
			for _, c := range a.Choices {
				if c.Code == "" || len(c.Code) > 64 || len(c.Label) > 200 || strings.ContainsAny(c.Code+c.Label, "<>") {
					return errors.New("invalid CDC field answer")
				}
			}
			if a.Tick != "" && (!(a.Mode == AnswerAsk || a.Mode == AnswerDefault && a.Value == a.Tick) || len(a.Tick) > 64 || strings.ContainsAny(a.Tick, "<>\r\n")) || len(a.Label) > 300 || strings.ContainsAny(a.Label, "<>") {
				return errors.New("invalid CDC field answer")
			}
		}
		if f.AppearsAfter != "" && f.AppearsAfter != AfterProceed && f.AppearsAfter != AfterSave {
			return errors.New("invalid CDC field appears_after")
		}
		for step, control := range f.Variants {
			if !variantKeyFormat.MatchString(step) || len(control.Kind) > 32 || (control.OptionsSource != "" && control.OptionsSource != f.Name) || len(control.KnownDigests) > 20 {
				return errors.New("invalid CDC control schema")
			}
		}
	}
	if a := p.Agent; a != nil {
		fwd, ok := p.Actions[AgentForward]
		if a.Kind != AgentDialog && a.Kind != AgentStep || !pageID.MatchString(a.Parent) || a.Parent == p.ID || len(a.Repair) > 64 || len(a.Since) > 10 || !ok || !identifier.MatchString(fwd.Request) || p.Path == "" {
			return errors.New("invalid agent page")
		}
	}
	for _, old := range p.PreviousPaths {
		if !pagePath.MatchString(old) || old == p.Path {
			return errors.New("invalid CDC previous page address")
		}
	}
	if len(p.Next) > 8 {
		return errors.New("invalid CDC next pages")
	}
	for _, next := range p.Next {
		if !pageID.MatchString(next) {
			return errors.New("invalid CDC next page")
		}
	}
	for _, prerequisite := range p.Prerequisites {
		if !identifier.MatchString(prerequisite) {
			return errors.New("invalid CDC prerequisite")
		}
	}
	for _, c := range p.Conditions {
		if !identifier.MatchString(c.Controller) || len(c.Choice) > 96 {
			return errors.New("invalid CDC condition")
		}
		for _, names := range [][]string{c.Reveals, c.Required, c.Readonly} {
			for _, name := range names {
				if !identifier.MatchString(name) {
					return errors.New("invalid CDC conditional field")
				}
			}
		}
	}
	for key, a := range p.Actions {
		for _, alt := range a.Alternatives {
			if !identifier.MatchString(alt) || alt == a.Request {
				return fmt.Errorf("page %s action %s: bad alternative %q", p.ID, key, alt)
			}
		}
		if len(a.Alternatives) > 4 || !identifier.MatchString(key) || !identifier.MatchString(a.Request) || a.Redirect == (a.Success != "") || len(a.Success) > 200 {
			return errors.New("invalid CDC action postcondition")
		}
	}
	return nil
}

func (s *Snapshot) Version() string { return s.version }

func (s *Snapshot) Page(id string) (Page, bool) {
	p, ok := s.pages[id]
	if !ok {
		return Page{}, false
	}
	// JSON round-trip also copies nested control variants and prerequisite slices.
	b, _ := json.Marshal(p)
	var copy Page
	_ = json.Unmarshal(b, &copy)
	return copy, true
}

// Encode is the immutable artifact saved with a proven version.
func (s *Snapshot) Encode() []byte {
	list := make([]Page, 0, len(s.pages))
	for _, id := range s.PageIDs() {
		list = append(list, s.pages[id])
	}
	b, _ := json.Marshal(list)
	return b
}

func DecodeArtifact(raw []byte) (*Snapshot, error) {
	var list []json.RawMessage
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&list); err != nil {
		return nil, errors.New("invalid CDC artifact")
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing CDC artifact data")
	}
	files := make([][]byte, len(list))
	for i := range list {
		files[i] = list[i]
	}
	return Decode(files...)
}

func (s *Snapshot) PageIDs() []string {
	ids := make([]string, 0, len(s.pages))
	for id := range s.pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

var baseline = func() *Snapshot {
	entries, err := pages.ReadDir("pages")
	if err != nil {
		panic(err)
	}
	var files [][]byte
	for _, e := range entries {
		b, err := pages.ReadFile("pages/" + e.Name())
		if err != nil {
			panic(err)
		}
		files = append(files, b)
	}
	s, err := Decode(files...)
	if err != nil {
		panic(fmt.Sprintf("invalid embedded CDC map: %v", err))
	}
	return s
}()

// Baseline is the reviewed map shipped with the binary. Decoding a candidate
// never proves or installs it; the store separately owns proof and release state.
func Baseline() *Snapshot { return baseline }
