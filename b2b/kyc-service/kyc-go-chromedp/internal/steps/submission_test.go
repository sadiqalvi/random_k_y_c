package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// fakeCDC is the portal as the runner sees it: home (links, application rows) and
// the investor-documents hub (document rows + dialog URLs), changing as documents
// are uploaded, the declaration goes through and the broker is tagged.
type fakeCDC struct {
	*fakeIDSession
	mu        sync.Mutex
	required  []string // page ids CDC lists as required
	uploaded  map[string]bool
	submitted bool
	tagged    bool
	calls     []string
	payloads  map[string]map[string]any
}

func newFakeCDC(required ...string) *fakeCDC {
	return &fakeCDC{fakeIDSession: &fakeIDSession{pages: map[string]string{}}, required: required,
		uploaded: map[string]bool{}, payloads: map[string]map[string]any{}}
}

var fakeSlug = map[string]string{"67": "upload-cnic-front", "69": "upload-cnic-back", "70": "upload-spec-signature-card",
	"73": "upload-profession", "75": "upload-business-pmd"}

func (f *fakeCDC) Get(_ context.Context, url string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.page50 != "" && strings.Contains(url, cgp.IdentityPage) {
		return f.page50, nil
	}
	if strings.Contains(url, "investor-documents") {
		var b strings.Builder
		b.WriteString(`<html><table>`)
		for _, id := range f.required {
			status := "Not Uploaded"
			if f.uploaded[id] {
				status = "Uploaded"
			}
			fmt.Fprintf(&b, `<tr><td headers="DOCUMENT">Doc %s *</td><td headers="MANDATORY">Required</td><td headers="STATUS">%s</td>`+
				`<td headers="UPLOAD_DOC"><a href="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/%s?p%s_operation=U&session=1')">Upload</a></td></tr>`,
				id, status, fakeSlug[id], id)
		}
		b.WriteString(`</table><a href="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/info?p86_uin=1&session=1')">Submit</a></html>`)
		return b.String(), nil
	}
	html := `<html><a href="/cdc/cgp/r/centralized-gateway-portal/review?p90_uin=1&session=1">Review</a>`
	if f.submitted {
		status := "Approval Pending"
		if f.tagged {
			status = "Approval Pending at Intermediary"
		}
		html += `<table><tr><td headers="TRAN_ID">2026-4242</td><td headers="STATUS">` + status + `</td></tr></table>`
	}
	return html + `</html>`, nil
}

func (f *fakeCDC) Upload(_ context.Context, url string, spec cgp.UploadSpec) (cgp.SubmitResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, slug := range fakeSlug {
		if strings.Contains(url, slug) {
			f.uploaded[id] = true
		}
	}
	f.calls = append(f.calls, "upload")
	return cgp.SubmitResult{OK: true}, nil
}

// stub is a page handler that records its call and payload.
func (f *fakeCDC) stub(section string, then func() error) worker.Handler {
	return func(_ context.Context, job store.Job) error {
		var body map[string]any
		_ = json.Unmarshal(job.Payload, &body)
		f.mu.Lock()
		f.calls = append(f.calls, section)
		f.payloads[section] = body
		f.mu.Unlock()
		if then != nil {
			return then()
		}
		return nil
	}
}

func (f *fakeCDC) handlers() SubmissionHandlers {
	return SubmissionHandlers{
		Personal: f.stub("personal", nil), Profession: f.stub("profession", nil), Nominee: f.stub("nominee", nil),
		Zakat: f.stub("zakat", nil), Fatca: f.stub("fatca", nil), Sdd: f.stub("sdd", nil),
		Review: f.stub("review", nil),
		Declaration: f.stub("declaration", func() error {
			f.mu.Lock()
			f.submitted = true
			f.mu.Unlock()
			return nil
		}),
		BrokerTag: f.stub("broker_tag", func() error {
			f.mu.Lock()
			f.tagged = true
			f.mu.Unlock()
			return nil
		}),
	}
}

func (f *fakeCDC) callOrder() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

