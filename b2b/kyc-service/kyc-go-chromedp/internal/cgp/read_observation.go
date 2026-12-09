package cgp

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// A fetched page has no reliable CSS visibility. Store its identifiers as a
// partial observation; only the existing rendered DOM can establish removals.
func observeRead(ctx context.Context, body, target string) error {
	observer := cdcmap.ObserverFrom(ctx)
	if observer == nil {
		return nil
	}
	snapshot := cdcmap.FromContext(ctx)
	u, err := url.Parse(target)
	if err != nil {
		return nil
	}
	// CDC's returned page number wins over route aliases. In particular the
	// document hub's workflow alias is 67, but its rendered page is 56 (live,
	// 2026-10-28). Unknown returned pages must reach the new-page detector too.
	page := ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"]
	for _, id := range snapshot.PageIDs() {
		if page != "" {
			break
		}
		p, _ := snapshot.Page(id)
		if p.Path != "" && p.Path == u.Path {
			page = id
			break
		}
	}
	if page == "" {
		return nil
	}
	o := cdcmap.Observation{Version: snapshot.Version(), Page: page, Complete: false}
	for key, values := range u.Query() {
		if strings.HasSuffix(key, "_current_step") && len(values) > 0 {
			o.Step = page + "." + values[0]
		}
	}
	for _, item := range DiscoverItems(body, "P"+page+"_") {
		o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: item.ID, Kind: item.Kind, Required: item.Required, Readonly: item.Readonly})
	}
	sort.Slice(o.Controls, func(i, j int) bool { return o.Controls[i].ID < o.Controls[j].ID })
	if page == "50" {
		o.Flags = IdentityFlags(ctx, body)
	}
	return observer.Observe(ctx, o)
}

// IdentityFlags is page 50's verification status as words (verified, needed,
// missing), never values (CDC_PROTECTED I6, T3).
func IdentityFlags(ctx context.Context, body string) map[string]string {
	state := ParseIdentityState(binding(ctx).normalizeIdentifiers(body))
	flags := map[string]string{}
	for name, value := range map[string]*bool{"email": state.Email, "mobile": state.Mobile, "biometric": state.Biometric, "iban": state.IBAN} {
		status := "missing"
		if value != nil {
			status = "needed"
			if *value {
				status = "verified"
			}
		}
		flags[name] = status
	}
	return flags
}
