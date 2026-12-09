//go:build rehearsal

package rehearsal

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// canonicalAPI is the additive D11 block of the partner's /journey (overhaul 4.3):
// what a partner app, Elements and the hosted page render. It fails when absent.
func (s *stack) canonicalAPI(t *testing.T, app string) kycstate.Journey {
	t.Helper()
	r := s.call(t, "GET", "/v1/kyc/applications/"+app+"/journey", nil)
	if r.Code != 200 {
		t.Fatalf("journey: %d %s", r.Code, r.Body)
	}
	var out struct {
		Canonical *kycstate.Journey `json:"canonical"`
	}
	_ = json.Unmarshal(r.Body, &out)
	if out.Canonical == nil {
		t.Fatalf("no canonical block on /journey: %.300s", r.Body)
	}
	return *out.Canonical
}

func switchAction(j kycstate.Journey) kycstate.Action {
	a, _ := action(j, "switch_account_type")
	return a
}

// ---- 8. Form-first, the drawer, and ASN -> NOR before CDC (Gate 5) ----------------

// TestJourney8FormFirstDrawer: the form is filled before CDC is touched; the type
// is upgraded ASN -> NOR before CDC; the drawer (the canonical descriptor on the
// partner API) follows each step: registration, Normal's biometric drawer and
// mobile questions at once, Confirm unlocked when CDC checks the date, the switch
// closed once CDC holds the type, liveness verified; the typed answers survive
// registration, sign-in, page 50 and CDC's form read (the non-overwriting merge);
// and every parity comparison on the way has unexplained=0 (F14).
func TestJourney8FormFirstDrawer(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(108, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate, "sim_not_own": true})
	app := s.createApp(t, a.CNIC, "ASN")
	parityZero := func(at string) {
		t.Helper()
		if u, w := s.parity(t, app, at); u != 0 {
			t.Errorf("parity at %s: %d unexplained (%s)", at, u, w)
		}
	}

	// Form-first: nothing has reached CDC, the form is open and the answers save.
	j := s.canonicalAPI(t, app)
	if j.Stage != kycstate.StageRegistration || !j.FormOpen || !j.Drawer.Visible || j.Drawer.Step == "" {
		t.Fatalf("before CDC: stage %s form_open %v drawer %+v", j.Stage, j.FormOpen, j.Drawer)
	}
	if sw := switchAction(j); !sw.Enabled || sw.Current != "ASN" {
		t.Fatalf("before CDC the switch is offered: %+v", sw)
	}
	typed := `{"personal":{"salutation":"MR.","full_name":"MY TYPED NAME","father_husband_relationship":"FATHER",
		"father_husband_name":"MY TYPED FATHER","date_of_birth":"1990-01-01","gender":"M","marital_status":"SINGLE"},
		"address":{"permanent_address":"F-79 Block B","permanent_city":"0332"}}`
	s.saveSections(t, app, map[string]string{"personal": typed, "profession": professionSection("J03")})

	// ASN -> NOR before CDC (F16 fixed): Normal's scrutiny comes into the drawer at once.
	if r := mustOK(t, "pre-CDC upgrade to NOR", s.step(t, app, "/account-type", map[string]string{"account_type": "NOR"}, 3*time.Minute)); r["next"] != "register" {
		t.Fatalf("pre-CDC upgrade: next %v", r["next"])
	}
	j = s.canonicalAPI(t, app)
	d := j.Drawer
	if !d.BiometricRequired || d.BiometricHelp == nil || d.BiometricHelp.CanConfirmNow || !d.MobileScrutinyForm || len(d.MobileFields) != 4 || switchAction(j).Current != "NOR" {
		t.Fatalf("after the upgrade: drawer %+v switch %+v", d, switchAction(j))
	}
	// The partner's answer names each NOR:50.3 question by the map's key, with the server's
	// words, and without CDC's item or page (PR 2, api.partnerView; it read f.Step "50.3").
	var keys []string
	for _, f := range d.MobileFields {
		if f.Label == "" || f.Key == "" || f.Item != "" || f.Step != "" {
			t.Fatalf("NOR:50.3 question as a partner reads it: %+v", f)
		}
		keys = append(keys, f.Key)
	}
	if strings.Join(keys, ",") != "belong_to,relative_cnic,relative_name_company_name,declaration" {
		t.Fatalf("NOR:50.3 questions: %v", keys)
	}
	t.Logf("drawer after ASN->NOR before CDC: mode %s step %s biometric %s mobile fields %d", d.Mode, d.Step, d.BiometricGate, len(d.MobileFields))

	// Registration and sign-in; the type goes to CDC once (NOR); the date is checked.
	s.register(t, app, a)
	s.signIn(t, app)
	mustOK(t, "account type on CDC", s.step(t, app, "/account-type", map[string]string{"account_type": "NOR"}, 4*time.Minute))
	r := mustOK(t, "issue date", s.step(t, app, "/steps/identity", map[string]string{"sub_step": "issue_date", "issue_date": a.IssueDate}, 4*time.Minute))
	if r["next"] != "biometric" {
		t.Fatalf("Normal after the date: %v", r)
	}
	j = s.canonicalAPI(t, app)
	d = j.Drawer
	if d.BiometricHelp == nil || !d.BiometricHelp.CanConfirmNow || d.Step != "biometric" || d.BiometricGate == kycstate.GateVerified {
		t.Fatalf("the date locked: Confirm must unlock: %+v", d)
	}
	if sw := switchAction(j); sw.Enabled || sw.Reason == "" {
		t.Fatalf("CDC holds the type: the switch is closed with the server's reason: %+v", sw)
	}
	if !j.FormOpen {
		t.Fatal("form-first: the form stays open while the liveness check waits")
	}
	parityZero("liveness pending")

	// The person completes the liveness check in CDC Access, then Confirm.
	s.fakePost(t, "/_admin/tick", map[string]any{"cnic": a.CNIC, "liveness": true})
	if r := mustOK(t, "confirm biometric", s.step(t, app, "/biometric/check", map[string]any{}, 4*time.Minute)); r["cleared"] != true {
		t.Fatalf("liveness Y: %v", r)
	}
	j = s.canonicalAPI(t, app)
	if g := gate(j, "liveness"); g.Status != kycstate.GateVerified || j.Drawer.BiometricHelp != nil {
		t.Fatalf("after Confirm: liveness %+v drawer %+v", g, j.Drawer)
	}
	parityZero("liveness verified")

	// CDC's form read (NADRA's values on 52.1) never writes over what was typed.
	if rr := s.call(t, "POST", "/v1/kyc/applications/"+app+"/schema", map[string]string{"sub_step": "nadra"}); rr.Code == 202 {
		var pj job
		_ = json.Unmarshal(rr.Body, &pj)
		if pj.ID != "" {
			pj = s.wait(t, app, pj.ID, 4*time.Minute)
		}
		t.Logf("CDC form read: %s %s (the typed answers are checked either way)", pj.Status, truncate(pj.Error, 160))
	} else {
		t.Logf("CDC form read not started: %d %s", rr.Code, truncate(string(rr.Body), 160))
	}
	var nadra string
	_ = s.db.QueryRow(`SELECT coalesce(portal_facts->'nadra'->>'personal','') FROM kyc_applications WHERE id=$1`, app).Scan(&nadra)
	t.Logf("NADRA prefill stored: %v", nadra != "")
	dr := s.call(t, "GET", "/v1/kyc/applications/"+app+"/draft", nil)
	if !strings.Contains(string(dr.Body), "MY TYPED NAME") || !strings.Contains(string(dr.Body), "MY TYPED FATHER") {
		t.Fatalf("the typed answers did not survive registration, sign-in, page 50 and the form read: %.400s", dr.Body)
	}
	parityZero("form read")
	t.Logf("JOURNEY 8 PASS (%s)", fmtDur(time.Since(start)))
}

