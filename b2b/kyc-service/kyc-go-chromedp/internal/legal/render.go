package legal

import (
	"html"
	"regexp"
	"strings"
)

var (
	mdBold   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdItalic = regexp.MustCompile(`(^|[\s(])\*([^*\s][^*]*)\*`)
	mdCode   = regexp.MustCompile("`([^`]+)`")
	mdLink   = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+|mailto:[^\s)]+)\)`)
	mdList   = regexp.MustCompile(`^\s*(?:[-*]|\([a-z0-9]+\)|[0-9]+\.)\s+(.*)$`)
	mdRule   = regexp.MustCompile(`^\s*(?:-{3,}|\*{3,})\s*$`)
	mdTable  = regexp.MustCompile(`^\s*\|?[\s:|-]+\|?\s*$`)
)

// inline escapes first, so nothing in a document can become markup, then applies
// the few marks these documents use. A link is http, https or mailto only.
func inline(s string) string {
	s = html.EscapeString(s)
	s = mdCode.ReplaceAllString(s, "<code>$1</code>")
	s = mdBold.ReplaceAllString(s, "<strong>$1</strong>")
	s = mdItalic.ReplaceAllString(s, "$1<em>$2</em>")
	s = mdLink.ReplaceAllString(s, `<a href="$2" rel="noopener noreferrer" target="_blank">$1</a>`)
	return s
}

func tableCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

// HTML renders a document's Markdown for the public page: headings, paragraphs,
// lists, tables, quotes and the inline marks. Raw HTML in a document is shown as
// text. The repo is the owner's, but a token or a slip there must not become a
// script on a page people sign up from.
func HTML(md string) string {
	var b strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			flush()
		case strings.HasPrefix(t, "#"):
			flush()
			n := 0
			for n < len(t) && t[n] == '#' {
				n++
			}
			if n > 4 {
				n = 4
			}
			tag := string(rune('0' + n))
			b.WriteString("<h" + tag + ">" + inline(strings.TrimSpace(strings.TrimLeft(t, "#"))) + "</h" + tag + ">\n")
		case mdRule.MatchString(t):
			flush()
			b.WriteString("<hr>\n")
		case strings.HasPrefix(t, ">"):
			flush()
			b.WriteString("<blockquote>" + inline(strings.TrimSpace(strings.TrimLeft(t, "> "))) + "</blockquote>\n")
		case strings.HasPrefix(t, "|") && i+1 < len(lines) && mdTable.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			flush()
			b.WriteString("<table><thead><tr>")
			for _, c := range tableCells(t) {
				b.WriteString("<th>" + inline(c) + "</th>")
			}
			b.WriteString("</tr></thead><tbody>\n")
			i += 2
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				b.WriteString("<tr>")
				for _, c := range tableCells(lines[i]) {
					b.WriteString("<td>" + inline(c) + "</td>")
				}
				b.WriteString("</tr>\n")
			}
			i--
			b.WriteString("</tbody></table>\n")
		case mdList.MatchString(l):
			flush()
			b.WriteString("<ul>")
			for ; i < len(lines) && mdList.MatchString(lines[i]); i++ {
				b.WriteString("<li>" + inline(mdList.FindStringSubmatch(lines[i])[1]) + "</li>")
			}
			i--
			b.WriteString("</ul>\n")
		default:
			para = append(para, t)
		}
	}
	flush()
	return b.String()
}
