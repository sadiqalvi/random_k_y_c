package cgp

import (
	"context"
	"testing"
)

type lookupSession struct {
	gotItems map[string]string
	ret      string
}

func (s *lookupSession) Get(context.Context, string) (string, error) { return "", nil }
func (s *lookupSession) Submit(context.Context, SubmitSpec) (SubmitResult, error) {
	return SubmitResult{}, nil
}
func (s *lookupSession) ReadLiveValue(_ context.Context, _ string, items map[string]string, _ string) (string, error) {
	s.gotItems = items
	return s.ret, nil
}
func (s *lookupSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (s *lookupSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (s *lookupSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (s *lookupSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestLookupBankName_UsesFirst8Chars(t *testing.T) {
	fs := &lookupSession{ret: "MEEZAN BANK LIMITED"}
	flow := IdentityFlow{S: fs}
	bank, err := flow.LookupBankName(context.Background(), IdentityContext{CNIC: "42101", Instance: "9"}, "PK36 MEZN 0001 2345 6789 0123")
	if err != nil {
		t.Fatal(err)
	}
	if bank != "MEEZAN BANK LIMITED" {
		t.Errorf("bank = %q", bank)
	}
	// Only the first 8 chars of the normalised IBAN should be probed.
	if got := fs.gotItems["P50_IBAN"]; got != "PK36MEZN" {
		t.Errorf("probe = %q, want PK36MEZN (first 8, spaces stripped, upper)", got)
	}
}
