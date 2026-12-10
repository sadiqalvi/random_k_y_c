package fakecdc

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// brokerName is the broker a home row names, as live CDC draws it (the capture of
// 2026-11-30, testdata/live/page62_request_view_pending_2026-11-30.json: both rows say
// "ALPHA CAPITAL (PRIVATE) LIMITED"). Until Phase B1 the fake drew "Stock Market" there,
// so no row could be told apart by broker (#510).
func brokerName(code string) string {
	if b, ok := reference.BrokerByCode(code); ok {
		return b.Name
	}
	return code
}

// ---- 1: home ----------------------------------------------------------------

func (s *Server) dialogCs(path string) string {
	return "dcs-" + s.nextID("") // signed per render; never rebuilt by the worker
}

func (s *Server) homeLinks(ss *session, a *Account) []string {
	var out []string
	if a.ProfileID == "" {
		return out
	}
	p50 := a.p50Done()
	link := func(slug, label string, qv url.Values, disabled bool) string {
		return fmt.Sprintf(`<li data-disabled="%v"><a href="%s">%s</a></li>`, disabled, esc(pageURL(slug, qv)), label)
	}
	out = append(out, `<ul class="a-TreeView">`,
		link("profile-validation", "Identity Verification", q("p50_uin", a.CNIC, "p50_current_step", fmt.Sprint(a.p50Step()), "session", ss.ID), false),
		link("personal-info", "Personal Information", q("p52_uin", a.CNIC, "p52_current_step", "1", "session", ss.ID), !p50),
		link("other-details", "Other Details", q("p54_uin", a.CNIC, "p54_current_step", "1", "session", ss.ID), !p50),
		link("risk-profiling", "Risk Profiling", q("p55_uin", a.CNIC, "p55_current_step", "1", "session", ss.ID), !p50),
		link("investor-documents", "Documents", q("session", ss.ID), !p50),
		`</ul>`)
	return out
}

func (s *Server) getHome(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "1", "", qv)
	p := page{ID: "1", Title: "Home", Values: map[string]string{"P1_DISCREPANCY_CHECK": "0"}, Extra: []string{"P1_DISCREPANCY_CHECK"}}
	p.Links = s.homeLinks(ss, a)
	var body strings.Builder
	if a.ProfileID == "" {
		// Create Profile: one button per type (I8, I14).
		p.Buttons = []button{{Label: "Sahulat Account", Request: "Sahulat"}, {Label: "Normal Account", Request: "Normal"}}
	} else {
		fmt.Fprintf(&body, `<div class="t-Card"><u>Profile ID: %s </u><span>Status: %s</span><span>Acc/Type: (%s)</span></div>`, a.ProfileID, esc(a.profileStatus()), a.typeLabel())
	}
	if app := a.App; app != nil {
		v := q("p62_transaction_id", app.TranID, "p62_transaction_year", app.Year, "p62_is_edit", "TBR", "p62_asset_class", "SM",
			"p62_intermediary_name", app.Broker, "p62_status", app.Status, "p62_transaction_id_2", app.TranID, "p62_transaction_year_2", app.Year, "session", ss.ID)
		body.WriteString(`<table class="t-Report-report"><tr><th id="TRAN_ID">Tran ID</th><th id="STATUS">Status</th><th id="REMARKS">Remarks</th><th id="BUTTON"></th></tr>`)
		fmt.Fprintf(&body, `<tr><td headers="TRAN_ID">%s-%s</td><td headers="ELEMENT_ID">SM</td><td headers="ELEMENT_ID_DISPLAY">%s</td><td headers="STATUS">%s</td><td headers="STATUS_DATE">%s</td><td headers="ACCNUMBER"></td><td headers="REMARKS">%s</td><td headers="BUTTON"><a href="%s">View</a></td></tr></table>`,
			app.Year, app.TranID, esc(brokerName(app.Broker)), esc(app.Status), app.Submitted.Format("02-Jan-2006"), esc(app.Remarks), esc(pageURL("cgp-asset-class", v)))
		if app.Status == "TBR" || app.Discrepant || app.NoteKept {
			p.Values["P1_DISCREPANCY_CHECK"] = "1"
			note, field, section := app.Note, app.Field, app.Section
			if !app.Discrepant && !app.NoteKept {
				note, field, section = app.Remarks, "CNIC Back", "Documents"
			}
			// CDC's discrepancy grid: field, section, the reviewer's note, a link.
			fmt.Fprintf(&body, `<table class="a-GV-table"><tr class="a-GV-row"><td class="a-GV-cell">%s</td><td class="a-GV-cell">%s</td><td class="a-GV-cell">%s</td><td class="a-GV-cell"><a href="%s">Resolve</a></td></tr></table>`,
				esc(field), esc(section), esc(note), esc(pageURL("investor-documents", q("session", ss.ID))))
		}
	}
	p.Body = body.String()
	return s.html(r, p), "ok"
}

