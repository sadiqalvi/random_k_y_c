package cgp

import "regexp"

// Secret redaction — port of transport.py _redact_body. We log captured submit
// bodies for debugging, and those bodies carry P9999_PASSWORD and the *_OTP codes
// in clear text. Mask them before anything is logged. Never disable this.

var (
	// APEX JSON item form: {"n":"P9999_PASSWORD","v":"secret", ...}
	reItemSecret = regexp.MustCompile(`(?i)("n"\s*:\s*"[^"]*(?:PASSWORD|_OTP\b|OTP_|\bOTP\b)[^"]*"\s*,\s*"v"\s*:\s*")([^"]*)(")`)
	// Generic key:value form: "P9999_PASSWORD":"secret"
	reKeySecret = regexp.MustCompile(`(?i)("[^"]*(?:PASSWORD|_OTP\b|OTP_|\bOTP\b)[^"]*"\s*:\s*")([^"]*)(")`)
)

// RedactBody masks password/OTP values in a captured APEX submit body before it is
// logged. Best-effort on the two JSON shapes CGP uses; leaves everything else intact.
func RedactBody(body string) string {
	if body == "" {
		return ""
	}
	out := reItemSecret.ReplaceAllString(body, `${1}***${3}`)
	out = reKeySecret.ReplaceAllString(out, `${1}***${3}`)
	return out
}

// RedactValue masks a single secret value for log lines (e.g. a password variable).
func RedactValue(s string) string {
	if s == "" {
		return ""
	}
	return "***"
}
