package fakecdc

import (
	"fmt"
	"net/url"
	"strings"
)

// ---- 52, 54, 55: the form pages (CDC_PROTECTED §2a) -------------------------

type formStep struct {
	forward, alt, draft string
	next                func(a *Account, ss *session) string // where forward goes
}

func formURL(slug, page string, step int, a *Account, ss *session) string {
	return pageURL(slug, q("p"+page+"_uin", a.CNIC, "p"+page+"_current_step", fmt.Sprint(step), "session", ss.ID))
}

var formSteps = map[string]formStep{
	"52.1": {forward: "Next_Personal", draft: "Save_as_Draft_Personal", next: func(a *Account, ss *session) string { return formURL("personal-info", "52", 2, a, ss) }},
	"52.2": {forward: "Proceed_mobile", draft: "Save_as_Draft_Contact", next: func(a *Account, ss *session) string { return formURL("other-details", "54", 1, a, ss) }},
	"54.1": {forward: "Next_profession", draft: "Save_as_Draft_profession", next: func(a *Account, ss *session) string { return formURL("other-details", "54", 3, a, ss) }},
	"54.3": {forward: "Next_nominee", draft: "Save_as_Draft_nominee", next: func(a *Account, ss *session) string { return formURL("other-details", "54", 4, a, ss) }},
	"54.4": {forward: "Proceed_mobile", draft: "Save_as_Draft_zakat", next: func(a *Account, ss *session) string { return formURL("risk-profiling", "55", 1, a, ss) }},
	"55.1": {forward: "Next_FATCA", alt: "Proceed_mobile_FATCA", draft: "Save_as_Draft_fatca", next: func(a *Account, ss *session) string { return formURL("risk-profiling", "55", 2, a, ss) }},
	"55.2": {forward: "Proceed_mobile", draft: "Save_as_Draft_sdd", next: func(a *Account, ss *session) string { return pageURL("investor-documents", q("session", ss.ID)) }},
}

var formSlug = map[string]string{"52": "personal-info", "54": "other-details", "55": "risk-profiling"}

// NADRA's details CDC fills on 52.1 once the CNIC is verified (I9). Masked,
// made-up values: never a real person's.
func nadraValues(a *Account) map[string]string {
	if !a.DateLocked {
		return map[string]string{}
	}
	return map[string]string{
		"P52_FULL_NAME": "TEST APPLICANT " + last4(a.CNIC), "P52_FATHER_HUSBAND_NAME": "TEST FATHER", "P52_MOTHER_NAME": "TEST MOTHER",
		"P52_DATE_OF_BIRTH": "01/01/1990", "P52_UIN": a.CNIC, "P52_UIN_DATE_OF_ISSUE": a.IssueDate, "P52_GENDER": "M",
		"P52_PERMANENT_ADDRESS": "HOUSE 1 STREET 1", "P52_PERMANENT_CITY": "1101", "P52_PERMANENT_PROVINCE": "1", "P52_PERMANENT_COUNTRY": "PAK",
	}
}

func formGet(pg string) func(*Server, *session, *Account, url.Values) (string, string) {
	return func(s *Server, ss *session, a *Account, qv url.Values) (string, string) {
		step := atoi(qv.Get("p" + pg + "_current_step"))
		if step < 1 {
			step = 1
		}
		key := fmt.Sprintf("%s.%d", pg, step)
		fs, ok := formSteps[key]
		if !ok {
			key, fs = pg+".1", formSteps[pg+".1"]
		}
		r := s.newRender(ss, pg, key, qv)
		vals := nadraValues(a)
		for k, v := range a.Items {
			if strings.HasPrefix(k, "P"+pg+"_") {
				vals[k] = v
			}
		}
		p := page{ID: pg, Step: key, Account: a.Type, Values: vals}
		if m := qv.Get("success_msg"); m != "" {
			p.Success = decodeB64(m)
		}
		if a.App == nil || a.correctable() {
			p.Buttons = []button{{Label: "Save As Draft", Request: fs.draft}, {Label: "Next", Request: fs.forward}}
			if fs.alt != "" {
				p.Buttons = append(p.Buttons, button{Label: "Next", Request: fs.alt, ID: "B" + fs.alt + "_m"})
			}
		}
		if key == "52.2" {
			// Both cities fill their province (CDC's page has the action on both: the
			// Python worker read the permanent one live, 2026-09-04, city 0133 -> 04).
			p.DAs = append(p.DAs, da{Item: "P52_CURRENT_MAILING_CITY", Kind: "ajax", Process: "GET_PROVINCE"},
				da{Item: "P52_PERMANENT_CITY", Kind: "ajax", Process: "GET_PROVINCE"})
			// The hidden province codes the city's action fills. The map read them on
			// Normal only (its Sahulat readings skip hidden inputs, CDC_FORM_LIST.md);
			// CDC's page has them on both (the captures the Python worker was built on
			// were Sahulat).
			if a.Type != NOR {
				p.Extra = append(p.Extra, "P52_CURRENT_MAILING_PROVINCE_CODE", "P52_PERMANENT_PROVINCE_CODE")
			}
		}
		if key == "54.4" {
			// Z1: the affidavit link, signed per render.
			u := pageURL("affidavit-solemn-affirmation-form", q("session", ss.ID, "dialogCs", s.dialogCs("146")))
			p.Links = append(p.Links, fmt.Sprintf(`<a href="%s" class="run-da-link">Affidavit / Solemn Affirmation Form</a>`, esc(dialogJS(u, "Affidavit"))))
			p.DAs = append(p.DAs, da{Item: "run-da-link", Kind: "click", Process: "AFFIDAVIT_RELIGION"})
		}
		back := pageURL("profile-validation", q("p50_uin", a.CNIC, "p50_current_step", "1", "session", ss.ID))
		p.Buttons = append(p.Buttons, s.typeButton(ss, a, back))
		return s.html(r, p), "ok"
	}
}

