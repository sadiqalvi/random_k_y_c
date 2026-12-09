package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
)

// Live identity-verify panel — ONLY mounted when the app runs with live submit on
// (LIVE_SUBMIT=true). It holds one open CGP session per token so the OTP relay
// works: send OTP → the applicant reads the code from their email/SMS → verify.
// Every action here WRITES to CDC. Read-only otherwise; this is the one place the
// disposable app mutates, and only against the supplied test IDs.

type liveSess struct {
	cnic     string
	sess     cgp.IdentitySession
	release  func()
	instance string
	lastUsed time.Time
}

type livePanel struct {
	prov    *steps.BrowserIdentitySessionProvider
	mu      sync.Mutex
	byTok   map[string]*liveSess
}

// ptrb renders a *bool as verified/not/unknown for logs.
func ptrb(b *bool) string {
	if b == nil {
		return "unknown"
	}
	if *b {
		return "yes"
	}
	return "no"
}

func newLivePanel(prov *steps.BrowserIdentitySessionProvider) *livePanel {
	p := &livePanel{prov: prov, byTok: map[string]*liveSess{}}
	go p.sweep()
	return p
}

func (p *livePanel) sweep() {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for range t.C {
		p.mu.Lock()
		for tok, s := range p.byTok {
			if time.Since(s.lastUsed) > 15*time.Minute {
				s.release()
				delete(p.byTok, tok)
			}
		}
		p.mu.Unlock()
	}
}

func (p *livePanel) get(tok string) *liveSess {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.byTok[tok]
	if s != nil {
		s.lastUsed = time.Now()
	}
	return s
}

// POST /api/live/open {cnic} → logs in live, holds the session, returns a token.
func (p *livePanel) handleOpen(ids []TestID) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct{ CNIC string `json:"cnic"` }
		_ = json.NewDecoder(r.Body).Decode(&req)
		id, ok := find(ids, req.CNIC)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such test id"})
			return
		}
		// IMPORTANT: the browser context is a child of the ctx passed to Open, and
		// this session is HELD across later requests — so we must NOT pass a ctx that
		// gets cancelled when this handler returns (that was the "context canceled"
		// on the next action). The session's own perSession timeout + the idle
		// sweeper bound its lifetime; teardown is the release func's job.
		ctx := context.Background()
		sess, instance, release, err := p.prov.OpenLive(ctx, id.CNIC, id.Password)
		if err != nil && isTransientNav(err) {
			// A one-off DNS/network blip on navigate — retry once (same as the self-test).
			sess, instance, release, err = p.prov.OpenLive(ctx, id.CNIC, id.Password)
		}
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]string{"error": "login failed: " + err.Error()})
			return
		}
		// Activate the page-50 wizard before any OTP can be sent. BIO_Next is not
		// mere navigation: it is the required first page-50 WRITE that activates the
		// wizard server-side, and without it CGP answers a bare redirect instead of
		// "OTP has been sent" (proven in the Python worker, kyc_replay.start_identity;
		// see KYC_REFERENCE.md §7). This is the leading cause of "press OTP, nothing
		// happens" from the panel. Guarded: skip it if page 50 is already complete
		// (a submitted application), so a finished applicant is not walked back.
		bio := "skipped (already complete)"
		flow := cgp.IdentityFlow{S: sess}
		base := cgp.IdentityContext{CNIC: id.CNIC, Instance: instance}
		st := flow.ReadStateAcrossSubSteps(ctx, base)
		log.Printf("[panel] open cnic=%s instance=%s state: bio=%v email=%v mobile=%v iban=%v complete=%v",
			cgp.Digits(id.CNIC), instance, ptrb(st.Biometric), ptrb(st.Email), ptrb(st.Mobile), ptrb(st.IBAN), st.Complete())
		if !st.Complete() {
			if _, e := flow.AcknowledgeBiometric(ctx, base.WithStep(cgp.StepBiometric)); e != nil {
				bio = "BIO_Next failed: " + e.Error()
			} else {
				bio = "activated (BIO_Next)"
			}
		}
		log.Printf("[panel] open cnic=%s wizard=%s", cgp.Digits(id.CNIC), bio)
		tok := cgp.Digits(id.CNIC) + "-" + fmt.Sprint(time.Now().UnixNano())
		p.mu.Lock()
		p.byTok[tok] = &liveSess{cnic: id.CNIC, sess: sess, release: release, instance: instance, lastUsed: time.Now()}
		p.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"token": tok, "instance": instance, "wizard": bio})
	}
}

