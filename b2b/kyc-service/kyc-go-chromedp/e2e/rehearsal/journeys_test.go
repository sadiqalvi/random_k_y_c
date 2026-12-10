//go:build rehearsal

package rehearsal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// ---- shared paths -------------------------------------------------------------

// toIdentityForm: registration, sign-in, account type, the date (and for a
// Sahulat account the IBAN): the state every form journey starts from.
func (s *stack) toIdentity(t *testing.T, a applicant, app string) map[string]any {
	t.Helper()
	s.register(t, app, a)
	next := s.signIn(t, app)
	t.Logf("sign-in next: %v", next["next"])
	r := mustOK(t, "account type", s.step(t, app, "/account-type", map[string]string{"account_type": a.Type}, 4*time.Minute))
	if r["next"] != "issue_date" {
		t.Fatalf("after the account type: next %v, want issue_date", r["next"])
	}
	return mustOK(t, "issue date", s.step(t, app, "/steps/identity", map[string]string{"sub_step": "issue_date", "issue_date": a.IssueDate}, 4*time.Minute))
}

func (s *stack) iban(t *testing.T, app string, a applicant) map[string]any {
	t.Helper()
	return mustOK(t, "iban", s.step(t, app, "/steps/identity", map[string]string{"sub_step": "iban_verify", "iban": a.IBAN}, 5*time.Minute))
}

// sahulatDraft: the whole Sahulat form, a 2.3 MB CNIC front and back through
// nginx, a signature and a 600 KB zakat CZ-50 (status 6, page 81).
func (s *stack) sahulatDraft(t *testing.T, app string) {
	t.Helper()
	s.saveSections(t, app, map[string]string{"personal": personalSection(), "profession": professionSection("J08"),
		"zakat": `{"answers":{"Status":"6"}}`, "fatca": fatcaSection, "sdd": sddSection})
	s.saveDoc(t, app, "cnic_front", "front.png", "image/png", png(2300<<10))
	s.saveDoc(t, app, "cnic_back", "back.png", "image/png", png(2300<<10))
	s.saveDoc(t, app, "signature", "sign.png", "image/png", png(200<<10))
	s.saveDoc(t, app, "zakat_cz50", "cz50.pdf", "application/pdf", pdf(600<<10))
}

// submitted checks the submission job, CDC's row, the declaration and the
// canonical state after it.
func (s *stack) submitted(t *testing.T, a applicant, app string, docs map[string]int) fakeState {
	t.Helper()
	res := mustOK(t, "submission", s.submit(t, app))
	st := s.fakeState(t, a.CNIC)
	if st.Account.App == nil || st.Account.App.Status != "Approval Pending at Intermediary" {
		t.Fatalf("CDC holds no submitted application: %+v", st.Account.App)
	}
	for pg, kb := range docs {
		if d := st.Account.Docs[pg]; d == nil || d.Size != kb<<10 {
			t.Fatalf("page %s on CDC: %+v, want %d KB", pg, d, kb)
		}
	}
	if n := st.pressed("86", "Update"); n != 1 {
		t.Fatalf("86 Update pressed %d times, want once", n)
	}
	if n := st.pressed("62", "Submit"); n != 1 {
		t.Fatalf("62 Submit pressed %d times, want once", n)
	}
	if st.pressed("62", "Submit_Update")+st.pressed("56", "Submit_Update") != 0 {
		t.Fatal("Submit_Update was pressed (E5)")
	}
	t.Logf("CDC row %s %s; result %v", st.Account.App.TranID, st.Account.App.Status, res["detail"])
	j, truth, _ := s.canon(t, app)
	if !truth.Submission.Declared {
		t.Errorf("cdc_truth: the declaration is not recorded as sent")
	}
	if j.Stage != kycstate.StageSubmitted && j.Stage != kycstate.StageUnderReview {
		t.Errorf("Evaluate after the submit: stage %s, want submitted or under_review", j.Stage)
	}
	for kind, p := range s.proofs(t, app) {
		if p.CDCSlotStatus != store.SlotListed {
			t.Errorf("kyc_document_proofs %s: %s, want listed", kind, p.CDCSlotStatus)
		}
	}
	return st
}

