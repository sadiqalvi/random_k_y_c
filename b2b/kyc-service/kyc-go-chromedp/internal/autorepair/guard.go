package autorepair

import (
	"regexp"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
)

const (
	ActApply           = "apply"             // map-level; released after proof stages 1-2
	ActApplyWriteProof = "apply_write_proof" // map-level, but only a live write can prove it (stage 3)
	ActResolve         = "resolve"           // a rule change with nothing to change in the map
	ActOwner           = "owner"             // held for the owner
	ActCovered         = "covered"           // the other side of a rename already handled
)

// Disposition is what is done with one case. Category, Decision and Reason are
// plain text for the change log, the owner's email and the pull request.
type Disposition struct {
	Case     string      `json:"case"`
	Change   string      `json:"change"`
	Category string      `json:"category"`
	Control  string      `json:"control,omitempty"`
	Step     string      `json:"step,omitempty"`
	Required bool        `json:"required"`
	Label    string      `json:"label,omitempty"`
	Action   string      `json:"action"`
	Decision string      `json:"decision"`
	Agent    string      `json:"agent,omitempty"` // the model's class, for the record
	Reason   string      `json:"reason"`
	Ops      []cdcmap.Op `json:"ops,omitempty"`
}

// Category names what CDC changed, from the detector's kind and the control's
// shape (owner, 2026-10-30: "a classification system is very necessary").
func Category(c repair.CDCCase) string {
	tick := func(s *repair.CDCShape) bool { return s != nil && s.Kind == "checkbox" }
	switch c.Change {
	case "button_changed":
		if len(c.Buttons) > 0 {
			return "button_renamed"
		}
		return "button_missing"
	case "field_added":
		switch {
		case tick(c.After):
			return "tickbox_added"
		case c.After != nil && (c.After.Readonly || !c.After.Visible || c.After.Kind == "hidden"):
			return "control_added"
		case c.After != nil && c.After.Required:
			return "question_added_required"
		default:
			return "question_added_optional"
		}
	case "field_removed":
		if tick(c.Before) {
			return "tickbox_removed"
		}
		return "question_removed"
	case "field_moved":
		return "question_moved"
	case "options_changed":
		return "list_changed"
	case "required_changed":
		if c.After != nil && c.After.Required {
			return "now_required"
		}
		return "now_optional"
	case "kind_changed":
		return "type_changed"
	case "address_changed":
		return "address_changed"
	case "redirect_changed":
		return "flow_changed"
	case "flag_changed":
		return "rule_changed"
	case "new_message":
		return "message_changed"
	case "new_page":
		return "new_page"
	case "document_added":
		return "document_added"
	case "document_rule_changed":
		return "document_rule_changed"
	case "first_reading":
		return "first_reading"
	case "tick_after_proceed":
		return "tickbox_after_proceed"
	case "known_tick_after_proceed":
		return "tickbox_now_after_proceed"
	}
	return c.Change
}

// tickAllowed: a tick box CDC added, or shows only after Proceed, is handled
// although its name is an agreement (ACCEPTANCE, DECLARATION, CONSENT,
// AGREEMENT) or its page is protected: every CDC tick is automatic (owner,
// 2026-10-30, "make all cdc ticks automatic"). The account-type pages
// (Sahulat only), codes and passwords stay held.
func tickAllowed(c repair.CDCCase) bool {
	tick := c.Change == "tick_after_proceed" || c.Change == "known_tick_after_proceed" || c.Change == "field_added" && c.After != nil && c.After.Kind == "checkbox"
	return tick && !cdcmap.AccountTypePage(c.Page) && cdcmap.AgreementName(c.Control)
}

// agreementWords: a tick that agrees, confirms or declares. A tick without
// them that CDC does not require is a choice about the person (a joint
// account, a US person): it is never ticked for anyone.
var agreementWords = regexp.MustCompile(`(?i)\b(agree|accept|confirm|declar|consent|undertak|acknowledg|understood|terms|certif|authori[sz])`)

// tickCode is the code CDC's box sends when ticked, from the reading's list.
func tickCode(c repair.CDCCase) (code, label string) {
	for _, o := range c.Options {
		if o.Code != "" {
			return o.Code, o.Label
		}
	}
	return "", ""
}

