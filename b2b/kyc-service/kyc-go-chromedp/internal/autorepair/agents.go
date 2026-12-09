package autorepair

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

var errNoBudget = errors.New("no model budget left today")

// assess asks one agent about the cases, 10 per request, recording every
// request's tokens and estimated cost (owner, 2026-10-30).
func (r *Runner) assess(ctx context.Context, repairID string, client repair.Client, purpose string, cases []repair.CDCCase, blocking bool) ([]repair.CDCDecision, string, error) {
	var out []repair.CDCDecision
	for start := 0; start < len(cases); start += 10 {
		end := start + 10
		if end > len(cases) {
			end = len(cases)
		}
		limit := r.dailyRequests()
		if client.Provider == "deepseek" {
			limit = r.deepSeekDaily() // F29: all repairs, per day (was 240)
		}
		ok, err := r.Store.ReserveRepairRequest(ctx, client.Provider, r.now(), limit)
		if err != nil {
			return nil, "budget unavailable", err
		}
		if !ok {
			return nil, client.Provider + " daily request budget used up", errNoBudget
		}
		var usage repair.Usage
		c := client
		c.Observe = func(u repair.Usage) { usage = u }
		at := r.now()
		ds, err := c.AssessCDC(ctx, cases[start:end])
		outcome := "ok"
		var he *repair.HTTPError
		switch {
		case errors.As(err, &he):
			outcome = fmt.Sprintf("http_%d", he.Status)
		case errors.Is(err, repair.ErrModelTimeout):
			outcome = "timeout"
		case err != nil:
			outcome = "refused"
		}
		model := usage.Model
		if model == "" {
			model = client.Model
		}
		_ = r.Store.RecordRepairUsage(ctx, store.RepairUsage{At: at.UTC(), Provider: client.Provider, Model: model, Purpose: purpose, RepairID: repairID,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CacheHitTokens: usage.CacheHitTokens, CacheMissTokens: usage.CacheMissTokens,
			CostUSD: Cost(client.Provider, client.Model, usage, at), Peak: client.Provider == "deepseek" && DeepSeekPeak(at), Outcome: outcome})
		if err != nil {
			return nil, client.Provider + ": " + err.Error(), err
		}
		out = append(out, ds...)
	}
	return out, "", nil
}

// MajorCases reports a repair with a major change: one that needs judgement about
// what CDC now asks of a person or where the flow goes. The rest (a renamed
// control, a changed list, a hidden or read-only control, a message, an address)
// are minor. Owner, 2026-11-06: DeepSeek for major tasks, Gemini for minor ones.
// The guard decides what is done either way.
func MajorCases(cases []repair.CDCCase) bool {
	for _, c := range cases {
		switch Category(c) {
		// Owner, 2026-11-08: "utilize gemini for the renamed buttons, or new
		// questions or tick boxes, etc. and then use deepseek for new pages".
		// Gemini first for everything on a known page (renames, new or removed
		// questions, ticks, lists, required marks, a missing button); DeepSeek
		// first when the shape of the flow changes. Each is the other's fallback.
		case "new_page", "flow_changed", "question_moved", "document_added", "document_rule_changed":
			return true
		}
		if c.Protected {
			return true
		}
	}
	return false
}

// escalationAllowed applies DeepSeek's cost rules: a daily estimated-spend cap,
// and off-peak only unless applicants are held on the page (peak rates are
// double, owner 2026-10-30). The second value says why not.
func (r *Runner) escalationAllowed(ctx context.Context, blocking bool) (bool, string) {
	at := r.now()
	if DeepSeekPeak(at) {
		switch r.DeepSeekPeak {
		case "always":
		case "never":
			return false, "DeepSeek waits for off-peak (" + NextOffPeak(at).Format("15:04 UTC") + ")"
		default:
			if !blocking {
				return false, "DeepSeek waits for off-peak (" + NextOffPeak(at).Format("15:04 UTC") + "): nobody is held by this change"
			}
		}
	}
	if r.DeepSeekDailyUSD > 0 {
		spent, err := r.Store.RepairCostOn(ctx, r.Escalation.Provider, at)
		if err != nil || spent >= r.DeepSeekDailyUSD {
			return false, fmt.Sprintf("DeepSeek's daily cap ($%.2f) is reached", r.DeepSeekDailyUSD)
		}
	}
	return true, ""
}

// weakAnswer says why a guard result is the model's fault rather than a rule:
// those cases are worth a second opinion. Protected entries, new pages and the
// like are held whatever any model says, so they never escalate.
func weakAnswer(ds []Disposition) string {
	for _, d := range ds {
		if d.Action != ActOwner {
			continue
		}
		for _, sign := range []string{"gave no decision", "does not fit what the detector saw", "is not the same kind of control", "two different renames"} {
			if strings.Contains(d.Reason, sign) {
				return "the first agent's answer could not be used (" + d.Change + ": " + d.Reason + ")"
			}
		}
	}
	return ""
}