// completeDraft saves a full Normal-account draft: a salaried job (P014), zakat
// deductible, no US links, and the four documents Predict asks for.
func completeDraft(t *testing.T, st store.Store) {
	t.Helper()
	ctx := context.Background()
	if err := st.SetAccountType(ctx, "t1", "app1", "NOR"); err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{
		"personal": `{"personal":{"salutation":"MR.","full_name":"TEST APPLICANT","father_husband_relationship":"FATHER",
			"father_husband_name":"TEST FATHER","date_of_birth":"2000-01-01","gender":"M","marital_status":"SINGLE"},
			"address":{"permanent_address":"F-79 Block B","permanent_city":"0332"}}`,
		"profession": `{"answers":{"SourceOfIncome":"P014","GrossAnnualIncome":"J03","ProfessionIndustry":"Others (Please specify)",
			"IndustryOther":"IT","EmployerOrBusinessName":"Acme","JobTitle":"Engineer","Department":"Tech",
			"EmployerAddress":"Shahrah-e-Faisal","EmployerCity":"0332","EmployerCountry":"PAK"}}`,
		"zakat": `{"answers":{"Status":"5"}}`,
		"fatca": `{"answers":{"IsUSAPerson":false,"BornInUSA":false,"TaxResidenceCountry":"PAK","TIN":"4210100000011"}}`,
		"sdd":   `{"answers":{"IsPEP":false,"AccountOpenRefused":false,"OffshoreTaxLinks":false,"DealsPreciousItems":false,"IsDualNational":false}}`,
	}
	for name, raw := range sections {
		if err := st.SaveDraftSection(ctx, "t1", "app1", name, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"cnic_front", "cnic_back", "signature", "profession_income_proof"} {
		if err := st.SaveDraftDocument(ctx, "t1", "app1", store.DraftDocument{Kind: kind, Filename: kind + ".jpg",
			ContentType: "image/jpeg", Data: []byte("jpeg")}); err != nil {
			t.Fatal(err)
		}
	}
}

const submitBody = `{"password":"pw","declaration_accepted":true,"consent_share_profile":true,"terms_accepted":true}`

func runSubmission(t *testing.T, st store.Store, cdc *fakeCDC) (store.Job, error) {
	t.Helper()
	j, err := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	if err != nil {
		t.Fatal(err)
	}
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}
	err = Submission(prov, st, cdc.handlers())(context.Background(), j)
	got, _ := st.GetJob(context.Background(), "t1", "app1", j.ID)
	return got, err
}