// askLabel is CDC's wording for our form: the control's label, else its box's.
func askLabel(label, boxLabel string) string {
	if strings.TrimSpace(label) == "" {
		label = boxLabel
	}
	label = strings.NewReplacer("<", "", ">", "").Replace(strings.TrimSpace(label))
	if r := []rune(label); len(r) > 300 {
		label = string(r[:300])
	}
	return label
}

func base(c repair.CDCCase) Disposition {
	d := Disposition{Case: c.ID, Change: strings.TrimSpace(c.Change + " " + c.Control), Category: Category(c), Control: c.Control, Step: c.Step, Label: c.Label}
	if c.Change == "new_page" && c.Address != "" {
		d.Control, d.Change = c.Address, "new_page "+c.Address
	}
	if c.After != nil {
		d.Required = c.After.Required
	} else if c.Before != nil {
		d.Required = c.Before.Required
	}
	return d
}

func owner(c repair.CDCCase, reason string) Disposition {
	d := base(c)
	d.Action, d.Reason, d.Decision = ActOwner, reason, "held for the owner"
	return d
}

// submittedOnly: why a change seen only on a submitted application is held.
const submittedOnly = "only a submitted application's reading showed this: CDC draws the form read-only then, and nobody waits. A person adds it to the map's read-only view if it is one"

func today() string {
	return time.Now().In(time.FixedZone("Asia/Karachi", 5*3600)).Format("2006-01-02")
}

