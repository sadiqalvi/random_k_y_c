// Package cgp holds the CGP response classification (R1) and related transport
// helpers, ported faithfully from services/onboarding_worker/session.py.
//
// R1 — never trust the HTTP status code. CGP answers a *rejected* submission with
// HTTP 200 and a JSON errors body (e.g. duplicate signup → 200 +
// {"errors":[{"message":"User Already Exist"}], "pageSubmissionId":...}). A
// status-code-driven retry would loop forever thinking it progressed. So we
// classify the BODY.
package cgp

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Response is the classified result of a wwv_flow.accept reply (port of CgpResponse).
type Response struct {
	OK               bool
	Raw              string
	Errors           []string
	ErrorItems       []ErrorItem
	RedirectURL      string
	SuccessMessage   string
	PageSubmissionID string
}

// ErrorItem is an APEX field-scoped error ({message, pageItem, location}).
type ErrorItem struct {
	Message  string
	PageItem string
	Location string
}

// Typed errors for the response shapes parse_response *raises* on (deterministic
// portal states, not classifiable success/failure). Callers branch on these.
type ChallengeError struct{ Msg string }

func (e *ChallengeError) Error() string { return e.Msg }

type ProtectedItemError struct{ Item string }

func (e *ProtectedItemError) Error() string {
	if e.Item != "" {
		return "APEX rejected a change to a protected item (" + e.Item + ") -- deterministic, do not retry"
	}
	return "APEX rejected a change to a protected item -- deterministic, do not retry"
}

// UnavailableError is CDC's portal failing us (its own error page, or no answer at
// all) — never the applicant's input. Retryable. Msg optionally says which.
type UnavailableError struct{ Msg string }

func (e *UnavailableError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return "CDC returned its own error page in place of a response"
}

type SessionExpiredError struct{}

func (e *SessionExpiredError) Error() string { return "CGP reported the session is no longer valid" }

var (
	reProtectedItem = regexp.MustCompile(`protected page item (\w+)`)
	reNotifItem     = regexp.MustCompile(`(?is)<li[^>]*class="[^"]*a-Notification-item[^"]*"[^>]*>(.*?)</li>`)
	reNotifFallback = regexp.MustCompile(`(?s)class="[^"]*(?:a-Notification|t-Alert)[^"]*"[^>]*>(.*?)<`)
	reTags          = regexp.MustCompile(`<[^>]+>`)
	reWS            = regexp.MustCompile(`\s+`)
	reErrSummary    = regexp.MustCompile(`(?i)^\d+\s+errors?\s+(?:has|have)\s+occurred\.?$`)
)

// rawPayload mirrors the fields parse_response reads off a JSON body.
type rawPayload struct {
	Errors           []json.RawMessage `json:"errors"`
	RedirectURL      string            `json:"redirectURL"`
	Redirect         string            `json:"redirect"`
	PageSubmissionID string            `json:"pageSubmissionId"`
}

// ParseResponse classifies a wwv_flow.accept reply. This is the R1 implementation.
// It returns a typed error for the deterministic portal states (challenge, SSP
// violation, outage, expired session); otherwise a *Response is always returned.
func ParseResponse(body string) (Response, error) {
	text := strings.TrimSpace(body)

	if strings.HasPrefix(text, "{") {
		var p rawPayload
		if err := json.Unmarshal([]byte(text), &p); err == nil {
			// Failure: 200 OK carrying an errors array.
			if len(p.Errors) > 0 {
				var messages []string
				var details []ErrorItem
				for _, raw := range p.Errors {
					// Element may be an object {message,pageItem,location} or a bare string.
					// APEX can return location as a string ("inline") or array (["page", "inline"]).
					var obj struct {
						Message  string          `json:"message"`
						PageItem string          `json:"pageItem"`
						Location json.RawMessage `json:"location"`
					}
					if err := json.Unmarshal(raw, &obj); err == nil && obj.Message != "" {
						msg := strings.TrimSpace(obj.Message)
						if msg != "" {
							messages = append(messages, msg)
						}
						details = append(details, ErrorItem{Message: msg, PageItem: obj.PageItem, Location: parseLocation(obj.Location)})
						continue
					}
					var s string
					if err := json.Unmarshal(raw, &s); err == nil {
						if v := strings.TrimSpace(s); v != "" {
							messages = append(messages, v)
						}
					}
				}
				return Response{
					OK:               false,
					Raw:              text,
					Errors:           messages,
					ErrorItems:       details,
					PageSubmissionID: p.PageSubmissionID,
				}, nil
			}

			redirect := p.RedirectURL
			if redirect == "" {
				redirect = p.Redirect
			}
			if redirect != "" {
				return Response{
					OK:               true,
					Raw:              text,
					RedirectURL:      redirect,
					SuccessMessage:   DecodeRedirectParam(redirect, "success_msg"),
					PageSubmissionID: p.PageSubmissionID,
				}, nil
			}

			// JSON with neither errors nor a redirect: silence must never read as success.
			return Response{
				OK:               false,
				Raw:              text,
				Errors:           []string{"unrecognised JSON response with no redirectURL and no errors"},
				PageSubmissionID: p.PageSubmissionID,
			}, nil
		}
		// Fell through: looked like JSON but wasn't — treat as the HTML/other path below.
	}

	lowered := strings.ToLower(text)
	switch {
	case strings.Contains(lowered, "just a moment") ||
		strings.Contains(lowered, "cf-challenge") ||
		strings.Contains(lowered, "cdn-cgi/challenge"):
		return Response{}, &ChallengeError{Msg: "Cloudflare challenge returned in place of a response"}
	case strings.Contains(lowered, "session state protection violation"):
		item := ""
		if m := reProtectedItem.FindStringSubmatch(text); m != nil {
			item = m[1]
		}
		return Response{}, &ProtectedItemError{Item: item}
	case strings.Contains(lowered, "error processing computation") ||
		strings.Contains(lowered, "contact your application administrator"):
		return Response{}, &UnavailableError{}
	case strings.Contains(lowered, "session has expired") ||
		strings.Contains(lowered, "invalid session"):
		return Response{}, &SessionExpiredError{}
	}

	// APEX re-rendered the page with its error region. Read the <li> items; the
	// <h2> "N error(s) has occurred" is the count, never the message.
	items := matchAll(reNotifItem, text)
	if len(items) == 0 {
		items = matchAll(reNotifFallback, text)
	}
	var cleaned []string
	for _, it := range items {
		c := strings.TrimSpace(reWS.ReplaceAllString(reTags.ReplaceAllString(it, ""), " "))
		if c == "" || reErrSummary.MatchString(c) {
			continue
		}
		cleaned = append(cleaned, c)
	}
	if len(cleaned) > 0 {
		return Response{OK: false, Raw: text, Errors: cleaned}, nil
	}

	return Response{
		OK:     false,
		Raw:    text,
		Errors: []string{"non-JSON response from wwv_flow.accept (page re-render?)"},
	}, nil
}