func TestSubmission_SendsWholeApplicationInOrder(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")

	job, err := runSubmission(t, st, cdc)
	if err != nil {
		t.Fatalf("submission failed: %v (result %s)", err, job.Result)
	}
	want := "personal,profession,nominee,zakat,fatca,sdd,upload,upload,upload,upload,review,declaration,broker_tag"
	if got := cdc.callOrder(); got != want {
		t.Fatalf("pages driven:\n got %s\nwant %s", got, want)
	}
	for section, body := range cdc.payloads {
		if body["password"] != "pw" {
			t.Fatalf("%s did not get the password", section)
		}
	}
	if cdc.payloads["nominee"]["answers"] != nil {
		t.Fatalf("no nominee saved must submit as opted out, got %v", cdc.payloads["nominee"])
	}
	if cdc.payloads["personal"]["sub_step"] != "all" {
		t.Fatal("personal must save both sub-steps")
	}
	if p, _ := cdc.payloads["personal"]["personal"].(map[string]any); p["account_type"] != "NOR" {
		t.Fatalf("personal must carry the account type, got %v", p)
	}
	d := cdc.payloads["declaration"]
	if !strings.Contains(fmt.Sprint(d["dialog_url"]), "info?p86") || d["applicant_name"] != "TEST APPLICANT" || d["declaration_accepted"] != true {
		t.Fatalf("declaration payload: %v", d)
	}
	if !strings.Contains(fmt.Sprint(cdc.payloads["review"]["dialog_url"]), "review?p90") {
		t.Fatalf("review payload: %v", cdc.payloads["review"])
	}
	if a, _ := cdc.payloads["broker_tag"]["answers"].(map[string]any); a["consent_share_profile"] != true || a["terms_accepted"] != true {
		t.Fatalf("broker tag consent: %v", cdc.payloads["broker_tag"])
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != string(ledger.Submitted) {
		t.Fatalf("application status %s, want SUBMITTED", app.Status)
	}
	var res map[string]any
	_ = json.Unmarshal([]byte(job.Result), &res)
	if res["ok"] != true || res["reference_id"] != "2026-4242" {
		t.Fatalf("job result: %s", job.Result)
	}
}

// A retry after the declaration went through must never submit again: step 1 sees
// the application on CDC and only finishes the broker tag.
func TestSubmission_RetryAfterDeclarationDoesNotSubmitTwice(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")
	cdc.submitted = true // an earlier attempt got through page 86, then broke

	if _, err := runSubmission(t, st, cdc); err != nil {
		t.Fatal(err)
	}
	if got := cdc.callOrder(); got != "broker_tag" {
		t.Fatalf("after a submitted declaration only the broker tag may run, got %s", got)
	}
}

// CDC refusing a value is the applicant's to fix: the job stops for good, names
// the section, and nothing after it runs.
func TestSubmission_CDCRefusalIsActionRequired(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")
	h := cdc.handlers()
	h.Profession = cdc.stub("profession", func() error { return worker.Terminal("cgp validation 54/Next_profession: Job Title must be filled") })
	j, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}

	err := Submission(prov, st, h)(context.Background(), j)
	if !worker.IsTerminal(err) || !strings.Contains(err.Error(), "action required in profession") {
		t.Fatalf("want terminal action-required, got %v", err)
	}
	if got := cdc.callOrder(); got != "personal,profession" {
		t.Fatalf("nothing may run after the refusal, got %s", got)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", j.ID)
	if !strings.Contains(got.Result, `"action_required":true`) || !strings.Contains(got.Result, "Job Title must be filled") {
		t.Fatalf("result must carry the problem: %s", got.Result)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.CurrentPage != "submission:action_required:profession" || app.Status == string(ledger.Submitted) {
		t.Fatalf("app: page=%s status=%s", app.CurrentPage, app.Status)
	}
}

// A document CDC requires that we do not have stops before the declaration.
func TestSubmission_DocumentCDCRequiresIsActionRequired(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73", "75") // + business mobile letter

	_, err := runSubmission(t, st, cdc)
	if !worker.IsTerminal(err) || !strings.Contains(err.Error(), "CDC requires Doc 75") {
		t.Fatalf("want action required for the missing document, got %v", err)
	}
	if strings.Contains(cdc.callOrder(), "declaration") {
		t.Fatal("the declaration must not run with a required document missing")
	}
}

func TestCheckDraft_ListsEverythingMissing(t *testing.T) {
	st := newIDStore(t)
	_ = st.SetAccountType(context.Background(), "t1", "app1", "NOR")
	probs, err := CheckDraft(context.Background(), st, "t1", "app1", submissionPayload{})
	if err != nil {
		t.Fatal(err)
	}
	var sections []string
	for _, p := range probs {
		sections = append(sections, p.Section)
	}
	for _, want := range []string{"personal", "profession", "zakat", "fatca", "sdd", "declaration"} {
		if !strings.Contains(strings.Join(sections, ","), want) {
			t.Fatalf("missing %s in %v", want, sections)
		}
	}

	// A housewife (P006) needs a fund provider + the undertaking, no employer.
	completeDraft(t, st)
	_ = st.SaveDraftSection(context.Background(), "t1", "app1", "profession",
		json.RawMessage(`{"answers":{"SourceOfIncome":"P006","GrossAnnualIncome":"J01"}}`))
	probs, _ = CheckDraft(context.Background(), st, "t1", "app1", submissionPayload{DeclarationAccepted: true})
	got := fmt.Sprint(probs)
	if !strings.Contains(got, "fund_provider") || !strings.Contains(got, "undertaking_accepted") || strings.Contains(got, "job_title") {
		t.Fatalf("housewife problems: %v", probs)
	}

	completeDraft(t, st)
	if probs, _ := CheckDraft(context.Background(), st, "t1", "app1", submissionPayload{DeclarationAccepted: true}); len(probs) != 0 {
		t.Fatalf("complete draft reported problems: %v", probs)
	}
}

// missedConfirmCDC uploads the file but reports the commit as never seen, as the
// live browser did on 2026-10-30 for the CNIC front and the signature.
type missedConfirmCDC struct{ *fakeCDC }

func (f missedConfirmCDC) Upload(ctx context.Context, url string, spec cgp.UploadSpec) (cgp.SubmitResult, error) {
	_, _ = f.fakeCDC.Upload(ctx, url, spec)
	return cgp.SubmitResult{}, fmt.Errorf("the upload commit for %q on page 70 never fired", spec.Filename)
}

// A missed upload confirmation is not a failure when CDC lists the document.
func TestSubmission_MissedUploadConfirmationCheckedOnCDC(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")
	j, err := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := missedConfirmCDC{cdc}
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{wrapped}, instance: "1"}
	if err := Submission(prov, st, cdc.handlers())(context.Background(), j); err != nil {
		t.Fatalf("a document CDC lists as uploaded failed the job: %v", err)
	}
	if !strings.Contains(cdc.callOrder(), "declaration") {
		t.Fatalf("calls = %s", cdc.callOrder())
	}
}

// newOrderCDC is CDC since 2026-10-30: no declaration on the hub; "Submit Asset
// Class" opens page 62, and its "Submit Profile" submits with the broker.
type newOrderCDC struct{ *fakeCDC }

func (f newOrderCDC) Get(ctx context.Context, url string) (string, error) {
	html, err := f.fakeCDC.Get(ctx, url)
	return strings.Replace(html, `<a href="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/info?p86_uin=1&session=1')">Submit</a>`, "", 1), err
}
func (f newOrderCDC) Submit(ctx context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case spec.PageID == "56" && spec.ClickLabel == cgp.HubForwardLabel:
		f.calls = append(f.calls, "submit_asset_class")
		return cgp.SubmitResult{OK: true, Redirect: "https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class?session=1"}, nil
	case spec.PageID == "62" && spec.Request == "Submit":
		f.calls = append(f.calls, "submit_profile")
		body := map[string]any{}
		for k, v := range spec.Items {
			body[k] = v
		}
		f.payloads["submit_profile"] = body
		// As read live 2026-10-30: Submit Profile opens the declaration; the
		// declaration's own Submit is what submits (and carries the broker).
		f.tagged = true
		return cgp.SubmitResult{OK: true, Redirect: `javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/info?session=1&dialogCs=x',{title:"Declaration"})`}, nil
	}
	f.submits = append(f.submits, spec)
	return cgp.SubmitResult{OK: true}, nil
}
func (f newOrderCDC) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	opts := []cgp.PageSchemaOption{{Code: "", Label: "- Select -"}, {Code: "1", Label: "A"}, {Code: "2", Label: "B"}, {Code: "3", Label: "C"}}
	age := []cgp.PageSchemaOption{{Code: "5", Label: "18-30"}, {Code: "4", Label: "31-40"}, {Code: "1", Label: "Above 60"}}
	// As read live 2026-10-30 from the hub: the category is P62_INTERMEDIARY_CATEGORY_STP.
	category := []cgp.PageSchemaOption{{Code: "CS", Label: "Both Conventional & Shariah Compliant"}, {Code: "S", Label: "Only Shariah Compliant"}}
	return []cgp.PageSchemaItem{
		{ID: "P62_INTERMEDIARY_CATEGORY_STP", Kind: "radio", Visible: true, Required: true, Options: category},
		{ID: "P62_AGE_BRACKET", Kind: "select", Visible: true, Required: true, Options: age},
		{ID: "P62_RISK_APPETITE", Kind: "select", Visible: true, Required: true, Options: opts},
	}, nil
}