// incomeCodes: Sahulat's four bands, Normal's six (reference data, read live
// 2026-11-06). A code of the other type is refused, as CDC's list has no such
// value.
func incomeOK(t, code string) bool {
	if code == "" {
		return true
	}
	if t == NOR {
		return code >= "J01" && code <= "J06"
	}
	return code >= "J07" && code <= "J10"
}

func formPost(pg string) func(*Server, *submission) (map[string]any, string) {
	return func(s *Server, sub *submission) (map[string]any, string) {
		a := sub.acct
		key := sub.r.Step
		fs := formSteps[key]
		if a.App != nil && !a.correctable() {
			return errorsJSON("Application has already been submitted."), "locked"
		}
		if !a.p50Done() {
			return errorsJSON("Please complete Identity Verification first."), "identity_first"
		}
		draft := sub.Request == fs.draft
		forward := sub.Request == fs.forward || (fs.alt != "" && sub.Request == fs.alt)
		if !draft && !forward {
			return errorsJSON("Invalid Request"), "refused"
		}
		if v, sent := sub.Items["P54_SOURCE_EARNING_INCOME"]; draft && key == "54.1" && sent && v != a.Items["P54_SOURCE_EARNING_INCOME"] {
			a.reopenForm()
		}
		for k, v := range sub.Items {
			if strings.HasPrefix(k, "P"+pg+"_") {
				a.Items[k] = v
			}
		}
		if key == "54.1" && !incomeOK(a.Type, sub.Items["P54_GROSS_ANNUAL_INCOME"]) {
			return itemError("P54_GROSS_ANNUAL_INCOME", "Gross Annual Income is not valid for this account type."), "income_code_wrong_type"
		}
		// CDC's own words, read live 2026-12-09 (application b4931fa1): 52.2's Next
		// with a mailing city and no mailing province code, on a new profile with none
		// saved. Only that case was read: with no mailing city at all (the journeys that
		// send only a permanent address) CDC's answer was never seen, so the fake keeps
		// taking it as before (#263's first version refused it too, and five journeys
		// failed in the rehearsal of 2026-12-09 on a case no one had read on CDC).
		if key == "52.2" && forward && strings.TrimSpace(a.Items["P52_CURRENT_MAILING_CITY"]) != "" && strings.TrimSpace(a.Items["P52_CURRENT_MAILING_PROVINCE_CODE"]) == "" {
			return itemError("P52_CURRENT_MAILING_PROVINCE", "Mailing Address Province must be filled"), "no_mailing_province"
		}
		if key == "54.4" && forward && strings.TrimSpace(sub.Items["P54_ZAKAT_STATUS"]) == "7" && !a.Affidavit {
			return errorsJSON("Affidavit / Solemn Affirmation Form must be submitted to proceed"), "affidavit_missing"
		}
		if draft {
			return redirect(formURL(formSlug[pg], pg, atoi(key[len(pg)+1:]), a, sub.ss) + "&success_msg=" + url.QueryEscape(b64("Saved As Draft"))), "draft_" + key
		}
		a.Done[key] = true
		return redirect(fs.next(a, sub.ss)), "saved_" + key
	}
}

