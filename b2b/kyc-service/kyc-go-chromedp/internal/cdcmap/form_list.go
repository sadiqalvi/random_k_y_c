package cdcmap

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The form list (owner, 2026-10-30: "a complete list of all of the different
// types and id and their position on the form we require, so that the
// autonomous repair function can include that"): every CDC item, document and
// button of the Sahulat form, where CDC shows it (page, sub-step, place in page
// order), its kind, CDC's mark on it and what pyPSX does with it.
//
// form_reads.json holds CDC's pages as read live (structure and CDC's labels,
// never values). form_list.json is generated from it and the code by
// UPDATE_FORM_LIST=1 go test ./internal/api -run TestFormList, which also writes
// docs/CDC_FORM_LIST.md; the same test fails when the code and the list differ.

//go:embed form_reads.json
var formReadsJSON []byte

//go:embed form_list.json
var formListJSON []byte

// FormReads is form_reads.json.
type FormReads struct {
	About   string            `json:"_about"`
	Reads   map[string]string `json:"reads"`
	Steps   []FormReadStep    `json:"steps"`
	Buttons []FormButton      `json:"buttons"`
}

// FormReadStep is one CDC sub-step as read. Items are in page order; NotOnRead
// are items CDC shows for other profiles or answers (from the captured schema).
type FormReadStep struct {
	Step      string         `json:"step"`
	Section   string         `json:"section"`
	Read      string         `json:"read"`
	NamesOnly bool           `json:"names_only,omitempty"`
	Items     []FormReadItem `json:"items"`
	NotOnRead []FormReadItem `json:"not_on_read"`
}

type FormReadItem struct {
	ID       string `json:"id"`
	Type     string `json:"type,omitempty"`
	Label    string `json:"label,omitempty"`
	Visible  bool   `json:"visible,omitempty"`
	Required bool   `json:"required,omitempty"`
	Readonly bool   `json:"readonly,omitempty"`
}

// FormButton is one button CDC showed on a step. Role: forward (the one pyPSX
// presses), draft, back or other. An empty Request is a button whose script
// sends none (the hub's "Submit Asset Class").
type FormButton struct {
	Step    string `json:"step"`
	Label   string `json:"label,omitempty"`
	Request string `json:"request,omitempty"`
	Role    string `json:"role"`
	Hidden  bool   `json:"hidden,omitempty"`
	Note    string `json:"note,omitempty"`
}

// FormItem is one CDC item in the list.
//
// Position is the item's place in its step's page order as last read (1 is
// first); 0 means it was not on that read's page (CDC shows it for another
// profile or answer). On page 62 the order counts hidden items too.
// CDC: required, optional, locked (read-only), hidden, display, or "not read".
// PyPSX: asked, asked_when (When says when), filled (pyPSX sends it without
// asking), cdc (CDC's or NADRA's value, never sent), note (a text CDC shows),
// not_sent.
type FormItem struct {
	Step     string `json:"step"`
	Section  string `json:"section"`
	Position int    `json:"position"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Label    string `json:"label,omitempty"`
	CDC      string `json:"cdc"`
	PyPSX    string `json:"pypsx"`
	Answer   string `json:"answer,omitempty"`
	When     string `json:"when,omitempty"`
}

// FormDocument is one document CDC can ask for: its upload dialog (page and
// hub link), the file item there, and when CDC asks for it.
type FormDocument struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Page   string `json:"page"`
	Dialog string `json:"dialog"`
	Item   string `json:"item"`
	When   string `json:"when"`
}

// FormList is form_list.json.
type FormList struct {
	About     string            `json:"_about"`
	Reads     map[string]string `json:"reads"`
	Items     []FormItem        `json:"items"`
	Documents []FormDocument    `json:"documents"`
	Buttons   []FormButton      `json:"buttons"`
}

// LoadFormReads parses form_reads.json.
func LoadFormReads() (FormReads, error) {
	var r FormReads
	err := json.Unmarshal(formReadsJSON, &r)
	return r, err
}

var formList = func() FormList {
	var l FormList
	if err := json.Unmarshal(formListJSON, &l); err != nil {
		panic("cdcmap: form_list.json: " + err.Error())
	}
	return l
}()

// Form returns a copy of the form list.
func Form() FormList {
	b, _ := json.Marshal(formList)
	var l FormList
	_ = json.Unmarshal(b, &l)
	return l
}

// FormPlace is where the list puts a CDC item of a page ("52", or a sub-step
// "52.1"). The first match in list order wins.
func FormPlace(page, id string) (FormItem, bool) {
	for _, it := range formList.Items {
		if it.ID == id && (it.Step == page || strings.SplitN(it.Step, ".", 2)[0] == page) {
			return it, true
		}
	}
	return FormItem{}, false
}

// FormSteps returns the steps the list covers, in form order.
func FormSteps() []string {
	seen := map[string]bool{}
	var out []string
	for _, it := range formList.Items {
		if !seen[it.Step] {
			seen[it.Step] = true
			out = append(out, it.Step)
		}
	}
	return out
}

// RenderFormList is docs/CDC_FORM_LIST.md.
func RenderFormList(l FormList) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	w("# CDC form list: every item, document and button pyPSX needs\n\n")
	w("Generated from `internal/cdcmap/form_reads.json` (CDC's pages as read live) and the code\n")
	w("(`internal/api` form bindings and rules, `internal/cgp` items and documents). Do not edit by\n")
	w("hand: change `form_reads.json` or the code, then run\n")
	w("`UPDATE_FORM_LIST=1 go test ./internal/api -run TestFormList`. The test fails when the list and\n")
	w("the code differ. The repair agent reads the same list (`cdcmap.Form`, `cdcmap.FormPlace`):\n")
	w("each case it assesses carries the changed item's place, and an item seen on another sub-step\n")
	w("than the map's is a change (`field_moved`), held for the owner (AUTONOMOUS_REPAIR_PLAN.md).\n\n")
	w("Reads:\n\n")
	dates := make([]string, 0, len(l.Reads))
	for d := range l.Reads {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, d := range dates {
		w("- %s: %s\n", d, l.Reads[d])
	}
	w("\nColumns: **#** is the place in the step's page order as last read (0: not on that read's\n")
	w("page; CDC shows it for another profile or answer; on page 62 hidden items count too).\n")
	w("**CDC** is CDC's mark (required, optional, locked, hidden, display, not read). **pyPSX** is\n")
	w("what pyPSX does: asked, asked_when (see When), filled (sent without asking), cdc (CDC's or\n")
	w("NADRA's value, never sent), note (a text CDC shows), not_sent. **Answer** is where the saved\n")
	w("answer lives (draft section.group.key).\n")
	step := ""
	for _, it := range l.Items {
		if it.Step != step {
			step = it.Step
			w("\n## %s %s\n\n", it.Step, it.Section)
			w("| # | Item | Type | CDC | pyPSX | Answer | When | CDC's label |\n|---|---|---|---|---|---|---|---|\n")
		}
		w("| %d | `%s` | %s | %s | %s | %s | %s | %s |\n", it.Position, it.ID, it.Type, it.CDC, it.PyPSX, code(it.Answer), cell(it.When), cell(it.Label))
	}
	w("\n## Documents\n\n")
	w("Each document has its own upload dialog, opened from the document hub (page 56) by the\n")
	w("link CDC renders (signed per render, never built). The hub lists only the documents this\n")
	w("profile needs, so pyPSX finds each by its dialog, not by its row.\n\n")
	w("| Kind | Document | Dialog page | Hub link | File item | CDC asks for it |\n|---|---|---|---|---|---|\n")
	for _, d := range l.Documents {
		w("| `%s` | %s | %s | `%s` | `%s` | %s |\n", d.Kind, cell(d.Label), d.Page, d.Dialog, d.Item, cell(d.When))
	}
	w("\n## Buttons\n\n")
	w("The forward button is the one pyPSX presses. The map (`internal/cdcmap/pages`) names each\n")
	w("forward and draft request, with CDC's other names for it as alternatives.\n\n")
	w("| Step | Button | Request | Role | Shown | Note |\n|---|---|---|---|---|---|\n")
	for _, x := range l.Buttons {
		shown := "yes"
		if x.Hidden {
			shown = "hidden"
		}
		w("| %s | %s | %s | %s | %s | %s |\n", x.Step, cell(x.Label), code(x.Request), x.Role, shown, cell(x.Note))
	}
	return b.String()
}

func code(s string) string {
	if s == "" {
		return ""
	}
	return "`" + s + "`"
}

func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 140 {
		s = string(r[:137]) + "..."
	}
	return strings.ReplaceAll(s, "|", "/")
}
