package cgp

import (
	"errors"
	"strings"
	"testing"
)

// The canonical R1 case: HTTP 200 with an errors body is a REJECTION, and the
// message we surface must be the portal message, not the status.
func TestParse_JSONErrors_UserAlreadyExist(t *testing.T) {
	body := `{"errors":[{"message":"User Already Exist","pageItem":"P63_CNIC"}],"pageSubmissionId":"abc123"}`
	r, err := ParseResponse(body)
	if err != nil {
		t.Fatalf("unexpected typed error: %v", err)
	}
	if r.OK {
		t.Fatal("expected OK=false for an errors body (R1: never trust the 200)")
	}
	if len(r.Errors) != 1 || r.Errors[0] != "User Already Exist" {
		t.Fatalf("errors = %#v, want [User Already Exist]", r.Errors)
	}
	if r.PageSubmissionID != "abc123" {
		t.Fatalf("pageSubmissionId = %q, want abc123", r.PageSubmissionID)
	}
	if len(r.ErrorItems) != 1 || r.ErrorItems[0].PageItem != "P63_CNIC" {
		t.Fatalf("error items = %#v", r.ErrorItems)
	}
}

func TestParse_JSONErrors_BareStrings(t *testing.T) {
	body := `{"errors":["Incorrect CNIC or password"]}`
	r, _ := ParseResponse(body)
	if r.OK || len(r.Errors) != 1 || r.Errors[0] != "Incorrect CNIC or password" {
		t.Fatalf("got %#v", r)
	}
}

func TestParse_JSONRedirect_Success(t *testing.T) {
	body := `{"redirectURL":"f?p=101:9999:0::NO:::&success_msg=","pageSubmissionId":"x"}`
	r, err := ParseResponse(body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r.OK {
		t.Fatal("expected OK=true for a redirect body")
	}
	if !strings.Contains(r.RedirectURL, "9999") {
		t.Fatalf("redirect = %q", r.RedirectURL)
	}
}

func TestParse_JSON_NoErrorsNoRedirect_IsFailure(t *testing.T) {
	r, _ := ParseResponse(`{"pageSubmissionId":"y"}`)
	if r.OK {
		t.Fatal("silence must never read as success")
	}
}

func TestParse_CloudflareChallenge(t *testing.T) {
	_, err := ParseResponse(`<html><title>Just a moment...</title><body>cf-challenge</body></html>`)
	var ce *ChallengeError
	if !errors.As(err, &ce) {
		t.Fatalf("want ChallengeError, got %v", err)
	}
}

func TestParse_SSPViolation(t *testing.T) {
	_, err := ParseResponse(`Session State Protection violation: this may be caused by ... protected page item P50_BELONG_TO ...`)
	var pe *ProtectedItemError
	if !errors.As(err, &pe) {
		t.Fatalf("want ProtectedItemError, got %v", err)
	}
	if pe.Item != "P50_BELONG_TO" {
		t.Fatalf("item = %q, want P50_BELONG_TO", pe.Item)
	}
}

func TestParse_Outage(t *testing.T) {
	_, err := ParseResponse(`<html>Error processing computation. Contact your application administrator.</html>`)
	var ue *UnavailableError
	if !errors.As(err, &ue) {
		t.Fatalf("want UnavailableError, got %v", err)
	}
}

func TestParse_SessionExpired(t *testing.T) {
	_, err := ParseResponse(`Your session has expired.`)
	var se *SessionExpiredError
	if !errors.As(err, &se) {
		t.Fatalf("want SessionExpiredError, got %v", err)
	}
}

// A duplicate CNIC submitted through the transport comes back as a full HTML page,
// not JSON. We must read the <li> item ("User Already Exist"), never the <h2>
// count ("1 error has occurred").
func TestParse_HTMLNotificationRegion(t *testing.T) {
	body := `<div class="a-Notification a-Notification--error">
	  <h2 class="a-Notification-title aErrMsgTitle">1 error has occurred</h2>
	  <ul class="a-Notification-list htmldbUlErr">
	    <li class="a-Notification-item htmldbStdErr">User Already Exist</li>
	  </ul>
	</div>`
	r, err := ParseResponse(body)
	if err != nil {
		t.Fatalf("unexpected typed error: %v", err)
	}
	if r.OK {
		t.Fatal("expected failure")
	}
	if len(r.Errors) != 1 || r.Errors[0] != "User Already Exist" {
		t.Fatalf("errors = %#v, want [User Already Exist] (not the h2 count)", r.Errors)
	}
	for _, e := range r.Errors {
		if strings.Contains(strings.ToLower(e), "error has occurred") {
			t.Fatalf("leaked the APEX count summary: %q", e)
		}
	}
}

func TestParse_NonJSONGibberish(t *testing.T) {
	r, _ := ParseResponse(`<html><body>totally unexpected</body></html>`)
	if r.OK {
		t.Fatal("expected failure")
	}
	if len(r.Errors) == 0 || !strings.Contains(r.Errors[0], "non-JSON response") {
		t.Fatalf("errors = %#v", r.Errors)
	}
}
