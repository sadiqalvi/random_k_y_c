package steps

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

const hubForwardLabel = cgp.HubForwardLabel

// hubForwardProbe presses the hub's forward button ONCE and records where CDC
// goes, as structure only (route, page, buttons, field ids), so the new final
// step can be mapped. It writes to CDC (the owner approved it for his test
// account, 2026-10-30), so it runs only for CNICs in KYC_HUB_PROBE_CNICS (local
// settings, never git); for anyone else it refuses.
func hubForwardProbe(ctx context.Context, prov IdentitySessionProvider, st store.Store, job store.Job, app store.Application, password string) error {
	if !listed("KYC_HUB_PROBE_CNICS", app.CNIC) {
		return worker.Terminal("schema: hub_forward_probe is for listed test accounts only (KYC_HUB_PROBE_CNICS)")
	}
	sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), password)
	if err != nil {
		return sessionOpenError("schema", err)
	}
	defer release()
	live, ok := sess.(*liveBrowserSession)
	if !ok {
		return worker.Terminal("schema: hub_forward_probe needs the live browser")
	}
	hub := cgp.HubPath
	if instance != "" {
		hub += "?session=" + instance
	}
	res, serr := sess.Submit(ctx, cgp.SubmitSpec{URL: hub, PageID: "56", ClickLabel: hubForwardLabel, ExpectRedirect: true})
	route, page := "", ""
	if u, e := url.Parse(res.Redirect); e == nil && res.Redirect != "" {
		route = pathSlug(u.Path)
		for k := range u.Query() {
			if strings.HasSuffix(k, "_current_step") {
				page += k + " "
			}
		}
	}
	landed := live.describeCurrentPage(ctx)
	detail := fmt.Sprintf("pressed %q: ok=%v redirect=%s %s errors=%v success=%q submit_error=%v || landed: %s",
		hubForwardLabel, res.OK, route, page, res.Errors, res.SuccessMessage, serr != nil, landed)
	lvlog("hub forward probe: %s", detail)
	if serr != nil {
		lvlog("hub forward probe error: %v", serr)
	}
	setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": serr == nil, "sub_step": "hub_forward_probe", "detail": detail}))
	if serr != nil && !errors.Is(serr, context.Canceled) {
		return worker.Terminal("schema: hub forward probe: " + serr.Error())
	}
	return nil
}

func pathSlug(path string) string {
	path = strings.TrimRight(path, "/")
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// describeCurrentPage is the page the browser is on now, structure only: its
// route, CDC page id, open dialog frames (route only), buttons and field ids.
func (s *liveBrowserSession) describeCurrentPage(caller context.Context) string {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return "unavailable"
	}
	defer s.unlock()
	var where string
	_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){var p=location.pathname.split('/').pop();var id=(document.getElementById('pFlowStepId')||{}).value||'';var frames=[].slice.call(document.querySelectorAll('iframe')).map(function(f){try{return (f.getAttribute('src')||'').split('?')[0].split('/').pop()}catch(e){return ''}}).filter(Boolean);var items=[].slice.call(document.querySelectorAll('input,select,textarea')).map(function(e){return e.name&&/^P[0-9]+_/.test(e.name)?e.name:(e.id&&/^P[0-9]+_/.test(e.id)?e.id:'')}).filter(Boolean);var seen={};items=items.filter(function(x){if(seen[x])return false;seen[x]=1;return true});return 'route='+p+' page='+id+' dialogs='+frames.join(',')+' fields='+items.slice(0,60).join(',')})()`, &where))
	return where + " || " + pageButtons(ctx, "")
}
