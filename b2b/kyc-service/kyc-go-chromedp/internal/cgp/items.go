package cgp

import (
	"html"
	"regexp"
	"strings"
)

// ReadItems returns the current values of the named APEX page items from a
// rendered CGP page — a focused Go port of page_items.read_items (Python
// onboarding_worker). It handles <input>, <select> (selected <option>), and
// <textarea>, and preserves the one distinction callers rely on: an item CGP
// rendered EMPTY maps to "", while an item CGP never rendered is ABSENT from the
// result. Attribute order (id before/after value) does not matter.
//
// Nothing here mutates anything.
func ReadItems(pageHTML string, ids []string) map[string]string {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	text := html.UnescapeString(pageHTML)
	out := map[string]string{}

	for _, m := range reItemTag.FindAllStringSubmatchIndex(text, -1) {
		tag := strings.ToLower(text[m[2]:m[3]])
		attrsBlob := text[m[4]:m[5]]
		attrs := parseAttrs(attrsBlob)
		id := attrs["id"]
		if id == "" || !want[id] {
			// selects/textareas still need to be skipped over correctly, but if the
			// id isn't wanted we simply move on.
			continue
		}
		if _, done := out[id]; done {
			continue // first render wins
		}
		switch tag {
		case "select":
			out[id] = selectedOption(text, m[1])
		case "textarea":
			out[id] = textareaBody(text, m[1])
		default: // input
			out[id] = attrs["value"]
		}
	}
	return out
}

// ReadItem returns one item's value, or ("", false) when the page did not render it.
func ReadItem(pageHTML, id string) (string, bool) {
	v := ReadItems(pageHTML, []string{id})
	got, ok := v[id]
	return got, ok
}

// ItemSpec is one page item as CGP rendered it (subset of page_items.ItemSpec —
// input/select/textarea, which is all the personal/other pages use).
type ItemSpec struct {
	ID       string
	Kind     string // input | select | textarea
	Value    string
	Options  [][2]string // (value, label) pairs, in render order (selects)
	Readonly bool
	Required bool
}

// OptionValues returns just the option values.
func (s ItemSpec) OptionValues() []string {
	out := make([]string, 0, len(s.Options))
	for _, o := range s.Options {
		out = append(out, o[0])
	}
	return out
}

// DiscoverItems returns every input/select/textarea whose id starts with prefix
// (empty prefix = all), with its value, option set, and readonly/required flags —
// a Go port of page_items.discover_items for the fields the flow builders read.
// First render of an id wins.
func DiscoverItems(pageHTML, prefix string) map[string]ItemSpec {
	text := html.UnescapeString(pageHTML)
	found := map[string]ItemSpec{}
	for _, m := range reItemTag.FindAllStringSubmatchIndex(text, -1) {
		tag := strings.ToLower(text[m[2]:m[3]])
		blob := text[m[4]:m[5]]
		attrs := parseAttrs(blob)
		id := attrs["id"]
		if id == "" || (prefix != "" && !strings.HasPrefix(id, prefix)) {
			continue
		}
		if _, done := found[id]; done {
			continue
		}
		low := strings.ToLower(blob)
		switch tag {
		case "select":
			found[id] = ItemSpec{
				ID: id, Kind: "select",
				Value:    selectedOption(text, m[1]),
				Options:  optionsAfter(text, m[1]),
				Readonly: strings.Contains(low, "disabled"),
				Required: strings.Contains(low, "required"),
			}
		case "textarea":
			found[id] = ItemSpec{ID: id, Kind: "textarea", Value: textareaBody(text, m[1])}
		default:
			found[id] = ItemSpec{
				ID: id, Kind: "input", Value: attrs["value"],
				Readonly: strings.Contains(low, "readonly") || strings.Contains(low, "disabled"),
				Required: strings.Contains(low, "required"),
			}
		}
	}
	return found
}

// optionsAfter returns the (value,label) pairs of a <select> whose open tag ends
// at openEnd.
func optionsAfter(text string, openEnd int) [][2]string {
	end := strings.Index(text[openEnd:], "</select>")
	if end < 0 {
		return nil
	}
	body := text[openEnd : openEnd+end]
	var out [][2]string
	for _, o := range reOption.FindAllStringSubmatch(body, -1) {
		oattrs := parseAttrs(o[1])
		out = append(out, [2]string{oattrs["value"], cleanText(o[2])})
	}
	return out
}

var (
	reItemTag = regexp.MustCompile(`(?is)<(input|select|textarea)\b([^>]*)>`)
	reAttr    = regexp.MustCompile(`([a-zA-Z0-9_:-]+)\s*=\s*"([^"]*)"`)
	reOption  = regexp.MustCompile(`(?is)<option\b([^>]*)>(.*?)</option>`)
	// reTags and reWS are shared with classify.go.
)

func parseAttrs(blob string) map[string]string {
	out := map[string]string{}
	for _, a := range reAttr.FindAllStringSubmatch(blob, -1) {
		out[strings.ToLower(a[1])] = a[2]
	}
	return out
}

// selectedOption returns the value of the <option selected> after the <select>
// open tag ending at openEnd (index just past ">"), or "" if none is selected.
func selectedOption(text string, openEnd int) string {
	end := strings.Index(text[openEnd:], "</select>")
	if end < 0 {
		return ""
	}
	body := text[openEnd : openEnd+end]
	for _, o := range reOption.FindAllStringSubmatch(body, -1) {
		oattrs := parseAttrs(o[1])
		if strings.Contains(strings.ToLower(o[1]), "selected") {
			return oattrs["value"]
		}
	}
	return ""
}

func textareaBody(text string, openEnd int) string {
	end := strings.Index(text[openEnd:], "</textarea>")
	if end < 0 {
		return ""
	}
	return cleanText(text[openEnd : openEnd+end])
}

// cleanText strips tags, unescapes entities, and collapses whitespace (port of
// page_items._clean).
func cleanText(s string) string {
	s = reTags.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reWS.ReplaceAllString(s, " "))
}
