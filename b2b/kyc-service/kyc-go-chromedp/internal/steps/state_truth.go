package steps

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The worker is the only writer of cdc_truth (KYC overhaul 2.2; canonical-state
// spec §1.1). Each CDC read the worker already makes (home, page 50, the document
// hub, the declaration) is merged into the application's truth here, in shadow: no
// job reads it back, and a failed write is logged and changes nothing else.
// KYC_STATE_SHADOW=off turns it off. No extra request goes to CDC.

func stateShadowOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_STATE_SHADOW")), "off")
}

// noteTruth merges one CDC read into the truth, as the worker (store.ActorWorker).
func noteTruth(ctx context.Context, st store.Store, tenant, appID string, ev store.StateEvent, apply func(*kycstate.CDCTruth)) {
	if !stateShadowOn() || appID == "" {
		return
	}
	ss, ok := st.(store.ApplicationStates)
	if !ok {
		return
	}
	row, err := ss.UpdateCDCTruth(ctx, tenant, appID, store.ActorWorker, func(old json.RawMessage) (json.RawMessage, store.StateEvent, error) {
		t := kycstate.ParseTruth(old)
		apply(&t)
		return t.Encode(), ev, nil
	})
	if err != nil {
		log.Printf("[state] application %s: cdc_truth not written (%s): %v", appID, ev.Type, err)
		return
	}
	afterTruth(ctx, st, row)
}

// afterTruth evaluates the new truth (kycstate.Evaluate) and keeps the result with
// the version it came from; a newer write in the meantime wins (ErrConflict).
// The worker knows only the job-derived signals, so a registration-stage snapshot
// can differ from the API's evaluation, which has the sign-in's too.
var afterTruth = func(ctx context.Context, st store.Store, row store.ApplicationState) {
	ss, ok := st.(store.ApplicationStates)
	if !ok {
		return
	}
	app, err := st.GetApplication(ctx, row.Tenant, row.ApplicationID)
	if err != nil {
		return
	}
	in, _, ok := feed.Load(ctx, st, app, kycstate.Signals{}, time.Now())
	if !ok {
		return
	}
	j := kycstate.Evaluate(in)
	b, _ := json.Marshal(j)
	if err := ss.SaveEvaluation(ctx, row.Tenant, row.ApplicationID, in.TruthVersion, j.Stage, kycstate.Version, b); err != nil && err != store.ErrConflict {
		log.Printf("[state] application %s: evaluation not kept: %v", row.ApplicationID, err)
	}
}