func TestSubmission_CDCNewOrderSubmitsProfileWithBroker(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
		t.Fatal(err)
	}
	completeDraft(t, st)
	_ = st.SaveDraftSection(ctx, "t1", "app1", "personal", json.RawMessage(`{"details":{"full_name":"A","father_husband_name":"B","date_of_birth":"01/01/2000","gender":"F"},"address":{"permanent_address":"H 1","permanent_city":"0133","mailing_differs":false}}`))
	cdc := newOrderCDC{newFakeCDC("67", "69", "70", "73")}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}
	if err := Submission(prov, st, cdc.handlers())(ctx, j); err != nil {
		got, _ := st.GetJob(ctx, "t1", "app1", j.ID)
		t.Fatalf("new order: %v (%s)", err, got.Result)
	}
	order := cdc.callOrder()
	if !strings.Contains(order, "submit_asset_class,submit_profile,declaration") || strings.Contains(order, "broker_tag") {
		t.Fatalf("calls = %s", order)
	}
	sent := cdc.payloads["submit_profile"]
	if sent["P62_INTERMEDIARY_NAME"] != "00208" || sent["P62_ASSET_CLASS"] != "SM" || sent["P62_AGE_BRACKET"] == "" || sent["P62_RISK_APPETITE"] != "2" || sent["P62_CONSENT"] != "Y" {
		t.Fatalf("page 62 items: %v", sent)
	}
	if _, old := sent["P62_INTERMEDIARY_CATEGORY"]; old || sent["P62_INTERMEDIARY_CATEGORY_STP"] != "CS" {
		t.Fatalf("category not sent under the hub page's name: %v", sent)
	}
	if dialog, _ := cdc.payloads["declaration"]["dialog_url"].(string); !strings.Contains(dialog, "centralized-gateway-portal/info") {
		t.Fatalf("declaration not opened from CDC's answer: %v", cdc.payloads["declaration"])
	}
	app, _ := st.GetApplication(ctx, "t1", "app1")
	if app.Status != string(ledger.Submitted) {
		t.Fatalf("status = %s", app.Status)
	}

	// A broker-held test identity is saved but not submitted in the new order.
	t.Setenv("KYC_HOLD_BROKER_CNICS", "4210100000011")
	st2 := store.NewMemory()
	_, _ = st2.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"})
	completeDraft(t, st2)
	cdc2 := newOrderCDC{newFakeCDC("67", "69", "70", "73")}
	j2, _ := st2.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	if err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc2}, instance: "1"}, st2, cdc2.handlers())(ctx, j2); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cdc2.callOrder(), "submit_asset_class") || strings.Contains(cdc2.callOrder(), "submit_profile") {
		t.Fatalf("held identity pressed: %s", cdc2.callOrder())
	}
	if got, _ := st2.GetJob(ctx, "t1", "app1", j2.ID); !strings.Contains(got.Result, `"held":true`) {
		t.Fatalf("held result = %s", got.Result)
	}
}

