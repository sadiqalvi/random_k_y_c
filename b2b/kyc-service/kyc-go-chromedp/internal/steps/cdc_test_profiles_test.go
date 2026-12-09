package steps

import (
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"net/url"
)

// A typo must never write to the wrong account: any bad entry turns it all off.
func TestParseTestProfiles(t *testing.T) {
	got, err := parseTestProfiles(" 2509:retired , 9899:business:2509 ")
	if err != nil || got["2509"] != (testProfileSetting{Profile: "retired"}) || got["9899"] != (testProfileSetting{Profile: "business", Nominee: "2509"}) || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range []string{"2509:retire", "250:retired", "25O9:retired", "2509", "2509:retired,2509:business",
		"4210156382509:retired", "9899:business:9899", "9899:business:250", "9899:business:2509:x"} {
		if _, err := parseTestProfiles(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestTestProfileFor(t *testing.T) {
	t.Setenv("KYC_CDC_TEST_PROFILES", "2509:retired,9899:business:2509")
	if set := testProfileFor(walkIdentity{CNIC: "42101-5638250-9"}); set.Profile != "retired" || set.Nominee != "" {
		t.Fatalf("got %+v", set)
	}
	if set := testProfileFor(walkIdentity{CNIC: "4210100009899"}); set.Profile != "business" || set.Nominee != "2509" {
		t.Fatalf("got %+v", set)
	}
	if set := testProfileFor(walkIdentity{CNIC: "4210100001111"}); set.Profile != "" {
		t.Fatalf("unlisted account got %+v", set)
	}
	t.Setenv("KYC_CDC_TEST_PROFILES", "2509:retired,oops")
	if set := testProfileFor(walkIdentity{CNIC: "4210156382509"}); set.Profile != "" {
		t.Fatalf("bad setting still applied %+v", set)
	}
}

// Every draft is a Save As Draft CDC has (cgp.DraftRequests) and sets only items
// of its own page; nothing advances or submits. The nominee draft too.
func TestTestProfilesOnlySaveDrafts(t *testing.T) {
	lifetime := true
	nominee := testProfileDraft{"54", "3", cgp.NomineePage, "p54", cgp.NomineeItems(&cgp.NomineeAnswers{
		Relation: "BROTHER", Name: "Test Name", CNICOrPassport: "4210100002509", DocType: "CNIC", IssueDate: "01/01/2020", Lifetime: &lifetime, ContactNo: "03000000000"})}
	for name, build := range testProfiles {
		for _, d := range append(build("02/11/2026"), nominee) {
			if _, err := cgp.DraftRequest(d.Page, d.Step); err != nil {
				t.Fatalf("%s: %s.%s has no draft: %v", name, d.Page, d.Step, err)
			}
			for item := range d.Items {
				if !strings.HasPrefix(item, "P"+d.Page+"_") {
					t.Fatalf("%s: %s on page %s", name, item, d.Page)
				}
			}
		}
	}
	if nominee.Items["P54_NOMINEE_NIC"] != "4210100002509" || nominee.Items["P54_NOM_LIFETIME"] != "Y" || nominee.Items["P54_NOM_EXPIRY_DATE"] != "" {
		t.Fatalf("nominee items %v", nominee.Items)
	}
}

// Owner, 2026-11-06: 9899 is a Normal account with the same flow and 2509 as its
// nominee. The switch is only for an entry that says "normal".
func TestParseTestProfilesNormal(t *testing.T) {
	got, err := parseTestProfiles("2509:retired,9899:business:2509:normal")
	if err != nil {
		t.Fatal(err)
	}
	if s := got["9899"]; s.Profile != "business" || s.Nominee != "2509" || s.AccountType != cgp.AccountNormal {
		t.Fatalf("9899: %+v", s)
	}
	if s := got["2509"]; s.AccountType != "" || s.Nominee != "" {
		t.Fatalf("2509 stays as it is: %+v", s)
	}
	if s, err := parseTestProfiles("9899:business:normal"); err != nil || s["9899"].AccountType != cgp.AccountNormal {
		t.Fatalf("normal with no nominee: %+v %v", s, err)
	}
	for _, bad := range []string{"9899:business:normal:normal", "9899:business:NOR", "9899:business:2509:2509", "9899:business:9899"} {
		if _, err := parseTestProfiles(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The sub-steps home does not link are read, and 54.2 (never seen on CDC) is not.
func TestWalkSubSteps(t *testing.T) {
	seen := map[string]bool{}
	for _, u := range walkSubStepURLs("4210100000000", "123") {
		q, _ := url.Parse(u.url)
		for k, v := range q.Query() {
			if strings.HasSuffix(k, "_current_step") {
				seen[u.page+"."+v[0]] = true
			}
		}
	}
	for _, want := range []string{"50.2", "50.3", "50.4", "52.2", "54.3", "54.4", "55.2"} {
		if !seen[want] {
			t.Errorf("%s not read", want)
		}
	}
	if seen["54.2"] {
		t.Error("54.2 read")
	}
}