// ---- 1. Sahulat (ASN) happy path ------------------------------------------------

func TestJourney1Sahulat(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(101, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	s.register(t, app, a)
	// F10: where Register lands. The worker closes its window right after
	// Register; nothing reads the landing (CDC_PROTECTED E6).
	st := s.fakeState(t, a.CNIC)
	afterRegister := ""
	for i, e := range st.Events {
		if e.Page == "66" && e.Request == "Register" && i+1 < len(st.Events) {
			afterRegister = st.Events[i+1].Kind + " " + st.Events[i+1].Page
		}
	}
	t.Logf("FINDING F10: after Register the next request CDC sees is %q (the worker's window followed the redirect to home and was closed; the proof of Register is the later sign-in)", afterRegister)
	s.parity(t, app, "registered")
	next := s.signIn(t, app)
	r := mustOK(t, "account type", s.step(t, app, "/account-type", map[string]string{"account_type": "ASN"}, 4*time.Minute))
	t.Logf("sign-in next %v, account type next %v", next["next"], r["next"])
	st = s.fakeState(t, a.CNIC)
	if st.pressed("1", "Normal")+st.pressed("1", "Sahulat") != 1 || st.Account.Type != "ASN" {
		t.Fatalf("Create Profile once and the type ASN on CDC (I8): %+v", st.Account)
	}
	r = mustOK(t, "issue date", s.step(t, app, "/steps/identity", map[string]string{"sub_step": "issue_date", "issue_date": a.IssueDate}, 4*time.Minute))
	if r["next"] != "identity" {
		t.Fatalf("Sahulat after the date: next %v, want identity", r["next"])
	}
	s.iban(t, app, a)
	j, truth, _ := s.canon(t, app)
	if g := gate(j, "iban"); g.Status != kycstate.GateVerified {
		t.Errorf("Evaluate's IBAN gate: %+v (cdc_truth iban %+v)", g, truth.Page50)
	}
	if u, _ := s.parity(t, app, "identity done"); u != 0 {
		t.Errorf("identity done: %d unexplained differences", u)
	}
	s.sahulatDraft(t, app)
	s.submitted(t, a, app, map[string]int{"67": 2300, "69": 2300, "70": 200, "81": 600})
	if u, w := s.parity(t, app, "submitted"); u != 0 {
		t.Errorf("submitted: %d unexplained (%s)", u, w)
	}
	t.Logf("JOURNEY 1 PASS (%s)", fmtDur(time.Since(start)))
}

// ---- 2. Normal + liveness + 50.3 scrutiny ----------------------------------------

func TestJourney2Normal(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(102, "NOR")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate, "sim_not_own": true})
	app := s.createApp(t, a.CNIC, "NOR")
	r := s.toIdentity(t, a, app)
	// Step 1: the date is checked and locked, the liveness is not done: gated.
	if r["next"] != "biometric" || r["liveness_required"] != true {
		t.Fatalf("Normal after the date: %v", r)
	}
	st := s.fakeState(t, a.CNIC)
	if !st.Account.DateLocked || st.Account.Liveness || st.Account.Step1Done || st.Account.Type != "NOR" {
		t.Fatalf("CDC: date locked, liveness N, step 1 not done: %+v", st.Account)
	}
	j, _, _ := s.canon(t, app)
	if g := gate(j, "liveness"); !g.Required || g.Status == kycstate.GateVerified {
		t.Fatalf("Evaluate must hold the Normal account at the liveness gate: %+v (next %s)", g, j.Next)
	}
	s.parity(t, app, "liveness pending")
	r = mustOK(t, "proceed, liveness not done", s.step(t, app, "/biometric/check", map[string]any{}, 4*time.Minute))
	if r["cleared"] != false || r["next"] != "biometric" {
		t.Fatalf("liveness still N: %v", r)
	}
	if st := s.fakeState(t, a.CNIC); st.pressed("50", "BIO_Next") != 0 {
		t.Fatal("nothing may be pressed while the liveness is N (I11)")
	}
	s.fakePost(t, "/_admin/tick", map[string]any{"cnic": a.CNIC, "liveness": true})
	r = mustOK(t, "proceed, liveness done", s.step(t, app, "/biometric/check", map[string]any{}, 4*time.Minute))
	if r["cleared"] != true {
		t.Fatalf("liveness Y: %v", r)
	}
	// NOR:50.3: the SIM is not the applicant's: Belongs To Business, then the code.
	r1 := s.step(t, app, "/steps/identity", map[string]any{"sub_step": "sms_send", "mobile": a.Mobile, "belongs_to": "Business",
		"relative_name": "ACME TRADERS", "declaration_accepted": true}, 5*time.Minute)
	t.Logf("sms_send: %s %s %s", r1.Status, r1.Error, truncate(string(r1.Result), 300))
	st = s.fakeState(t, a.CNIC)
	if st.P50SMS == "" {
		t.Fatalf("no SMS code was sent on 50.3: %v", st.outcome("50", ""))
	}
	mustOK(t, "sms_verify", s.step(t, app, "/steps/identity", map[string]any{"sub_step": "sms_verify", "mobile": a.Mobile, "otp": st.P50SMS,
		"belongs_to": "Business", "relative_name": "ACME TRADERS", "declaration_accepted": true}, 5*time.Minute))
	if st = s.fakeState(t, a.CNIC); !st.Account.MobileVerified || st.Account.BelongTo != "Business" {
		t.Fatalf("CDC: mobile verified with owner Business: %+v", st.Account)
	}
	s.iban(t, app, a)
	s.saveSections(t, app, map[string]string{"personal": personalSection(), "profession": professionSection("J03"),
		"zakat": `{"answers":{"Status":"6"}}`, "fatca": fatcaSection, "sdd": sddSection})
	s.saveDoc(t, app, "cnic_front", "front.png", "image/png", png(900<<10))
	s.saveDoc(t, app, "cnic_back", "back.png", "image/png", png(900<<10))
	s.saveDoc(t, app, "signature", "sign.png", "image/png", png(150<<10))
	s.saveDoc(t, app, "profession_income_proof", "salary.png", "image/png", png(400<<10))
	s.saveDoc(t, app, "business_pmd_letter", "pmd.png", "image/png", png(300<<10))
	s.saveDoc(t, app, "zakat_cz50", "cz50.pdf", "application/pdf", pdf(550<<10))
	st = s.submitted(t, a, app, map[string]int{"67": 900, "69": 900, "70": 150, "73": 400, "75": 300, "81": 550})
	if inc := st.outcome("54", "Next_profession"); len(inc) == 0 || strings.Contains(strings.Join(inc, ","), "income_code_wrong_type") {
		t.Fatalf("54.1 must take the Normal income code J03: %v", inc)
	}
	s.parity(t, app, "submitted")
	t.Logf("JOURNEY 2 PASS (%s)", fmtDur(time.Since(start)))
}