// Guard applies the plan's and the owner's rules to the model's proposals. It
// never accepts a name or code the reading does not show, never patches a
// protected entry, and never deletes anything from the map. When the model and
// the detector disagree it holds the case for the owner.
//
// Owner's rules (2026-10-30): a question CDC adds and requires is asked on our
// form; an optional one is left empty, or, when it is generic (the same answer
// suits everyone, like the broker's questions), answered with one CDC code for
// every applicant. A question CDC removes stays in the map and is sent only
// when CDC shows it. Renamed buttons and fields keep every name.
func Guard(base0 *cdcmap.Snapshot, cases []repair.CDCCase, evidence []Evidence, decisions []repair.CDCDecision) []Disposition {
	byID := map[string]repair.CDCDecision{}
	for _, d := range decisions {
		byID[d.ID] = d
	}
	since := today()
	out := make([]Disposition, 0, len(cases))
	renamed := map[string]string{} // logical key -> new name, to cover the pair's other case
	pairs := map[string]string{}   // old CDC name -> new CDC name
	for i, c := range cases {
		d, ok := byID[c.ID]
		ev := evidence[i]
		page, _ := base0.Page(c.Page)
		switch {
		case ev.Change.Submitted:
			// Whatever a model says: the map's read-only view is reviewed code
			// (cmd/cdcmap-build), and an edit made from it would loosen the page an
			// applicant fills in (2026-11-24: repair db498e57adebe0a0 planned to let
			// page 52.2's mailing country be absent).
			out = append(out, owner(c, submittedOnly))
			continue
		case !ok:
			out = append(out, owner(c, "the agent gave no decision"))
			continue
		case !ev.Found:
			out = append(out, owner(c, "no recorded CDC reading still shows this change"))
			continue
		case c.Protected && !tickAllowed(c):
			out = append(out, owner(c, "protected CDC behaviour (codes, passwords, consent, declaration, Sahulat-only, final submit): CDC_PROTECTED.md section 7"))
			continue
		case !contains(allowedClasses[c.Change], d.Class):
			out = append(out, owner(c, "the agent's class ("+d.Class+") does not fit what the detector saw ("+c.Change+")"))
			continue
		}
		disp := base(c)
		switch c.Change {
		case "new_page":
			// Owner, 2026-11-08: "use deepseek for new pages, so that the map stays
			// unaffected". DeepSeek's plan (PlanCDCPage) is checked here against
			// CDC's own reading; agentPageOps decides what is applied.
			pd, why := agentPageOps(base0, c, ev, d.Page, since)
			if why != "" {
				held := owner(c, why)
				held.Ops = pd.Ops // a plan that needs the person stays in the record, ready
				out = append(out, held)
				continue
			}
			disp = pd
		case "document_added":
			out = append(out, owner(c, "CDC's document list has a row the map does not know: pyPSX cannot upload it until a person maps it"))
			continue
		case "first_reading":
			out = append(out, owner(c, "the first reading of a page the map has never recorded: a person adds its items; nobody waits on it"))
			continue
		case "document_rule_changed":
			out = append(out, owner(c, "CDC changed whether this document is asked for: the form's document list is reviewed code"))
			continue
		case "new_message":
			out = append(out, owner(c, "CDC answered with a message the map does not expect; a person must read it"))
			continue
		case "field_moved":
			out = append(out, owner(c, "a question moved to another sub-step: the save that sends it changes, which is code"))
			continue
		case "flag_changed":
			disp.Action, disp.Decision = ActResolve, "nothing to change: the flow follows CDC's own flags"
			disp.Reason = "CDC changed how it marks " + c.Control + " for a test identity"
		case "redirect_changed":
			disp.Action, disp.Decision = ActApply, "the map records the new next page"
			disp.Reason = "CDC now sends this page on to page " + c.Control
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpSetNext, Page: c.Page, Next: []string{c.Control}}}
		case "address_changed":
			path := ev.Reading.Path
			if path == "" {
				out = append(out, owner(c, "the new address is not in the reading"))
				continue
			}
			disp.Action, disp.Decision = ActApply, "new address used; the old one is kept"
			disp.Reason = "CDC moved page " + c.Page + " to " + c.Control
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpSetPath, Page: c.Page, Path: path}}
		case "button_changed":
			key := ""
			for k, a := range page.Actions {
				if a.Request == c.Control || contains(a.Alternatives, c.Control) {
					key = k
				}
			}
			if key == "" || !contains(c.Buttons, d.Replacement) {
				out = append(out, owner(c, "the button pyPSX presses is gone and no new one matches: CDC may have changed the flow"))
				continue
			}
			disp.Category = "button_renamed"
			disp.Action, disp.Decision = ActApply, "both names kept; pyPSX presses the one the page shows"
			disp.Reason = "CDC shows button " + d.Replacement + " for " + c.Control
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpAddAlternative, Page: c.Page, Key: key, Name: d.Replacement}}
		case "field_removed", "field_added":
			if d.Class == "renamed" {
				oldName, newName := c.Control, d.Replacement
				before, after := c.Before, shapeFor(ev.Reading, d.Replacement)
				if c.Change == "field_added" {
					oldName, newName = d.Replacement, c.Control
					before, after = variantShape(page, oldName, c.Step), c.After
				}
				key := knownNames(page)[oldName]
				if key == "" || !sameShape(before, after) {
					out = append(out, owner(c, "the proposed rename "+oldName+" -> "+newName+" is not the same kind of control"))
					continue
				}
				if prev, done := renamed[key]; done {
					if prev == newName {
						disp.Action, disp.Decision, disp.Reason = ActCovered, "same rename as another line", "covered"
						out = append(out, disp)
						continue
					}
					out = append(out, owner(c, "two different renames proposed for "+oldName))
					continue
				}
				renamed[key] = newName
				pairs[oldName] = newName
				disp.Category = "renamed"
				if after != nil && after.Kind == "checkbox" {
					disp.Category = "tickbox_renamed"
				}
				disp.Control = newName
				disp.Action, disp.Decision = ActApply, "both names kept; pyPSX sends the one the page shows"
				disp.Reason = "CDC renamed " + oldName + " to " + newName + "; the question is unchanged"
				disp.Ops = []cdcmap.Op{{Op: cdcmap.OpRenameField, Page: c.Page, Key: key, Name: newName}}
				break
			}
			if c.Change == "field_removed" {
				key := knownNames(page)[c.Control]
				if key == "" {
					out = append(out, owner(c, "the removed control is not in the map"))
					continue
				}
				// Only a Normal account stopped showing it: that account's shape
				// records it as not shown. The field stays expected on Sahulat.
				if c.AccountType == cdcmap.AccountNormal {
					kind := "input"
					if c.Before != nil && c.Before.Kind != "" {
						kind = c.Before.Kind
					}
					disp.Action = ActApply
					disp.Decision = "kept in the map; the Normal account's shape records it as not shown"
					disp.Reason = "CDC no longer shows " + c.Control + " on a Normal account"
					disp.Ops = []cdcmap.Op{{Op: cdcmap.OpSetVariant, Page: c.Page, Key: key, Step: c.Step, Control: &cdcmap.Control{Kind: kind}}}
					break
				}
				disp.Action = ActApply
				disp.Decision = "kept in the map; sent only when CDC shows it"
				disp.Reason = "CDC no longer shows " + c.Control + " (it may come back, or differ by profile)"
				disp.Ops = []cdcmap.Op{{Op: cdcmap.OpMayBeAbsent, Page: c.Page, Key: key, Since: since}}
				break
			}
			a := c.After
			if a == nil {
				out = append(out, owner(c, "the added control is not in the reading"))
				continue
			}
			tick := a.Kind == "checkbox" && a.Visible && !a.Readonly
			// An agreement or declaration that is not a tick (text to accept,
			// a signature field): a person decides. Ticks are automatic.
			if d.Class == "agreement_text" && !tick {
				out = append(out, owner(c, "the agent reads it as an agreement or declaration that is not a tick box"))
				continue
			}
			// A Normal account's new control with no sub-step would be sent to
			// every account's page, so a person looks at it.
			if c.AccountType == cdcmap.AccountNormal && c.Step == "" {
				out = append(out, owner(c, "a control only a Normal account shows, on a page with no sub-step"))
				continue
			}
			op := cdcmap.Op{Op: cdcmap.OpAddField, Page: c.Page, Key: c.Control, Name: c.Control}
			if c.Step != "" {
				op.Step = c.Step
				op.Control = controlFor(ev.Reading, c.Control)
			}
			ans := &cdcmap.Answer{Step: c.Step, Since: since}
			code, boxLabel := tickCode(c)
			switch {
			case a.Readonly || !a.Visible || a.Kind == "hidden":
				ans.Mode = cdcmap.AnswerEmpty
				disp.Decision = "not shown: CDC fills or displays it"
			case tick && (a.Required || d.Class == "agreement_text" || agreementWords.MatchString(c.Label+" "+boxLabel)):
				if code == "" {
					out = append(out, owner(c, "the code the tick box sends is not in the reading"))
					continue
				}
				ans.Mode, ans.Value, ans.Tick, ans.Label = cdcmap.AnswerDefault, code, code, askLabel(c.Label, boxLabel)
				disp.Decision = "ticked automatically for every applicant (owner, 2026-10-30: all CDC ticks are automatic)"
			case tick:
				ans.Mode = cdcmap.AnswerEmpty
				disp.Decision = "left unticked: a choice about the person, not an agreement"
			case a.Required && d.Answer == "default" && d.Value != "" && optionCode(cdcmap.ControlDetail{Options: optionDetails(c)}, d.Value) && !Personal(c.Label, c.Control):
				// Owner, 2026-11-08: a generic required question (the same answer
				// suits everyone) is answered, not brought to the applicant.
				ans.Mode, ans.Value = cdcmap.AnswerDefault, d.Value
				disp.Decision = "generic, required by CDC: every applicant is answered " + optionLabel(c, d.Value)
			case a.Required:
				ans.Mode = cdcmap.AnswerAsk
				disp.Decision = "asked on our form (CDC requires it)"
			// A generic question gets one code for all; ticks are handled above.
			case d.Answer == "default" && d.Value != "" && a.Kind != "checkbox":
				ans.Mode, ans.Value = cdcmap.AnswerDefault, d.Value
				disp.Decision = "generic: every applicant is answered " + optionLabel(c, d.Value)
			default:
				ans.Mode = cdcmap.AnswerEmpty
				disp.Decision = "left empty (optional)"
			}
			op.Answer = ans
			disp.Action = ActApply
			disp.Reason = "CDC added " + c.Control
			disp.Ops = []cdcmap.Op{op}
		case "tick_after_proceed":
			a := c.After
			code, boxLabel := tickCode(c)
			if a == nil || a.Kind != "checkbox" || code == "" {
				out = append(out, owner(c, "the new tick, or the code its box sends, is not in the reading"))
				continue
			}
			op := cdcmap.Op{Op: cdcmap.OpAddField, Page: c.Page, Key: c.Control, Name: c.Control, After: cdcmap.AfterProceed}
			if c.Step != "" {
				op.Step = c.Step
				op.Control = controlFor(ev.Reading, c.Control)
			}
			op.Answer = &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: code, Tick: code, Label: askLabel(c.Label, boxLabel), Step: c.Step, Since: since}
			disp.Action = ActApply
			disp.Decision = "ticked automatically (owner, 2026-10-30): CDC shows it only after Proceed, so pyPSX presses Proceed, ticks it and presses again"
			disp.Reason = "CDC refused Proceed until " + c.Control + " was ticked; the box was not on the page before"
			disp.Ops = []cdcmap.Op{op}
		case "known_tick_after_proceed":
			key := knownNames(page)[c.Control]
			if key == "" {
				out = append(out, owner(c, "the tick is not in the map"))
				continue
			}
			disp.Action = ActApply
			disp.Decision = "the map records that CDC shows it only after Proceed; pyPSX presses Proceed, ticks it and presses again (once)"
			disp.Reason = "CDC no longer shows " + c.Control + " at first; it appears once Proceed is pressed"
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpAppearsAfter, Page: c.Page, Key: key, After: cdcmap.AfterProceed}}
		case "options_changed":
			key := knownNames(page)[c.Control]
			control := controlFor(ev.Reading, c.Control)
			if key == "" || control == nil || control.OptionsDigest == "" || c.Step == "" {
				out = append(out, owner(c, "the changed list is not in the reading"))
				continue
			}
			disp.Action, disp.Decision = ActApply, "both lists kept; our form reads CDC's list with the page"
			disp.Reason = "CDC changed the choices of " + c.Control
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpAddDigest, Page: c.Page, Key: key, Step: c.Step, Digest: control.OptionsDigest}}
		case "required_changed", "kind_changed":
			key := knownNames(page)[c.Control]
			control := controlFor(ev.Reading, c.Control)
			if key == "" || control == nil || c.Step == "" {
				out = append(out, owner(c, "the changed control is not in the reading"))
				continue
			}
			disp.Action = ActApply
			disp.Decision = "the map takes CDC's structure; CDC's answer to the next save confirms it (rolled back if refused)"
			disp.Reason = "CDC changed " + c.Control + " (" + disp.Category + ")"
			disp.Ops = []cdcmap.Op{{Op: cdcmap.OpSetVariant, Page: c.Page, Key: key, Step: c.Step, Control: control}}
		default:
			out = append(out, owner(c, "an unknown kind of change"))
			continue
		}
		out = append(out, disp)
	}
	// The other side of a structure-checked rename is explained by it, whatever
	// the model called that side (2026-10-29 live: Gemini named the added
	// control a rename and the removed one "removed"). A protected side stays
	// held; the rename itself still has to pass the proofs.
	for oldName, newName := range pairs {
		for i, c := range cases {
			if out[i].Action == ActCovered || len(out[i].Ops) > 0 && out[i].Ops[0].Op == cdcmap.OpRenameField || c.Protected {
				continue
			}
			if c.Change == "field_removed" && c.Control == oldName || c.Change == "field_added" && c.Control == newName {
				d := base(c)
				d.Action, d.Decision, d.Reason = ActCovered, "explained by the rename "+oldName+" -> "+newName, "covered"
				out[i] = d
			}
		}
	}
	for i := range out {
		for _, d := range decisions {
			if d.ID == out[i].Case {
				out[i].Agent = d.Class
				if d.Replacement != "" {
					out[i].Agent += " -> " + d.Replacement
				}
				if d.Answer != "" {
					out[i].Agent += "; " + d.Answer
					if d.Value != "" {
						out[i].Agent += " " + d.Value
					}
				}
			}
		}
	}
	return out
}

