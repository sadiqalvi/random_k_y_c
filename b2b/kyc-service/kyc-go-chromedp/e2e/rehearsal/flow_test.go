//go:build rehearsal

package rehearsal

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

const pw = "Rehearse#2026x"

// applicant is one journey's made-up person (CNICs start 99999: never a real
// series; the fake serves anything).
type applicant struct {
	CNIC, Email, Mobile, Type, IssueDate, IBAN string
}

func newApplicant(n int, accountType string) applicant {
	run := env("REHEARSAL_RUN", "000") // a fresh database per rehearsal; a loop on one database sets it
	return applicant{
		CNIC:  fmt.Sprintf("99999%03s%03d00", run, n%1000),
		Email: fmt.Sprintf("journey%d@example.test", n), Mobile: fmt.Sprintf("03000000%03d", n%1000),
		Type: accountType, IssueDate: "01/01/2015", IBAN: "PK36MEZN0000001123456702",
	}
}

// register runs pages 63, 65 and 66 through the API, reading the codes the
// fake "sent".
func (s *stack) register(t *testing.T, app string, a applicant) {
	t.Helper()
	mustOK(t, "63 identity", s.step(t, app, "/identity", map[string]string{"email": a.Email, "mobile": a.Mobile}, 3*time.Minute))
	mustOK(t, "65 password", s.step(t, app, "/password", map[string]string{"password": pw}, 3*time.Minute))
	st := s.fakeState(t, a.CNIC)
	if st.EmailCode == "" || st.SMSCode == "" {
		t.Fatalf("fake-cdc sent no codes for %s", a.CNIC[9:])
	}
	mustOK(t, "66 register", s.step(t, app, "/otp", map[string]string{"email_otp": st.EmailCode, "sms_otp": st.SMSCode}, 3*time.Minute))
}

// signIn links the password and waits for the sign-in job: its next.
func (s *stack) signIn(t *testing.T, app string) map[string]any {
	t.Helper()
	j := s.step(t, app, "/credentials/link", map[string]string{"password": pw}, 4*time.Minute)
	return mustOK(t, "sign in", j)
}

// Bodies: what a partner's form saves (docs/KYC_INTEGRATION_GUIDE.md §4.7).
func personalSection() string {
	return `{"personal":{"salutation":"MR.","full_name":"TEST APPLICANT","father_husband_relationship":"FATHER",
		"father_husband_name":"TEST FATHER","date_of_birth":"1990-01-01","gender":"M","marital_status":"SINGLE"},
		"address":{"permanent_address":"F-79 Block B","permanent_city":"0332"}}`
}

func professionSection(income string) string {
	return `{"answers":{"SourceOfIncome":"P014","GrossAnnualIncome":"` + income + `","ProfessionIndustry":"Others (Please specify)",
		"IndustryOther":"IT","EmployerOrBusinessName":"Acme","JobTitle":"Engineer","Department":"Tech",
		"EmployerAddress":"Shahrah-e-Faisal","EmployerCity":"0332","EmployerCountry":"PAK"}}`
}

const (
	fatcaSection = `{"answers":{"IsUSAPerson":false,"BornInUSA":false,"TaxResidenceCountry":"PAK","TIN":"4210100000011"}}`
	sddSection   = `{"answers":{"IsPEP":false,"AccountOpenRefused":false,"OffshoreTaxLinks":false,"DealsPreciousItems":false,"IsDualNational":false}}`
	submitBody   = `{"declaration_accepted":true,"consent_share_profile":true,"terms_accepted":true}`
)

func (s *stack) saveSections(t *testing.T, app string, sections map[string]string) {
	t.Helper()
	for name, body := range sections {
		r := s.call(t, "PUT", "/v1/kyc/applications/"+app+"/draft/"+name, body)
		if r.Code != 200 {
			t.Fatalf("save %s: %d %s", name, r.Code, r.Body)
		}
	}
}

// png and pdf are made-up files of an exact size, as CDC sniffs them (F6).
func png(size int) []byte {
	b := make([]byte, size)
	copy(b, "\x89PNG\r\n\x1a\n")
	for i := 8; i < size; i++ {
		b[i] = byte(i * 31)
	}
	return b
}

func pdf(size int) []byte {
	b := make([]byte, size)
	copy(b, "%PDF-1.4\n")
	for i := 9; i < size; i++ {
		b[i] = byte('a' + i%26)
	}
	return b
}

func (s *stack) saveDoc(t *testing.T, app, kind, name, ctype string, data []byte) int {
	t.Helper()
	body := map[string]string{"filename": name, "content_type": ctype, "file_base64": base64.StdEncoding.EncodeToString(data)}
	r := s.call(t, "PUT", "/v1/kyc/applications/"+app+"/draft/documents/"+kind, body)
	if r.Code != 200 {
		t.Fatalf("save document %s (%d KB): %d %.300s", kind, len(data)>>10, r.Code, r.Body)
	}
	return r.Code
}

// submit sends the draft and waits for the submission job.
func (s *stack) submit(t *testing.T, app string) job {
	t.Helper()
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/submit", submitBody)
	if r.Code != 202 {
		t.Fatalf("submit: %d %.600s", r.Code, r.Body)
	}
	var j job
	_ = json.Unmarshal(r.Body, &j)
	return s.wait(t, app, j.ID, 12*time.Minute)
}