func eventPayload(v map[string]any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// proofItem is one of page 50's flag items, from the sub-step read or any merged one.
func proofItem(vs cgp.VerificationState, name string) (string, bool) {
	if v, ok := vs.ProofItems[name]; ok {
		return v, true
	}
	for _, items := range vs.StepItems {
		if v, ok := items[name]; ok {
			return v, true
		}
	}
	return "", false
}

func boolp(b bool) *bool { return &b }

// page50Reading maps a page 50 state onto the truth's reading, with the v2
// contracts' verdicts on it (a verdict that could not be read is left out).
func page50Reading(vs cgp.VerificationState, accountType string) kycstate.Page50Reading {
	r := kycstate.Page50Reading{AccountType: firstNonEmpty(vs.AccountType, accountType), Email: vs.Email, Mobile: vs.Mobile, IBAN: vs.IBAN, IBANWords: vs.IBANText, PageComplete: vs.Complete()}
	if vs.IssueDateRendered || vs.Biometric != nil || vs.Step1Passed {
		r.Step1Done = boolp(vs.Step1Done())
	}
	// CDC's own item first: the issue_date step copies the date fields from its read
	// before the press onto the merged state, so IssueDateLocked can be stale there.
	if v, ok := proofItem(vs, "P50_BIO_CHECK_NADRA_TABLE"); ok {
		r.DateLocked = boolp(strings.EqualFold(strings.TrimSpace(v), "disabled"))
	} else if vs.IssueDateRendered {
		r.DateLocked = boolp(vs.IssueDateLocked)
	}
	if v, ok := proofItem(vs, "P50_NADRA_VERIFIED_1"); ok {
		r.Liveness = boolp(strings.EqualFold(strings.TrimSpace(v), "Y"))
	}
	if v, ok := proofItem(vs, "P50_RAAST_CHECK"); ok {
		r.IBANFlag = strings.TrimSpace(v)
	}
	if v, ok := proofItem(vs, "P50_IBAN_DISABLE_CHECK"); ok && strings.TrimSpace(v) != "" {
		r.IBANBoxLocked = boolp(strings.EqualFold(strings.TrimSpace(v), "disabled"))
	}
	r.Verdicts = map[string]string{}
	if v := page50Contracts.Evaluate("50", "next", step1Evidence(vs, accountType)); v.Verdict != contracts.VerdictUnread {
		r.Verdicts["50/next"] = v.Verdict
	}
	// The bank name is not part of a read (it is CDC's answer to a typed IBAN), so the
	// precondition is left unknown, not failed.
	ibanRead := contracts.Evidence{AccountType: firstNonEmpty(vs.AccountType, accountType), Answered: true, After: page50Readings(vs)}
	if v := page50Contracts.Evaluate("50", "verify_iban", ibanRead); v.Verdict != contracts.VerdictUnread {
		r.Verdicts["50/verify_iban"] = v.Verdict
	}
	return r
}

// notePage50 records a page 50 read (event type says which).
func notePage50(ctx context.Context, st store.Store, tenant, appID, eventType, request string, vs cgp.VerificationState, accountType string) {
	r := page50Reading(vs, accountType)
	verdict := r.Verdicts["50/verify_iban"]
	if request == "" {
		verdict = r.Verdicts["50/next"]
	}
	noteTruth(ctx, st, tenant, appID, store.StateEvent{Type: eventType, Page: "50", Request: request, Verdict: verdict,
		Payload: eventPayload(map[string]any{"iban_flag": r.IBANFlag, "verdicts": r.Verdicts})}, func(t *kycstate.CDCTruth) {
		t.ApplyPage50(r, time.Now())
	})
}

// homeReading maps CDC's home onto the truth for this application's broker.
func homeReading(home cgp.ResumeState, app store.Application) kycstate.HomeReading {
	mine := brokerHome(home, app)
	r := kycstate.HomeReading{
		AccountType: home.AccountType,
		HasProfile:  home.AccountType != "" || len(home.ProfileDrafts) > 0 || len(home.Applications) > 0,
		Submitted:   mine.HasSubmittedApplication(),
		TBR:         mine.HasDiscrepancy() || anyTBR(mine),
	}
	for _, a := range mine.Applications {
		r.Approved = r.Approved || a.IsApproved()
		r.Rejected = r.Rejected || strings.Contains(strings.ToLower(a.Status), "reject")
		if r.Status == "" {
			r.Status, r.Reference = a.Status, a.TranID
		}
	}
	// As steps.Resume's opened_here: an approved application with this broker.
	r.OpenedHere = r.Approved && app.BrokerCode != ""
	r.Elsewhere = otherBroker(home, app)
	for _, d := range mine.Discrepancies {
		r.Remarks = append(r.Remarks, kycstate.Remark{Section: d.Section, Field: d.FieldName, Note: d.Note, Page: d.ResolvePage})
	}
	return r
}

func noteHome(ctx context.Context, st store.Store, app store.Application, home cgp.ResumeState) {
	r := homeReading(home, app)
	noteTruth(ctx, st, app.Tenant, app.ID, store.StateEvent{Type: "home_read", Page: "1", Verdict: contracts.VerdictProven,
		Payload: eventPayload(map[string]any{"submitted": r.Submitted, "tbr": r.TBR, "approved": r.Approved, "remarks": len(r.Remarks)})}, func(t *kycstate.CDCTruth) {
		t.ApplyHome(r, time.Now())
	})
}

// noteHub records the hub's rows (nil when not read) and its button ("" when not read).
func noteHub(ctx context.Context, st store.Store, tenant, appID string, rows []cgp.DocumentRow, button string) {
	r := kycstate.HubReading{Button: button}
	if rows != nil {
		r.Rows = []kycstate.HubRow{}
		for _, row := range rows {
			kind := row.Kind
			if kind == "" {
				kind = cgp.DocumentKindByPage[row.PageID]
			}
			r.Rows = append(r.Rows, kycstate.HubRow{Kind: kind, Page: row.PageID, Required: row.Required, Uploaded: row.Uploaded})
		}
	}
	noteTruth(ctx, st, tenant, appID, store.StateEvent{Type: "hub_read", Page: "56", Payload: eventPayload(map[string]any{"rows": len(r.Rows), "button": button})}, func(t *kycstate.CDCTruth) {
		t.ApplyHub(r, time.Now())
	})
}

// noteDocumentListed: CDC's hub lists the file pyPSX sent (worker; the proof outlives the bytes).
func noteDocumentListed(ctx context.Context, st store.Store, tenant, appID, kind string) {
	if !stateShadowOn() {
		return
	}
	if ss, ok := st.(store.ApplicationStates); ok {
		if err := ss.RecordDocumentAtCDC(ctx, tenant, appID, kind, cgp.DocumentPages[kind], store.SlotListed, time.Now()); err != nil && err != store.ErrNotFound {
			log.Printf("[state] application %s: document %s at CDC not recorded: %v", appID, kind, err)
		}
	}
}

func noteDeclared(ctx context.Context, st store.Store, tenant, appID string) {
	noteTruth(ctx, st, tenant, appID, store.StateEvent{Type: "declaration_sent", Page: "86", Request: "Submit", Verdict: contracts.VerdictProven}, func(t *kycstate.CDCTruth) {
		t.ApplyDeclared(time.Now())
	})
}

// parityIdentityNext logs the worker's identityNext beside Evaluate's next step
// (shadow parity, 2.4; identity_gate.go is one of the old state paths).
func parityIdentityNext(ctx context.Context, st store.Store, app store.Application, next string) {
	if !stateShadowOn() || strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_STATE_PARITY")), "off") {
		return
	}
	j, row, ok := feed.Evaluate(ctx, st, app, kycstate.Signals{}, time.Now())
	if !ok {
		return
	}
	agree, words, unknown := kycstate.Summary(kycstate.Compare(kycstate.Legacy{Source: "identity_gate", IdentityNext: next}, j, kycstate.ParseTruth(row.CDCTruth)))
	log.Printf("[state] parity application=%s source=identity_gate agree=%v unexplained=%d stage=%s state_version=%d diffs=%s", app.ID, agree, unknown, j.Stage, row.StateVersion, words)
}

// hubButton words cgp.HubForwardState.
func hubButton(found, disabled bool) string {
	switch {
	case !found:
		return "absent"
	case disabled:
		return "disabled"
	}
	return "enabled"
}
