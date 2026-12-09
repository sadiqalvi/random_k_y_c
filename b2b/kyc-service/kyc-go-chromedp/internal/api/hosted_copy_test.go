package api

import (
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
)

// bannedCopy is what the hosted page and the error log never say (Step 1b, owner
// 2026-12-04, issues #6 and #8; H5 overrides the copy of 2026-11-12 and 13): the 30-day
// device note, the automatic-password note, the playful wait lines, "Switch to" on the
// type choice, and a sentence that names pyPSX's page to a white-label partner's people.
var bannedCopy = regexp.MustCompile(`(?i)30 days|creates your password automatically|hyping|kettle|chai\b|glasses|salaam|polishing|sharpening|manners|what an API is|knocking|guest list|wiping our feet|welcome mat|big book|nudging|politely|dusting off|ironing|pencils|switch to |pyPSX's page|the pyPSX page|pyPSX verification page`)

// jsStrings returns every string literal in src (quotes and template text), comments
// skipped: what the script can put on the screen.
func jsStrings(src string) []string {
	var out []string
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return out
			}
			i += end + 3
		case c == '\'' || c == '"' || c == '`':
			var b strings.Builder
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' && i+1 < len(src) {
					i++
				}
				b.WriteByte(src[i])
			}
			out = append(out, b.String())
		}
	}
	return out
}

// htmlText returns the page's visible text: tags and comments removed.
func htmlText(src string) string {
	src = regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(src, " ")
	src = regexp.MustCompile(`(?s)<script.*?</script>`).ReplaceAllString(src, " ")
	return html.UnescapeString(regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAllString(src, " "))
}

// Every string the hosted page can show is plain and white-label: no issue number, page
// number or CDC item id (partner report #9), and none of bannedCopy.
func TestHostedCopyIsPlainAndWhiteLabel(t *testing.T) {
	texts := append(jsStrings(string(hostedJS)), htmlText(string(hostedHTML)))
	if len(texts) < 200 {
		t.Fatalf("only %d strings read from hosted.js: the reader is broken", len(texts))
	}
	for _, s := range texts {
		if plainRef.MatchString(s) {
			t.Errorf("internal reference shown: %q", s)
		}
		if bannedCopy.MatchString(s) {
			t.Errorf("banned copy: %q", s)
		}
	}
	// The sign-out link stays, alone (H5: "keep a subtle Sign out").
	if !strings.Contains(string(hostedHTML), `<a href="#" id="forgetDevice">Sign out</a>`) {
		t.Error("the sign-out link is gone")
	}
}

// What a partner reads in GET .../errors, and what the person reads when the hosted page
// closes, never names pyPSX's page (issue #8).
func TestErrorWordsAreWhiteLabel(t *testing.T) {
	for _, kind := range errlog.Kinds() {
		for _, mode := range []string{"", "plain", "sealed", "hosted"} {
			if s := errlog.DescribeFor(kind, mode); bannedCopy.MatchString(s) {
				t.Errorf("%s/%s: %q", kind, mode, s)
			}
		}
	}
	for name, s := range map[string]string{"noLink": noLink, "linkUsed": linkUsed, "cnicLocked": cnicLocked, "sessionEnded": sessionEnded} {
		if bannedCopy.MatchString(s) {
			t.Errorf("%s: %q", name, s)
		}
	}
}
