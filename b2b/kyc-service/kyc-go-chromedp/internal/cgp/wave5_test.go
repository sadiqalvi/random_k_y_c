package cgp

import (
	"context"
	"strings"
	"testing"
)

func TestDraftRequest_EveryKYCPage(t *testing.T) {
	// flow/drafts + test_drafts.test_every_kyc_page_has_its_captured_draft_process
	cases := []struct {
		page, step, want string
	}{
		{"50", "", "Save_as_Draft"},
		{"52", "1", "Save_as_Draft_Personal"},
		{"52", "2", "Save_as_Draft_Contact"},
		{"54", "1", "Save_as_Draft_profession"},
		{"54", "3", "Save_as_Draft_nominee"},
		{"54", "4", "Save_as_Draft_zakat"},
		{"55", "1", "Save_as_Draft_fatca"},
		{"55", "2", "Save_as_Draft_sdd"},
		{"62", "", "Draft"},
	}
	if len(DraftRequests) != 9 {
		t.Fatalf("len(DraftRequests)=%d want 9", len(DraftRequests))
	}
	for _, tc := range cases {
		got, err := DraftRequest(tc.page, tc.step)
		if err != nil || got != tc.want {
			t.Errorf("DraftRequest(%q,%q)=%q,%v want %q", tc.page, tc.step, got, err, tc.want)
		}
	}
}

func TestDraftRequest_UnknownRefuses(t *testing.T) {
	if _, err := DraftRequest("99", ""); err == nil {
		t.Fatal("expected error for unknown page")
	}
	if _, err := DraftRequest("54", "2"); err == nil {
		t.Fatal("expected error for wrong sub-step")
	}
}

type draftSess struct {
	last SubmitSpec
	err  error
}

