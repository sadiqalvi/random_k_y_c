package steps

import (
	"encoding/json"
	"strings"
)

// unmarshalAnswers decodes a step payload whose "answers" object maps onto a cgp
// struct without json tags (profession, nominee, zakat, fatca, sdd). Go matches
// untagged fields case-insensitively but not across underscores, so the
// documented snake_case keys ("source_of_income") would be silently dropped.
// Underscores are removed from the answer keys first; "SourceOfIncome" still
// works, and a key already present in the other spelling is never overwritten.
func unmarshalAnswers(raw []byte, v any) error {
	return json.Unmarshal(snakeAnswers(raw), v)
}

func snakeAnswers(raw []byte) []byte {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return raw
	}
	var ans map[string]json.RawMessage
	if a, ok := top["answers"]; !ok || json.Unmarshal(a, &ans) != nil || ans == nil {
		return raw
	}
	out := make(map[string]json.RawMessage, len(ans))
	for k, val := range ans {
		if !strings.Contains(k, "_") {
			out[k] = val
		}
	}
	for k, val := range ans {
		if !strings.Contains(k, "_") {
			continue
		}
		nk := strings.ReplaceAll(k, "_", "")
		clash := false
		for have := range out {
			if strings.EqualFold(have, nk) {
				clash = true
				break
			}
		}
		if !clash {
			out[nk] = val
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	top["answers"] = b
	if res, err := json.Marshal(top); err == nil {
		return res
	}
	return raw
}