func optionLabel(c repair.CDCCase, code string) string {
	for _, o := range c.Options {
		if o.Code == code && o.Label != "" {
			return "\"" + o.Label + "\" (" + code + ")"
		}
	}
	return code
}

func controlFor(o cdcmap.Observation, name string) *cdcmap.Control {
	for _, oc := range o.Controls {
		if oc.ID == name {
			return &cdcmap.Control{Kind: oc.Kind, Required: oc.Required, Readonly: oc.Readonly, Visible: oc.Visible, OptionsDigest: oc.OptionsDigest}
		}
	}
	return nil
}

func shapeFor(o cdcmap.Observation, name string) *repair.CDCShape {
	for _, oc := range o.Controls {
		if oc.ID == name {
			return shapeOfObserved(oc)
		}
	}
	return nil
}

func variantShape(p cdcmap.Page, name, step string) *repair.CDCShape {
	for _, f := range p.Fields {
		if f.Name == name {
			if v, ok := f.Variants[step]; ok {
				return shapeOfVariant(v)
			}
		}
	}
	return nil
}

// Plan sums dispositions: owner wins; otherwise the ops and whether a live
// write proof is needed.
type Plan struct {
	Owner      bool
	Resolve    bool // only rule changes, nothing to apply
	WriteProof bool
	Ops        []cdcmap.Op
}

