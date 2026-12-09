package cgp

import (
	"regexp"
	"strings"
)

// Dates in the shape CGP's datepickers render them (DD/MM/YYYY), vs the
// YYYY-MM-DD an HTML <input type="date"> produces. Posting the browser's format
// straight through would be rejected or, worse, silently misread. Port of
// flow/dates.py.
var (
	reISODate = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	reCGPDate = regexp.MustCompile(`^(\d{2})/(\d{2})/(\d{4})$`)
)

// ToCGPDate converts YYYY-MM-DD -> DD/MM/YYYY. Idempotent; anything unrecognised
// is returned as-is rather than mangled.
func ToCGPDate(value string) string {
	text := strings.TrimSpace(value)
	if m := reISODate.FindStringSubmatch(text); m != nil {
		return m[3] + "/" + m[2] + "/" + m[1]
	}
	return text
}

// FromCGPDate converts DD/MM/YYYY -> YYYY-MM-DD, for handing a rendered value to
// a date input. Idempotent.
func FromCGPDate(value string) string {
	text := strings.TrimSpace(value)
	if m := reCGPDate.FindStringSubmatch(text); m != nil {
		return m[3] + "-" + m[2] + "-" + m[1]
	}
	return text
}
