package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"io"
	"net/http"
	"strings"
)

func hostedBodyLimit(action string) int64 {
	if action == "document" {
		return 25 << 20
	}
	return 64 << 10
}
func (s *Server) hostedDownstream(w http.ResponseWriter, r *http.Request, action string, b map[string]json.RawMessage, raw []byte, v custody.Session, app store.Application) bool {
	str := func(k string) string { var s string; json.Unmarshal(b[k], &s); return s }
	enqueue := func(step string, p map[string]any) {
		p["credential_version"] = v.Version
		data, _ := json.Marshal(p)
		s.enqueueNamedStep(w, r, step, data)
	}
	switch action {
	case "intake":
		// The five things given up front (Phase B1, owner 2026-11-30): the CNIC's date
		// of issue, the IBAN, the KYC email and mobile (the CNIC is the application's).
		// Kept for the verification chain, which starts from them at once.
		if field, problem := s.saveIntake(r.Context(), v, b); problem != "" {
			if field == "" {
				writeErr(w, 503, "PYPSX-2901", problem)
			} else {
				writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "detail": problem, "state": "invalid", "field": field})
			}
			return true
		}
		// The chain starts at the page's next read of the state (hosted state, the secure
		// fields' model): this action holds the application's action lease, which the
		// chain's first step needs.
		writeJSON(w, 200, map[string]any{"complete": true})
		return true
	case "account_type":
		// The ASN/NOR switch (Evaluate's switch_account_type action; canonical.go, G4a):
		// pyPSX's record before CDC holds an account; after, CDC's page 113 by the
		// worker while nothing is submitted (Phase B3, #312).
		s.switchAccountTypeOn(w, r.Context(), app, str("account_type"), func(want string) {
			enqueue("account_type", map[string]any{"sub_step": steps.SwitchSubStep, "account_type": want})
		})
		return true
	case "consent":
		page := str("page")
		if page == "66" {
			enqueue("signup", map[string]any{"sub_step": "agreement"})
		} else if page == "86" || page == "62" {
			enqueue("schema", map[string]any{"sub_step": "consent", "page": page})
		} else {
			writeErr(w, 422, "PYPSX-2401", "unsupported consent")
		}
		return true
	case "save_form":
		var fields map[string]json.RawMessage
		if json.Unmarshal(b["fields"], &fields) != nil || fields == nil {
			writeErr(w, 422, "PYPSX-2401", "form answers required")
			return true
		}
		incomeVersion := str("income_declaration_version")
		if str("section") == "profession" && incomeVersion == "" && s.bundledDeclarations(r.Context(), v) {
			// The sign-up tick covers the income declaration (owner, 2026-10-27).
			var prof cgp.ProfessionAnswers
			if raw, _ := json.Marshal(fields); json.Unmarshal(raw, &prof) == nil {
				if d, err := s.hostedIncomeDeclaration(r.Context(), v.Tenant, v.AppID, prof); err == nil && d != nil && d["complete"] == true {
					if version, ok := d["version"].(string); ok && version != "" {
						incomeVersion = version
						fields["UndertakingAccepted"] = rawValue(true)
					}
				}
			}
		}
		if e := s.saveHostedForm(r.Context(), v.Tenant, v.AppID, str("section"), str("group"), fields, incomeVersion); e != nil {
			// The questions it is about, as keys and fixed words (H43, 2026-11-22).
			var refusal *formRefusal
			if errors.As(e, &refusal) {
				writeJSON(w, 422, map[string]any{"code": "PYPSX-2413", "detail": e.Error(), "fields": refusal.Fields})
				return true
			}
			writeErr(w, 422, "PYPSX-2413", e.Error())
			return true
		}
		writeJSON(w, 200, map[string]bool{"saved": true})
		return true
	case "document", "delete_document":
		kind := str("kind")
		if _, ok := cgp.DocumentPages[kind]; !ok {
			writeErr(w, 422, "PYPSX-2416", "unknown document kind")
			return true
		}
		chi.RouteContext(r.Context()).URLParams.Add("kind", kind)
		if action == "delete_document" {
			s.deleteDraftDocument(w, r)
			return true
		}
		var doc draftDocReq
		if json.Unmarshal(raw, &doc) != nil {
			writeErr(w, 422, "PYPSX-2417", "invalid document")
			return true
		}
		data, e := base64.StdEncoding.DecodeString(doc.FileBase64)
		// The kind's own type and size (CDC's, 2.5 MB or 600 KB) are checked where
		// every path saves it, putDraftDocument (partner report H50, 2026-11-22).
		if e != nil || len(data) == 0 {
			writeErr(w, 422, "PYPSX-2417", "Upload a PDF, PNG or JPEG.")
			return true
		}
		ct := http.DetectContentType(data)
		if ct != "application/pdf" && ct != "image/png" && ct != "image/jpeg" {
			writeErr(w, 422, "PYPSX-2417", "Upload a PDF, PNG or JPEG.")
			return true
		}
		doc.ContentType = ct
		clean, _ := json.Marshal(doc)
		r.Body = io.NopCloser(bytes.NewReader(clean))
		s.putDraftDocument(w, r)
		return true
	case "schema":
		page, step := str("page"), str("step")
		allowed := false
		for _, f := range hostedForms {
			parts := strings.Split(f.Page, ".")
			if page == parts[0] && step == parts[1] {
				allowed = true
			}
		}
		if page == "62" && step == "1" {
			allowed = true
		}
		if !allowed {
			writeErr(w, 422, "PYPSX-2401", "unsupported form page")
			return true
		}
		payload := map[string]any{"sub_step": "schema", "page": page, "step": step}
		if page == "62" {
			broker, ok := reference.BrokerByCode(app.BrokerCode)
			if !ok {
				writeErr(w, 422, "PYPSX-2419", "broker unavailable")
				return true
			}
			payload["set_items"] = map[string]string{"P62_ASSET_CLASS": "SM", "P62_INTERMEDIARY_CATEGORY": "CS", "P62_INTERMEDIARY_NAME": broker.Code, "P62_ASSET_ELEMENTID": broker.IntermediaryID, "P62_ACCOUNT_TYPE": "ASN"}
		}
		enqueue("schema", payload)
		return true
	case "documents":
		enqueue("documents", map[string]any{"sub_step": "list"})
		return true
	case "prefill":
		// One read for the whole form: NADRA's details and every form page
		// (owner, 2026-10-28). The person only sees that the form is loading.
		// offline_after: the form needs no CDC window once it is read (2026-10-28:
		// the window stayed open until the idle reaper closed it 17 minutes later).
		// A read is kept until something changed on CDC's side: the form's answers
		// stay in pyPSX's draft until the submit, so CDC's pages change only by CDC
		// (partner report H46, 2026-11-22: a partner that prefills on every open
		// waited 12 to 15 s; owner, the same day: read again only after a change on
		// CDC's side, never because time passed; it was 6 hours).
		if s.formReadCurrent(r.Context(), v.Tenant, v.AppID) {
			writeJSON(w, 200, map[string]any{"recent": true})
			return true
		}
		enqueue("schema", map[string]any{"sub_step": "form_pages", "offline_after": true})
		return true
	case "income_declaration":
		var prof cgp.ProfessionAnswers
		if json.Unmarshal(b["fields"], &prof) != nil {
			writeErr(w, 422, "PYPSX-2413", "Profession answers required.")
			return true
		}
		d, e := s.hostedIncomeDeclaration(r.Context(), v.Tenant, v.AppID, prof)
		if e != nil {
			writeErr(w, 422, "PYPSX-2413", "Cannot render income declaration.")
		} else if d == nil {
			writeJSON(w, 200, map[string]any{"text": "No source-of-income declaration is required for this occupation.", "complete": false})
		} else {
			writeJSON(w, 200, d)
		}
		return true
	case "mobile_declaration":
		if s.familyNameMissing(r.Context(), app, str("belongs_to")) {
			writeErr(w, 422, "PYPSX-2413", errNameFirst.Error())
			return true
		}
		d, e := s.hostedMobileDeclaration(r.Context(), v, app, b)
		if e != nil {
			writeErr(w, 422, "PYPSX-2413", e.Error())
		} else {
			writeJSON(w, 200, d)
		}
		return true
	case "verify_identity":
		sub := str("operation")
		switch sub {
		case "read_state", "read_state_full", "bio_ack":
			enqueue("identity", map[string]any{"sub_step": sub})
		case "email_send":
			// The email for the KYC application, typed by the applicant at this
			// step, never the first pyPSX email step's (owner, 2026-11-13). A Resend
			// with no email (Phase B1, the Verify panel) uses the one given before: the
			// intake's, or the last send's (identity_details).
			given := str("email")
			if given == "" {
				given = s.identityInputs(r.Context(), v.Tenant, v.AppID)["email"]
			}
			email, ok := custody.ValidKYCEmail(given)
			if !ok {
				writeErr(w, 422, "PYPSX-2413", "Enter your own email. CDC sends its code there, and CDC and your broker will contact you there.")
				return true
			}
			if e := s.saveIdentityInputs(r.Context(), v, map[string]json.RawMessage{"email": rawValue(email)}); e != nil {
				writeErr(w, 503, "PYPSX-2901", "Cannot save identity details.")
				return true
			}
			enqueue("identity", map[string]any{"sub_step": sub, "email": email})
		case "email_verify", "sms_verify":
			if str("otp") == "" {
				writeErr(w, 422, "PYPSX-2413", "CDC code required")
				return true
			}
			// The verify steps use what the code was sent to (saved at the send):
			// CDC checks the SMS code against that number, and the confirmed
			// value becomes part of the contact of record.
			saved := s.identityInputs(r.Context(), v.Tenant, v.AppID)
			payload := map[string]any{"sub_step": sub, "otp": str("otp")}
			if sub == "email_verify" {
				payload["email"] = saved["email"]
			} else {
				payload["mobile"], payload["belongs_to"], payload["relative_name"], payload["relative_cnic"] = saved["mobile"], saved["belongs_to"], saved["relative_name"], saved["relative_cnic"]
				// A family owner's code is refused by CDC without the declaration
				// (cgp.MobileItems); it was accepted at the send for this number and
				// owner, so it goes with the verify too. Journey 10b (2026-11-29): the
				// hosted page and the secure fields sent it only with the send, and
				// every family-SIM verify failed; the plain API sends it on both.
				if v := saved["mobile_declaration_version"]; v != "" && reference.IsFamily(saved["belongs_to"]) {
					payload["declaration_accepted"], payload["mobile_declaration_version"] = true, v
				}
			}
			enqueue("identity", payload)
		case "sms_send":
			if str("mobile") == "" { // a Resend (Phase B1): the number and owner given before
				saved := s.identityInputs(r.Context(), v.Tenant, v.AppID)
				for _, k := range []string{"mobile", "belongs_to", "relative_name", "relative_cnic"} {
					if str(k) == "" && saved[k] != "" {
						b[k] = rawValue(saved[k])
					}
				}
			}
			mobile, ok := custody.ValidKYCMobile(str("mobile"))
			if !ok {
				writeErr(w, 422, "PYPSX-2413", "Enter the mobile number for your KYC application (03XXXXXXXXX). CDC sends its code there.")
				return true
			}
			b["mobile"] = rawValue(mobile)
			owner := str("belongs_to")
			if owner != reference.MobileSelf && owner != reference.MobileBusiness && !reference.IsFamily(owner) {
				writeErr(w, 422, "PYPSX-2413", "Select the phone owner.")
				return true
			}
			// A business's SIM: CDC asks the company's name (required) and no declaration
			// (#498, read live on 9899, 2026-12-03, ERRATA L27 and L29).
			if owner == reference.MobileBusiness && strings.TrimSpace(str("relative_name")) == "" {
				writeErr(w, 422, "PYPSX-2413", "Enter the company's name: CDC asks for it when the number belongs to a business.")
				return true
			}
			if s.familyNameMissing(r.Context(), app, owner) {
				writeErr(w, 422, "PYPSX-2413", errNameFirst.Error())
				return true
			}
			if reference.IsFamily(owner) {
				d, e := s.hostedMobileDeclaration(r.Context(), v, app, b)
				// The sign-up tick covers the generated family declaration (owner,
				// 2026-10-27): no separate load-and-accept on this page.
				if e == nil && d["complete"] == true && !rawAccepted(b, "declaration_accepted") && s.bundledDeclarations(r.Context(), v) {
					if version, ok := d["version"].(string); ok {
						b["mobile_declaration_version"], b["declaration_accepted"] = rawValue(version), rawValue(true)
					}
				}
				if e != nil || d["complete"] != true || d["version"] != str("mobile_declaration_version") || !rawAccepted(b, "declaration_accepted") {
					writeErr(w, 422, "PYPSX-2413", "Complete and review the family mobile declaration.")
					return true
				}
			}

			inputs := map[string]json.RawMessage{"mobile": rawValue(str("mobile")), "belongs_to": b["belongs_to"], "relative_name": rawValue(str("relative_name")), "relative_cnic": rawValue(str("relative_cnic")), "mobile_declaration_version": rawValue("")}
			if rawAccepted(b, "declaration_accepted") {
				inputs["mobile_declaration_version"] = rawValue(str("mobile_declaration_version"))
			}
			if e := s.saveIdentityInputs(r.Context(), v, inputs); e != nil {
				writeErr(w, 503, "PYPSX-2901", "Cannot save identity details.")
				return true
			}
			var accepted bool
			json.Unmarshal(b["declaration_accepted"], &accepted)
			enqueue("identity", map[string]any{"sub_step": sub, "mobile": str("mobile"), "belongs_to": str("belongs_to"), "relative_name": str("relative_name"), "relative_cnic": str("relative_cnic"), "declaration_accepted": accepted})
		case "iban_verify":
			iban, err := cgp.CheckPakistanIBAN(str("iban"))
			if err != nil {
				writeErr(w, 422, "PYPSX-2413", err.Error())
				return true
			}
			if e := s.saveIdentityInputs(r.Context(), v, map[string]json.RawMessage{"iban": rawValue(iban)}); e != nil {
				writeErr(w, 503, "PYPSX-2901", "Cannot save bank details.")
				return true
			}
			enqueue("identity", map[string]any{"sub_step": sub, "iban": iban})
		default:
			writeErr(w, 422, "PYPSX-2401", "unsupported verification action")
		}
		return true
	case "prepare":
		if e := s.checkHostedIncomeConsent(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return true
		}
		// Nothing goes to CDC while a page or a document is missing; the answer
		// names each one (the page links back to it).
		if model, e := s.hostedFormModel(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 503, "PYPSX-2901", "form unavailable")
			return true
		} else if e := incompleteError(model); e != nil {
			writeErr(w, 422, "PYPSX-2418", e.Error())
			return true
		}
		if !rawAccepted(b, "confirmed") {
			writeErr(w, 422, "PYPSX-2401", "Confirm saving your reviewed information to CDC.")
			return true
		}
		payload, _ := json.Marshal(map[string]any{"prepare_only": true, "credential_version": v.Version})
		r.Body = io.NopCloser(bytes.NewReader(payload))
		s.submitApplication(w, r)
		return true
	case "submit", "correct":
		// #510 (Phase B1): another broker's application waits for CDC's approval, or CDC
		// approved one: nothing is submitted here (the worker refuses it too, but only
		// after the person pressed Submit). Said with the stage's own word.
		if st := s.evaluateNow(r.Context(), app).Stage; st == kycstate.StagePendingElsewhere || st == kycstate.StageBrokerConnect {
			refuse(w, 409, "PYPSX-2425", st, map[string]string{kycstate.StagePendingElsewhere: kycstate.PendingElsewhereNotice, kycstate.StageBrokerConnect: kycstate.OpenedElsewhereNotice}[st])
			return true
		}
		if action == "correct" && !s.correctionsOpenNow(r.Context(), app) {
			refuseCorrections(w) // E5: never a job that cannot finish (owner, 2026-11-29)
			return true
		}
		if e := s.checkHostedIncomeConsent(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return true
		}
		if model, e := s.hostedFormModel(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 503, "PYPSX-2901", "form unavailable")
			return true
		} else if e := incompleteError(model); e != nil {
			writeErr(w, 422, "PYPSX-2418", e.Error())
			return true
		}
		if e := s.acceptHostedConsent(r.Context(), v, "86", str("declaration_version"), rawAccepted(b, "declaration_accepted")); e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return true
		}
		if action == "correct" && !correctionsOpen(app) { // D9: notes CDC no longer asks are history
			writeErr(w, 409, "PYPSX-2426", "Refresh the CDC correction request before resubmitting.")
			return true
		}

		// The declaration is signed with the applicant's full name from the form's
		// first field (NADRA's name), not a name typed at review (owner, 2026-10-29).
		// Stage 2 (owner, 2026-12-04): the name CDC locks on 52.1 first, so the
		// declaration never carries a name typed before NADRA's read.
		name := s.declarationName(r.Context(), app)
		if name == "" {
			name = str("applicant_name")
		}
		// CDC takes the broker request with the submit since 2026-10-30 (page 62's
		// "Submit Profile"): its terms, profile sharing and documents are covered by
		// the sign-up tick (bundledTermsVersion), recorded here as for page 62.
		brokerTerms := false
		if version, covered := s.bundledConsent(r.Context(), v, "62"); covered {
			brokerTerms = s.acceptBundledConsent(r.Context(), v, "62", version) == nil
		}
		payload, _ := json.Marshal(map[string]any{"declaration_accepted": true, "applicant_name": name, "profile_only": true,
			"consent_share_profile": brokerTerms, "terms_accepted": brokerTerms, "declaration_version": str("declaration_version"), "mode": map[bool]string{true: "resolve", false: ""}[action == "correct"], "credential_version": v.Version})
		r.Body = io.NopCloser(bytes.NewReader(payload))
		s.submitApplication(w, r)
		return true
	case "broker":
		if steps.BrokerHeld(app.CNIC) { // a held test identity (steps/hold.go)
			writeErr(w, 409, "PYPSX-2425", "This application is held for testing: no broker request is sent.")
			return true
		}
		// Direct broker connection must not bypass the full runner's unknown-field gate.
		if e := journey.Gate(cdcmap.WithSnapshot(r.Context(), s.activeCDCMap(r.Context())), s.st, v.Tenant, v.AppID); e != nil {
			msg := "Current CDC requirements need mapping review before broker connection."
			if errors.Is(e, journey.ErrUnanswered) {
				msg = "Answer the other questions first."
			}
			writeErr(w, 422, "PYPSX-2423", msg)
			return true
		}
		brokerVersion := str("broker_terms_version")
		brokerAccepted := rawAccepted(b, "terms_accepted") && rawAccepted(b, "consent_share_profile") && rawAccepted(b, "intermediary_docs_accepted")
		if bv, covered := s.bundledConsent(r.Context(), v, "62"); brokerVersion == "" && !brokerAccepted && covered {
			// The combined sign-up tick covers page 62's three boxes (owner,
			// 2026-10-27); broker_tag re-checks CDC's live text against this version.
			brokerVersion = bv
			if e := s.acceptBundledConsent(r.Context(), v, "62", brokerVersion); e != nil {
				writeErr(w, 422, "PYPSX-2426", e.Error())
				return true
			}
			for _, k := range []string{"terms_accepted", "consent_share_profile", "intermediary_docs_accepted"} {
				b[k] = rawValue(true)
			}
			b["broker_terms_version"] = rawValue(brokerVersion)
		} else if e := s.acceptHostedConsent(r.Context(), v, "62", brokerVersion, brokerAccepted); e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return true
		}

		answers, e := s.hostedBrokerAnswers(r.Context(), v, app, b)
		if e != nil {
			writeErr(w, 422, "PYPSX-2426", e.Error())
			return true
		}
		enqueue("broker_tag", map[string]any{"answers": answers, "consent_version": str("broker_terms_version")})
		return true
	case "forget":
		if !rawAccepted(b, "confirmed") {
			writeErr(w, 422, "PYPSX-2401", "Confirm removal of your saved sign-in.")
			return true
		}
		rt, ok := s.retainer()
		if !ok {
			writeErr(w, 503, "PYPSX-2901", "credential service unavailable")
			return true
		}
		if e := s.managed.Stale(r.Context(), app.CNIC); e != nil {
			writeErr(w, 503, "PYPSX-2901", "revocation unavailable")
			return true
		}
		if e := rt.ForgetRetainedCredential(r.Context(), app.CNIC); e != nil {
			writeErr(w, 503, "PYPSX-2901", "credential removal unavailable")
			return true
		}
		if e := s.creds.PurgeCredential(r.Context(), v.Tenant, v.AppID); e != nil {
			writeErr(w, 503, "PYPSX-2901", "credential removal unavailable")
			return true
		}
		writeJSON(w, 200, map[string]bool{"removed": true})
		return true
	}
	return false
}