func (s *Server) postHome(sub *submission) (map[string]any, string) {
	a := sub.acct
	want := map[string]string{"Sahulat": ASN, "Sahulat_1": ASN, "Normal": NOR, "Normal_1": NOR}[sub.Request]
	if want == "" || a.ProfileID != "" {
		return errorsJSON("Invalid Request"), "refused"
	}
	u := pageURL(slugStart, q("p139_type", want, "session", sub.ss.ID, "dialogCs", s.dialogCs(slugStart)))
	return redirect(dialogJS(u, "Account Type")), "dialog_139"
}

// ---- 139: Start (MODEL: never read live, G16) ---------------------------------

func (s *Server) getStart(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "139", "", qv)
	req := "Start_SahWeb"
	if qv.Get("p139_type") == NOR {
		req = "Start_NorWeb"
	}
	return s.html(r, page{ID: "139", Title: "Account Type", Values: map[string]string{},
		Buttons: []button{{Label: "Start", Request: req}, {Label: "Start", Request: strings.TrimSuffix(req, "Web") + "Mob"}}}), "ok"
}

func (s *Server) postStart(sub *submission) (map[string]any, string) {
	a := sub.acct
	if !strings.HasPrefix(sub.Request, "Start_") {
		return errorsJSON("Invalid Request"), "refused"
	}
	if a.ProfileID == "" {
		s.tran++
		a.ProfileID = fmt.Sprintf("2026-%d", 43000+s.tran)
		a.Type = sub.r.Query["p139_type"]
		if a.Type == "" {
			a.Type = ASN
		}
	}
	back := pageURL("profile-validation", q("p50_uin", a.CNIC, "p50_current_step", "1", "session", sub.ss.ID))
	return redirect(dialogClose(back)), "profile_created"
}

// ---- 113: account type --------------------------------------------------------

// typeLinkDrawn: page 50-55's Change Account Type button carries its dialog
// link in the HTML. #312 (E17) as recorded: an existing account's page has no
// link. MODEL of when: once step 1 is done (owner, 2026-11-12: the type changes
// only while nothing is done on CDC).
func (a *Account) typeLinkDrawn() bool { return !a.Step1Done || a.Scenario.TypeLinkOnExisting }

func (s *Server) typeButton(ss *session, a *Account, back string) button {
	if !a.typeLinkDrawn() {
		// The button is drawn; what it opens comes from a script after the press
		// (G13: "a page's HTML has no link to the dialog"). MODEL of the script: it asks
		// for the dialog's address (an ajax process; CDC's own script was not read) and
		// opens page 113 in an iframe, as APEX's dialogs do (read live 2026-11-06, the
		// worker's press finds iframe[src*=cgp-account-type], cdc_account_type_press.go).
		js := "apex.server.process('ACCOUNT_TYPE_DIALOG',{x01:'" + strings.ReplaceAll(back, "'", "") + "'}).then(function(j){if(!j.url)return;var f=document.createElement('iframe');f.src=j.url;f.title='Account Type';document.body.appendChild(f)})"
		return button{Label: "Change Account Type", OnClick: js, ID: "BChangeAccountType"}
	}
	u := pageURL("cgp-account-type", q("p113_back", back, "session", ss.ID, "dialogCs", s.dialogCs("113")))
	return button{Label: "Change Account Type", OnClick: strings.TrimPrefix(dialogJS(u, "Account Type"), "javascript:"), ID: "BChangeAccountType"}
}