// ---- 146: the zakat affidavit (Z1) ---------------------------------------------

func (s *Server) getP146(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "146", "", qv)
	return s.html(r, page{ID: "146", Values: map[string]string{"P146_RELIGION": ss.Religion},
		Body:    "<p>do hereby declare that I am a Non-Muslim (Religion: " + esc(ss.Religion) + ") and according to my faith, I am not obliged to pay zakat</p>",
		Buttons: []button{{Label: "Submit", Request: "Submit"}}}), "ok"
}

func (s *Server) postP146(sub *submission) (map[string]any, string) {
	if strings.TrimSpace(sub.ss.Religion) == "" {
		// CDC takes it (unread whether it always does): the fake says so, so that a test sees
		// an affidavit sent with no religion.
		sub.acct.AffidavitBlank = true
	}
	sub.acct.Affidavit = true
	back := formURL("other-details", "54", 4, sub.acct, sub.ss)
	return redirect(dialogClose(back)), "affidavit"
}

// ---- 56: the document hub, and the upload dialogs (F6) ---------------------------

var uploadSlugs = map[string]string{
	"upload-cnic-front": "67", "upload-cnic-back": "69", "upload-spec-signature-card": "70", "upload-nom-cnic-front": "71",
	"upload-nom-cnic-back": "72", "upload-profession": "73", "upload-retirement": "74", "upload-business-pmd": "75",
	"upload-fatca": "76", "upload-mailing-address": "79", "upload-permanent-address": "80", "upload-zakat-declaration": "81",
	"upload-solemn-affirmation": "82",
}

var slugOfUpload = func() map[string]string {
	m := map[string]string{}
	for s, p := range uploadSlugs {
		m[p] = s
	}
	return m
}()

var docLabels = map[string]string{
	"67": "CNIC Front", "69": "CNIC Back", "70": "Specimen Signature Card", "71": "Nominee CNIC Front", "72": "Nominee CNIC Back",
	"73": "Proof of Profession / Income", "74": "Retirement Proof", "75": "Business PMD Letter", "76": "FATCA W-9",
	"79": "Mailing Address Proof", "80": "Permanent Address Proof", "81": "Zakat Declaration (CZ-50)", "82": "Solemn Affirmation",
}

var docOrder = []string{"67", "69", "70", "71", "72", "73", "74", "75", "76", "79", "80", "81", "82"}

// requiredDocs is the hub's list for this account (cdcmap page 56 Documents,
// read live 2026-11-06/07): required, optional, or not drawn.
func requiredDocs(a *Account) map[string]string {
	out := map[string]string{"67": "required", "69": "required", "79": "optional", "80": "optional"}
	occ := a.Items["P54_SOURCE_EARNING_INCOME"]
	if a.Type == NOR {
		out["70"] = "required"
		if occ == "P013" {
			out["74"] = "required"
		} else if occ != "" && occ != "P005" && occ != "P006" && occ != "P015" {
			out["73"] = "required"
		}
	} else if a.p50Done() {
		out["70"] = "required" // optional on 2009 with page 50 done and an empty form (2026-12-03): why is not known
	} else {
		out["70"] = "optional"
	}
	if strings.TrimSpace(a.Items["P54_NOMINEE"]) != "" {
		out["71"], out["72"] = "required", "required"
	}
	if a.BelongTo == "Business" {
		out["75"] = "required"
	}
	if a.Items["P55_USA_PERSON"] == "Y" {
		out["76"] = "required"
	}
	switch strings.TrimSpace(a.Items["P54_ZAKAT_STATUS"]) {
	case "6":
		out["81"] = "required"
	case "7":
		out["82"] = "required"
	}
	for _, d := range a.Scenario.DocDrift { // a test's switch (Scenario.DocDrift)
		if strings.TrimSpace(a.Items[d.Item]) == d.Value && (d.Need == "required" || d.Need == "optional") {
			out[d.Page] = d.Need
		}
	}
	return out
}

func (s *Server) missingDocs(a *Account) []string {
	var out []string
	for _, pg := range docOrder {
		if requiredDocs(a)[pg] == "required" && a.Docs[pg] == nil {
			out = append(out, pg)
		}
	}
	return out
}

