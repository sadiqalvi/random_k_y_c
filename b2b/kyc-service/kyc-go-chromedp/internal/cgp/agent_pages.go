package cgp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Pages the repair agent mapped from CDC's reading (cdcmap.Page.Agent; owner,
// 2026-11-08: "deepseek for new pages ... the whole kyc module after it is
// published, should not need manual intervention"). No Go code names them; they
// are run from the map with a fixed set of actions: open, fill from the map's
// answers (addMapKnowledge), press the forward action, follow CDC's redirect.
//
//   - A dialog (AgentDialog) behind a link on its parent: CDC refuses the
//     parent's forward press until it is submitted, as it did for the zakat
//     affidavit (page 146, 2026-11-07). After such a refusal the parent is saved
//     as a draft (so CDC's dialog shows what was entered), the dialog is opened
//     from the link on the parent, its forward action is pressed, and the parent
//     is pressed again, once.
//   - A step (AgentStep): CDC now sends the parent's forward press to it. Its
//     forward action is pressed and the flow follows on to where CDC sends it
//     next, at most maxAgentSteps pages in a row.
//
// A submit made for an agent page is marked AgentPass and never starts another
// round, so nothing here can loop.

const maxAgentSteps = 3

// agentPages lists the active map's agent pages of kind whose parent is parent.
func agentPages(m *cdcmap.Snapshot, kind, parent string) []cdcmap.Page {
	var out []cdcmap.Page
	if m == nil {
		return nil
	}
	for _, id := range m.PageIDs() {
		p, _ := m.Page(id)
		if p.Agent != nil && p.Agent.Kind == kind && (parent == "" || p.Agent.Parent == parent) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// cdcRefused: CDC answered the press with its own message (not a transport or
// browser failure).
func cdcRefused(err error) bool {
	var v *ValidationError
	return errors.As(err, &v)
}

// DialogLink finds the signed address of the dialog whose route is slug on a
// page's HTML (apex.navigation.dialog('...<slug>...')). CDC signs it per render:
// it is read, never built.
func DialogLink(html, slug string) string {
	if slug == "" {
		return ""
	}
	re := regexp.MustCompile(`apex\.navigation\.dialog\('([^']*` + regexp.QuoteMeta(slug) + `[^']*)'`)
	m := re.FindStringSubmatch(unescapeAPEX(html))
	if m == nil {
		return ""
	}
	return unescapeAPEX(m[1])
}

// DialogLinks lists every dialog address on a page (for the walk's discovery of
// dialogs the map does not know).
func DialogLinks(html string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range reAnyDialog.FindAllStringSubmatch(unescapeAPEX(html), -1) {
		link := unescapeAPEX(m[1])
		if !seen[link] {
			seen[link] = true
			out = append(out, link)
		}
	}
	return out
}

var reAnyDialog = regexp.MustCompile(`apex\.navigation\.dialog\('([^']+)'`)

func routeSlug(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func resolveAgainst(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// agentDialogs handles a refused press on a page that has agent dialogs. The
// original refusal is returned when no dialog link is on the page.
func agentDialogs(ctx context.Context, s submitter, spec SubmitSpec, old, page cdcmap.Page, res SubmitResult, err error) (SubmitResult, error) {
	dialogs := agentPages(binding(ctx).current, cdcmap.AgentDialog, spec.PageID)
	g, ok := s.(getter)
	if len(dialogs) == 0 || !ok {
		return res, err
	}
	if request := draftRequestFor(spec, old, page); request != "" {
		draft := spec
		draft.Request, draft.RequestAlternatives, draft.SkipValidate, draft.AgentPass = request, nil, true, true
		if _, derr := s.Submit(ctx, draft); derr != nil {
			return res, err
		}
	}
	html, gerr := g.Get(ctx, spec.URL)
	if gerr != nil {
		return res, err
	}
	opened := 0
	for _, d := range dialogs {
		link := DialogLink(html, routeSlug(d.Path))
		if link == "" {
			continue
		}
		forward := d.Actions[cdcmap.AgentForward].Request
		if _, derr := mappedSubmit(ctx, s, SubmitSpec{URL: resolveAgainst(spec.URL, link), PageID: d.ID, Request: forward, Items: map[string]string{}, ExpectRedirect: true, AgentPass: true}); derr != nil {
			return res, fmt.Errorf("CDC page %s (opened from page %s): %w", d.ID, spec.PageID, derr)
		}
		opened++
	}
	if opened == 0 {
		return res, err
	}
	again := spec
	again.AgentPass = true
	return s.Submit(ctx, again)
}

// agentSteps follows CDC's redirect through agent step pages.
func agentSteps(ctx context.Context, s submitter, res SubmitResult) (SubmitResult, error) {
	m := binding(ctx).current
	for i := 0; i < maxAgentSteps && res.Redirect != ""; i++ {
		u, err := url.Parse(res.Redirect)
		if err != nil {
			return res, nil
		}
		var step *cdcmap.Page
		for _, p := range agentPages(m, cdcmap.AgentStep, "") {
			if p.Path == u.Path {
				p := p
				step = &p
			}
		}
		if step == nil {
			return res, nil
		}
		forward := step.Actions[cdcmap.AgentForward].Request
		next, err := mappedSubmit(ctx, s, SubmitSpec{URL: res.Redirect, PageID: step.ID, Request: forward, Items: map[string]string{}, ExpectRedirect: true, AgentPass: true})
		if err != nil {
			return res, fmt.Errorf("CDC page %s: %w", step.ID, err)
		}
		res = next
	}
	return res, nil
}