func (s *Server) hostedBrokerAnswers(ctx context.Context, v custody.Session, app store.Application, b map[string]json.RawMessage) (cgp.BrokerTagAnswers, error) {
	a := cgp.BrokerTagAnswers{AssetClass: "SM", IntermediaryCategory: "CS", AccountType: policy.Of(app.AccountType), ConsentShareProfile: rawAccepted(b, "consent_share_profile"), TermsAccepted: rawAccepted(b, "terms_accepted"), IntermediaryDocsAccepted: rawAccepted(b, "intermediary_docs_accepted")}
	if !a.ConsentShareProfile || !a.TermsAccepted || !a.IntermediaryDocsAccepted {
		return a, fmt.Errorf("Review and accept the broker documents and terms.")
	}
	if json.Unmarshal(b["risk_answers"], &a.RiskAnswers) != nil {
		return a, fmt.Errorf("Answer the current risk questions.")
	}
	broker, ok := reference.BrokerByCode(app.BrokerCode)
	if !ok {
		return a, fmt.Errorf("Broker configuration unavailable.")
	}
	a.BrokerCode = broker.Code
	a.IntermediaryCode = broker.IntermediaryID
	model, e := s.hostedFormModel(ctx, v.Tenant, v.AppID)
	if e != nil {
		return a, e
	}
	allowed := map[string]bool{}
	saved := s.savedBrokerAnswers(ctx, v.Tenant, v.AppID)
	if a.RiskAnswers == nil {
		a.RiskAnswers = map[string]string{}
	}
	for _, q := range model["risk_questions"].([]map[string]any) {
		key := q["item"].(string)
		allowed[key] = true
		// Not asked (owner, 2026-10-29): CDC's second choice, unless an answer was
		// saved; the age bracket from the date of birth (broker_questions.go).
		if a.RiskAnswers[key] == "" {
			if m := matchBrokerAnswer(key, saved[key], q["options"].([]reference.Option)); m != "" {
				a.RiskAnswers[key] = m
			} else if key != "P62_AGE_BRACKET" {
				a.RiskAnswers[key] = secondChoice(q["options"].([]reference.Option))
			} else {
				a.RiskAnswers[key] = matchBrokerAnswer(key, s.ageBracketFor(ctx, v.Tenant, v.AppID), q["options"].([]reference.Option))
			}
		}
		valid := false
		for _, o := range q["options"].([]reference.Option) {
			if o.Value == a.RiskAnswers[key] {
				valid = true
			}
		}
		if !valid {
			return a, fmt.Errorf("Load and answer the current broker risk questions.")
		}
	}
	for k := range a.RiskAnswers {
		if !allowed[k] {
			return a, fmt.Errorf("Unmapped risk question.")
		}
	}
	return a, nil
}

