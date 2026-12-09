package cgp

import "strings"

// normalizeIdentifiers preserves every byte except actual id/name/for attribute
// values. A regex over the whole document could rewrite applicant text that
// happens to contain an attribute-looking string, or JavaScript source.
func (b mapBinding) normalizeIdentifiers(body string) string {
	if len(b.reverse) == 0 {
		return body
	}
	var out strings.Builder
	start := 0
	for start < len(body) {
		rel := strings.IndexByte(body[start:], '<')
		if rel < 0 {
			out.WriteString(body[start:])
			break
		}
		open := start + rel
		out.WriteString(body[start:open])
		if strings.HasPrefix(body[open:], "<!--") {
			end := strings.Index(body[open+4:], "-->")
			if end < 0 {
				out.WriteString(body[open:])
				break
			}
			end += open + 7
			out.WriteString(body[open:end])
			start = end
			continue
		}
		end := open + 1
		quote := byte(0)
		for end < len(body) {
			ch := body[end]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '\'' || ch == '"' {
				quote = ch
			} else if ch == '>' {
				break
			}
			end++
		}
		if end == len(body) {
			out.WriteString(body[open:])
			break
		}
		end++
		tag := body[open:end]
		nameEnd := 1
		for nameEnd < len(tag) && isHTMLName(tag[nameEnd]) {
			nameEnd++
		}
		name := strings.ToLower(tag[1:nameEnd])
		out.WriteString(b.normalizeTag(tag, nameEnd))
		start = end
		if name == "script" || name == "style" || name == "textarea" || name == "title" {
			closing := strings.Index(strings.ToLower(body[start:]), "</"+name)
			if closing < 0 {
				out.WriteString(body[start:])
				break
			}
			out.WriteString(body[start : start+closing])
			start += closing
		}
	}
	return out.String()
}
func isHTMLName(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == ':'
}
func htmlSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' }
func (b mapBinding) normalizeTag(tag string, i int) string {
	var out strings.Builder
	last := 0
	for i < len(tag) {
		for i < len(tag) && htmlSpace(tag[i]) {
			i++
		}
		begin := i
		for i < len(tag) && isHTMLName(tag[i]) {
			i++
		}
		if begin == i {
			i++
			continue
		}
		attribute := strings.ToLower(tag[begin:i])
		for i < len(tag) && htmlSpace(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] != '=' {
			continue
		}
		i++
		for i < len(tag) && htmlSpace(tag[i]) {
			i++
		}
		if i >= len(tag) {
			break
		}
		quote := byte(0)
		if tag[i] == '\'' || tag[i] == '"' {
			quote = tag[i]
			i++
		}
		begin = i
		for i < len(tag) {
			if quote != 0 && tag[i] == quote || quote == 0 && (htmlSpace(tag[i]) || tag[i] == '>') {
				break
			}
			i++
		}
		if attribute == "id" || attribute == "name" || attribute == "for" {
			if old := b.reverse[tag[begin:i]]; old != "" {
				out.WriteString(tag[last:begin])
				out.WriteString(old)
				last = i
			}
		}
		if quote != 0 && i < len(tag) {
			i++
		}
	}
	out.WriteString(tag[last:])
	return out.String()
}