// POST /api/live/probe {token, step} — DEBUG: render page 50 at the given
// current_step and return every EMAIL-related affordance (inputs, links, onclick
// handlers, edit icons) so we can find how CDC exposes changing a verified email.
// Read-only (a GET navigation); no submit.
func (p *livePanel) handleProbe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
		Step  string `json:"step"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	if req.Step == "" {
		req.Step = cgp.StepEmail
	}
	base := cgp.IdentityContext{CNIC: s.cnic, Instance: s.instance, CurrentStep: req.Step}
	html, err := s.sess.Get(context.Background(), base.URL())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	// Return every line mentioning email/edit/change/otp so the caller can grep it.
	// Presence of the key editable inputs (not just status summaries).
	present := map[string]bool{}
	for _, id := range []string{"P50_EMAIL_ADDRESS", "P50_EMAIL_OTP", "P50_MOBILE_NUMBER",
		"P50_SMS_OTP", "P50_IBAN", "P50_BANK_NAME", "P50_BELONG_TO"} {
		present[id] = strings.Contains(html, `id="`+id+`"`)
	}
	var hits []string
	for _, ln := range strings.Split(html, "\n") {
		low := strings.ToLower(ln)
		if strings.Contains(ln, `id="P50_IBAN"`) || strings.Contains(ln, `id="P50_EMAIL_ADDRESS"`) ||
			strings.Contains(ln, `id="P50_BANK_NAME"`) || strings.Contains(low, "please input") ||
			strings.Contains(low, "edit") || strings.Contains(low, "change email") {
			t := strings.TrimSpace(ln)
			if len(t) > 400 {
				t = t[:400]
			}
			if t != "" {
				hits = append(hits, t)
			}
		}
	}
	log.Printf("[panel] probe step=%s cnic=%s htmlLen=%d present=%v", req.Step, s.cnic, len(html), present)
	writeJSON(w, http.StatusOK, map[string]any{"step": req.Step, "html_len": len(html), "present": present, "hits": hits})
}

// POST /api/live/close {token}
func (p *livePanel) handleClose(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token string `json:"token"` }
	_ = json.NewDecoder(r.Body).Decode(&req)
	p.mu.Lock()
	if s := p.byTok[req.Token]; s != nil {
		s.release()
		delete(p.byTok, req.Token)
	}
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"ok": "closed"})
}

// POST /api/live/verify {token, action, ...} — one identity verification action.
func (p *livePanel) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token       string `json:"token"`
		Action      string `json:"action"`
		Email       string `json:"email"`
		Mobile      string `json:"mobile"`
		OTP         string `json:"otp"`
		IBAN        string `json:"iban"`
		BelongsTo   string `json:"belongs_to"`
		Declaration bool   `json:"declaration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	flow := cgp.IdentityFlow{S: s.sess}
	// Each page-50 sub-step has its own current_step; addressing the wrong one is why
	// an OTP never sends / the IBAN widgets don't render. Position the context on the
	// sub-step the action belongs to.
	base := cgp.IdentityContext{CNIC: s.cnic, Instance: s.instance}
	ctx := context.Background()
	log.Printf("[panel] verify action=%s cnic=%s instance=%s", req.Action, s.cnic, s.instance)

	var err error
	switch req.Action {
	case "send_email_otp":
		_, err = flow.SendEmailOTP(ctx, base.WithStep(cgp.StepEmail), req.Email)
	case "verify_email_otp":
		_, err = flow.VerifyEmailOTP(ctx, base.WithStep(cgp.StepEmail), req.OTP)
	case "send_sms_otp":
		belongs := req.BelongsTo
		if belongs == "" || strings.EqualFold(belongs, "self") {
			belongs = cgp.OwnerSelf
		}
		_, err = flow.SendSMSOTP(ctx, base.WithStep(cgp.StepMobile), req.Mobile, belongs, "", "", req.Declaration)
	case "verify_sms_otp":
		belongs := req.BelongsTo
		if belongs == "" || strings.EqualFold(belongs, "self") {
			belongs = cgp.OwnerSelf
		}
		_, err = flow.VerifySMSOTP(ctx, base.WithStep(cgp.StepMobile), req.Mobile, req.OTP, belongs, "", "", req.Declaration)
	case "lookup_bank":
		// Read-only: resolve the bank name CDC's live AJAX fills for an IBAN. No submit.
		idctx := base.WithStep(cgp.StepIBAN)
		bank, e := flow.LookupBankName(ctx, idctx, req.IBAN)
		if e != nil {
			writeJSON(w, http.StatusOK, map[string]string{"error": e.Error()})
			return
		}
		if bank == "" {
			writeJSON(w, http.StatusOK, map[string]string{"error": "bank name did not resolve for this IBAN (CDC returned nothing)"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"ok": "bank resolved: " + bank, "bank": bank})
		return
	case "verify_iban":
		idctx := base.WithStep(cgp.StepIBAN)
		bank, _ := flow.LookupBankName(ctx, idctx, req.IBAN)
		if _, e := flow.VerifyIBAN(ctx, idctx, req.IBAN, bank); e != nil {
			err = e
			if bank == "" {
				err = fmt.Errorf("%w (bank name did not resolve for this IBAN)", e)
			}
		} else {
			writeJSON(w, http.StatusOK, map[string]string{"ok": "IBAN verified", "bank": bank})
			return
		}
	default:
		writeJSON(w, http.StatusOK, map[string]string{"error": "unknown action " + req.Action})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": req.Action + " succeeded"})
}

// submitMeta maps a schema page id to how CGP advances it: the page slug, the APEX
// request, the p-prefix, the current_step value, and whether current_step must be
// sent as an item (the Proceed_mobile advances carry it; the Next_* ones don't).
type submitMeta struct {
	slug     string
	request  string
	prefix   string
	step     string
	sendStep bool
}

var pageSubmit = map[string]submitMeta{
	"52.1": {"personal-info", "Next_Personal", "p52", "1", false},
	"52.2": {"personal-info", "Proceed_mobile", "p52", "2", true},
	"54.1": {"other-details", "Next_profession", "p54", "1", false},
	"54.3": {"other-details", "Next_nominee", "p54", "3", false},
	"54.4": {"other-details", "Proceed_mobile", "p54", "4", true},
	"55.1": {"risk-profiling", "Next_FATCA", "p55", "1", false},
	"55.2": {"risk-profiling", "Proceed_mobile", "p55", "2", true},
}

// POST /api/live/raw {token, page, items} — submit a page's raw APEX items live,
// exactly as the schema-driven form collected them (answered-only: the client omits
// blanks). This is the form-fill path the reference UI drives, page by page.
func (p *livePanel) handleRaw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string            `json:"token"`
		Page  string            `json:"page"`
		Items map[string]string `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	meta, ok := pageSubmit[req.Page]
	if !ok {
		writeJSON(w, http.StatusOK, map[string]string{"error": "page " + req.Page + " is not submittable here"})
		return
	}
	url := fmt.Sprintf("%s/cdc/cgp/r/centralized-gateway-portal/%s?%s_uin=%s&%s_current_step=%s&session=%s",
		p.prov.Endpoints.BaseURL, meta.slug, meta.prefix, s.cnic, meta.prefix, meta.step, s.instance)
	items := map[string]string{}
	for k, v := range req.Items {
		if v != "" { // answered-only: never overwrite CGP's value with a blank
			items[k] = v
		}
	}
	if meta.sendStep {
		items[meta.prefix[1:]+"_CURRENT_STEP"] = meta.step // e.g. P54_CURRENT_STEP
	}
	pageID := strings.SplitN(req.Page, ".", 2)[0]
	_, err := s.sess.Submit(context.Background(), cgp.SubmitSpec{
		URL: url, PageID: pageID, Request: meta.request, Items: items, ExpectRedirect: true,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": "page " + req.Page + " submitted (" + meta.request + ")"})
}

// POST /api/live/step {token, step, answers} — submit one form step's answers live,
// so the whole form can be driven (and its runtime errors caught) from the app.
// answers is the raw JSON for that step's answer struct (the same shape the worker
// takes in a job payload).
func (p *livePanel) handleStep(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token   string          `json:"token"`
		Step    string          `json:"step"`
		Answers json.RawMessage `json:"answers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	ctx := context.Background()
	var err error
	switch req.Step {
	case "profession":
		var a cgp.ProfessionAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.ProfessionFlow{S: s.sess}.SubmitProfession(ctx, s.cnic, s.instance, a)
		}
	case "fatca":
		var a cgp.FatcaAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.FatcaFlow{S: s.sess}.SubmitFatca(ctx, s.cnic, s.instance, a)
		}
	case "sdd":
		var a cgp.SddAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.SddFlow{S: s.sess}.Submit(ctx, s.cnic, s.instance, "", a)
		}
	case "nominee":
		var a *cgp.NomineeAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.NomineeFlow{S: s.sess}.SubmitNominee(ctx, s.cnic, s.instance, a)
		}
	case "zakat":
		var a cgp.ZakatAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.ZakatFlow{S: s.sess}.Submit(ctx, s.cnic, s.instance, "", a)
		}
	case "personal_details":
		var a cgp.PersonalDetailsAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.PersonalFlow{S: s.sess}.SubmitPersonalDetails(ctx, s.cnic, s.instance, a)
		}
	case "address":
		var a cgp.AddressAnswers
		if err = json.Unmarshal(req.Answers, &a); err == nil {
			_, err = cgp.PersonalFlow{S: s.sess}.SubmitAddress(ctx, s.cnic, s.instance, a)
		}
	default:
		writeJSON(w, http.StatusOK, map[string]string{"error": "unknown step " + req.Step})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ok": req.Step + " submitted"})
}

