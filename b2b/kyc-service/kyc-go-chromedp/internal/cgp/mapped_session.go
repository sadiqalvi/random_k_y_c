package cgp

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Existing Go field names are stable logical keys at this boundary. Only the
// pinned map names go to CDC. Guards, values and acceptance remain in Go.
type mapBinding struct {
	fields, reverse map[string]string
	base, current   *cdcmap.Snapshot
}

var bindingCache sync.Map

func binding(ctx context.Context) mapBinding {
	version := cdcmap.FromContext(ctx).Version()
	if cached, ok := bindingCache.Load(version); ok {
		return cached.(mapBinding)
	}
	b := mapBinding{fields: map[string]string{}, reverse: map[string]string{}, base: cdcmap.Baseline(), current: cdcmap.FromContext(ctx)}
	for _, id := range b.base.PageIDs() {
		old, _ := b.base.Page(id)
		next, ok := b.current.Page(id)
		if !ok {
			continue
		}
		for key, f := range old.Fields {
			if n, ok := next.Fields[key]; ok {
				b.fields[f.Name] = n.Name
				if n.Name != f.Name {
					b.reverse[n.Name] = f.Name
				}
				// An old name CDC may show again reads back as the same field.
				for _, alias := range n.Aliases {
					if alias != f.Name {
						b.reverse[alias] = f.Name
					}
				}
			}
		}
	}
	actual, _ := bindingCache.LoadOrStore(version, b)
	return actual.(mapBinding)
}

func mappedReadValue(ctx context.Context, s Session, target string, items map[string]string, read string) (string, error) {
	b := binding(ctx)
	if name := b.fields[read]; name != "" {
		read = name
	}
	return s.ReadLiveValue(ctx, b.address(target, false), b.items(items), read)
}
func mappedDerive(ctx context.Context, s Session, target string, items map[string]string, read []string) (map[string]string, error) {
	b := binding(ctx)
	values, err := s.DeriveValues(ctx, b.address(target, false), b.items(items), b.names(read))
	return reverseKeys(b, values), err
}
func reverseKeys[V any](b mapBinding, in map[string]V) map[string]V {
	if in == nil {
		return nil
	}
	out := make(map[string]V, len(in))
	for key, value := range in {
		if old := b.reverse[key]; old != "" {
			key = old
		}
		out[key] = value
	}
	return out
}
func mappedSchema(ctx context.Context, s Session, target, prefix string, items map[string]string) ([]PageSchemaItem, error) {
	b := binding(ctx)
	out, err := s.ReadPageSchema(ctx, b.address(target, false), prefix, b.items(items))
	for i := range out {
		if old := b.reverse[out[i].ID]; old != "" {
			out[i].ID = old
		}
	}
	return out, err
}
func mappedPrompts(ctx context.Context, s Session, target string, ids []string, items map[string]string) (map[string]*PagePrompt, error) {
	b := binding(ctx)
	out, err := s.ReadPagePrompts(ctx, b.address(target, false), b.names(ids), b.items(items))
	return reverseKeys(b, out), err
}
func mappedDiagnostics(ctx context.Context, s Session, target string, ids []string, items map[string]string) (map[string]DomDiagnostic, error) {
	b := binding(ctx)
	out, err := s.ReadDomDiagnostics(ctx, b.address(target, false), b.names(ids), b.items(items))
	return reverseKeys(b, out), err
}

// MapGet applies the job's pin to reads made directly by step handlers.
func MapGet(ctx context.Context, s interface {
	Get(context.Context, string) (string, error)
}, target string) (string, error) {
	return mappedGet(ctx, s, target)
}

// MapSchema applies the pin while preserving unknown live field identifiers.
func MapSchema(ctx context.Context, s Session, target, prefix string, items map[string]string) ([]PageSchemaItem, error) {
	return mappedSchema(ctx, s, target, prefix, items)
}

