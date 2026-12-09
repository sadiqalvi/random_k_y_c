package steps

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The document hub's "Submit Asset Class" in the daily walk (owner, 2026-10-31).
// It is CDC's last step before the broker page: with every document uploaded and
// the form saved, it opens page 62 (`cgp-asset-class`) and sends nothing (read
// live 2026-10-30, known-issues #252). The walk presses it for a test account
// whose CDC home shows no submitted application, so page 62 as a new applicant
// sees it is read every day. The session stays read-only: every POST and page
// submit is refused in the browser (enableReadOnly), so a button that has started
// to send a request sends nothing; the walk tells the owner by email. If CDC's
// home shows the application submitted after the press, the walk tells the owner
// too; that test account can then no longer show the steps before the submit,
// and the owner gives a new CNIC (owner, 2026-10-31).

// Forward outcomes, as stored in logs and sent to the owner (no values).
const (
	ForwardOpened62    = "opened_62"      // page 62 opened, nothing refused: CDC's order as mapped
	ForwardSentRequest = "sent_request"   // the press tried to send a request; the walk refused it
	ForwardElsewhere   = "went_elsewhere" // another page or a dialog opened
	ForwardNoEffect    = "no_effect"      // nothing opened within the wait
	ForwardAbsent      = "absent"         // no button: not pressed
	// ForwardDisabled: CDC draws the button disabled (not pressed). Told apart from
	// absent since 2026-11-22 (known-issues #454): every test account read "absent"
	// for two weeks while CDC drew it disabled, and a real submission then failed on
	// it (#453: the IBAN was not verified on CDC).
	ForwardDisabled = "disabled"
)

type forwardResult struct {
	Kind     string
	Landed   string   // route of the page or dialog that opened (path only)
	Blocked  []string // what the read-only session refused that the press sent
	Messages []string // CDC's own messages on the page, if nothing opened
	// OpenedRefused: requests page 62 sent while loading (its lists), refused
	// like every walk read's; not the press.
	OpenedRefused []string
}

// forwardWait is how long the walk waits for the press to open a page. The
// owner's own press and the 2026-10-30 probe opened page 62 at once; 20 s
// leaves room for a slow CDC without holding the walk long.
const forwardWait = 20 * time.Second

// walkForwardEnabled: KYC_CDC_WALK_FORWARD=off stops the walk pressing the
// button (every other read stays). Default on (owner, 2026-10-31).
func walkForwardEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_CDC_WALK_FORWARD")), "off")
}

// blockedRequest names a request the read-only walk refused: "page submit" or
// "METHOD path", then the CDC page that sent it and the kind of request, read
// from the APEX form fields p_flow_step_id and p_request. Never the query or
// any other field (p_instance is the session id; the values are the person's).
// A request to another site than CDC (base) is named by its host and marked
// "not CDC": 2026-10-31 live, the hub's "Submit Asset Class" also posts an
// analytics event (POST /2/httpapi), which sends nothing to CDC.
func blockedRequest(req *network.Request, base string) string {
	if req == nil {
		return "unknown"
	}
	name := req.Method + " "
	if u, err := url.Parse(req.URL); err == nil {
		b, _ := url.Parse(base)
		// Cloudflare's own checks (/cdn-cgi/) on CDC's host are not CDC either.
		if b == nil || b.Host == "" || !strings.EqualFold(u.Host, b.Host) || strings.HasPrefix(u.Path, "/cdn-cgi/") {
			return name + u.Host + u.Path + " " + notCDC
		}
		name += u.Path
	}
	if strings.Contains(req.URL, "wwv_flow.accept") {
		name = "page submit"
	}
	var body strings.Builder
	for _, e := range req.PostDataEntries {
		if b, err := base64.StdEncoding.DecodeString(e.Bytes); err == nil {
			body.Write(b)
		}
	}
	if form, err := url.ParseQuery(body.String()); err == nil {
		if page := form.Get("p_flow_step_id"); page != "" && len(page) <= 6 {
			name += " page=" + page
		}
		if r := form.Get("p_request"); r != "" {
			kind, process, _ := strings.Cut(r, "=")
			if kind == "APPLICATION_PROCESS" && len(process) <= 64 {
				kind += "=" + process
			} else if len(kind) > 32 {
				kind = kind[:32]
			}
			name += " request=" + kind
		}
	}
	return name
}

// notCDC marks a refused request to another site (analytics); never CDC's.
const notCDC = "(not CDC)"

// pressRefusals keeps the refusals the press itself caused: CDC requests sent
// by the hub, or by an unnamed page. Page 62's own requests while it loads (its
// lists) are page 62's reads, and requests to other sites send nothing to CDC;
// both are kept apart (opened), never alerted on.
func pressRefusals(all []string) (press, opened []string) {
	for _, b := range all {
		if strings.Contains(b, " page=62") || strings.HasSuffix(b, notCDC) {
			opened = append(opened, b)
			continue
		}
		press = append(press, b)
	}
	return press, opened
}