// ---- 3. IBAN answered later (P50_RAAST_CHECK N then Y) and the image-only answer --

func TestJourney3AsyncIBAN(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(103, "ASN")
	// N on the press and the next read, Y on the read after (#458).
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate, "raast_after": 2})
	app := s.createApp(t, a.CNIC, "ASN")
	s.toIdentity(t, a, app)
	r := s.iban(t, app, a)
	t.Logf("iban with RAAST N: %v", r)
	if r["iban_verified"] == true {
		t.Fatalf("CDC still says N: the IBAN must not read verified (#453): %v", r)
	}
	j, truth, _ := s.canon(t, app)
	g := gate(j, "iban")
	if g.Status == kycstate.GateVerified || g.BlocksSubmit {
		t.Fatalf("D4: an unverified IBAN warns and never blocks the submit: %+v (truth %+v)", g, truth.Page50)
	}
	if u, w := s.parity(t, app, "iban pending"); u != 0 {
		t.Errorf("iban pending: %d unexplained (%s)", u, w)
	}
	s.sahulatDraft(t, app)
	s.submitted(t, a, app, map[string]int{"67": 2300, "69": 2300, "81": 600})
	st := s.fakeState(t, a.CNIC)
	if st.Account.RaastFlag != "Y" {
		t.Fatalf("the submission's 50.4 read should have seen CDC flip to Y: %s", st.Account.RaastFlag)
	}
	_, truth, row := s.canon(t, app)
	j, _, _ = s.canon(t, app)
	if g := gate(j, "iban"); g.Status != kycstate.GateVerified {
		t.Fatalf("after CDC's later Y, cdc_truth must say verified: gate %+v truth %+v (state_version %d)", g, truth.Page50, row.StateVersion)
	}
	s.parity(t, app, "iban verified later")

	// The image-only answer (no P50_RAAST_CHECK drawn): a second applicant.
	b := newApplicant(113, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": b.CNIC, "issue_date": b.IssueDate, "iban_image_only": true})
	app2 := s.createApp(t, b.CNIC, "ASN")
	s.toIdentity(t, b, app2)
	r = s.iban(t, app2, b)
	if r["ok"] != true || strings.Contains(strings.ToLower(str(r, "detail")), "not verified") {
		t.Fatalf("the image and words alone say verified: %v", r)
	}
	j, _, _ = s.canon(t, app2)
	if g := gate(j, "iban"); g.Status != kycstate.GateVerified {
		t.Fatalf("Evaluate on the image-only answer: %+v", g)
	}
	t.Logf("JOURNEY 3 PASS (%s)", fmtDur(time.Since(start)))
}