// accountTypeDialogURL answers the button's script on an existing account: a fresh,
// signed page-113 address (the HTML never carries it).
func (s *Server) accountTypeDialogURL(ss *session, back string) string {
	return pageURL("cgp-account-type", q("p113_back", back, "session", ss.ID, "dialogCs", s.dialogCs("113")))
}

func (s *Server) getAccountType(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "113", "", qv)
	return s.html(r, page{ID: "113", Title: "Account Type", Values: map[string]string{"P113_ACCOUNT_TYPE": a.Type},
		Buttons: []button{{Label: "Save", Request: "Save"}, {Label: "Cancel", OnClick: "apex.navigation.dialog.close(false)"}}}), "ok"
}

func (s *Server) postAccountType(sub *submission) (map[string]any, string) {
	a := sub.acct
	want := strings.ToUpper(strings.TrimSpace(sub.Items["P113_ACCOUNT_TYPE"]))
	if want != ASN && want != NOR {
		return itemError("P113_ACCOUNT_TYPE", "Account Type must have some value."), "refused"
	}
	// Both ways on an existing account, read live on 9899, 2026-12-03 ("Account Type has
	// been Updated"). To Sahulat the verifications, documents and zakat answer stay; the
	// place of birth, income and industry go and the hub's forward button closes. To
	// Normal the CNIC check, its date lock, the liveness and the mobile are asked again;
	// the email, IBAN, documents and answers stay.
	existing := a.Step1Done
	if a.App != nil {
		// MODEL (E17): CDC's words for a refused change were never read.
		return itemError("P113_ACCOUNT_TYPE", "Account Type cannot be changed once verification has started."), "type_locked"
	}
	if a.Type != want {
		a.Type = want
		a.TypeSwitch++
		if existing && want == ASN {
			for _, id := range []string{"P52_PLACE_OF_BIRTH", "P54_GROSS_ANNUAL_INCOME", "P54_PROFESSION_OCCUPATION_INDUSTRY", "P54_INDUSTRY_OTHER"} {
				delete(a.Items, id)
			}
		}
		if existing {
			// L22, L32, L33 (9899, 2026-12-03): after a switch either way the hub's
			// button opened only once 52, 54 and 55 were pressed on again. MODEL: which
			// of them CDC needs was not separated, so all three are asked for.
			a.reopenForm()
			delete(a.Done, "52.2")
		}
		if want == NOR {
			a.Liveness = a.Scenario.LivenessDone
			if existing {
				a.Liveness, a.Step1Done, a.DateLocked, a.MobileVerified = false, false, false, false
			}
		}
	}
	back := pageURL("profile-validation", q("p50_uin", a.CNIC, "p50_current_step", "1", "session", sub.ss.ID, "success_msg", b64("Account Type has been Updated")))
	return redirect(dialogClose(back)), "type_" + want
}

// getP85: how to do the liveness check; its button only goes back to page 50 (read live
// on 9899, 2026-12-03).
func (s *Server) getP85(ss *session, a *Account, qv url.Values) (string, string) {
	r := s.newRender(ss, "85", "", qv)
	back := pageURL("profile-validation", q("p50_uin", a.CNIC, "p50_current_step", "1", "session", ss.ID))
	return s.html(r, page{ID: "85", Title: "Identity Verification", Body: "<p>Perform Liveness Verification</p>",
		Buttons: []button{{Label: "Proceed for Next Verification Step", OnClick: "apex.navigation.redirect('" + back + "')", ID: "Button1"}}}), "ok"
}

// reopenForm: CDC wants 54.4 and 55 pressed on again before the hub's forward button
// (read live on 9899, 2026-12-03, after an occupation draft and after the type switch).
func (a *Account) reopenForm() {
	delete(a.Done, "54.4")
	delete(a.Done, "55.2")
}

// ---- 50: identity verification (CDC_PROTECTED §2) ----------------------------

func (a *Account) p50Step() int {
	switch {
	case !a.Step1Done:
		return 1
	case !a.EmailVerified:
		return 2
	case !a.MobileVerified:
		return 3
	}
	return 4
}

