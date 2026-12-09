package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"strings"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// submitGuard is the list of page submits a tab may send, page id to request
// names. It is checked three times: the spec before anything is filled, the body
// the page built (its own page id and request, not ours), and in the browser, where
// any other submit is aborted. A body that cannot be read is refused.
// Why (owner, 2026-12-03, Stage 1): the draft probe writes on CDC, and a mistake in
// our own code, or CDC's page submitting by itself, must never press Submit, Proceed
// or Submit_Update.
type submitGuard map[string]map[string]bool

// guardNeverAllowed can be on no guard, whatever it lists.
func guardNeverAllowed(page, request string) bool {
	r := strings.ToLower(request)
	switch page {
	case "62", "86", "90", "50", "63", "65", "66", "94":
		return true
	}
	return strings.Contains(r, "proceed") || strings.Contains(r, "next") || strings.Contains(r, "submit") || strings.Contains(r, "update") || r == ""
}

func (g submitGuard) allows(page, request string) bool {
	return !guardNeverAllowed(page, request) && g[page][request]
}

// backgroundAllowed: a change handler's request of a listed page. Its body must name the
// page; one that cannot be read is refused.
func backgroundAllowed(pages map[string]bool, contentType, body string) bool {
	page, request, err := acceptTarget(contentType, body)
	return err == nil && pages[page] && strings.HasPrefix(request, "PLUGIN=")
}

// setGuard limits the tab to g and refuses every background request that is not a
// plain read. An empty g refuses every submit too.
// Why background requests (2026-12-03, live on 9899): changing the occupation on 54.1
// and pressing nothing still changed the saved occupation and closed "Submit Asset
// Class". No page submit had been sent: CDC's own change handlers save by wwv_flow.ajax.
func (s *liveBrowserSession) setGuard(ctx context.Context, g submitGuard) error {
	if g == nil {
		g = submitGuard{}
	}
	s.mu.Lock()
	s.guard = g
	s.mu.Unlock()
	return chromedp.Run(ctx, fetch.Enable().WithPatterns([]*fetch.RequestPattern{
		{URLPattern: "*", RequestStage: fetch.RequestStageRequest},
		{URLPattern: "*wwv_flow.accept*", RequestStage: fetch.RequestStageResponse},
	}))
}

// guardRefusesBackground: any request that could write, other than a page submit
// (guardRefuses decides those).
func (s *liveBrowserSession) guardRefusesBackground(e *fetch.EventRequestPaused) bool {
	s.mu.Lock()
	on, pages := s.guard != nil, s.guardPages
	s.mu.Unlock()
	m := e.Request.Method
	if on && m == "POST" && len(pages) > 0 && strings.HasSuffix(strings.SplitN(e.Request.URL, "?", 2)[0], "/wwv_flow.ajax") && backgroundAllowed(pages, headerValue(e.Request.Headers, "Content-Type"), extractPostData(e.Request)) {
		return false
	}
	return on && !strings.Contains(e.Request.URL, "wwv_flow.accept") && (strings.Contains(e.Request.URL, "wwv_flow.ajax") || (m != "GET" && m != "HEAD" && m != "OPTIONS"))
}

// guardChange stands for the page submit CDC's own change handler makes (no request).
const guardChange = "(change)"

// onceLeft and takeOnce: a press the owner allowed once (probeReopen). It is spent
// when it is sent, whatever CDC answers.
func (s *liveBrowserSession) onceLeft(page, request string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guardOnce[page+"/"+request]
}

func (s *liveBrowserSession) takeOnce(page, request string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.guardOnce[page+"/"+request] {
		return false
	}
	delete(s.guardOnce, page+"/"+request)
	return true
}

func (s *liveBrowserSession) guardSpec(spec cgp.SubmitSpec) error {
	s.mu.Lock()
	g := s.guard
	s.mu.Unlock()
	if g == nil {
		return nil
	}
	if spec.ChangeOnly && s.onceLeft(spec.PageID, guardChange) {
		return nil // CDC's own page submit from a change handler, allowed once (guardRefuses)
	}
	if !(g.allows(spec.PageID, spec.Request) || s.onceLeft(spec.PageID, spec.Request)) || spec.ChangeOnly || spec.ClickLabel != "" || spec.SkipNavigate {
		return fmt.Errorf("guard: page %s request %s is not allowed in this run", spec.PageID, spec.Request)
	}
	for _, alt := range spec.RequestAlternatives {
		if !g.allows(spec.PageID, alt) && !s.onceLeft(spec.PageID, alt) {
			return fmt.Errorf("guard: page %s request %s is not allowed in this run", spec.PageID, alt)
		}
	}
	return nil
}

// guardBody reads the page's own body; the returned func ends the pass.
func (s *liveBrowserSession) guardBody(c captured, _ cgp.SubmitSpec) (func(), error) {
	s.mu.Lock()
	g := s.guard
	s.mu.Unlock()
	if g == nil {
		return func() {}, nil
	}
	page, request, err := acceptTarget(c.ContentType, c.Body)
	if err != nil {
		return nil, errors.New("guard: the page's submit could not be read, so it was not sent")
	}
	if !g.allows(page, request) && !s.takeOnce(page, request) {
		return nil, fmt.Errorf("guard: the page built a submit of page %s request %s, which is not allowed", page, request)
	}
	s.mu.Lock()
	s.guardPass = true
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.guardPass = false
		s.mu.Unlock()
	}, nil
}

// guardRefuses: with a guard, a page submit leaves the browser only as a replay the
// guard has read. One caught for replay is aborted by captureForReplay itself.
func (s *liveBrowserSession) guardRefuses(e *fetch.EventRequestPaused) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.guard == nil {
		return false
	}
	if headerValue(e.Request.Headers, replayHeader) != "" {
		return !s.guardPass
	}
	if s.cdcOwnSubmit && s.guardOnce["50/"+guardChange] {
		page, request, err := acceptTarget(headerValue(e.Request.Headers, "Content-Type"), extractPostData(e.Request))
		if err == nil && page == "50" && request == "" {
			delete(s.guardOnce, "50/"+guardChange)
			return false
		}
	}
	return !(s.interceptArmed && s.replayArmed)
}

// acceptTarget is the page id and request of a wwv_flow.accept body.
func acceptTarget(contentType, body string) (page, request string, err error) {
	get := func(string) []string { return nil }
	media, params, merr := mime.ParseMediaType(contentType)
	if merr != nil {
		return "", "", merr
	}
	switch media {
	case "application/x-www-form-urlencoded":
		v, e := url.ParseQuery(body)
		if e != nil {
			return "", "", e
		}
		get = func(k string) []string { return v[k] }
	case "multipart/form-data":
		v := map[string][]string{}
		r := multipart.NewReader(strings.NewReader(body), params["boundary"])
		for {
			part, e := r.NextPart()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", "", e
			}
			if n := part.FormName(); n == "p_request" || n == "p_flow_step_id" {
				b, e := io.ReadAll(io.LimitReader(part, 4096))
				if e != nil {
					return "", "", e
				}
				v[n] = append(v[n], string(b))
			}
		}
		get = func(k string) []string { return v[k] }
	default:
		return "", "", errors.New("unknown body type")
	}
	p, q := get("p_flow_step_id"), get("p_request")
	if len(p) != 1 || len(q) != 1 || p[0] == "" {
		return "", "", errors.New("page or request missing or repeated")
	}
	return p[0], q[0], nil
}
