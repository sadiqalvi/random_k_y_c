package autorepair

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The agent's own record of each pull request (owner, 2026-10-31: "i want the
// agent to perform the pr and actually provide a detailed description for that
// pr, and document that for itself so that later on when for eg. a fix is
// reverted by cdc or the new version is not working it can simply look at the
// documentation, find the pr and either revert back to or reference the old
// code").
//
// Every PR carries the same text three ways: the PR description, the record
// file docs/cdc-repairs/<repair id>.md, and one appended row of
// docs/cdc-repairs/INDEX.md (append only, like the change log). A later repair
// of the same page lists the earlier ones (their PRs, map versions and what
// they changed), so the agent, the owner and a developer can go back to the
// version before a fix: the map in the service by its version, the code by
// reverting the PR.

const indexPath = kycRoot + "docs/cdc-repairs/INDEX.md"

// PRDescription is the detailed description of one repair's pull request.
// history is every earlier repair of the same page, newest first.
func PRDescription(rep store.CDCRepair, st State, stages []StageResult, history []store.CDCRepair, draft bool) string {
	var b strings.Builder
	if draft {
		// Owner, 2026-11-06: two held PRs could not be understood. Say first what
		// merging does and what the owner has to do.
		b.WriteString("## What you need to do\n\n")
		b.WriteString("**Nothing changes in the map or on the server by merging this.** It only saves this record in the repo. ")
		b.WriteString("The change below is waiting for a person because the agents may not fix it alone. ")
		b.WriteString("To fix it: ask a developer or a local Claude session to map it, then deploy; the next walk closes it. Merge this record whenever you like.\n\n")
	}
	b.WriteString("## What CDC changed\n\n")
	fmt.Fprintf(&b, "CDC page %s, seen on %s. ", rep.Page, firstNonEmpty(st.SeenOn, "(date not recorded)"))
	if st.Blocking {
		b.WriteString("Jobs that write this page waited until it was fixed; other pages kept running.\n\n")
	} else {
		b.WriteString("A rule or page-order change; nobody was held by it.\n\n")
	}
	if len(st.Dispositions) > 0 {
		b.WriteString("| Change | CDC item | Sub-step | Required | Kind | What the agent did | Why |\n|---|---|---|---|---|---|---|\n")
		for _, d := range st.Dispositions {
			req := "no"
			if d.Required {
				req = "yes"
			}
			decision := d.Decision
			if d.Action == ActOwner {
				decision = "held for the owner"
			}
			fmt.Fprintf(&b, "| %s | `%s` %s | %s | %s | %s | %s | %s |\n", cell(d.Change), cell(d.Control), cell(d.Label), cell(d.Step), req, cell(strings.ReplaceAll(d.Category, "_", " ")), cell(decision), cell(d.Reason))
		}
		b.WriteString("\n")
	} else if len(st.Cases) > 0 {
		for _, c := range st.Cases {
			fmt.Fprintf(&b, "- %s `%s`\n", c.Change, c.Control)
		}
		b.WriteString("\n")
	}
	if st.Note != "" {
		b.WriteString(st.Note + "\n\n")
	}

	b.WriteString("## What this PR changes\n\n")
	if draft {
		fmt.Fprintf(&b, "- The CDC map: nothing. The service stays on `%.12s`.\n", rep.BaseVersion)
	} else {
		fmt.Fprintf(&b, "- The CDC map: version `%.12s` becomes `%.12s`. The service already runs the candidate (released after the proof below); this PR keeps the code in step.\n", rep.BaseVersion, firstNonEmpty(rep.CandidateVersion, "(none)"))
	}
	var ops []string
	for _, d := range st.Dispositions {
		for _, op := range d.Ops {
			line := op.Op + " " + firstNonEmpty(op.Name, op.Key)
			if op.Step != "" {
				line += " (" + op.Step + ")"
			}
			ops = append(ops, strings.TrimSpace(line))
		}
	}
	if len(ops) > 0 {
		fmt.Fprintf(&b, "- Map edits on page %s: %s. Nothing is removed: old names, lists and addresses stay in the map, so a CDC that goes back to them is recognised.\n", rep.Page, strings.Join(ops, "; "))
	}
	fmt.Fprintf(&b, "- Records: `docs/cdc-repairs/%s.md` (this text), one row in `docs/cdc-repairs/INDEX.md`, rows in `docs/CDC_CHANGE_LOG.md` (and `docs/SAHULAT_FORM.md` for a form page).\n\n", rep.ID)

	if len(stages) > 0 {
		b.WriteString("## Proof\n\n")
		for _, s := range stages {
			state := "failed"
			if s.Passed {
				state = "passed"
			} else if s.Skipped {
				state = "not run"
			}
			who := ""
			if s.Identity != "" {
				who = " (" + s.Identity + ")"
			}
			fmt.Fprintf(&b, "- Stage %d %s%s: %s\n", s.Stage, state, who, s.Detail)
		}
		b.WriteString("\n")
	}
	if st.Provider != "" {
		fmt.Fprintf(&b, "Assessed by %s %s (%d request(s)).", st.Provider, st.Model, st.Requests)
		if st.Escalated != "" {
			b.WriteString(" " + st.Escalated + ".")
		}
		b.WriteString("\n\n")
	}

	b.WriteString("## How to undo\n\n")
	if draft {
		b.WriteString("- Nothing was applied, so there is nothing to undo. Reverting this PR only removes the record, and the change log is append-only, so leave it.\n\n")
	} else {
	fmt.Fprintf(&b, "- In the service: the previous map `%.12s` is kept. The first live runs on the candidate are watched; if they fail, the service rolls back to it by itself. By hand: activate `%.12s` again (`cdcmap-release`, AI_AGENT_OPERATIONS.md).\n", rep.BaseVersion, rep.BaseVersion)
	b.WriteString("- In the code: revert this PR's merge commit (`git revert -m 1 <merge>`); the map page file returns to the version before.\n")
	b.WriteString("- If CDC goes back to what it showed before: nothing to do. The map still knows the old names, lists and addresses.\n\n")
	}

	b.WriteString("## Earlier repairs of this page\n\n")
	if len(history) == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("| Repair | Status | Map | Pull request |\n|---|---|---|---|\n")
		for _, h := range history {
			fmt.Fprintf(&b, "| `%s` (%s) | %s | `%.12s` → `%.12s` | %s |\n", h.ID, h.UpdatedAt.Format("2006-01-02"), strings.ToLower(strings.ReplaceAll(h.Status, "_", " ")), h.BaseVersion, firstNonEmpty(h.CandidateVersion, "none"), firstNonEmpty(h.PRURL, "none"))
		}
		b.WriteString("\n")
	}

	// For the agent and any tool that reads these records later.
	type change struct {
		Kind    string `json:"kind"`
		Control string `json:"control,omitempty"`
		Step    string `json:"step,omitempty"`
		Action  string `json:"action"`
	}
	machine := struct {
		Repair    string   `json:"repair"`
		Page      string   `json:"page"`
		Base      string   `json:"base_version"`
		Candidate string   `json:"candidate_version,omitempty"`
		Held      bool     `json:"held"`
		Changes   []change `json:"changes"`
		Earlier   []string `json:"earlier_repairs,omitempty"`
	}{Repair: rep.ID, Page: rep.Page, Base: rep.BaseVersion, Candidate: rep.CandidateVersion, Held: draft, Changes: []change{}}
	for _, d := range st.Dispositions {
		machine.Changes = append(machine.Changes, change{Kind: d.Change, Control: d.Control, Step: d.Step, Action: d.Action})
	}
	for _, h := range history {
		machine.Earlier = append(machine.Earlier, h.ID)
	}
	raw, _ := json.MarshalIndent(machine, "", "  ")
	b.WriteString("<details><summary>Record for the agent</summary>\n\n```json\n" + string(raw) + "\n```\n</details>\n")
	return b.String()
}

// IndexRow is the repair's line in docs/cdc-repairs/INDEX.md.
func IndexRow(rep store.CDCRepair, st State, branch string, draft bool) string {
	var changes []string
	for _, d := range st.Dispositions {
		changes = append(changes, d.Change+" "+d.Control)
	}
	if len(changes) == 0 {
		for _, c := range st.Cases {
			changes = append(changes, c.Change+" "+c.Control)
		}
	}
	state := "released"
	if draft {
		state = "held for the owner"
	}
	return fmt.Sprintf("| %s | `%s` | %s | %s | `%.12s` → `%.12s` | %s | `%s` |\n",
		firstNonEmpty(st.SeenOn, rep.UpdatedAt.Format("2006-01-02")), rep.ID, rep.Page, cell(strings.Join(changes, "; ")), rep.BaseVersion, firstNonEmpty(rep.CandidateVersion, "none"), state, branch)
}

// pageHistory is every other repair of page, newest first.
func pageHistory(all []store.CDCRepair, page, except string) []store.CDCRepair {
	var out []store.CDCRepair
	for _, r := range all {
		if r.Page == page && r.ID != except {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func cell(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "|", "/"), "\n", " "))
}