func Summarize(ds []Disposition) Plan {
	var p Plan
	resolveOnly := len(ds) > 0
	for _, d := range ds {
		switch d.Action {
		case ActOwner:
			p.Owner = true
		case ActApplyWriteProof:
			p.WriteProof = true
		}
		if d.Action != ActResolve && d.Action != ActCovered {
			resolveOnly = false
		}
		p.Ops = append(p.Ops, d.Ops...)
	}
	p.Resolve = resolveOnly && !p.Owner
	return p
}

// agentPageOps turns DeepSeek's plan for a new page into map edits, under the
// owner's rules, using only what CDC's reading shows. A non-empty reason means
// the page is held for the owner (with the edits, when there are some).
//
//   - Never a protected page id (sign-up, declaration, account type, ...).
//   - The parent is a known, unprotected page; a dialog's parent is the page the
//     walk opened it from, when the reading says so (CDC beats the model).
//   - The forward button is on the page; a step never presses a Submit.
//   - Every visible control is answered: a tick that agrees, confirms or
//     declares (or that CDC requires) is ticked with the code its box sends; any
//     other tick is left unticked; read-only or hidden controls are left empty;
//     an optional question is left empty or given one generic code. A required
//     question that is not a tick needs the applicant: the page is held, with
//     the plan ready (owner, 2026-10-30: a required question is asked).
func agentPageOps(m *cdcmap.Snapshot, c repair.CDCCase, ev Evidence, plan *repair.CDCPagePlan, since string) (Disposition, string) {
	d := base(c)
	switch {
	case cdcmap.ProtectedPage(c.Page) || cdcmap.AccountTypePage(c.Page):
		return d, "a new page with a protected page number: CDC_PROTECTED.md section 7"
	case OutsidePath(ev.Reading) && ev.Reading.Path != "":
		d.Ops = []cdcmap.Op{{Op: cdcmap.OpAddPage, Page: c.Page, Path: ev.Reading.Path, Outside: true}}
		d.Action, d.Category = ActApply, "new_page"
		d.Decision = "recorded as off the account-opening path (an account utility or a viewer): never pressed, its controls not compared"
		d.Reason = "CDC page " + c.Page + " (" + c.Address + ") has a password field or nothing that passes it"
		return d, ""
	case plan == nil:
		return d, "a page the map does not know, and no plan for it from DeepSeek yet"
	case ev.Reading.Path == "":
		return d, "the new page's address is not in the reading"
	case ev.Reading.From != "" && plan.Parent != ev.Reading.From:
		return d, "DeepSeek's parent page (" + plan.Parent + ") is not the page CDC opened it from (" + ev.Reading.From + ")"
	case !contains(ev.Reading.Buttons, plan.Forward):
		return d, "the forward button DeepSeek chose is not on the page"
	case notForward.MatchString(plan.Forward):
		return d, "the button DeepSeek chose (" + plan.Forward + ") goes back, closes or deletes"
	}
	kind := cdcmap.AgentDialog
	if plan.Kind == "step" {
		kind = cdcmap.AgentStep
	}
	ops := []cdcmap.Op{{Op: cdcmap.OpAddPage, Page: c.Page, Path: ev.Reading.Path, Forward: plan.Forward, Agent: &cdcmap.AgentPage{Kind: kind, Parent: plan.Parent, Since: since}}}
	byID := map[string]repair.CDCPageAnswer{}
	for _, a := range plan.Answers {
		byID[a.ID] = a
	}
	details := map[string]cdcmap.ControlDetail{}
	for _, det := range ev.Reading.Details {
		details[det.ID] = det
	}
	asked := []string{}
	for _, oc := range ev.Reading.Controls {
		if oc.Kind == "hidden" || !strings.HasPrefix(oc.ID, "P"+c.Page+"_") {
			continue
		}
		det := details[oc.ID]
		ans := &cdcmap.Answer{Mode: cdcmap.AnswerEmpty, Since: since}
		tick := oc.Kind == "checkbox" && oc.Visible && !oc.Readonly
		code := ""
		for _, o := range det.Options {
			if o.Code != "" {
				code = o.Code
				break
			}
		}
		a := byID[oc.ID]
		switch {
		case !oc.Visible || oc.Readonly:
		case tick && (oc.Required || agreementWords.MatchString(det.Label)):
			if code == "" {
				return Disposition{Ops: ops}, "the code tick box " + oc.ID + " sends is not in the reading"
			}
			ans.Mode, ans.Value, ans.Tick, ans.Label = cdcmap.AnswerDefault, code, code, askLabel(det.Label, "")
		case tick:
		// Owner, 2026-11-08: "if it is a questionaire, that is required, we first
		// see what it is asking ... generic questions. we can answer the generic
		// questions and no need to bring it to the front user. however if it is a
		// personal question, like mother name, or brother name etc. than we simply
		// bring that question to the front end. via the api."
		case a.Answer == "default" && a.Value != "" && optionCode(det, a.Value) && !Personal(det.Label, oc.ID):
			ans.Mode, ans.Value = cdcmap.AnswerDefault, a.Value
		case oc.Required || a.Answer == "ask":
			asked = append(asked, oc.ID)
			ans.Mode, ans.Label, ans.Kind = cdcmap.AnswerAsk, askLabel(det.Label, oc.ID), oc.Kind
			for _, o := range det.Options {
				if o.Code != "" && len(ans.Choices) < 300 {
					ans.Choices = append(ans.Choices, cdcmap.OptionDetail{Code: o.Code, Label: strings.NewReplacer("<", "", ">", "").Replace(o.Label)})
				}
			}
		}
		if cdcmap.ProtectedName(oc.ID) && ans.Tick == "" && ans.Mode != cdcmap.AnswerEmpty {
			return Disposition{Ops: ops}, "a protected control on the new page: " + oc.ID
		}
		ops = append(ops, cdcmap.Op{Op: cdcmap.OpAddField, Page: c.Page, Key: oc.ID, Name: oc.ID, Answer: ans})
	}
	if len(ops) > 50 {
		return Disposition{Ops: ops[:50]}, "the new page has more controls than one map change may add"
	}
	d.Ops = ops
	d.Action = ActApply
	d.Category = "new_page"
	d.Decision = "mapped by the agent as a " + kind + " from page " + plan.Parent + "; pyPSX passes it with " + plan.Forward
	if len(asked) > 0 {
		d.Decision += "; the applicant is asked " + strings.Join(asked, ", ") + " on our form and through the API (journey)"
	}
	d.Reason = "CDC added page " + c.Page + " (" + c.Address + ")"
	return d, ""
}

