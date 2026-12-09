package steps

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// CDC's mobile step (50.3) as read live 2026-11-13 (cdc-walk -probe-mobile and
// -probe-change, CDC_PROTECTED I12): before the number is submitted, the number
// box and "Verify Mobile Number" only; after CDC's own change handler submits the
// page, "Generate OTP" (SMS_OTP) and the code box too. No P50_BELONG_TO for a SIM
// registered to the CNIC.
func page50Mobile(mobileVerified string, buttons ...string) string {
	s := `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">` +
		`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">` +
		`<input type="hidden" id="P50_PMD_VERIFIED" value="` + mobileVerified + `">` +
		`<input type="text" id="P50_MOBILE_NUMBER" value="03001112223">` +
		`<textarea id="P50_PMD_STATUS_NON_VER">Please generate and input SMS OTP (if required) to verify your mobile number. Click 'Verify Mobile Number' to proceed.</textarea>`
	for _, b := range buttons {
		s += `<button onclick="apex.submit({request:'` + b + `',validate:true});">` + b + `</button>`
	}
	return s
}

// requests is what went to CDC on the mobile step, a number submit as "number"
// (the warm window presses step 1's Next first; that is left out).
func requests(fs *fakeIDSession) []string {
	var out []string
	for _, s := range fs.submits {
		switch {
		case s.ChangeOnly:
			out = append(out, "number")
		case s.Request != "Proceed_Biometric" && s.Request != "BIO_Next":
			out = append(out, s.Request)
		}
	}
	return out
}

const smsSend = `{"password":"pw","sub_step":"sms_send","mobile":"03001112223","belongs_to":"Self"}`

func lastSubmit(fs *fakeIDSession, request string) cgp.SubmitSpec {
	for i := len(fs.submits) - 1; i >= 0; i-- {
		if fs.submits[i].Request == request && !fs.submits[i].ChangeOnly {
			return fs.submits[i]
		}
	}
	return cgp.SubmitSpec{}
}

// The owner's run, 2026-11-13: the number is submitted (CDC's own page submit),
// then "Generate OTP" is pressed with the number quiet and no change fired again.
func TestSMSSend_SubmitsTheNumberThenGeneratesTheCode(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "Proceed_Mobile_Verification"),
		numberAfter: page50Mobile("N", "SMS_OTP", "Proceed_Mobile_Verification")}
	got, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if r := requests(fs); len(r) != 2 || r[0] != "number" || r[1] != "SMS_OTP" {
		t.Fatalf("CDC got %v; want the number submitted, then Generate OTP", r)
	}
	for _, s := range fs.submits {
		if s.ChangeOnly && (len(s.FireChangeFor) != 1 || s.FireChangeFor[0] != "P50_MOBILE_NUMBER" || s.Request != "") {
			t.Fatalf("number submit: %+v", s)
		}
	}
	if send := lastSubmit(fs, "SMS_OTP"); len(send.FireChangeFor) != 0 || send.Items["P50_MOBILE_NUMBER"] != "03001112223" {
		t.Fatalf("Generate OTP must not change the number again: %+v", send)
	}
	if !strings.Contains(got.Result, "mobile OTP sent") {
		t.Fatalf("result: %s", got.Result)
	}
}

// CDC drew "Generate OTP" already (the number was submitted earlier): pressed at once.
func TestSMSSend_CodeButtonDrawn_SendsCode(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "SMS_OTP", "Proceed_Mobile_Verification")}
	if _, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend); err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if r := requests(fs); len(r) != 1 || r[0] != "SMS_OTP" {
		t.Fatalf("CDC got %v", r)
	}
}

// CDC verified the number on its own submit: no code, the screen moves on.
func TestSMSSend_CDCVerifiesOnTheNumberSubmit(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "Proceed_Mobile_Verification"), numberAfter: page50Mobile("Y")}
	got, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if r := requests(fs); len(r) != 1 || r[0] != "number" {
		t.Fatalf("CDC got %v", r)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(got.Result), &res)
	if res["mobile_verified"] != true || res["otp_required"] != false || res["next"] != "identity" {
		t.Fatalf("result: %s", got.Result)
	}
}

// After the number submit and "Verify Mobile Number" CDC neither verified it nor
// offers a code: CDC's words (digits masked) and, for a SIM not registered to the
// CNIC, what to do (choose who it belongs to). No code is asked for.
func TestSMSSend_NoCodeOfferedAfterTheNumber(t *testing.T) {
	st := newIDStore(t)
	refused := strings.Replace(page50Mobile("N", "Proceed_Mobile_Verification"), "Please generate", "Provided Mobile Number 0300 is not registered with the CNIC. Please generate", 1)
	fs := &fakeIDSession{page50: page50Mobile("N", "Proceed_Mobile_Verification"), numberAfter: refused, mobileAfter: refused}
	_, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err == nil || !strings.Contains(err.Error(), "CDC did not verify this mobile number") || strings.Contains(err.Error(), "0300 ") || !strings.Contains(err.Error(), "choose who it belongs to") {
		t.Fatalf("want CDC's words (digits masked) and the owner hint, got %v", err)
	}
	if r := requests(fs); len(r) != 2 || r[0] != "number" || r[1] != "Proceed_Mobile_Verification" {
		t.Fatalf("CDC got %v", r)
	}
}