// classifyForward is what one press did. start is the hub's route; landed the
// address (or dialog source) after the press, "" when nothing opened.
func classifyForward(clicked, landed string, blocked []string) forwardResult {
	r := forwardResult{Blocked: blocked}
	if clicked == "disabled" {
		r.Kind = ForwardDisabled
		return r
	}
	if clicked != "clicked" {
		r.Kind = ForwardAbsent
		return r
	}
	if landed != "" {
		if u, err := url.Parse(landed); err == nil {
			r.Landed = pathSlug(u.Path)
		}
	}
	switch {
	case len(blocked) > 0:
		r.Kind = ForwardSentRequest
	case r.Landed == "cgp-asset-class" && !strings.HasPrefix(landed, "dialog:"):
		r.Kind = ForwardOpened62
	case landed != "":
		r.Kind = ForwardElsewhere
	default:
		r.Kind = ForwardNoEffect
	}
	return r
}

// pressForwardReadOnly renders rawURL, presses its enabled button labelled
// label once, and reports what opened and what the read-only block refused.
// Only for the read-only walk: it refuses on any other session.
func (s *liveBrowserSession) pressForwardReadOnly(caller context.Context, rawURL, label string) (forwardResult, error) {
	s.mu.Lock()
	readOnly := s.readOnly
	s.mu.Unlock()
	if !readOnly {
		return forwardResult{}, errors.New("the walk's forward press needs the read-only session")
	}
	ctx, done := s.op(caller, opGetTimeout+forwardWait)
	defer done()
	if err := s.lock(ctx); err != nil {
		return forwardResult{}, err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return forwardResult{}, err
	}
	var start string
	if err := chromedp.Run(ctx, chromex.Evaluate(`location.pathname`, &start)); err != nil {
		return forwardResult{}, err
	}
	s.mu.Lock()
	mark := len(s.blocked)
	s.mu.Unlock()
	if err := s.pace.wait(ctx); err != nil {
		return forwardResult{}, err
	}
	var clicked string
	js := fmt.Sprintf(`(function(){var b=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].find(x=>((x.innerText||x.value||'').trim()===%q));if(!b)return 'absent';if(b.disabled||b.getAttribute('aria-disabled')==='true'||b.offsetParent===null)return 'disabled';b.click();return 'clicked'})()`, label)
	if err := chromedp.Run(ctx, chromex.Evaluate(js, &clicked)); err != nil {
		return forwardResult{}, err
	}
	if clicked != "clicked" {
		// What the hub showed instead: the visible buttons' words, digits masked;
		// not the header's, which hold the person's name and login times
		// (2026-11-07: "absent" on a hub that showed the button in another read).
		var shown string
		_ = chromedp.Run(ctx, chromex.Evaluate(`location.pathname+' | '+[...document.querySelectorAll('button,a.t-Button')].filter(b=>b.offsetParent!==null&&!b.closest('.t-NavigationBar,.t-Header,.t-Header-nav')).map(b=>(b.innerText||'').replace(/\s+/g,' ').replace(/[0-9]/g,'#').trim().slice(0,30)).filter(Boolean).join(' / ')`, &shown))
		lvlog("hub %q %s; the page shows: %s", label, clicked, shown)
	}
	landed := ""
	if clicked == "clicked" {
		deadline := time.Now().Add(forwardWait)
		for landed == "" && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return forwardResult{}, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			var where struct {
				Path   string `json:"path"`
				Href   string `json:"href"`
				Dialog string `json:"dialog"`
			}
			_ = chromedp.Run(ctx, chromex.Evaluate(`(function(){var f=[].slice.call(document.querySelectorAll('iframe')).map(function(x){return x.getAttribute('src')||''}).filter(function(x){return x.indexOf('centralized-gateway-portal/')>=0})[0]||'';return {path:location.pathname,href:location.href,dialog:f}})()`, &where))
			switch {
			case where.Path != "" && where.Path != start:
				landed = where.Href
			case where.Dialog != "":
				landed = "dialog:" + strings.SplitN(where.Dialog, "?", 2)[0]
			}
			s.mu.Lock()
			refused := len(s.blocked) > mark
			s.mu.Unlock()
			if refused {
				// Give CDC's script a moment to show its answer, then stop.
				time.Sleep(time.Second)
				break
			}
		}
		if landed != "" && !strings.HasPrefix(landed, "dialog:") {
			_ = cgp.WaitAPEXReady(ctx, 15*time.Second)
		}
	}
	s.mu.Lock()
	blocked, opened := pressRefusals(append([]string(nil), s.blocked[mark:]...))
	s.mu.Unlock()
	r := classifyForward(clicked, strings.TrimPrefix(landed, "dialog:"), blocked)
	r.OpenedRefused = opened
	if strings.HasPrefix(landed, "dialog:") && r.Kind == ForwardOpened62 {
		r.Kind = ForwardElsewhere // page 62 inside a dialog is a change too
	}
	if r.Kind == ForwardNoEffect || r.Kind == ForwardSentRequest {
		_ = chromedp.Run(ctx, chromex.Evaluate(`Array.from(document.querySelectorAll('#APEX_ERROR_MESSAGE,#APEX_SUCCESS_MESSAGE,.a-Notification-item,.t-Alert-body,.t-Form-error,.a-Form-error,.ui-dialog-content')).map(e=>(e.innerText||'').replace(/\s+/g,' ').trim().slice(0,200)).filter(Boolean).slice(0,3)`, &r.Messages))
	}
	return r, nil
}