// p50Done: CDC lets the application go on once the IBAN was pressed, verified
// or not (#453, D4).
func (a *Account) p50Done() bool {
	return a.Step1Done && a.EmailVerified && a.MobileVerified && a.IBANPressed
}

func yn(b bool) string {
	if b {
		return "Y"
	}
	return "N"
}

func (s *Server) p50Values(a *Account) map[string]string {
	v := map[string]string{
		"P50_UIN": a.CNIC, "P50_UIN_DATE_OF_ISSUE": a.IssueDate, "P50_ACC_TYPE_CODE": a.Type, "P50_ACCOUNT_TYPE_CODE": a.Type,
		"P50_ACCOUNT_TYPE_CODE_1": a.Type, "P50_CDS_ACCOUNT_TYPE": a.Type,
		"P50_EMAIL_ADDRESS": a.itemOr("P50_EMAIL_ADDRESS", a.Email), "P50_EMAIL_VERIFIED": yn(a.EmailVerified),
		"P50_MOBILE_NUMBER": a.itemOr("P50_MOBILE_NUMBER", a.Mobile), "P50_PMD_VERIFIED": yn(a.MobileVerified),
		"P50_IBAN": a.IBAN, "P50_BANK_NAME": a.Bank, "P50_BELONG_TO": a.BelongTo,
	}
	if a.DateLocked {
		v["P50_BIO_CHECK_NADRA_TABLE"] = "disabled"
	}
	if a.Type == NOR {
		v["P50_NADRA_VERIFIED_1"] = yn(a.Liveness)
		v["P50_NADRA_VERIFIED_VAL"] = map[bool]string{true: "Verified", false: "Not Verified"}[a.Liveness]
	}
	if a.EmailVerified {
		v["P50_EMAIL_STATUS"] = "Your Email Address has been verified successfully."
	} else {
		v["P50_EMAIL_STATUS_NON_VER"] = "Please generate and input Email OTP to verify your email address."
	}
	if a.MobileVerified {
		v["P50_PMD_STATUS"] = "Your Mobile Number has been verified successfully."
	} else {
		v["P50_PMD_STATUS_NON_VER"] = "Please generate and input SMS OTP (if required) to verify your mobile number. Click 'Verify Mobile Number' to proceed."
	}
	// 50.4 as read live on both sides, 2026-11-23 (CDC_PROTECTED I6).
	switch {
	case a.RaastFlag == "Y":
		v["P50_RAAST_CHECK"] = "Y"
		v["P50_RAAST_VERIFIED1"] = "/i/tick_green.png"
		v["P50_IBAN_STATUS"] = `Your IBAN has been verified successfully. Click "Proceed to Next Step" to proceed.`
		v["P50_IBAN_DISABLE_CHECK"] = "disabled"
	case a.IBANPressed:
		v["P50_RAAST_CHECK"] = "N"
		v["P50_RAAST_VERIFIED1"] = "/i/not_verified.png"
		v["P50_IBAN_STATUS_NON_VER"] = "IBAN has not been verified. Please input correct IBAN in 'Identity Verification' section or contact CDCPL."
		v["P50_IBAN_DISABLE_CHECK"] = "enabled"
	default:
		v["P50_RAAST_CHECK"] = "N"
		v["P50_IBAN_DISABLE_CHECK"] = "enabled"
	}
	if a.Scenario.IBANImageOnly {
		delete(v, "P50_RAAST_CHECK") // the response toggle: image and words only
	}
	return v
}