func (b mapBinding) items(items map[string]string) map[string]string {
	if items == nil {
		return nil
	}
	out := make(map[string]string, len(items))
	for k, v := range items {
		if name := b.fields[k]; name != "" {
			k = name
		}
		out[k] = v
	}
	return out
}

func (b mapBinding) names(ids []string) []string {
	if ids == nil {
		return nil
	}
	out := append([]string(nil), ids...)
	for i, k := range out {
		if name := b.fields[k]; name != "" {
			out[i] = name
		}
	}
	return out
}

func (b mapBinding) address(raw string, reverse bool) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	for _, id := range b.base.PageIDs() {
		old, _ := b.base.Page(id)
		next, ok := b.current.Page(id)
		if !ok || old.DynamicURL || next.DynamicURL {
			continue
		}
		from, to := old.Path, next.Path
		if reverse {
			from, to = to, from
		}
		if u.Path == from {
			u.Path = to
			break
		}
	}
	return u.String()
}

type submitter interface {
	Submit(context.Context, SubmitSpec) (SubmitResult, error)
}

func mappedSubmit(ctx context.Context, s submitter, spec SubmitSpec) (SubmitResult, error) {
	if observer := cdcmap.ObserverFrom(ctx); observer != nil {
		if err := observer.BeforeWrite(ctx, spec.PageID); err != nil {
			return SubmitResult{}, err
		}
	}
	b := binding(ctx)
	old, known := b.base.Page(spec.PageID)
	next, exists := b.current.Page(spec.PageID)
	if !known && exists && next.Agent != nil {
		old, known = next, true // a page the agent mapped: no Go code knows it (agent_pages.go)
	}
	if !known || !exists {
		return SubmitResult{}, errors.New("CDC page is absent from pinned map")
	}
	found := false
	// Two actions can share one CDC button (page 50's Proceed_Mobile_Verification:
	// verify_mobile with the SMS code, verify_mobile_pmd without, 2026-11-13). The
	// one whose postcondition the caller asked for wins; otherwise the first by
	// request, as before (every other request has one action).
	keys := make([]string, 0, len(old.Actions))
	for key, action := range old.Actions {
		if action.Request == spec.Request && action.Success == spec.Expect && action.Redirect == spec.ExpectRedirect {
			keys = append([]string{key}, keys...)
		} else if action.Request == spec.Request {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		a, ok := next.Actions[key]
		if !ok {
			return SubmitResult{}, errors.New("CDC action is absent from pinned map")
		}
		spec.Request, spec.Expect, spec.ExpectRedirect = a.Request, a.Success, a.Redirect
		// The map's other names for this action (cdcmap.Action.Alternatives): the
		// browser presses whichever the page shows (2026-10-29: 55.1's Next_FATCA
		// became Proceed_mobile_FATCA). A caller's own list wins.
		if len(spec.RequestAlternatives) == 0 {
			spec.RequestAlternatives = a.Alternatives
		}
		found = true
		break
	}
	// Runtime-discovered requests and delete labels must retain their existing
	// rendered-page checks (CDC signed dialogs, KYC_REFERENCE R3).
	if !found && !old.DynamicActions && spec.ClickLabel == "" {
		return SubmitResult{}, errors.New("CDC action is absent from reviewed map")
	}
	spec.URL = b.address(spec.URL, false)
	spec.Items = b.items(spec.Items)
	spec.FireChangeFor = b.names(spec.FireChangeFor)
	if name := b.fields[spec.RequireItem]; name != "" {
		spec.RequireItem = name
	}
	addMapKnowledge(ctx, &spec, next)
	spec.CDCMapVersion = b.current.Version()
	res, err := s.Submit(ctx, spec)
	if err != nil && spec.After == "" && tickRefused(err) {
		res, err = pressAgain(ctx, s, spec, old, next, res, err)
	} else if err != nil && !spec.AgentPass && cdcRefused(err) {
		res, err = agentDialogs(ctx, s, spec, old, next, res, err)
	}
	if err == nil && !spec.AgentPass {
		res, err = agentSteps(ctx, s, res)
	}
	res.Redirect = b.address(res.Redirect, true)
	return res, err
}

// tickRefusal is CDC refusing a press because a box is not ticked. Read live on
// 54.1, 2026-10-29: "Undertaking and Declaration/ Disclaimer/ Terms &
// Conditions must be checked".
var tickRefusal = regexp.MustCompile(`(?i)must be (checked|ticked)|please (check|tick) |(tick|check) the box`)

// tickRefused reads every message CDC gave, not only the first the error shows.
func tickRefused(err error) bool {
	if tickRefusal.MatchString(err.Error()) {
		return true
	}
	var v *ValidationError
	if errors.As(err, &v) {
		for _, m := range append([]string{v.Message}, v.PortalErrors...) {
			if tickRefusal.MatchString(m) {
				return true
			}
		}
	}
	return false
}

// pressAgain handles a tick CDC renders only once a press is refused for it
// (owner, 2026-10-30: "when you press proceed the tick box appears and we are
// told to proceed we need to tick that box"; 54.1 did it after a save on
// 2026-10-29).
//
//   - The map knows the tick (appears_after, or a tick CDC may not render at
//     once) and the submit has its value (the person's answer, or reviewed
//     Go): pressed again once, on a fresh render, which shows the box, and the
//     browser sends it. For a tick that appears after a save, the answers are
//     saved as a draft first, as ProfessionFlow does. The second press is
//     marked (SubmitSpec.After), so it is never repeated.
//   - The submit already sends a tick or agreement the map knows without that
//     mark: its own code handles it (54.1's ProfessionFlow saves a draft and
//     presses again), so nothing more happens here.
//   - Otherwise the tick is new: the page is rendered again and observed as a
//     render after a refusal, never filled or pressed. The detector reports the
//     new tick and the observer holds the page, so the job waits for the
//     repair agent instead of failing.
func pressAgain(ctx context.Context, s submitter, spec SubmitSpec, old, page cdcmap.Page, res SubmitResult, err error) (SubmitResult, error) {
	absent := page.MayBeAbsentNames()
	late, save, handled := 0, false, false
	for _, f := range page.Fields {
		if spec.Items[f.Name] == "" {
			continue
		}
		switch {
		case f.AppearsAfter != "" || absent[f.Name] && isTick(f):
			late++
			save = save || f.AppearsAfter == cdcmap.AfterSave
		case isTick(f) || cdcmap.ProtectedName(f.Name):
			handled = true
		}
	}
	if late == 0 {
		if o, ok := s.(afterObserver); ok && !handled && !spec.SkipNavigate && cdcmap.ObserverFrom(ctx) != nil {
			var hold *cdcmap.HoldError
			if oerr := o.ObserveAfter(ctx, spec); errors.As(oerr, &hold) {
				return res, oerr
			}
		}
		return res, err
	}
	again := spec
	again.After = cdcmap.AfterProceed
	if save {
		if request := draftRequestFor(spec, old, page); request != "" {
			draft := spec
			draft.Request, draft.RequestAlternatives, draft.SkipValidate = request, nil, true
			draft.Items = map[string]string{}
			for k, v := range spec.Items {
				if f, ok := page.Fields[k]; !ok || f.AppearsAfter == "" {
					draft.Items[k] = v
				}
			}
			if _, derr := s.Submit(ctx, draft); derr != nil {
				return res, err
			}
			again.After = cdcmap.AfterSave
		}
	}
	return s.Submit(ctx, again)
}

// afterObserver renders a page again and observes it as a render after a
// refused press, without filling or pressing anything (steps.liveBrowserSession).
type afterObserver interface {
	ObserveAfter(context.Context, SubmitSpec) error
}

func isTick(f cdcmap.Field) bool {
	for _, v := range f.Variants {
		if v.Kind == "checkbox" {
			return true
		}
	}
	return f.Answer != nil && f.Answer.Tick != ""
}

// draftRequestFor names the page's draft save in the pinned map, or "".
func draftRequestFor(spec SubmitSpec, old, page cdcmap.Page) string {
	step := ""
	if u, err := url.Parse(spec.URL); err == nil {
		for key, values := range u.Query() {
			if strings.HasSuffix(key, "_current_step") && len(values) > 0 {
				step = values[0]
			}
		}
	}
	request := DraftRequests[draftKey{Page: spec.PageID, Step: step}]
	if request == "" {
		return ""
	}
	for key, a := range old.Actions {
		if a.Request == request {
			if n, ok := page.Actions[key]; ok {
				return n.Request
			}
		}
	}
	return request
}

type getter interface {
	Get(context.Context, string) (string, error)
}

func mappedGet(ctx context.Context, s getter, target string) (string, error) {
	b := binding(ctx)
	body, err := s.Get(ctx, b.address(target, false))
	if err != nil {
		return body, err
	}
	if err := observeRead(ctx, body, b.address(target, false)); err != nil {
		return "", err
	}
	// Rewrite identifiers only. Replacing arbitrary strings could alter a value
	// that happens to equal a field name, or change CDC's signed hidden state.
	body = b.normalizeIdentifiers(body)
	return body, nil
}

// addMapKnowledge applies what the pinned map adds to a submit (owner,
// 2026-10-30: nothing is deleted; questions CDC adds are asked, left empty or
// given one answer for everyone). With none of it in the map the submit is
// unchanged. Every added item is optional: the browser drops it when the page
// does not render it, so an answer is never sent to a page without the field.
func addMapKnowledge(ctx context.Context, spec *SubmitSpec, page cdcmap.Page) {
	step := ""
	if u, err := url.Parse(spec.URL); err == nil {
		for key, values := range u.Query() {
			if strings.HasSuffix(key, "_current_step") && len(values) > 0 {
				step = spec.PageID + "." + values[0]
			}
		}
	}
	absent := page.MayBeAbsentNames()
	answers := cdcmap.AnswersFrom(ctx)
	optional := func(name string) {
		for _, n := range spec.OptionalItems {
			if n == name {
				return
			}
		}
		spec.OptionalItems = append(spec.OptionalItems, name)
	}
	names := make([]string, 0, len(page.Fields))
	for key := range page.Fields {
		names = append(names, key)
	}
	sort.Strings(names)
	for _, key := range names {
		f := page.Fields[key]
		_, sent := spec.Items[f.Name]
		if sent && len(f.Aliases) > 0 {
			if spec.ItemAlternatives == nil {
				spec.ItemAlternatives = map[string][]string{}
			}
			spec.ItemAlternatives[f.Name] = append([]string(nil), f.Aliases...)
		}
		if sent && (absent[f.Name] || f.AppearsAfter != "") {
			// A tick CDC renders only after a refused press is not on the first
			// render: the browser drops it there and pressAgain sends it.
			optional(f.Name)
		}
		a := f.Answer
		if sent || a == nil || a.Step != "" && step != "" && a.Step != step {
			continue
		}
		value, ok := "", false
		switch a.Mode {
		case cdcmap.AnswerDefault:
			value, ok = a.Value, true
		case cdcmap.AnswerAsk:
			value, ok = answers[f.Name]
			// An asked tick sends the code CDC's box sends, only when the person
			// ticked it on our form.
			if a.Tick != "" {
				value, ok = a.Tick, ok && ticked(value)
			}
		}
		if !ok || value == "" {
			continue
		}
		if spec.Items == nil {
			spec.Items = map[string]string{}
		}
		spec.Items[f.Name] = value
		optional(f.Name)
	}
}

// ticked reads the person's answer to an asked tick on our form.
func ticked(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "n", "no", "false", "0", "off":
		return false
	}
	return true
}
