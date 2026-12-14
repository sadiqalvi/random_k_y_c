package store

import (
	"html"
	"strings"
)

// cdcWords decodes the HTML codes CDC's home table carries (&#x2F; is "/",
// &#x27; is "'") in a saved CDC status or remark. The home reader kept them until
// 2026-12-14 (cgp/text.go): application b4931fa1's status was saved as
// "Validated&#x2F; Approved" and shown that way to partners and on the hosted
// page. Decoding on load fixes those rows without touching the data, and keeps a
// saved status equal to a new reading of the same words, so no "status changed"
// event or email is sent for the codes alone (eventmail, steps.recordCDC).
func cdcWords(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return strings.TrimSpace(html.UnescapeString(s))
}
