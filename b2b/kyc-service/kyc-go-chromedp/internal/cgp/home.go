package cgp

import (
	"html"
	"regexp"
	"strings"
)

// HubSection is one onboarding-section nav item on the CGP post-login home/hub,
// e.g. "Identity Verification" -> profile-validation, step 1. This is the resume
// state: which sections exist, their current step, and whether they are locked.
//
// Real markup (captured live, PII redacted):
//
//	<li data-id="" data-disabled="true" data-icon="m6" data-shortcut="">
//	  <a href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_uin=<CNIC>&amp;p50_current_step=1&amp;session=<S>">Identity Verification</a>
//	</li>
type HubSection struct {
	Label       string // "Identity Verification"
	Route       string // "profile-validation" (last path segment before the query)
	Href        string // full href (unescaped)
	CurrentStep string // from p<N>_current_step=<step>
	Disabled    bool   // data-disabled="true" on the <li>
}

var (
	// Layout-agnostic: matches an <a> with any attributes before/after href, so it
	// works for both the <li data-disabled><a href> menu and the APEX TreeView
	// (<a tabindex role class="a-TreeView-label" href ...>) the hub renders.
	reAnchor         = regexp.MustCompile(`(?is)<a\b([^>]*?)\bhref="([^"]+)"([^>]*?)>([^<]*)</a>`)
	reStep           = regexp.MustCompile(`current_step=(\d+)`)
	reAnchorDisabled = regexp.MustCompile(`(?i)(?:aria-disabled|data-disabled)="true"`)
)

// hubExclude are portal routes that are chrome, not onboarding sections. Using an
// exclude-set (not an allowlist) means a NEW section CDC adds is still picked up —
// the same "don't hardcode the section list" lesson as the Python document parser.
var hubExclude = map[string]bool{
	"home": true, "login": true, "logout": true, "sign-out": true,
	"change-password": true, "": true,
}

// ParseHubSections extracts the onboarding section list from the home/hub HTML.
// Selects portal section links by route (excluding chrome links), deduped by route.
func ParseHubSections(pageHTML string) []HubSection {
	var out []HubSection
	seen := map[string]bool{}
	for _, m := range reAnchor.FindAllStringSubmatch(pageHTML, -1) {
		attrsA, href, attrsB := m[1], html.UnescapeString(m[2]), m[3]
		label := strings.TrimSpace(html.UnescapeString(m[4]))
		if !strings.Contains(href, "/centralized-gateway-portal/") || label == "" {
			continue
		}
		route := routeOf(href)
		if hubExclude[route] || seen[route] {
			continue
		}
		seen[route] = true
		step := ""
		if sm := reStep.FindStringSubmatch(href); sm != nil {
			step = sm[1]
		}
		out = append(out, HubSection{
			Label:       label,
			Route:       route,
			Href:        href,
			CurrentStep: step,
			Disabled:    reAnchorDisabled.MatchString(attrsA + attrsB),
		})
	}
	return out
}

// routeOf returns the last path segment before the query string.
func routeOf(href string) string {
	path := href
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	path = strings.TrimRight(path, "/")
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}