func (s *Server) hostedMobileDeclaration(ctx context.Context, v custody.Session, app store.Application, b map[string]json.RawMessage) (map[string]any, error) {
	d, e := s.st.GetDraft(ctx, v.Tenant, v.AppID)
	if e != nil {
		return nil, e
	}
	var p struct {
		Details  cgp.PersonalDetailsAnswers `json:"details"`
		Personal cgp.PersonalDetailsAnswers `json:"personal"`
	}
	json.Unmarshal(d.Sections["personal"], &p)
	if p.Details.FullName == "" {
		p.Details = p.Personal
	}
	str := func(k string) string { var s string; json.Unmarshal(b[k], &s); return s }
	// The title: CDC's salutation once CDC's form was read (Q4: CDC fills it; a draft
	// from before Phase B1 may still hold one typed), else none (reference.RenderDeclaration).
	title, name := p.Details.Salutation, p.Details.FullName
	if model, e := s.hostedFormModel(ctx, v.Tenant, v.AppID); e == nil {
		forms := model["forms"].([]hostedForm)
		for _, f := range forms {
			for _, x := range f.Fields {
				if title == "" && x.Item == "P52_SALUTATION" && answered(x.Value) {
					title = fmt.Sprint(x.Value)
				}
			}
		}
		if locked := lockedFullName(forms); locked != "" {
			name = locked
		}
	}
	a := map[string]any{"full_name": name, "salutation": title, "cnic": app.CNIC, "mobile": str("mobile"), "mobile_belongs_to": str("belongs_to"), "relative_cnic": str("relative_cnic"), "relative_name": str("relative_name")}
	rendered, e := reference.RenderDeclaration(reference.DeclMobileNumber, a, "ASN")
	if rendered == nil && e == nil {
		e = fmt.Errorf("Select a family phone owner to load the declaration.")
	}
	if rendered != nil {
		hash := sha256.Sum256([]byte(fmt.Sprint(rendered["text"])))
		rendered["version"] = hex.EncodeToString(hash[:])
	}
	return rendered, e
}