// The owner on CDC's own page, 2026-11-18: after the number was typed again only
// "Verify Mobile Number" was drawn; pressing it made "Generate OTP" appear. The
// worker does the same: number, Verify (number quiet), then Generate OTP.
func TestSMSSend_VerifyThenGenerateWhenOnlyVerifyIsDrawn(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "Proceed_Mobile_Verification"),
		numberAfter: page50Mobile("N", "Proceed_Mobile_Verification"),
		mobileAfter: page50Mobile("N", "SMS_OTP", "Proceed_Mobile_Verification")}
	got, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if r := requests(fs); len(r) != 3 || r[0] != "number" || r[1] != "Proceed_Mobile_Verification" || r[2] != "SMS_OTP" {
		t.Fatalf("CDC got %v; want the number, Verify Mobile Number, then Generate OTP", r)
	}
	if press := lastSubmit(fs, "Proceed_Mobile_Verification"); len(press.FireChangeFor) != 0 || press.Items["P50_BELONG_TO"] != "Self" {
		t.Fatalf("Verify must carry the owner and not change the number again: %+v", press)
	}
	if !strings.Contains(got.Result, "mobile OTP sent") {
		t.Fatalf("result: %s", got.Result)
	}
}

// CDC refuses "Verify Mobile Number" for a SIM not registered to the CNIC: the
// person is told to choose who the SIM belongs to.
func TestSMSSend_NotRegisteredAsksForTheOwner(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "Proceed_Mobile_Verification"),
		numberAfter:     page50Mobile("N", "Proceed_Mobile_Verification"),
		mobileVerifyErr: cgp.NewValidationError("50", "Proceed_Mobile_Verification", []string{"Provided Mobile Number is not registered with the CNIC. Please provide registered Mobile Number"})}
	_, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err == nil || !strings.Contains(err.Error(), "not registered with the CNIC") || !strings.Contains(err.Error(), "choose who it belongs to") {
		t.Fatalf("want CDC's words and the owner hint, got %v", err)
	}
}

// A family member's or business number: the owner is set with its own change event
// (CDC records it with a server call on P50_BELONG_TO).
func TestSMSSend_OtherOwnerSetWithItsChange(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "SMS_OTP", "Proceed_Mobile_Verification")}
	payload := `{"password":"pw","sub_step":"sms_send","mobile":"03001112223","belongs_to":"Business"}`
	if _, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, payload); err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if send := lastSubmit(fs, "SMS_OTP"); len(send.FireChangeFor) != 1 || send.FireChangeFor[0] != "P50_BELONG_TO" || send.Items["P50_BELONG_TO"] != "Business" {
		t.Fatalf("owner: %+v", send)
	}
}

// The code verify types only what a person types: no change on the number (it would
// run CDC's handler again; 2026-09-25: extra codes voided the pending one), and the
// owner chosen in the Belongs To that CDC draws after "Generate OTP" (2026-11-18).
func TestSMSVerify_ChoosesTheOwnerOnly(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("N", "SMS_OTP", "Proceed_Mobile_Verification")}
	payload := `{"password":"pw","sub_step":"sms_verify","mobile":"03001112223","otp":"123456","belongs_to":"Self"}`
	_, _ = runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, payload)
	v := lastSubmit(fs, "Proceed_Mobile_Verification")
	if v.Request == "" || len(v.FireChangeFor) != 1 || v.FireChangeFor[0] != "P50_BELONG_TO" || v.Items["P50_BELONG_TO"] != "Self" || v.Items["P50_SMS_OTP"] != "123456" {
		t.Fatalf("verify: %+v", v)
	}
	for _, s := range fs.submits {
		if s.ChangeOnly {
			t.Fatal("the verify must not submit the number again")
		}
	}
}

// A number CDC already shows verified is not sent again (I10).
func TestSMSSend_AlreadyVerified_SendsNothing(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{page50: page50Mobile("Y")}
	got, err := runIdentityJob(t, st, &wizardProvider{sess: fs, instance: "INST"}, smsSend)
	if err != nil {
		t.Fatalf("sms_send: %v", err)
	}
	if len(requests(fs)) != 0 {
		t.Fatalf("CDC got %v", requests(fs))
	}
	if !strings.Contains(got.Result, "already verified") {
		t.Fatalf("result: %s", got.Result)
	}
}

func TestPageOffersRequest(t *testing.T) {
	vs := cgp.ParseIdentityState(page50Mobile("N", "Proceed_Mobile_Verification") + `<script>var note="SMS_OTP";</script>`)
	if vs.OffersSMSSend {
		t.Fatalf("a bare mention of SMS_OTP is not its button: %+v", vs)
	}
}

// Only CDC's own change submit (no request name) passes the session's filter.
func TestEmptyRequest(t *testing.T) {
	for body, want := range map[string]bool{
		"p_flow_id=101&p_request=&p_json=x":   true,
		"p_flow_id=101&p_request=":            true,
		"p_flow_id=101&p_json=x":              true,
		"p_flow_id=101&p_request=SMS_OTP&x=1": false,
		"p_request=Save_as_Draft":             false,
	} {
		if got := emptyRequest(body); got != want {
			t.Errorf("%q: %v, want %v", body, got, want)
		}
	}
}