func (d *draftSess) Get(context.Context, string) (string, error) { return "", nil }
func (d *draftSess) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	d.last = s
	if d.err != nil {
		return SubmitResult{}, d.err
	}
	return SubmitResult{OK: true, Redirect: "/x"}, nil
}
func (d *draftSess) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (d *draftSess) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (d *draftSess) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (d *draftSess) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (d *draftSess) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestSaveDraft_SkipsValidateAndBlanks(t *testing.T) {
	// test_a_draft_save_never_forces_validation + test_a_draft_never_blanks_an_unanswered_field
	s := &draftSess{}
	_, err := SaveDraft(context.Background(), s, "https://cgp.example/x", "54", "1", map[string]string{
		"P54_ACCOUNT_TYPE":            "ASN",
		"P54_SOURCE_EARNING_INCOME":   "",
		"P54_GROSS_ANNUAL_INCOME":     "   ",
		"P54_NAME_OF_EMPLOYER_BUSINESS": "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.last.Request != "Save_as_Draft_profession" {
		t.Errorf("request=%q", s.last.Request)
	}
	if !s.last.SkipValidate {
		t.Error("SkipValidate must be true")
	}
	if len(s.last.Items) != 1 || s.last.Items["P54_ACCOUNT_TYPE"] != "ASN" {
		t.Errorf("items=%v", s.last.Items)
	}
}

func TestBrokerTagItems_BrokerInIntermediaryName(t *testing.T) {
	items, err := BrokerTagItems(BrokerTagAnswers{
		AssetClass: "SM", IntermediaryCategory: "CS",
		BrokerCode: "00208", ConsentShareProfile: true, TermsAccepted: true,
		IntermediaryDocsAccepted: true, AcceptIPS: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if items["P62_INTERMEDIARY_NAME"] != "00208" {
		t.Errorf("broker field = %q", items["P62_INTERMEDIARY_NAME"])
	}
	if _, ok := items["P62_STOCK_BROKER_LIST"]; ok {
		t.Error("P62_STOCK_BROKER_LIST must not be sent")
	}
	if items["P62_ACCEPTANCE_IPS"] != "N" {
		t.Errorf("IPS default must be N, got %q", items["P62_ACCEPTANCE_IPS"])
	}
}

func TestBrokerTagItems_RequiresConsent(t *testing.T) {
	_, err := BrokerTagItems(BrokerTagAnswers{AssetClass: "SM", IntermediaryCategory: "CS"})
	if err == nil {
		t.Fatal("expected consent error")
	}
}

func TestAccountTypeFlow_ScrapesDialogCs(t *testing.T) {
	back := `
<li><a href="javascript:apex.navigation.dialog('/change-password?session=1',{});">Change Password</a></li>
<button onclick="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/cgp-account-type?p113_back_page=50&session=1&dialogCs=34Eq8l9YMF3N9O82QWwB7ol1Lk7fbJX5aONsY6C2oYy',{});">Account Type</button>
`
	s := &acctSess{getHTML: back}
	flow := AccountTypeFlow{S: s}
	_, err := flow.Submit(context.Background(), "42101", "1", AccountTypeAnswers{AccountType: AccountAsaan}, "50", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.last.URL, "cgp-account-type") || !strings.Contains(s.last.URL, "dialogCs=34Eq8l9") {
		t.Errorf("url=%q", s.last.URL)
	}
	if s.last.Items["P113_ACCOUNT_TYPE"] != AccountAsaan {
		t.Errorf("items=%v", s.last.Items)
	}
}

type acctSess struct {
	getHTML string
	last    SubmitSpec
}

func (a *acctSess) Get(context.Context, string) (string, error) { return a.getHTML, nil }
func (a *acctSess) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	a.last = s
	return SubmitResult{OK: true, Redirect: "/x"}, nil
}
func (a *acctSess) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (a *acctSess) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (a *acctSess) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (a *acctSess) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (a *acctSess) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestReadAccountTypeChoices_AndFromHome(t *testing.T) {
	choose := `apex.submit({request:'Sahulat'}); apex.submit({request:'Normal'});`
	got := ReadAccountTypeChoices(choose)
	if len(got) != 2 {
		t.Fatalf("choices=%v", got)
	}
	card := `Acc/Type: (NORMAL)<`
	if AccountTypeFromHome(card) != AccountNormal {
		t.Errorf("from home = %q", AccountTypeFromHome(card))
	}
	sah := `Acc/Type: (SAHULAT)<`
	if AccountTypeFromHome(sah) != AccountAsaan {
		t.Errorf("sahulat = %q", AccountTypeFromHome(sah))
	}
}

func TestProfileStart_StartRequestPrefersWeb(t *testing.T) {
	html := `apex.submit({request:'Start_NorMob'}); apex.submit({request:'Start_NorWeb'});`
	name, err := startRequest(html)
	if err != nil || name != "Start_NorWeb" {
		t.Fatalf("got %q %v", name, err)
	}
}

func TestExtractSavedDraft_RenderedVsUnknown(t *testing.T) {
	// test_saved_draft: empty rendered ≠ never rendered
	blank := `<form><select id="P54_FUND_PROVIDER" name="P54_FUND_PROVIDER"><option value=""></option><option value="FATHER">FATHER</option></select></form>`
	values, rendered := ExtractSavedDraft(blank, "p54")
	if _, ok := values["fund_provider"]; ok {
		t.Error("blank must not be in values")
	}
	found := false
	for _, r := range rendered {
		if r == "fund_provider" {
			found = true
		}
	}
	if !found {
		t.Errorf("fund_provider must be in rendered: %v", rendered)
	}

	hidden := `<form><input type="text" id="P54_SOURCE_EARNING_INCOME" name="P54_SOURCE_EARNING_INCOME" value="P014" /></form>`
	values2, rendered2 := ExtractSavedDraft(hidden, "p54")
	if values2["source_of_income"] != "P014" {
		t.Errorf("values=%v", values2)
	}
	for _, r := range rendered2 {
		if r == "fund_provider" {
			t.Error("fund_provider must NOT be in rendered when never shown")
		}
	}
}

func TestStepAlreadyPerformed_AndScanThrottled_Errors(t *testing.T) {
	e := &StepAlreadyPerformed{Step: "account_type", Message: "already done"}
	if e.Error() != "already done" {
		t.Error(e.Error())
	}
	s := &ScanThrottled{Reason: "daily limit", Remaining: 0}
	if s.Error() != "daily limit" {
		t.Error(s.Error())
	}
}