// ---- 4. An existing CDC account, a password reset, wrong and expired codes --------

func TestJourney4ExistingAccountAndCodes(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(104, "ASN")
	s.fakePost(t, "/_admin/seed", map[string]any{"cnic": a.CNIC, "email": a.Email, "mobile": a.Mobile, "password": "OldPass#2025x", "type": "ASN", "verified": true})
	app := s.createApp(t, a.CNIC, "ASN")
	j := s.step(t, app, "/identity", map[string]string{"email": a.Email, "mobile": a.Mobile}, 3*time.Minute)
	if j.Succeeded || !strings.Contains(j.Error+string(j.Result), "already registered") {
		t.Fatalf("page 63 on an existing CNIC must refuse registration: %s %s %s", j.Status, j.Error, j.Result)
	}
	s.parity(t, app, "existing account found")
	// No password on our side: CDC's forgot password (94), a wrong code first.
	mustOK(t, "generate otp (94)", s.step(t, app, "/forgot-password", map[string]any{}, 3*time.Minute))
	st := s.fakeState(t, a.CNIC)
	bad := s.step(t, app, "/forgot-password/reset", map[string]string{"email_otp": "000000", "sms_otp": st.SMSCode, "new_password": pw, "confirm_password": pw}, 3*time.Minute)
	if bad.Succeeded || !strings.Contains(bad.Error+string(bad.Result), "OTP is incorrect") {
		t.Fatalf("a wrong reset code: %s %s %s", bad.Status, bad.Error, bad.Result)
	}
	r := mustOK(t, "reset (94)", s.step(t, app, "/forgot-password/reset", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode, "new_password": pw, "confirm_password": pw}, 4*time.Minute))
	if r["next"] != "sign_in" {
		t.Fatalf("after the reset: %v", r)
	}
	next := s.signIn(t, app)
	t.Logf("sign-in after the reset: next %v", next["next"])
	if next["next"] != "form" && next["next"] != "identity" {
		t.Fatalf("an existing verified profile goes on to the form: %v", next)
	}
	jj, truth, _ := s.canon(t, app)
	t.Logf("Evaluate for the existing account: stage %s next %s profile %s", jj.Stage, jj.Next, truth.ProfileStatus)
	if u, w := s.parity(t, app, "existing account signed in"); u > 0 {
		// The API routed on its own record (identity done, no CDC login) while the worker
		// has not read page 50 for this application: the sign-in signal split of F14.
		t.Logf("FINDING F14 (sign-in signal split, a Gate 6 blocker): %s", w)
	}

	// Wrong and expired registration codes keep the draft and the files (a new person).
	b := newApplicant(114, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": b.CNIC, "issue_date": b.IssueDate})
	app2 := s.createApp(t, b.CNIC, "ASN")
	s.saveSections(t, app2, map[string]string{"personal": personalSection()})
	s.saveDoc(t, app2, "cnic_front", "front.png", "image/png", png(1200<<10))
	before := s.call(t, "GET", "/v1/kyc/applications/"+app2+"/draft", nil)
	mustOK(t, "63", s.step(t, app2, "/identity", map[string]string{"email": b.Email, "mobile": b.Mobile}, 3*time.Minute))
	mustOK(t, "65", s.step(t, app2, "/password", map[string]string{"password": pw}, 3*time.Minute))
	st = s.fakeState(t, b.CNIC)
	w := s.step(t, app2, "/otp", map[string]string{"email_otp": st.EmailCode, "sms_otp": "999999"}, 3*time.Minute)
	if w.Succeeded || !strings.Contains(w.Error+string(w.Result), "SMS OTP") {
		t.Fatalf("a wrong SMS code: %s %s %s", w.Status, w.Error, w.Result)
	}
	s.fakePost(t, "/_admin/tick", map[string]any{"cnic": b.CNIC, "expire_codes": true})
	e := s.step(t, app2, "/otp", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode}, 3*time.Minute)
	if e.Succeeded || !strings.Contains(strings.ToLower(e.Error+string(e.Result)), "expired") {
		t.Fatalf("expired codes: %s %s %s", e.Status, e.Error, e.Result)
	}
	mustOK(t, "resend", s.step(t, app2, "/otp/resend", map[string]any{}, 3*time.Minute))
	st = s.fakeState(t, b.CNIC)
	mustOK(t, "66 with the new codes", s.step(t, app2, "/otp", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode}, 3*time.Minute))
	after := s.call(t, "GET", "/v1/kyc/applications/"+app2+"/draft", nil)
	if !strings.Contains(string(after.Body), `"personal"`) || !strings.Contains(string(after.Body), `"cnic_front"`) || len(after.Body) < len(before.Body)/2 {
		t.Fatalf("the draft or the file was lost across wrong codes: before %s after %s", truncate(string(before.Body), 200), truncate(string(after.Body), 200))
	}
	if p := s.proofs(t, app2)["cnic_front"]; p.Size != 1200<<10 || p.Version != 1 {
		t.Fatalf("kyc_document_proofs cnic_front: %+v", p)
	}
	t.Logf("JOURNEY 4 PASS (%s)", fmtDur(time.Since(start)))
}