// hubForwardEnabled: D11, "disabled until CDC has taken every step before it".
func (s *Server) hubForwardEnabled(a *Account) bool {
	if a.Scenario.HubDisabled || !a.p50Done() {
		return false
	}
	for _, k := range []string{"52.2", "54.4", "55.2"} {
		if !a.Done[k] {
			return false
		}
	}
	return len(s.missingDocs(a)) == 0
}

func (s *Server) getHub(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "56", "", qv)
	var b strings.Builder
	b.WriteString(`<table class="t-Report-report"><tr><th id="DOCUMENT">Document</th><th id="MANDATORY">Mandatory</th><th id="STATUS">Status</th><th id="FILE_NAME">File</th><th id="UPLOAD_DOC">Action</th></tr>`)
	req := requiredDocs(a)
	for _, pg := range docOrder {
		need, ok := req[pg]
		if !ok {
			continue
		}
		d := a.Docs[pg]
		status, file := "Not Uploaded", ""
		if d != nil {
			status, file = "Uploaded", d.Name
		}
		link := func(op, label string) string {
			u := pageURL(slugOfUpload[pg], q("p"+pg+"_operation", op, "session", ss.ID, "dialogCs", s.dialogCs(pg)))
			return fmt.Sprintf(`<a href="%s">%s</a>`, esc(dialogJS(u, docLabels[pg])), label)
		}
		action := link("U", "Upload")
		if d != nil {
			action = link("V", "View") + " " + link("D", "Delete")
		}
		if a.App != nil && !a.correctable() {
			action = "" // a submitted application's rows have no upload link (ERRATA §3)
		}
		mand := "Not Required"
		if need == "required" {
			mand = "Required"
		}
		star := ""
		if need == "required" {
			star = " *"
		}
		fmt.Fprintf(&b, `<tr><td headers="DOCUMENT">%s%s</td><td headers="MANDATORY">%s</td><td headers="STATUS">%s</td><td headers="FILE_NAME">%s</td><td headers="UPLOAD_DOC">%s</td></tr>`,
			docLabels[pg], star, mand, status, esc(file), action)
	}
	b.WriteString(`</table>`)
	p := page{ID: "56", Values: map[string]string{}, Body: b.String(), Links: s.homeLinks(ss, a)}
	if a.App != nil && a.App.Discrepant {
		// A profile CDC asks to correct (read live on 7009, 2026-12-10, known-issues #531):
		// "Submit Update" sends nothing and opens the declaration ("CGP Profile
		// Submission", page 86 "info"), whose Update sends the corrected profile.
		// The dialog is an iframe, as APEX's dialogs are (the worker reads its src,
		// steps.OpenHubUpdate); the press sends no request.
		u := pageURL("info", q("session", ss.ID, "dialogCs", s.dialogCs("86")))
		open := "var f=document.createElement('iframe');f.title='CGP Profile Submission';f.src='" + strings.ReplaceAll(u, "'", "") + "';document.body.appendChild(f);"
		p.Buttons = []button{{Label: "Save As Draft", Request: "Save_as_Draft"},
			{Label: "Submit Update", OnClick: open, ID: "Button2"}}
	} else if a.App != nil {
		// E5: an opened or submitted account's hub draws "Submit Update" in place
		// of "Submit Asset Class". It is protected: pyPSX never presses it (#258).
		p.Buttons = []button{{Label: "Submit Update", Request: "Submit_Update"}}
	} else {
		p.Buttons = []button{{Label: "Save As Draft", Request: "Save_as_Draft"},
			{Label: "Submit Asset Class", OnClick: "apex.navigation.redirect('" + pageURL("cgp-asset-class", q("p62_is_edit", "PRE-DRAFT", "session", ss.ID)) + "')", Disabled: !s.hubForwardEnabled(a), ID: "BSubmitAssetClass"}}
	}
	return s.html(r, p), "ok"
}

func (s *Server) postHub(sub *submission) (map[string]any, string) {
	switch sub.Request {
	case "Save_as_Draft":
		return redirect(pageURL("investor-documents", q("session", sub.ss.ID))), "draft"
	case "Submit_Update":
		// Never pressed by pyPSX (E5). If it ever is, the journeys see this outcome.
		return errorsJSON("Submit Update is protected in the rehearsal."), "SUBMIT_UPDATE_PRESSED"
	}
	return errorsJSON("Invalid Request"), "refused"
}

const maxDocKB = 2559 // page 67's data-max-file-size (F6)
const maxPDFKB = 600

