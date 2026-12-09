package store

import (
	"encoding/json"
)

// MergePortalFacts folds a fresh portal read into what we already knew.
// Port of ledger.merge_portal_facts (Wave 3 subset: nadra write-once per account
// type, account_type last-write-wins, empty values skipped). stored is never mutated.
func MergePortalFacts(stored, incoming map[string]any) map[string]any {
	merged := map[string]any{}
	for k, v := range stored {
		merged[k] = v
	}
	if incoming == nil {
		return merged
	}
	for key, value := range incoming {
		if isEmptyFact(value) {
			continue
		}
		if key == "nadra" {
			existing, _ := merged["nadra"].(map[string]any)
			incomingNadra, _ := value.(map[string]any)
			if NadraBlank(incomingNadra) {
				continue // a read with no identity details is not a NADRA read
			}
			if existing != nil && incomingNadra != nil && !NadraBlank(existing) {
				exType, _ := existing["account_type"].(string)
				inType, _ := incomingNadra["account_type"].(string)
				if exType != "" && exType == inType {
					continue // write-once for this account type
				}
			}
			merged["nadra"] = value
			continue
		}
		merged[key] = value
	}
	return merged
}

func isEmptyFact(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case string:
		return x == ""
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

// FactsToJSON marshals portal facts for persistence.
func FactsToJSON(facts map[string]any) json.RawMessage {
	if facts == nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(facts)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// FactsFromJSON parses a portal-facts blob.
func FactsFromJSON(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

// NadraCacheUsable reports whether a cached nadra blob may be served for currentType
// (fetch_nadra_autofill write-once rule).
func NadraCacheUsable(facts map[string]any, currentType string) (map[string]any, bool) {
	cached, _ := facts["nadra"].(map[string]any)
	if cached == nil || NadraBlank(cached) {
		return nil, false
	}
	cachedType, _ := cached["account_type"].(string)
	if cachedType == "" {
		return nil, false // predate type tagging — re-read once
	}
	if currentType != "" && cachedType != currentType {
		return nil, false
	}
	// Also compare against top-level account_type when present.
	if top, _ := facts["account_type"].(string); top != "" && cachedType != top {
		return nil, false
	}
	return cached, true
}

// NadraBlank: a NADRA set with no identifying detail. 2026-10-27 live: read
// before CDC had verified the CNIC, page 52 came back with every NADRA field
// empty; write-once then kept that empty set and served it as the cache. Such a
// set is neither stored over a real one nor used as the cache.
func NadraBlank(n map[string]any) bool {
	if n == nil {
		return true
	}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	for _, k := range []string{"full_name", "father_husband_name", "current_address", "permanent_address"} {
		if str(n, k) != "" {
			return false
		}
	}
	if p, _ := n["personal"].(map[string]any); p != nil {
		for _, k := range []string{"P52_FULL_NAME", "P52_FATHER_HUSBAND_NAME", "P52_DATE_OF_BIRTH"} {
			if str(p, k) != "" {
				return false
			}
		}
	}
	return true
}
