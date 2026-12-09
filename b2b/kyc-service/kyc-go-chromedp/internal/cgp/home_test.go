package cgp

import "testing"

// Fixture mixing BOTH observed layouts (session/UIN fake, no PII):
//   - APEX TreeView anchors (attrs BEFORE href) — the layout that broke the first parser
//   - an aria-disabled anchor
//   - chrome links (home / Sign Out / Change Password) that must be excluded
//   - a duplicate route that must be deduped
const hubFixture = `
<ul class="a-TreeView">
<li><a tabindex="-1" role="treeitem" class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_uin=0000000000000&amp;p50_current_step=1&amp;session=999" aria-level="1" aria-selected="false">Identity Verification</a></li>
<li><a role="treeitem" aria-disabled="true" class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/personal-info?p52_uin=0000000000000&amp;p52_current_step=2&amp;session=999">Personal Information</a></li>
<li><a class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/other-details?session=999">Related Information</a></li>
<li><a class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/risk-profiling?p55_current_step=3&amp;session=999">Risk Profiling</a></li>
<li><a class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/investor-documents?session=999">Upload Documents</a></li>
<li><a class="a-TreeView-label" href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_current_step=1&amp;session=999">Identity Verification (dupe)</a></li>
<li><a href="/cdc/cgp/r/centralized-gateway-portal/home?session=999">Home</a></li>
<li><a href="/cdc/cgp/r/centralized-gateway-portal/logout?session=999">Sign Out</a></li>
<li><a href="/cdc/cgp/r/centralized-gateway-portal/change-password">Change Password</a></li>
</ul>`

func TestParseHubSections(t *testing.T) {
	got := ParseHubSections(hubFixture)
	want := []HubSection{
		{Label: "Identity Verification", Route: "profile-validation", CurrentStep: "1", Disabled: false},
		{Label: "Personal Information", Route: "personal-info", CurrentStep: "2", Disabled: true},
		{Label: "Related Information", Route: "other-details", CurrentStep: "", Disabled: false},
		{Label: "Risk Profiling", Route: "risk-profiling", CurrentStep: "3", Disabled: false},
		{Label: "Upload Documents", Route: "investor-documents", CurrentStep: "", Disabled: false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d sections, want %d (chrome links excluded, dupe deduped): %#v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Label != w.Label || g.Route != w.Route || g.CurrentStep != w.CurrentStep || g.Disabled != w.Disabled {
			t.Errorf("section %d = {%q %q step=%q disabled=%v}, want {%q %q step=%q disabled=%v}",
				i, g.Label, g.Route, g.CurrentStep, g.Disabled, w.Label, w.Route, w.CurrentStep, w.Disabled)
		}
	}
}

func TestParseHubSections_Empty(t *testing.T) {
	if s := ParseHubSections(`<html><body>no sections here</body></html>`); len(s) != 0 {
		t.Fatalf("want 0, got %#v", s)
	}
}