func (s *Server) getP50(ss *session, a *Account, qv url.Values) (string, string) {
	step := atoi(qv.Get("p50_current_step"))
	if step < 1 || step > 4 {
		step = 1
	}
	if step == 4 && a.IBANPressed && a.RaastFlag == "N" && a.Scenario.RaastAfter > 0 {
		a.RaastReads++
		if a.RaastReads >= a.Scenario.RaastAfter {
			a.RaastFlag = "Y" // CDC answered the IBAN later (#458)
		}
	}
	key := fmt.Sprintf("50.%d", step)
	r := s.newRender(ss, "50", key, qv)
	p := page{ID: "50", Step: key, Account: a.Type, Title: "Identity Verification", Values: s.p50Values(a)}
	if a.Scenario.IBANImageOnly {
		p.Omit = map[string]bool{"P50_RAAST_CHECK": true} // the response toggle: image and words only
	}
	if m := qv.Get("success_msg"); m != "" {
		p.Success = decodeB64(m)
	}
	back := pageURL("profile-validation", q("p50_uin", a.CNIC, "p50_current_step", "1", "session", ss.ID))
	p.Buttons = append(p.Buttons, button{Label: "Save As Draft", Request: "Save_as_Draft"})
	switch step {
	case 1:
		switch {
		case !a.DateLocked:
			p.Buttons = append(p.Buttons, button{Label: "Next", Request: "Proceed_Biometric"})
			p.DAs = append(p.DAs, da{Item: "P50_UIN_DATE_OF_ISSUE", Kind: "ajax", Process: "CHECK_DOI"})
		case a.Type == NOR && !a.Liveness:
			// The liveness wait: neither step-1 name is drawn (I11). Since 2026-12-03 (9899) CDC
			// draws this one, which only opens page 85's instructions.
			p.Buttons = append(p.Buttons, button{Label: "Perform Liveness Verification", Request: "Proceed_Liveness"})
		default:
			p.Buttons = append(p.Buttons, button{Label: "Next", Request: "BIO_Next"})
		}
	case 2:
		if !a.EmailVerified {
			p.Buttons = append(p.Buttons, button{Label: "Send OTP", Request: "EMAIL_OTP"}, button{Label: "Verify Email", Request: "Proceed_Email_Verification"})
			if a.P50Email.Code != "" {
				p.Texts = append(p.Texts, "P50_EMAIL_OTP") // the code box, once a code was sent
			}
		}
	case 3:
		if !a.MobileVerified {
			p.DAs = append(p.DAs, da{Item: "P50_MOBILE_NUMBER", Kind: "submit"})
			p.Buttons = append(p.Buttons, button{Label: "Verify Mobile Number", Request: "Proceed_Mobile_Verification"})
			if a.BelongTo != "" && a.BelongTo != "Self" {
				p.Buttons = append(p.Buttons, button{Label: "Generate OTP", Request: "SMS_OTP"})
			}
			if a.P50SMS.Code != "" {
				p.Texts = append(p.Texts, "P50_SMS_OTP") // drawn beside Belongs To after Generate OTP (I12, 2026-11-18)
			}
		}
	case 4:
		if a.Type == NOR && !a.Liveness {
			p.NoItems = true // G14: 50.4 on Normal draws nothing until the liveness check
		} else if a.RaastFlag != "Y" {
			p.DAs = append(p.DAs, da{Item: "P50_IBAN", Kind: "ajax", Process: "GET_BANK_NAME"})
			p.Buttons = append(p.Buttons, button{Label: "Verify IBAN & Proceed Next", Request: "Proceed_RAAST_Verification"})
		}
	}
	if a.p50Done() {
		p.Buttons = append(p.Buttons, button{Label: "Proceed to Next Step", Request: "Proceed"})
	}
	p.Buttons = append(p.Buttons, s.typeButton(ss, a, back))
	return s.html(r, p), "ok"
}

func decodeB64(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		s = u
	}
	if b, err := b64dec(s); err == nil {
		return string(b)
	}
	return ""
}

func p50URL(a *Account, ss *session, step int, extra ...string) string {
	v := q("p50_uin", a.CNIC, "session", ss.ID)
	if step > 0 {
		v.Set("p50_current_step", fmt.Sprint(step))
	}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], b64(extra[i+1]))
	}
	return pageURL("profile-validation", v)
}

