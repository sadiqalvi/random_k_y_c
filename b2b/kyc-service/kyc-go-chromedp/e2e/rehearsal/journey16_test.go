//go:build rehearsal

package rehearsal

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// ---- 16. A pyPSX fault on submit: held silently, replayed by the team --------------------
//
// The silent ops hold (owner, 2026-12-14, D1 to D9; internal/opshold, docs/OPS_HOLD.md). The
// 2026-12-09 case (#525, b4931fa1): CDC refused page 52.2 with "Mailing Address Province
// must be filled", a question pyPSX fills from the city and never asks the person. fake-cdc's
// switch no_province_answer makes the city's lookup answer nothing, so the submission meets
// exactly that refusal. Then:
//   - the job is held (WAITING_PYPSX), with the question named for the team;
//   - the partner reads a send in progress everywhere: the job, the application, the journey,
//     the canonical stage (submitting), no action-required or failure category for a webhook,
//     nothing in its error log; nothing more was sent to CDC (no declaration);
//   - the team's audit has the hold, and the parity gate stays at 0 unexplained;
//   - "the fix": the switch goes off; the team replays it on the internal route. The replay
//     reads CDC's home first (D9), then a continuation sends the whole application once:
//     the declaration and page 62 pressed once each, Submit_Update never (E5).
// The mailing city 0133 is this journey's alone: the worker keeps a city's province for the
// whole process (cgp.ProvinceCache), and another journey's lookup of it would hide the fault.
func TestJourney16OpsHold(t *testing.T) {
	s := newStack(t)
	if s.db == nil {
		t.Skip("REHEARSAL_DB not set")
	}
	start := time.Now()
	a := newApplicant(116, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate, "no_province_answer": true})
	app := s.createApp(t, a.CNIC, "ASN")
	s.toIdentity(t, a, app)
	s.iban(t, app, a)
	s.saveSections(t, app, map[string]string{
		"personal": `{"personal":{"salutation":"MR.","full_name":"TEST APPLICANT","father_husband_relationship":"FATHER",
			"father_husband_name":"TEST FATHER","date_of_birth":"1990-01-01","gender":"M","marital_status":"SINGLE"},
			"address":{"permanent_address":"F-79 Block B","permanent_city":"0332","mailing_differs":true,
			"mailing_address":"House 7 Street 9","mailing_city":"0133"}}`,
		"profession": professionSection("J08"), "zakat": `{"answers":{"Status":"6"}}`, "fatca": fatcaSection, "sdd": sddSection})
	s.saveDoc(t, app, "cnic_front", "front.png", "image/png", png(300<<10))
	s.saveDoc(t, app, "cnic_back", "back.png", "image/png", png(300<<10))
	s.saveDoc(t, app, "signature", "sign.png", "image/png", png(100<<10))
	s.saveDoc(t, app, "zakat_cz50", "cz50.pdf", "application/pdf", pdf(100<<10))

	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/submit", submitBody)
	if r.Code != 202 {
		t.Fatalf("submit: %d %.400s", r.Code, r.Body)
	}
	var sub job
	_ = json.Unmarshal(r.Body, &sub)

	// 1. Held, not failed: the question named for the team.
	var status, fault, field, page string
	for deadline := time.Now().Add(12 * time.Minute); ; {
		if err := s.db.QueryRow(`SELECT status, hold_fault, hold_field, hold_page FROM kyc_jobs WHERE id=$1`, sub.ID).Scan(&status, &fault, &field, &page); err != nil {
			t.Fatal(err)
		}
		if status == "WAITING_PYPSX" || status == "FAILED" || status == "COMPLETED" || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Second)
	}
	if status != "WAITING_PYPSX" || fault != "pypsx_filled_field" || field != "mailing_province" || page != "52" {
		t.Fatalf("submission %s: status %s fault %s field %s page %s, want held for mailing_province on 52", sub.ID, status, fault, field, page)
	}
	t.Logf("held after %s: fault %s, question %s, page %s", fmtDur(time.Since(start)), fault, field, page)

	// 2. What the partner reads: a send in progress, nothing of the fault.
	jr := s.call(t, "GET", "/v1/kyc/applications/"+app+"/jobs/"+sub.ID, nil)
	var held job
	_ = json.Unmarshal(jr.Body, &held)
	if jr.Code != 200 || held.Status != "CLAIMED" || held.Done || held.Error != "" {
		t.Fatalf("the held job as the partner reads it: %d %s", jr.Code, jr.Body)
	}
	ar := s.call(t, "GET", "/v1/kyc/applications/"+app, nil)
	for _, body := range [][]byte{jr.Body, ar.Body} {
		for _, leak := range []string{"WAITING_PYPSX", "held_for_ops", "pypsx_filled_field", "Province", "action_required", "pypsx_fault"} {
			if bytes.Contains(body, []byte(leak)) {
				t.Fatalf("the partner reads %q: %.600s", leak, body)
			}
		}
	}
	if er := s.call(t, "GET", "/v1/kyc/applications/"+app+"/errors", nil); er.Code != 200 || bytes.Contains(er.Body, []byte(sub.ID)) {
		t.Fatalf("the partner's error log: %d %.600s", er.Code, er.Body)
	}
	j, _, _ := s.canon(t, app)
	if j.Stage != kycstate.StageSubmitting {
		t.Fatalf("canonical stage %s, want submitting", j.Stage)
	}
	if cat, action := webhooks.Category(s.storeApp(t, app), j.Stage); cat != "" || action {
		t.Fatalf("a webhook would say %q action_required=%v", cat, action)
	}
	if u, w := s.parity(t, app, "held"); u != 0 {
		t.Errorf("held: %d unexplained (%s)", u, w)
	}
	st := s.fakeState(t, a.CNIC)
	if st.Account.App != nil || st.pressed("86", "Update") != 0 {
		t.Fatalf("something was sent to CDC after the refusal: %+v, 86 Update %d", st.Account.App, st.pressed("86", "Update"))
	}
	if !auditHas(t, s, sub.ID, "held", 2*time.Minute) {
		t.Fatal("the team's audit has no hold (kyc-worker's ops loop did not see it)")
	}

	// 3. The fix, then the team's replay: CDC's home read first, then one send.
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	rr := s.internal(t, "POST", "/v1/internal/kyc/ops/holds/"+sub.ID+"/replay",
		map[string]any{"by": "rehearsal", "why": "fake-cdc answers the province again (journey 16)", "same_build": true})
	if rr.Code != 202 {
		t.Fatalf("replay: %d %s", rr.Code, rr.Body)
	}
	var replay struct {
		CheckJobID string `json:"check_job_id"`
	}
	_ = json.Unmarshal(rr.Body, &replay)
	if !auditHas(t, s, sub.ID, "replay_continued", 3*time.Minute) {
		t.Fatal("the replay did not continue")
	}
	var checkStatus, checkResult string
	_ = s.db.QueryRow(`SELECT status, COALESCE(result,'') FROM kyc_jobs WHERE id=$1`, replay.CheckJobID).Scan(&checkStatus, &checkResult)
	if checkStatus != "COMPLETED" || !strings.Contains(checkResult, `"submitted":false`) {
		t.Fatalf("CDC's home was not read first: %s %s", checkStatus, checkResult)
	}
	// The partner polls the job it had: it leads to the continuation, which sends it.
	done := s.wait(t, app, sub.ID, 12*time.Minute)
	if !done.Succeeded {
		t.Fatalf("the replayed submission: %s %s %s", done.Status, done.Error, done.Result)
	}
	st = s.fakeState(t, a.CNIC)
	if st.Account.App == nil || st.Account.App.Status != "Approval Pending at Intermediary" {
		t.Fatalf("CDC holds no submitted application after the replay: %+v", st.Account.App)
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
	if j, _, _ := s.canon(t, app); j.Stage != kycstate.StageSubmitted && j.Stage != kycstate.StageUnderReview {
		t.Errorf("after the replay: stage %s", j.Stage)
	}
	if u, w := s.parity(t, app, "replayed"); u != 0 {
		t.Errorf("replayed: %d unexplained (%s)", u, w)
	}
	t.Logf("JOURNEY 16 PASS (%s)", fmtDur(time.Since(start)))
}

// internal calls kyc-api's internal routes (never public at nginx) with the rehearsal's token.
func (s *stack) internal(t *testing.T, method, path string, body any) resp {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, env("REHEARSAL_INTERNAL", "http://kyc-api:8088")+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", os.Getenv("REHEARSAL_INTERNAL_TOKEN"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, b}
}

// auditHas waits for an ops audit line of the job.
func auditHas(t *testing.T, s *stack, jobID, action string, wait time.Duration) bool {
	t.Helper()
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(time.Second) {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM kyc_ops_audit WHERE job_id=$1 AND action=$2`, jobID, action).Scan(&n); err == nil && n > 0 {
			return true
		}
	}
	return false
}
