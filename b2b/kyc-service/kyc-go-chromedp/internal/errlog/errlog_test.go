package errlog

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
)

type final struct{ msg string }

func (f final) Error() string  { return f.msg }
func (f final) Terminal() bool { return true }

func TestForJob(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&cdcmap.HoldError{Page: "54"}, CDCChanged},
		{journey.ErrMappingRequired, CDCChanged},
		{cgp.NewValidationError("52", "save", []string{"x"}), CDCRefused},
		// steps.classify passes it on as worker.Terminal(text): the type is gone.
		{final{cgp.NewValidationError("52", "save", []string{"x"}).Error()}, CDCRefused},
		{final{"cgp login failed"}, CDCRefused},
		{&cgp.PasswordPolicyError{Reason: "needs a digit"}, PasswordRule},
		{&cgp.UnavailableError{}, CDCDown},
		{fmt.Errorf("job timed out: %w", context.DeadlineExceeded), CDCDown},
		{journey.ErrUnanswered, Missing},
		{final{"account_type: application is SUBMITTED; account type already settled"}, Refused},
		{errors.New("dial tcp: connection reset"), PyPSXFault},
		{nil, ""},
	} {
		if got := ForJob(c.err); got != c.want {
			t.Errorf("ForJob(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestEveryKindHasASentence(t *testing.T) {
	for _, k := range Kinds() {
		if Describe(k) == "" {
			t.Errorf("no sentence for %s", k)
		}
	}
}

func TestCategories(t *testing.T) {
	if StepCategory("identity", "iban_verify") != "bank" || StepCategory("zakat", "") != "zakat" || StepCategory("nope", "") != "other" {
		t.Fatal("step categories")
	}
	if ReviewCategory("Bank Details IBAN") != "bank" || ReviewCategory("CNIC Front") != "documents" || ReviewCategory("Something new") != "application" {
		t.Fatal("review categories")
	}
	if FormCategory("personal", "address") != "address" || FormCategory("sdd", "answers") != "due_diligence" {
		t.Fatal("form categories")
	}
	if ForCode("PYPSX-2006") != "" || ForCode("PYPSX-2413") != Missing || ForCode("PYPSX-2499") != Refused {
		t.Fatal("codes")
	}
}

type namedKind struct{ kind string }

func (e namedKind) Error() string     { return "submission: action required in asset_class" }
func (e namedKind) ErrorKind() string { return e.kind }

// Partner report H53 (2026-11-23): a step that names its kind (worker.TerminalKind)
// keeps it in the error log; an empty name falls through to the usual reading.
func TestForJobKeepsANamedKind(t *testing.T) {
	if got := ForJob(fmt.Errorf("wrapped: %w", namedKind{IBANNotVerified})); got != IBANNotVerified {
		t.Fatalf("named kind: %q", got)
	}
	if got := ForJob(namedKind{""}); got != PyPSXFault {
		t.Fatalf("empty name: %q", got)
	}
	for _, k := range []string{IBANNotVerified, CDCHeld} {
		if Describe(k) == "" {
			t.Fatalf("%s has no sentence", k)
		}
	}
}

// A step's CDC validation names its question by pyPSX's key (2026-12-09, b4931fa1).
func TestRefusedField(t *testing.T) {
	for _, tc := range []struct {
		err   string
		want  Refusal
		found bool
	}{
		{"submission: action required in personal: cgp validation 52/Proceed_mobile: Mailing Address Province must be filled", Refusal{"address", "mailing_province", true}, true},
		{"cgp validation 52/Proceed_mobile: Mailing Address City must be filled", Refusal{"address", "mailing_city", false}, true},
		{"cgp validation 52/Proceed_mobile: something CDC never labelled", Refusal{}, false},
		{"pyPSX could not open the page", Refusal{}, false},
	} {
		got, ok := RefusedField(errors.New(tc.err))
		if ok != tc.found || got != tc.want {
			t.Errorf("%q: %+v %v, want %+v %v", tc.err, got, ok, tc.want, tc.found)
		}
	}
}