func escalationReason(err error, note string) string {
	if note != "" {
		return note
	}
	if err != nil {
		return err.Error()
	}
	return "the first agent could not settle it"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// AssessForBenchmark runs one agent on the cases with the runner's budget and
// usage records (purpose "benchmark"), for cmd/cdc-repair -benchmark.
func (r *Runner) AssessForBenchmark(ctx context.Context, client repair.Client, cases []repair.CDCCase) ([]repair.CDCDecision, string, error) {
	return r.assess(ctx, "", client, "benchmark", cases, true)
}

// planPages asks DeepSeek how to pass each new page (owner, 2026-11-08: "use
// gemini for the renamed buttons, or new questions or tick boxes ... and then
// use deepseek for new pages, so that the map stays unaffected"). It uses the
// same budget, usage record and off-peak rule as DeepSeek's other requests.
// Without DeepSeek, Gemini plans it. The plan rides on the case's decision and
// Guard checks it against CDC's reading (agentPageOps).
func (r *Runner) planPages(ctx context.Context, repairID string, base *cdcmap.Snapshot, cases []repair.CDCCase, evidence []Evidence, decisions []repair.CDCDecision, blocking bool, budget *Budget) string {
	client := r.Model
	if r.Escalation != nil && r.Escalation.Provider == "deepseek" {
		ok, wait := r.escalationAllowed(ctx, blocking)
		if why := r.paidHold(budget); ok && why != "" {
			ok, wait = false, why // F29: DeepSeek's per-repair cap
		}
		if ok {
			client = *r.Escalation
			if r.MajorThinking != "" {
				client.DeepSeekThinking = r.MajorThinking
			}
		} else if wait != "" && r.Model.Provider != "deepseek" {
			return wait
		}
	}
	known := []repair.CDCKnownPage{}
	for _, id := range base.PageIDs() {
		p, _ := base.Page(id)
		if cdcmap.ProtectedPage(id) || cdcmap.AccountTypePage(id) {
			continue
		}
		known = append(known, repair.CDCKnownPage{Page: id, Address: routeOf(p.Path)})
	}
	note := ""
	for i, c := range cases {
		if c.Change != "new_page" || i >= len(evidence) || !evidence[i].Found {
			continue
		}
		di := -1
		for j := range decisions {
			if decisions[j].ID == c.ID && decisions[j].Class == "new_step" {
				di = j
			}
		}
		if di < 0 {
			continue
		}
		o := evidence[i].Reading
		if OutsidePath(o) {
			continue // recorded as off the path by the guard; no plan needed
		}
		pc := repair.CDCPageCase{Page: c.Page, Address: routeOf(o.Path), Buttons: o.Buttons, From: o.From, Pages: known}
		details := map[string]cdcmap.ControlDetail{}
		for _, d := range o.Details {
			details[d.ID] = d
		}
		for _, oc := range o.Controls {
			if oc.Kind == "hidden" || len(pc.Controls) >= 120 {
				continue
			}
			ctl := repair.CDCPageControl{ID: oc.ID, Kind: oc.Kind, Required: oc.Required, Readonly: oc.Readonly, Visible: oc.Visible, Label: details[oc.ID].Label}
			for _, op := range details[oc.ID].Options {
				ctl.Options = append(ctl.Options, repair.CDCOption{Code: op.Code, Label: op.Label})
			}
			pc.Controls = append(pc.Controls, ctl)
		}
		limit := r.dailyRequests()
		if client.Provider == "deepseek" {
			limit = r.deepSeekDaily() // F29: all repairs, per day (was 240)
		}
		if ok, err := r.Store.ReserveRepairRequest(ctx, client.Provider, r.now(), limit); err != nil || !ok {
			return client.Provider + " daily request budget used up"
		}
		var usage repair.Usage
		cl := client
		cl.Observe = func(u repair.Usage) { usage = u }
		at := r.now()
		plan, err := cl.PlanCDCPage(ctx, pc)
		budget.spent(client.Provider, 1)
		outcome := "ok"
		if err != nil {
			outcome, note = "refused", client.Provider+" could not plan page "+c.Page+": "+err.Error()
		}
		model := usage.Model
		if model == "" {
			model = client.Model
		}
		_ = r.Store.RecordRepairUsage(ctx, store.RepairUsage{At: at.UTC(), Provider: client.Provider, Model: model, Purpose: "new_page", RepairID: repairID,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CacheHitTokens: usage.CacheHitTokens, CacheMissTokens: usage.CacheMissTokens,
			CostUSD: Cost(client.Provider, client.Model, usage, at), Peak: client.Provider == "deepseek" && DeepSeekPeak(at), Outcome: outcome})
		if err == nil {
			p := plan
			decisions[di].Page = &p
		}
	}
	return note
}

func routeOf(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}