func (s *Server) postP50(sub *submission) (map[string]any, string) {
	a, ss, it := sub.acct, sub.ss, sub.Items
	if v, ok := it["P50_MOBILE_NUMBER"]; ok && v != "" && !a.MobileVerified {
		a.Items["P50_MOBILE_NUMBER"] = v
	}
	if v, ok := it["P50_EMAIL_ADDRESS"]; ok && v != "" && !a.EmailVerified {
		// CDC's change handler saves a typed email before it refuses (#462).
		a.Items["P50_EMAIL_ADDRESS"] = v
	}
	sc := a.Scenario
	switch sub.Request {
	case "":
		// The mobile number's own change handler (I4/I12): saved, page redrawn.
		a.MobileTyped = true
		return redirect(p50URL(a, ss, 3)), "mobile_typed"
	case "Save_as_Draft":
		return redirect(p50URL(a, ss, atoi(sub.r.Query["p50_current_step"]), "success_msg", "Saved As Draft")), "draft"
	case "Proceed_Biometric":
		date := strings.TrimSpace(it["P50_UIN_DATE_OF_ISSUE"])
		want := sc.IssueDate
		if want == "" {
			want = "01/01/2015"
		}
		if a.DateLocked {
			return redirect(p50URL(a, ss, 0, "success_msg", "CNIC Verified Successfully")), "already_verified"
		}
		if date == "" {
			return itemError("P50_UIN_DATE_OF_ISSUE", "Date of Issuance must have some value."), "no_date"
		}
		if date != want && !(s.AcceptAnyDate && sc.IssueDate == "" && realDate(date, s.now())) {
			return itemError("P50_UIN_DATE_OF_ISSUE", "Please provide correct CNIC issue date. Incorrect issue date."), "wrong_date"
		}
		a.IssueDate, a.DateLocked = date, true
		// I6: once step 1 passes CDC verifies the email and a SIM registered to the
		// CNIC by itself.
		a.EmailVerified = true
		a.MobileVerified = !sc.SIMNotOwn
		if a.Type == NOR && !a.Liveness {
			// I11: back to step 1, no sub-step named, no forward button.
			return redirect(p50URL(a, ss, 0, "success_msg", "CNIC Verified Successfully")), "liveness_wait"
		}
		a.Step1Done = true
		return redirect(p50URL(a, ss, 2, "success_msg", "CNIC Verified Successfully")), "step1_cleared"
	case "Proceed_Liveness":
		return redirect(pageURL("identity-verification", q("session", ss.ID))), "liveness_instructions"
	case "BIO_Next":
		if !a.DateLocked || (a.Type == NOR && !a.Liveness) {
			return errorsJSON("Please complete Biometric Verification through CDC Access App."), "liveness_pending"
		}
		a.Step1Done = true
		return redirect(p50URL(a, ss, 2)), "step1_cleared"
	case "EMAIL_OTP":
		if !a.Step1Done {
			return redirect(p50URL(a, ss, 1)), "step1_pending" // CDC takes it and sends nothing (2026-09-26)
		}
		a.P50Email.Sends++
		a.P50Email.Code = codeFor(sc.EmailCode, a.P50Email.Sends+1, "246810")
		a.P50Email.SentAt = s.now()
		return redirect(p50URL(a, ss, 2, "success_msg", "OTP has been sent to your provided Email Address Successfully")), "email_code_sent"
	case "Proceed_Email_Verification":
		ok, exp := s.codeOK(a.P50Email, it["P50_EMAIL_OTP"], sc.codeTTL())
		if !ok {
			if exp {
				return itemError("P50_EMAIL_OTP", "OTP has expired. Please generate a new OTP."), "email_code_expired"
			}
			return itemError("P50_EMAIL_OTP", "Invalid OTP. Please enter correct OTP."), "email_code_wrong"
		}
		a.EmailVerified = true
		return redirect(p50URL(a, ss, 3, "success_msg", "Email Address Verified Successfully")), "email_verified"
	case "Proceed_Mobile_Verification", "SMS_OTP":
		return s.p50Mobile(sub)
	case "Proceed_RAAST_Verification":
		iban := strings.ToUpper(strings.ReplaceAll(it["P50_IBAN"], " ", ""))
		if strings.TrimSpace(it["P50_BANK_NAME"]) == "" {
			return itemError("P50_BANK_NAME", "Bank name must be filled"), "no_bank" // I15
		}
		if len(iban) != 24 || !strings.HasPrefix(iban, "PK") || iban[2:4] == "00" {
			return itemError("P50_IBAN", "Please enter a valid IBAN and in the correct format"), "bad_iban"
		}
		a.IBAN, a.Bank, a.IBANPressed, a.RaastReads = iban, it["P50_BANK_NAME"], true, 0
		a.RaastFlag = "N"
		if sc.RaastAfter == 0 {
			a.RaastFlag = "Y"
		}
		// The page refreshes and shows CDC's verdict (owner, 2026-11-23).
		return redirect(p50URL(a, ss, 4)), "iban_" + a.RaastFlag
	case "Proceed":
		if !a.p50Done() {
			return errorsJSON("Please complete all verification steps."), "incomplete"
		}
		return redirect(pageURL("personal-info", q("p52_uin", a.CNIC, "p52_current_step", "1", "session", ss.ID))), "complete"
	}
	return errorsJSON("Invalid Request"), "refused"
}