func optionCode(det cdcmap.ControlDetail, code string) bool {
	for _, o := range det.Options {
		if o.Code == code {
			return true
		}
	}
	return false
}

// personalWords mark a question only the applicant can answer, whatever the
// model says: their own or a relative's name, identity, contact, address,
// money, work or family (owner, 2026-11-08: "a personal question, like mother
// name, or brother name etc."). Generic questions (the kind of investment, how
// long, a yes/no that suits everyone) do not match.
var personalWords = regexp.MustCompile(`(?i)\b(name|father|mother|husband|wife|spouse|brother|sister|son|daughter|child|relative|guardian|nominee|family|maiden|birth|age|gender|marital|religion|cnic|nic|passport|identity|id card|address|city|phone|mobile|email|contact|income|salary|earning|wealth|asset|employer|occupation|profession|job|business|company|bank|iban|account number|signature|tax|ntn|tin)\b`)

// Personal reports a question only the applicant can answer, from CDC's label
// (or, without one, its control name).
func Personal(label, control string) bool {
	if strings.TrimSpace(label) == "" {
		label = strings.ReplaceAll(control, "_", " ")
	}
	return personalWords.MatchString(label)
}

func optionDetails(c repair.CDCCase) []cdcmap.OptionDetail {
	out := make([]cdcmap.OptionDetail, 0, len(c.Options))
	for _, o := range c.Options {
		out = append(out, cdcmap.OptionDetail{Code: o.Code, Label: o.Label})
	}
	return out
}

// notForward: buttons that never pass a page (owner's rule for new pages: the
// forward button completes the page and moves on).
var notForward = regexp.MustCompile(`(?i)cancel|close|back|previous|prev_|delete|remove|reset|logout|sign_?out`)

// OutsidePath: a page that is not a step of opening an account, read from CDC's
// reading: it has a password field (change password, page 107 on 2026-11-08),
// or no button that passes it (a viewer with only Back, page 134).
func OutsidePath(o cdcmap.Observation) bool {
	for _, c := range o.Controls {
		if c.Kind == "password" {
			return true
		}
	}
	for _, b := range o.Buttons {
		if !notForward.MatchString(b) {
			return false
		}
	}
	return true
}