func matchAll(re *regexp.Regexp, s string) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if len(m) > 1 {
			out = append(out, m[1])
		}
	}
	return out
}

var reParam = regexp.MustCompile(`=([^&\s"]+)`)

// DecodeRedirectParam extracts a base64 param (e.g. success_msg / notification_msg)
// from a redirect URL and best-effort decodes it, stripping HTML. Returns "" if
// absent or undecodable. Port of session.decode_redirect_param.
func DecodeRedirectParam(rawURL, param string) string {
	re := regexp.MustCompile(regexp.QuoteMeta(param) + `=([^&\s"]+)`)
	m := re.FindStringSubmatch(rawURL)
	if m == nil {
		return ""
	}
	return decodeB64Token(m[1], true)
}

func decodeB64Token(tok string, stripHTML bool) string {
	if u, err := url.QueryUnescape(tok); err == nil {
		tok = u
	}
	// Split off checksum / trailing parts at /, ~, %
	splitRe := regexp.MustCompile(`[/%~]`)
	head := splitRe.Split(tok, 2)[0]

	// If head contains comma/dot separated base64 segments (like "T1RQ... .,IFN1...")
	if strings.ContainsAny(head, ".,") {
		var parts []string
		for _, seg := range regexp.MustCompile(`[.,\s]+`).Split(head, -1) {
			seg = strings.TrimSpace(seg)
			if seg != "" {
				if d := tryB64(seg, stripHTML); d != "" {
					parts = append(parts, d)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	}

	for _, cand := range []string{head, tok} {
		if d := tryB64(cand, stripHTML); d != "" {
			return d
		}
	}
	return ""
}

func tryB64(s string, stripHTML bool) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for pad := 0; pad < 4; pad++ {
		padded := s + strings.Repeat("=", pad)
		var raw []byte
		if b, err := base64.StdEncoding.DecodeString(padded); err == nil {
			raw = b
		} else if b, err := base64.URLEncoding.DecodeString(padded); err == nil {
			raw = b
		} else if b, err := base64.RawStdEncoding.DecodeString(padded); err == nil {
			raw = b
		} else if b, err := base64.RawURLEncoding.DecodeString(padded); err == nil {
			raw = b
		} else {
			continue
		}

		str := string(raw)
		if stripHTML {
			if idx := strings.Index(str, "<"); idx != -1 {
				str = str[:idx]
			}
			str = strings.TrimSpace(reWS.ReplaceAllString(reTags.ReplaceAllString(str, ""), " "))
		}
		str = strings.TrimSpace(str)
		if str != "" && isMostlyPrintable(str) {
			return str
		}
	}
	return ""
}

func isMostlyPrintable(s string) bool {
	if len(s) == 0 {
		return false
	}
	printable := 0
	for _, r := range s {
		if unicode.IsPrint(r) || unicode.IsSpace(r) {
			printable++
		}
	}
	return float64(printable)/float64(len(s)) > 0.8
}

func parseLocation(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		return strings.Join(arr, ", ")
	}
	return string(raw)
}