// p50Mobile is 50.3 (I3, I4, I12; NOR:50.3's Belongs To scrutiny).
func (s *Server) p50Mobile(sub *submission) (map[string]any, string) {
	a, ss, it, sc := sub.acct, sub.ss, sub.Items, sub.acct.Scenario
	if !a.Step1Done {
		return redirect(p50URL(a, ss, 1)), "step1_pending"
	}
	if a.MobileVerified {
		return redirect(p50URL(a, ss, 4)), "already_verified"
	}
	owner := strings.TrimSpace(it["P50_BELONG_TO"])
	if owner == "" {
		return itemError("P50_BELONG_TO", "Mobile Number Belongs To must be selected"), "no_owner"
	}
	if owner != "Self" {
		if owner != "Business" && len(digits(it["P50_RELATIVE_CNIC"])) != 13 {
			return itemError("P50_RELATIVE_CNIC", "Relative CNIC must be of 13 digits"), "no_relative_cnic"
		}
		if strings.TrimSpace(it["P50_RELATIVE_NAME_COMPANY_NAME"]) == "" {
			return itemError("P50_RELATIVE_NAME_COMPANY_NAME", "Name must have some value."), "no_relative_name"
		}
		// Read live on 9899, 2026-12-03 (#498): CDC hides and clears the declaration for
		// Self and Business, and shows it for a family owner only.
		if owner != "Business" && it["P50_DECLARATION"] != "Y" {
			return itemError("P50_DECLARATION", "Declaration must be checked"), "no_declaration"
		}
	}
	a.BelongTo = owner
	if sub.Request == "SMS_OTP" {
		a.P50SMS.Sends++
		a.P50SMS.Code = codeFor(sc.SMSCode, a.P50SMS.Sends+1, "135790")
		a.P50SMS.SentAt = s.now()
		return redirect(p50URL(a, ss, 3, "success_msg", "OTP has been sent on your provided Mobile Number Successfully")), "sms_code_sent"
	}
	if code := strings.TrimSpace(it["P50_SMS_OTP"]); code != "" {
		ok, exp := s.codeOK(a.P50SMS, code, sc.codeTTL())
		if !ok {
			if exp {
				return itemError("P50_SMS_OTP", "OTP has expired. Please generate a new OTP."), "sms_code_expired"
			}
			return itemError("P50_SMS_OTP", "Invalid OTP. Please enter correct OTP."), "sms_code_wrong"
		}
		a.MobileVerified = true
		return redirect(p50URL(a, ss, 4, "success_msg", "Mobile Number Verified Successfully")), "mobile_verified"
	}
	if owner == "Self" {
		if sc.SIMNotOwn {
			return itemError("P50_MOBILE_NUMBER", "Provided Mobile Number is not registered with the CNIC"), "sim_not_own"
		}
		a.MobileVerified = true
		return redirect(p50URL(a, ss, 4, "success_msg", "Your Mobile Number has been verified successfully")), "mobile_verified_pmd"
	}
	// Another owner: CDC now draws Generate OTP (I12, read 2026-11-18).
	return redirect(p50URL(a, ss, 3)), "owner_saved"
}

// realDate: a DD/MM/YYYY date that exists and is not in the future (-accept-any-date).
func realDate(d string, now time.Time) bool {
	t, err := time.Parse("02/01/2006", d)
	return err == nil && !t.After(now)
}