// TestJourney4bExistingAccountDrawer (Gate 6 refinement 2): a returning person whose
// CDC account was verified before signs in; page 50 reads complete without the IBAN
// flag. The descriptor keeps the IBAN pending (D4) but shows them no drawer, no
// error, nothing blocking: they go to the form.
func TestJourney4bExistingAccountDrawer(t *testing.T) {
	s := newStack(t)
	start := time.Now()
	a := newApplicant(124, "ASN")
	s.fakePost(t, "/_admin/seed", map[string]any{"cnic": a.CNIC, "email": a.Email, "mobile": a.Mobile, "password": pw, "type": "ASN", "verified": true})
	app := s.createApp(t, a.CNIC, "ASN")
	if j := s.step(t, app, "/identity", map[string]string{"email": a.Email, "mobile": a.Mobile}, 3*time.Minute); j.Succeeded {
		t.Fatalf("page 63 must refuse an existing CNIC: %s", j.Result)
	}
	// pyPSX holds no password for an account it did not register: CDC's forgot
	// password (94), as journey 4, then the sign-in.
	mustOK(t, "generate otp (94)", s.step(t, app, "/forgot-password", map[string]any{}, 3*time.Minute))
	st := s.fakeState(t, a.CNIC)
	mustOK(t, "reset (94)", s.step(t, app, "/forgot-password/reset", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode, "new_password": pw, "confirm_password": pw}, 4*time.Minute))
	s.signIn(t, app)
	j := s.canonicalAPI(t, app)
	if j.Stage != kycstate.StageForm || j.Drawer.Visible || len(j.Drawer.ActionableErrors) != 0 {
		t.Fatalf("a verified returning account: stage %s drawer %+v", j.Stage, j.Drawer)
	}
	if g := gate(j, "iban"); g.Status == kycstate.GateVerified || g.BlocksSubmit {
		t.Fatalf("the IBAN stays pending (D4) and never blocks: %+v", g)
	}
	if u, w := s.parity(t, app, "returning verified account"); u != 0 {
		t.Errorf("parity: %d unexplained (%s)", u, w)
	}
	t.Logf("JOURNEY 4b PASS (%s)", fmtDur(time.Since(start)))
}