// Owner alerts: the worker sets one sender at start (cmd/worker,
// KYC_REPAIR_OWNER_EMAIL). Without it an alert is only logged.
var ownerAlert struct {
	sync.Mutex
	send func(ctx context.Context, subject, text string) error
}

// SetOwnerAlert sets how the walk and the submission tell the owner about a
// CDC change that needs a person (nil: log only).
func SetOwnerAlert(send func(ctx context.Context, subject, text string) error) {
	ownerAlert.Lock()
	ownerAlert.send = send
	ownerAlert.Unlock()
}

// alertOwner never carries a CNIC, password or session id: callers pass a test
// account's label and CDC's page names only.
func alertOwner(ctx context.Context, subject, text string) {
	ownerAlert.Lock()
	send := ownerAlert.send
	ownerAlert.Unlock()
	lvlog("owner alert: %s", subject)
	if send == nil {
		return
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := send(sendCtx, subject, text); err != nil {
		lvlog("owner alert not sent: %v", err)
	}
}

// forwardAlert is the owner's email for a press that did not do what the map
// says. Nil for the mapped outcome.
func forwardAlert(label string, r forwardResult, submittedAfter bool) (subject, text string, ok bool) {
	if label == "" {
		label = "a test account"
	}
	var b strings.Builder
	switch {
	case submittedAfter:
		subject = "pyPSX KYC: CDC submitted " + label + " after \"Submit Asset Class\""
		fmt.Fprintf(&b, "The daily read-only walk pressed \"Submit Asset Class\" on the document hub for test account %s. Afterwards CDC's home shows the application as submitted.\n\n", label)
		b.WriteString("pyPSX did not press \"Submit Profile\" or the declaration's Submit; the walk refuses every request that would send something. CDC may now submit the application from the hub, without the broker page.\n\n")
		b.WriteString("This test account can no longer show the steps before the submit. Please give a new CNIC (a new applicant with the form and documents saved, not submitted) for this test, and check one real application by hand before the next one runs.\n")
	case r.Kind == ForwardSentRequest:
		subject = "pyPSX KYC: CDC's \"Submit Asset Class\" now sends a request"
		fmt.Fprintf(&b, "The daily read-only walk pressed \"Submit Asset Class\" on the document hub for test account %s. The button tried to send a request to CDC (%s). The walk refused it, so nothing was sent and the account is unchanged.\n\n", label, strings.Join(r.Blocked, ", "))
		b.WriteString("Until now this button only opened the broker page (62). If it now submits, a real applicant's run would submit there. Please press it once by hand on a test account and tell pyPSX what CDC did; if it submits, give a new CNIC for testing.\n")
	case r.Kind == ForwardElsewhere:
		subject = "pyPSX KYC: CDC's \"Submit Asset Class\" opens another page"
		fmt.Fprintf(&b, "The daily read-only walk pressed \"Submit Asset Class\" on the document hub for test account %s. CDC opened %q instead of the broker page (cgp-asset-class). Nothing was sent.\n\nThe submission stops at this step until the map knows the new page.\n", label, r.Landed)
	case r.Kind == ForwardNoEffect:
		subject = "pyPSX KYC: CDC's \"Submit Asset Class\" did nothing"
		fmt.Fprintf(&b, "The daily read-only walk pressed \"Submit Asset Class\" on the document hub for test account %s and no page opened within %s. Nothing was sent.\n", label, forwardWait)
	default:
		return "", "", false
	}
	if len(r.Messages) > 0 {
		b.WriteString("\nCDC's message: " + strings.Join(r.Messages, " | ") + "\n")
	}
	return subject, b.String(), true
}

// staleStageAlert: a test account meant for the steps before the submit whose
// CDC home now shows a submitted application (someone or CDC submitted it).
func staleStageAlert(label, stage string) (subject, text string) {
	subject = "pyPSX KYC: test account " + label + " is now submitted on CDC"
	text = fmt.Sprintf("The daily read-only walk found that CDC's home shows a submitted application for test account %s, which is listed as %q (before the submit). The walk now reads it as a submitted account, so the pages before the submit (the document hub's \"Submit Asset Class\" and the broker page as a new applicant sees them) are no longer read every day.\n\nPlease give a new CNIC for that stage and change the account's stage in the test-account file.\n", label, stage)
	return subject, text
}

// preSubmitStage: a fixture stage whose account must not show a submitted application.
func preSubmitStage(stage string) bool {
	switch stage {
	case store.StageRegistered, store.StageIdentityVerified, store.StageFormSaved:
		return true
	}
	return false
}