// Page 62's intermediary category, by the page CDC opened (2026-10-30).
func TestCategoryItem(t *testing.T) {
	both := cgp.PageSchemaOption{Code: "B", Label: "Both  Conventional & Shariah Compliant"}
	for _, c := range []struct {
		name       string
		items      []cgp.PageSchemaItem
		item, code string
		ok         bool
	}{
		{"not in the read", nil, cgp.CategoryItemApproved, "CS", true},
		{"approved page", []cgp.PageSchemaItem{{ID: "P62_INTERMEDIARY_CATEGORY", Options: []cgp.PageSchemaOption{{Code: "CS"}, {Code: "S"}}}}, cgp.CategoryItemApproved, "CS", true},
		{"hub page, other code", []cgp.PageSchemaItem{{ID: "P62_INTERMEDIARY_CATEGORY_STP", Options: []cgp.PageSchemaOption{{Code: ""}, both}}}, cgp.CategoryItemHub, "B", true},
		{"hub page, no list", []cgp.PageSchemaItem{{ID: "P62_INTERMEDIARY_CATEGORY_STP"}}, cgp.CategoryItemHub, "CS", true},
		{"hub page, no such choice", []cgp.PageSchemaItem{{ID: "P62_INTERMEDIARY_CATEGORY_STP", Options: []cgp.PageSchemaOption{{Code: "S", Label: "Only Shariah Compliant"}}}}, cgp.CategoryItemHub, "CS", false},
	} {
		item, code, ok := categoryItem(c.items)
		if item != c.item || ok != c.ok || ok && code != c.code {
			t.Errorf("%s: %s %s %v", c.name, item, code, ok)
		}
	}
}

// noDeclarationCDC: Submit Profile answers without opening the declaration.
type noDeclarationCDC struct{ newOrderCDC }

func (f noDeclarationCDC) Submit(ctx context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	res, err := f.newOrderCDC.Submit(ctx, spec)
	if spec.PageID == "62" {
		res.Redirect = ""
	}
	return res, err
}

// "Submit Profile" alone is never taken as the submit (2026-10-30 live: pyPSX
// marked SUBMITTED while CDC's home showed a saved draft).
func TestSubmission_NewOrderNotSubmittedWithoutDeclaration(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	_, _ = st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"})
	completeDraft(t, st)
	_ = st.SaveDraftSection(ctx, "t1", "app1", "personal", json.RawMessage(`{"details":{"full_name":"A","father_husband_name":"B","date_of_birth":"01/01/2000","gender":"F"},"address":{"permanent_address":"H 1","permanent_city":"0133","mailing_differs":false}}`))
	cdc := noDeclarationCDC{newOrderCDC{newFakeCDC("67", "69", "70", "73")}}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	if err == nil || !worker.IsTerminal(err) {
		t.Fatalf("err = %v", err)
	}
	if app, _ := st.GetApplication(ctx, "t1", "app1"); app.Status == string(ledger.Submitted) {
		t.Fatal("marked SUBMITTED without CDC's declaration")
	}
}
