package cgp

import (
	"html"
	"strings"
)

// cellText is a cell of a CDC table as a person reads it: tags dropped, then
// CDC's HTML codes decoded (&#x2F; is "/", &#x27; is "'", &amp;, &nbsp;) and
// spaces folded. Oracle APEX escapes the text of its report cells; the home
// table was read with the tags dropped only, so a status reached partners and
// the hosted page as "Validated&#x2F; Approved" (application b4931fa1, read
// 2026-12-14). Tags go first, so a coded "&lt;b&gt;" stays text.
func cellText(s string) string {
	s = html.UnescapeString(reTags.ReplaceAllString(s, ""))
	s = strings.ReplaceAll(s, " ", " ")
	return strings.TrimSpace(reWS.ReplaceAllString(s, " "))
}
