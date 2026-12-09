package cgp

import (
	"context"
	"errors"
	"testing"
)

// redirectSession is a fake Session that echoes a fixed redirect on Submit, so the
// declaration's congratulation-page assertion is testable offline.
type redirectSession struct {
	redirect string
	submits  []SubmitSpec
}

func (f *redirectSession) Get(context.Context, string) (string, error) { return "", nil }
func (f *redirectSession) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	return SubmitResult{OK: true, Redirect: f.redirect}, nil
}
func (f *redirectSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (f *redirectSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *redirectSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (f *redirectSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (f *redirectSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestDeclarationFlow_RequiresURL(t *testing.T) {
	fs := &redirectSession{}
	flow := DeclarationFlow{S: fs}
	_, err := flow.Submit(context.Background(), "", DeclarationAnswers{
		ApplicantName: "Ali", DocumentsConfirmed: true, DeclarationAccepted: true,
	})
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError for missing URL, got %v", err)
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit without a URL")
	}
}

func TestDeclarationFlow_RequiresBothChecks(t *testing.T) {
	fs := &redirectSession{redirect: "/congratulation"}
	flow := DeclarationFlow{S: fs}
	_, err := flow.Submit(context.Background(), "/page86", DeclarationAnswers{
		ApplicantName: "Ali", DocumentsConfirmed: true, DeclarationAccepted: false,
	})
	if err == nil {
		t.Fatal("want error when the declaration checkbox is not accepted")
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit when a required check is missing")
	}
}

func TestDeclarationFlow_SubmitOnCongratulation(t *testing.T) {
	fs := &redirectSession{redirect: "javascript:apex.navigation.dialog('.../congratulation?p87_check=N')"}
	flow := DeclarationFlow{S: fs}
	if _, err := flow.Submit(context.Background(), "/page86", DeclarationAnswers{
		ApplicantName: "Ali", DocumentsConfirmed: true, DeclarationAccepted: true,
	}); err != nil {
		t.Fatal(err)
	}
	sp := fs.submits[0]
	if sp.Request != "Submit" || sp.PageID != "86" {
		t.Errorf("bad submit: %+v", sp)
	}
	if sp.Items["P86_DECLARATION"] != "Y" || sp.Items["P86_DOCS_CHECK"] != "TRUE" || sp.Items["P86_NAME"] != "Ali" {
		t.Errorf("declaration items wrong: %v", sp.Items)
	}
}

func TestDeclarationFlow_FailsWithoutCongratulation(t *testing.T) {
	// A redirect that is not the congratulation page must NOT be reported as success.
	fs := &redirectSession{redirect: "/some/other/page"}
	flow := DeclarationFlow{S: fs}
	_, err := flow.Submit(context.Background(), "/page86", DeclarationAnswers{
		ApplicantName: "Ali", DocumentsConfirmed: true, DeclarationAccepted: true,
	})
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError when no congratulation page, got %v", err)
	}
}