func uploadGet(pg string) func(*Server, *session, *Account, url.Values) (string, string) {
	return func(s *Server, ss *session, a *Account, qv url.Values) (string, string) {
		r := s.newRender(ss, pg, "", qv)
		op := strings.ToUpper(qv.Get("p" + pg + "_operation"))
		accept, size := "image/png,image/jpeg", maxDocKB
		if pg == "81" || pg == "82" {
			accept, size = "application/pdf", maxPDFKB
		}
		p := page{ID: pg, Values: map[string]string{}, Extra: []string{"P" + pg + "_FILE_NAME_STAGED", "P" + pg + "_OPERATION"}}
		p.Values["P"+pg+"_OPERATION"] = op
		if op == "D" {
			p.NoItems = true
			p.Buttons = []button{{Label: "Delete", Request: "DELETE"}}
		} else if op == "V" {
			p.NoItems = true
			if d := a.Docs[pg]; d != nil {
				p.Body = fmt.Sprintf(`<p class="file">%s</p>`, esc(d.Name))
			}
		} else {
			p.NoItems = true
			p.Body = fmt.Sprintf(`<div class="t-Form-fieldContainer"><label for="P%[1]s_FILE_NAME">File</label><input type="file" id="P%[1]s_FILE_NAME" name="P%[1]s_FILE_NAME" accept="%[2]s" data-max-file-size="%[3]d"></div>`, pg, accept, size)
			p.DAs = []da{{Item: "P" + pg + "_FILE_NAME", Kind: "upload"}}
			p.Buttons = []button{{Label: "Save Document", Request: "Upload"}}
		}
		return s.html(r, p), "ok"
	}
}

func uploadPost(pg string) func(*Server, *submission) (map[string]any, string) {
	return func(s *Server, sub *submission) (map[string]any, string) {
		a := sub.acct
		hub := pageURL("investor-documents", q("session", sub.ss.ID))
		if a.App != nil && !a.correctable() {
			return errorsJSON("Application has already been submitted."), "locked"
		}
		switch {
		case sub.file != nil:
			// Phase 1, the attach: CDC checks type and size and stages the file.
			d := sub.file
			pdf := pg == "81" || pg == "82"
			isPDF := strings.HasPrefix(string(sub.fileBytes), "%PDF")
			isImg := strings.HasPrefix(string(sub.fileBytes), "\x89PNG") || strings.HasPrefix(string(sub.fileBytes), "\xff\xd8\xff")
			if pdf && !isPDF {
				return errorsJSON("Invalid file type. Supported file types application/pdf."), "wrong_type"
			}
			if !pdf && !isImg {
				return errorsJSON("Invalid file type. Supported file types image/png, image/jpeg."), "wrong_type"
			}
			limit := maxDocKB
			if pdf {
				limit = maxPDFKB
			}
			if d.Size > limit*1024 {
				return errorsJSON(fmt.Sprintf("File size exceeds the maximum allowed size of %d KB.", limit)), "too_large"
			}
			d.Page = pg
			if sub.r.Staged == nil {
				sub.r.Staged = map[string]*Doc{}
			}
			sub.r.Staged[pg] = d
			return map[string]any{"staged": "F" + d.SHA256[:16], "psid": sub.r.PSID}, fmt.Sprintf("staged_%dKB", d.Size/1024)
		case sub.Request == "Upload":
			d := sub.r.Staged[pg]
			if d == nil {
				return errorsJSON("Please select a file to upload."), "nothing_staged"
			}
			a.Docs[pg] = d
			return redirect(dialogClose(hub)), "committed"
		case sub.Request == "DELETE":
			delete(a.Docs, pg)
			return redirect(dialogClose(hub)), "deleted"
		}
		return errorsJSON("Invalid Request"), "refused"
	}
}

// ---- 62: asset class and broker (D7, D10); 86 declaration; 87 -------------------

func (s *Server) getP62(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "62", "62.1", qv)
	vals := map[string]string{"P62_ASSET_CLASS": "SM"}
	for k, v := range a.Items {
		if strings.HasPrefix(k, "P62_") {
			vals[k] = v
		}
	}
	p := page{ID: "62", Step: "62.1", Account: a.Type, Values: vals}
	if qv.Get("p62_is_edit") == "TBR" && a.App != nil {
		// The request view from home's row (D10): status and remarks, read only.
		// "Submit Update Request" is drawn and protected (E5, #258).
		p.Extra = []string{"P62_STATUS", "P62_REJECT_REMARKS", "P62_TRANSACTION_ID"}
		p.Values["P62_STATUS"] = a.App.Status
		p.Values["P62_REJECT_REMARKS"] = a.App.Remarks
		p.Values["P62_TRANSACTION_ID"] = a.App.TranID
		p.NoItems = true
		p.Buttons = []button{{Label: "Submit Update Request", Request: "Submit_Update"}}
		return s.html(r, p), "request_view"
	}
	p.Buttons = []button{{Label: "Save As Draft", Request: "Draft"}, {Label: "Submit Profile", Request: "Submit"}}
	return s.html(r, p), "ok"
}