// errNameFirst: a family SIM was chosen before the applicant's full name was given.
var errNameFirst = errors.New("Enter your full name in Personal information first: the family mobile declaration is signed with it.")

// familyNameMissing: on the hosted page, a family SIM chosen before the applicant's full
// name is given (owner, 2026-12-04, Stage 2). The declaration is signed with it, so the
// page says to enter the name first instead of "complete the declaration". Elements keep
// their own answer, state name_needed (#500).
func (s *Server) familyNameMissing(ctx context.Context, app store.Application, owner string) bool {
	return reference.IsFamily(owner) && strings.TrimSpace(s.declarationName(ctx, app)) == ""
}

// lockedFullName is the full name CDC holds locked on 52.1 (NADRA's), "" when CDC does
// not lock it or its form was not read. The declarations are signed with it (owner,
// 2026-12-04, Stage 2): a name the person typed before NADRA's read can be stale.
func lockedFullName(forms []hostedForm) string {
	for _, f := range forms {
		if f.Section != "personal" || f.Group != "details" {
			continue
		}
		for _, x := range f.Fields {
			if x.Key == "full_name" && (x.CDCLocked || x.Readonly) {
				if v, ok := x.Value.(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			}
		}
	}
	return ""
}

// lockedName is lockedFullName for an application.
func (s *Server) lockedName(ctx context.Context, tenant, id string) string {
	model, e := s.hostedFormModel(ctx, tenant, id)
	if e != nil {
		return ""
	}
	return lockedFullName(model["forms"].([]hostedForm))
}

// declarationName is the name the declaration is signed with: CDC's locked name, else
// the full name the person gave.
func (s *Server) declarationName(ctx context.Context, a store.Application) string {
	if n := s.lockedName(ctx, a.Tenant, a.ID); n != "" {
		return n
	}
	return s.applicantName(ctx, a)
}

func (s *Server) hostedIncomeDeclaration(ctx context.Context, tenant, id string, prof cgp.ProfessionAnswers) (map[string]any, error) {
	draft, e := s.st.GetDraft(ctx, tenant, id)
	if e != nil {
		return nil, e
	}
	app, e := s.st.GetApplication(ctx, tenant, id)
	if e != nil {
		return nil, e
	}
	var p struct {
		Details  cgp.PersonalDetailsAnswers `json:"details"`
		Personal cgp.PersonalDetailsAnswers `json:"personal"`
	}
	json.Unmarshal(draft.Sections["personal"], &p)
	if p.Details.FullName == "" {
		p.Details = p.Personal
	}
	name := p.Details.FullName
	if locked := s.lockedName(ctx, tenant, id); locked != "" {
		name = locked
	}
	a := map[string]any{"full_name": name, "cnic": app.CNIC, "father_husband_name": p.Details.FatherHusbandName, "father_husband_relationship": p.Details.FatherHusbandRelationship, "gender": p.Details.Gender, "source_of_income": prof.SourceOfIncome, "fund_provider": prof.FundProvider}
	d, e := reference.RenderDeclaration(reference.DeclSourceOfIncome, a, "ASN")
	if d != nil {
		hash := sha256.Sum256([]byte(fmt.Sprint(d["text"])))
		d["version"] = hex.EncodeToString(hash[:])
	}
	return d, e
}

func (s *Server) checkHostedIncomeConsent(ctx context.Context, tenant, id string) error {
	d, e := s.st.GetDraft(ctx, tenant, id)
	if e != nil {
		return e
	}
	var p struct {
		Answers cgp.ProfessionAnswers `json:"answers"`
		Version string                `json:"income_declaration_version"`
	}
	json.Unmarshal(d.Sections["profession"], &p)
	if p.Answers.UndertakingAccepted == nil || !*p.Answers.UndertakingAccepted {
		return nil
	} // completeness is checked by CheckSubmission
	rendered, e := s.hostedIncomeDeclaration(ctx, tenant, id, p.Answers)
	if e != nil {
		return e
	}
	if rendered != nil && (rendered["complete"] != true || rendered["version"] != p.Version) {
		return fmt.Errorf("Your declaration details changed. Review and accept the income declaration again.")
	}
	return nil
}

// formReadCurrent: a completed read of every form page, by the current reader, and
// nothing changed on CDC's side since (owner, 2026-11-22; until then a read older
// than 6 hours was repeated, logging in to CDC on every return):
//   - no CDC step after it that writes to CDC (sign-up, identity, the form pages,
//     the declaration, the submission and its corrections; only reads may follow);
//   - the CDC map it was read with is still the active one (a new map means CDC
//     changed its portal). A read with no map recorded is not judged by it.
func (s *Server) formReadCurrent(ctx context.Context, tenant, id string) bool {
	jobs, err := s.st.ListJobs(ctx, tenant, id)
	if err != nil {
		return false
	}
	var read *store.Job
	for i, j := range jobs {
		var r struct {
			SubStep string `json:"sub_step"`
			Reader  int    `json:"reader"`
		}
		if j.Step == "schema" && j.Status == store.JobCompleted && json.Unmarshal([]byte(j.Result), &r) == nil && r.SubStep == "form_pages" && r.Reader >= formReader && (read == nil || j.UpdatedAt.After(read.UpdatedAt)) {
			read = &jobs[i]
		}
	}
	if read == nil {
		return false
	}
	for _, j := range jobs {
		if j.ID != read.ID && j.UpdatedAt.After(read.UpdatedAt) && !readOnlyCDCStep(j) {
			return false
		}
	}
	return read.CDCMapVersion == "" || read.CDCMapVersion == s.activeCDCMap(ctx).Version()
}

// readOnlyCDCStep: a job that only reads CDC (its pages, home, the document list),
// so it changes nothing the form read holds. Anything else counts as a change.
func readOnlyCDCStep(j store.Job) bool {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(j.Payload, &p)
	switch j.Step {
	case "schema", "resume", "refresh_hub", "password_reset":
		return true
	case "documents":
		return p.SubStep == "list" || p.SubStep == "view" || p.SubStep == ""
	}
	return false
}