// POST /api/live/status {token} — read home status, review discrepancies, and hub sections
func (p *livePanel) handleStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	ctx := context.Background()
	homeURL := fmt.Sprintf("%s/cdc/cgp/r/centralized-gateway-portal/home?session=%s", p.prov.Endpoints.BaseURL, s.instance)
	homeHTML, err := s.sess.Get(ctx, homeURL)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "failed to read home: " + err.Error()})
		return
	}
	hs := cgp.ParseHomeStatus(homeHTML)
	sections := cgp.ParseHubSections(homeHTML)
	writeJSON(w, http.StatusOK, map[string]any{
		"discrepancy_flag": hs.DiscrepancyFlag,
		"has_discrepancy":  hs.HasDiscrepancy(),
		"discrepancies":    hs.Discrepancies,
		"sections":         sections,
	})
}

// POST /api/live/prefill {token} — read AKSA / NADRA prefill and readonly items from Page 52
func (p *livePanel) handlePrefill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	s := p.get(req.Token)
	if s == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "no live session — open one first"})
		return
	}
	ctx := context.Background()
	pflow := cgp.PersonalFlow{S: s.sess}
	prefill, err := pflow.FetchPersonalPrefill(ctx, s.cnic, s.instance)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "failed to fetch prefill: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, prefill)
}