func (s *Server) postP62(sub *submission) (map[string]any, string) {
	a := sub.acct
	switch sub.Request {
	case "Submit_Update":
		return errorsJSON("Submit Update is protected in the rehearsal."), "SUBMIT_UPDATE_PRESSED"
	case "Draft":
		return redirect(pageURL("cgp-asset-class", q("p62_is_edit", "PRE-DRAFT", "session", sub.ss.ID))), "draft"
	case "Submit":
	default:
		return errorsJSON("Invalid Request"), "refused"
	}
	if !s.hubForwardEnabled(a) && a.App == nil {
		return errorsJSON("Please complete all sections and upload all required documents."), "hub_not_ready"
	}
	for _, it := range []string{"P62_CONSENT", "P62_ACCEPTANCE"} {
		if sub.Items[it] != "Y" {
			return itemError(it, "Please accept the terms and conditions."), "no_consent"
		}
	}
	if strings.TrimSpace(sub.Items["P62_INTERMEDIARY_NAME"]) == "" {
		return itemError("P62_INTERMEDIARY_NAME", "Intermediary Name must have some value."), "no_broker"
	}
	for k, v := range sub.Items {
		if strings.HasPrefix(k, "P62_") {
			a.Items[k] = v
		}
	}
	// Submit Profile opens the declaration (page 86, "info"), whose Update is
	// the submit (D7, known-issues #267).
	u := pageURL("info", q("session", sub.ss.ID, "dialogCs", s.dialogCs("86")))
	return redirect(dialogJS(u, "Declaration")), "declaration_opened"
}

func (s *Server) getP86(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "86", "", qv)
	return s.html(r, page{ID: "86", Values: map[string]string{"P86_NAME": "TEST APPLICANT " + last4(a.CNIC)},
		Body:    `<p class="declaration">I hereby declare that the information provided is true and correct.</p>`,
		Buttons: []button{{Label: "Review", OnClick: "void(0)"}, {Label: "Submit", Request: "Update"}, {Label: "Cancel", OnClick: "apex.navigation.dialog.close(false)"}}}), "ok"
}

func (s *Server) postP86(sub *submission) (map[string]any, string) {
	a := sub.acct
	if sub.Request != "Update" && sub.Request != "Submit" {
		return errorsJSON("Invalid Request"), "refused"
	}
	if sub.Items["P86_DECLARATION"] != "Y" {
		return itemError("P86_DECLARATION", "Please accept the declaration."), "no_declaration"
	}
	outcome := "submitted"
	if a.App == nil {
		s.tran++
		a.App = &Application{TranID: fmt.Sprint(s.tran), Year: "2026", Broker: a.Items["P62_INTERMEDIARY_NAME"], Submitted: s.now()}
	} else {
		a.App.Resubmits++
		outcome = "resubmitted"
	}
	// LIVE (2026-12-10, b4931fa1, known-issues #533): after the corrected profile is sent
	// the row stays "Approval Pending at Intermediary", the profile stops reading
	// "Discrepant", and home keeps listing the note with its flag (NoteKept).
	a.App.Status, a.App.Remarks = "Approval Pending at Intermediary", ""
	a.App.NoteKept = a.App.NoteKept || a.App.Discrepant
	a.App.Discrepant = false
	u := pageURL("congratulation", q("p87_check", "N", "session", sub.ss.ID, "dialogCs", s.dialogCs("87")))
	return redirect(dialogClose(u)), outcome
}

func (s *Server) getP87(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "87", "", qv)
	body := `<h2>Congratulations!</h2><p>Your profile has been submitted successfully.</p>`
	if a.App != nil {
		body += fmt.Sprintf(`<p>Transaction ID: %s-%s</p>`, a.App.Year, a.App.TranID)
	}
	return s.html(r, page{ID: "87", Values: map[string]string{}, Body: body,
		Buttons: []button{{Label: "Home", OnClick: "location.href='" + portal + "home?session=" + ss.ID + "'"}}}), "ok"
}