// ---- 5. Abandoned mid-form, the stack restarted, the bytes purged after 7 days ------

// Part one: a partial form and a file. scripts/rehearse.sh then restarts kyc-api and
// kyc-worker and runs TestJourney5Resume.
func TestJourney5Abandon(t *testing.T) {
	s := newStack(t)
	a := newApplicant(105, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	s.toIdentity(t, a, app)
	s.iban(t, app, a)
	s.saveSections(t, app, map[string]string{"personal": personalSection()})
	s.saveDoc(t, app, "cnic_front", "front.png", "image/png", png(2300<<10))
	j, _, _ := s.canon(t, app)
	if j.Stage != kycstate.StageForm || j.CanSubmit {
		t.Fatalf("abandoned mid-form: stage %s can_submit %v", j.Stage, j.CanSubmit)
	}
	t.Logf("JOURNEY 5 abandoned at stage %s next %s (restart follows)", j.Stage, j.Next)
}

func TestJourney5Resume(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(105, "ASN")
	app := s.appByCNIC(t, a.CNIC)
	d := s.call(t, "GET", "/v1/kyc/applications/"+app+"/draft", nil)
	if d.Code != 200 || !strings.Contains(string(d.Body), `"cnic_front"`) || !strings.Contains(string(d.Body), `"personal"`) {
		t.Fatalf("#441: after the restart the draft and its file must be there: %d %s", d.Code, truncate(string(d.Body), 300))
	}
	p := s.proofs(t, app)["cnic_front"]
	if p.Size != 2300<<10 || p.SHA256 == "" {
		t.Fatalf("the proof after the restart: %+v", p)
	}
	s.saveSections(t, app, map[string]string{"profession": professionSection("J08"), "zakat": `{"answers":{"Status":"6"}}`, "fatca": fatcaSection, "sdd": sddSection})
	s.saveDoc(t, app, "cnic_back", "back.png", "image/png", png(2300<<10))
	s.saveDoc(t, app, "signature", "sign.png", "image/png", png(200<<10))
	s.saveDoc(t, app, "zakat_cz50", "cz50.pdf", "application/pdf", pdf(600<<10))
	st := s.submitted(t, a, app, map[string]int{"67": 2300, "69": 2300, "81": 600})
	if st.Account.Docs["67"].SHA256 != p.SHA256 {
		t.Fatalf("CDC holds another file than the one saved before the restart")
	}
	// Seven days on: the bytes go (the worker's sweeper, E15/G2d); the proof stays.
	if _, err := s.db.Exec(`UPDATE kyc_draft_documents SET expires_at = now() - interval '1 minute' WHERE application_id=$1`, app); err != nil {
		t.Fatal(err)
	}
	n, err := s.canonStore(t).PurgeExpiredDocuments(context.Background())
	if err != nil || n == 0 {
		t.Fatalf("purge: %d %v", n, err)
	}
	p = s.proofs(t, app)["cnic_front"]
	if p.BytesPurgedAt == nil || p.CDCSlotStatus != store.SlotListed {
		t.Fatalf("after the purge the proof keeps what CDC holds: %+v", p)
	}
	j, _, _ := s.canon(t, app)
	if dr := doc(j, "cnic_front"); !dr.AtCDC || dr.Reupload {
		t.Fatalf("E15: a CDC-listed file whose bytes are gone is still recognised: %+v", dr)
	}
	if u, w := s.parity(t, app, "after purge"); u != 0 {
		t.Errorf("after purge: %d unexplained (%s)", u, w)
	}
	t.Logf("JOURNEY 5 PASS (%s, resume part)", fmtDur(time.Since(start)))
}

// ---- 6. ASN <-> NOR before CDC and on page 113 after registration (#312) -------------

func TestJourney6TypeSwitch(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	// Before anything reaches CDC: the account-type job on a new application.
	p := newApplicant(116, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": p.CNIC, "issue_date": p.IssueDate})
	pre := s.createApp(t, p.CNIC, "ASN")
	// F16 fixed at Gate 5 (owner, 2026-11-27; ERRATA §4c): ASN <-> NOR before CDC is
	// pyPSX's own record only, as often as the person likes, and registration then
	// goes through. Until Gate 5 this asserted the bug (page 63 refused for good).
	for _, want := range []string{"NOR", "ASN", "NOR"} {
		sw := mustOK(t, "pre-CDC switch to "+want, s.step(t, pre, "/account-type", map[string]string{"account_type": want}, 3*time.Minute))
		if sw["next"] != "register" {
			t.Fatalf("pre-CDC switch to %s: next %v, want register", want, sw["next"])
		}
		if st := s.fakeState(t, p.CNIC); st.Account != nil && (st.Account.Registered || st.Account.TypeSwitch != 0) {
			t.Fatalf("a switch before registration touched CDC: %+v", st.Account)
		}
		if a := s.storeApp(t, pre); a.AccountType != want || a.CDCAccountExists() {
			t.Fatalf("after the pre-CDC switch to %s: type %q, cdc account %v (page %q)", want, a.AccountType, a.CDCAccountExists(), a.CurrentPage)
		}
	}
	s.register(t, pre, p) // 63, 65, 66: must all go through now
	s.signIn(t, pre)
	r := mustOK(t, "account type after registration", s.step(t, pre, "/account-type", map[string]string{"account_type": "NOR"}, 4*time.Minute))
	if st := s.fakeState(t, p.CNIC); !st.Account.Registered || st.Account.Type != "NOR" {
		t.Fatalf("after the pre-CDC switches and Register, CDC must hold a NOR profile: %+v", st.Account)
	}
	if r["next"] != "issue_date" {
		t.Fatalf("after the account type on CDC: next %v, want issue_date", r["next"])
	}
	if j, _, _, ok := s.canonOK(t, pre); ok && !j.Drawer.BiometricRequired {
		t.Fatalf("a NOR profile must carry the biometric drawer: %+v", j.Drawer)
	}
	t.Logf("F16 FIXED: ASN->NOR->ASN->NOR before CDC, then 63/65/66 and a NOR profile on CDC")
	s.parity(t, pre, "registered after pre-CDC switches")

	// After registration: a fresh application, Sahulat on CDC, step 1 done.
	a := newApplicant(106, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	s.toIdentity(t, a, app)
	st := s.fakeState(t, a.CNIC)
	t.Logf("CDC type after sign-in: %s (113 Saves %d)", st.Account.Type, st.Account.TypeSwitch)
	want := map[string]string{"ASN": "NOR", "NOR": "ASN"}[st.Account.Type]
	// After registration and step 1: the API's account-type job is once only, and
	// CDC's page has no 113 link any more (#312 as modelled).
	post := s.step(t, app, "/account-type", map[string]string{"account_type": want}, 3*time.Minute)
	t.Logf("FINDING #312 post-registration switch to %s: %s %s %s", want, post.Status, post.Error, truncate(string(post.Result), 200))
	if post.Succeeded && s.fakeState(t, a.CNIC).Account.Type == want {
		t.Logf("FINDING #312: CDC took the switch")
	}
	st = s.fakeState(t, a.CNIC)
	gets113 := 0
	for _, e := range st.Events {
		if e.Kind == "get" && e.Page == "113" {
			gets113++
		}
	}
	t.Logf("FINDING #312: page 113 opened %d time(s) in total; type on CDC %s", gets113, st.Account.Type)
	// The person upgrades on CDC's own page: NOR's liveness gate must come at once.
	if st.Account.Type == "ASN" {
		s.fakePost(t, "/_admin/tick", map[string]any{"cnic": a.CNIC, "set_type": "NOR"})
		rs := s.step(t, app, "/steps/identity", map[string]string{"sub_step": "read_state"}, 4*time.Minute)
		t.Logf("read_state after CDC shows NOR: %s %s %s", rs.Status, rs.Error, truncate(string(rs.Result), 300))
		j, truth, _ := s.canon(t, app)
		t.Logf("Evaluate after the upgrade: type %s stage %s next %s switch %+v liveness %+v", j.AccountType, j.Stage, j.Next, j.TypeSwitch, gate(j, "liveness"))
		if truth.AccountType != "NOR" {
			t.Fatalf("cdc_truth must carry CDC's new type NOR: %q", truth.AccountType)
		}
		if g := gate(j, "liveness"); !g.Required || g.Status == kycstate.GateVerified {
			t.Fatalf("NOR's liveness gate must apply at once after the upgrade: %+v", g)
		}
	}
	s.parity(t, app, "after the switch")
	t.Logf("JOURNEY 6 PASS (%s)", fmtDur(time.Since(start)))
}

// ---- 7. Returned for correction (TBR) -----------------------------------------------

func TestJourney7TBR(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(107, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	s.toIdentity(t, a, app)
	s.iban(t, app, a)
	s.sahulatDraft(t, app)
	s.submitted(t, a, app, map[string]int{"67": 2300, "69": 2300, "81": 600})
	remarks := "CNIC Back image is blurry. Please upload a clear copy."
	s.fakePost(t, "/_admin/tick", map[string]any{"cnic": a.CNIC, "return": remarks})
	// The status scan (every few seconds in the rehearsal, weekdays only) reads home.
	how := "status scan"
	deadline := time.Now().Add(90 * time.Second)
	var j kycstate.Journey
	var truth kycstate.CDCTruth
	for {
		j, truth, _ = s.canon(t, app)
		if truth.ProfileStatus == kycstate.ProfileTBR || len(truth.Submission.Remarks) > 0 || j.Stage == kycstate.StageNeedsCorrection {
			break
		}
		if time.Now().After(deadline) {
			if how == "resume" {
				t.Fatalf("no CDC read recorded the return: stage %s truth %+v", j.Stage, truth.Submission)
			}
			how, deadline = "resume", time.Now().Add(3*time.Minute)
			s.step(t, app, "/resume", map[string]any{}, 3*time.Minute)
		}
		time.Sleep(2 * time.Second)
	}
	t.Logf("the return reached cdc_truth by the %s", how)
	if j.Stage != kycstate.StageNeedsCorrection || j.Next != "corrections" {
		t.Fatalf("Evaluate on a TBR: stage %s next %s, want needs_correction / corrections", j.Stage, j.Next)
	}
	found := false
	for _, rm := range j.Remarks {
		if strings.Contains(rm.Note, "blurry") {
			found = true
			t.Logf("remark on step %s: %s", rm.Step, rm.Note)
		}
	}
	if !found {
		t.Fatalf("CDC's remarks must reach Evaluate: %+v", j.Remarks)
	}
	// Corrections are sent from pyPSX since 2026-12-09 (owner, known-issues #531).
	if act, ok := action(j, "submit_corrections"); !ok || !act.Enabled {
		t.Fatalf("submit_corrections must be offered while CDC asks for corrections: %+v", act)
	}
	st := s.fakeState(t, a.CNIC)
	if !st.Account.App.Discrepant || st.Account.App.Status != "Approval Pending at Intermediary" {
		t.Fatalf("CDC's correction shape (read live on 7009 and b4931fa1): %+v", st.Account.App)
	}
	if u, w := s.parity(t, app, "returned for correction"); u != 0 {
		t.Errorf("returned for correction: %d unexplained (%s)", u, w)
	}
	// The person sends the corrections: the pages and documents again, then the hub's
	// "Submit Update" opens the declaration, and its Update sends them.
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/submit", `{"mode":"resolve","declaration_accepted":true,"consent_share_profile":true,"terms_accepted":true}`)
	if r.Code != 202 {
		t.Fatalf("corrections: %d %.600s", r.Code, r.Body)
	}
	var jb job
	_ = json.Unmarshal(r.Body, &jb)
	res := mustOK(t, "corrections", s.wait(t, app, jb.ID, 12*time.Minute))
	st = s.fakeState(t, a.CNIC)
	if st.Account.App.Discrepant || st.Account.App.Resubmits != 1 {
		t.Fatalf("CDC holds no corrected profile: %+v (result %v)", st.Account.App, res["detail"])
	}
	// As read live on b4931fa1 (2026-12-10, #533): CDC still lists the note after the Update.
	// pyPSX must read it as history, not as a correction asked again.
	if !st.Account.App.NoteKept {
		t.Fatalf("fake-cdc no longer keeps the note after the Update (M6): %+v", st.Account.App)
	}
	if n := st.pressed("86", "Update"); n != 2 {
		t.Fatalf("86 Update pressed %d times, want twice (the submission and the corrections)", n)
	}
	if st.pressed("62", "Submit_Update")+st.pressed("56", "Submit_Update") != 0 {
		t.Fatal("page 62's Submit_Update was pressed (E5: the hub's Submit Update opens the declaration instead)")
	}
	// pyPSX reads it back: nothing left to correct.
	deadline = time.Now().Add(90 * time.Second)
	for {
		j, _, _ = s.canon(t, app)
		if j.Stage == kycstate.StageSubmitted || j.Stage == kycstate.StageUnderReview {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the corrections: stage %s, want submitted or under_review", j.Stage)
		}
		time.Sleep(2 * time.Second)
	}
	if act, ok := action(j, "submit_corrections"); !ok || act.Enabled {
		t.Fatalf("submit_corrections still offered after CDC took the corrections: %+v", act)
	}
	if u, w := s.parity(t, app, "corrections sent"); u != 0 {
		t.Errorf("corrections sent: %d unexplained (%s)", u, w)
	}
	t.Logf("JOURNEY 7 PASS (%s): %v", fmtDur(time.Since(start)), res["detail"])
}
