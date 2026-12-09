// Package reference exposes the captured CGP form schema — the offline source of
// truth for how every field renders: which are dropdowns (and their options),
// which are auto-filled and locked (NADRA-owned, read-only), which are required,
// and which are revealed only by another answer (the conditionals).
//
// The data (`data/schema_{ASN,NOR}.json`) was captured read-only from the live
// portal by the Python worker's probe (reference/form_schema.py) and is embedded
// here verbatim, so this package answers instantly and never touches CGP. It backs
// the disposable reference app (cmd/disposable) — the team-facing "what does this
// field do" reference — and can gate the UI client-side without a per-keystroke
// round trip.
package reference

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

//go:embed data/*
var dataFS embed.FS

// AccountTypes are the two captured account variants.
const (
	AccountASN = "ASN" // Asaan / Sahulat (simplified)
	AccountNOR = "NOR" // Normal
)

// Field is how one CGP page item renders.
type Field struct {
	Item      string   `json:"-"`
	Kind      string   `json:"kind"` // "select" (dropdown) | "text" | ...
	Label     string   `json:"label"`
	MaxLength *int     `json:"max_length"`
	Options   []string `json:"options"`  // dropdown option codes (empty for free text)
	ReadOnly  bool     `json:"readonly"` // true => auto-filled / locked, applicant cannot edit
	Required  bool     `json:"required"`
	Visible   bool     `json:"visible"`
}

// IsDropdown reports whether the field is a value-list select.
func (f Field) IsDropdown() bool { return f.Kind == "select" && len(f.Options) > 0 }

// Behaviour is a one-word human label for how the applicant experiences the field.
func (f Field) Behaviour() string {
	switch {
	case !f.Visible:
		return "hidden"
	case f.ReadOnly:
		return "auto-filled (locked)"
	case f.IsDropdown():
		return "dropdown"
	default:
		return "free text"
	}
}

// Conditional is a "when item = value, these fields change" rule.
type Conditional struct {
	Reveals         []string `json:"reveals"`
	VisibleFields   []string `json:"visible"`
	RequiredVisible []string `json:"required_visible"`
	ReadOnlyVisible []string `json:"readonly_visible"`
}

// Schema is the parsed capture for one account type.
type Schema struct {
	AccountType            string                      `json:"account_type"`
	CapturedAt             string                      `json:"captured_at"`
	Source                 string                      `json:"_source"`
	Caveats                map[string]string           `json:"_caveats"`
	Pages                  map[string]map[string]Field `json:"pages"`
	FatcaConditionals      map[string]Conditional      `json:"fatca_conditionals"`
	LifetimeConditional    map[string]map[string]Field `json:"lifetime_conditional"`
	OccupationConditionals map[string]Conditional      `json:"occupation_conditionals"`
	ZakatConditionals      map[string]Conditional      `json:"zakat_conditionals"`
}

// Schema reads run concurrently in worker lanes; protect lazy map population.
var cacheMu sync.Mutex
var cache = map[string]*Schema{}

// Load returns the schema for an account type ("ASN" or "NOR"), parsed once.
func Load(accountType string) (*Schema, error) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if accountType == "" {
		accountType = AccountASN
	}
	if s, ok := cache[accountType]; ok {
		return s, nil
	}
	raw, err := dataFS.ReadFile("data/schema_" + accountType + ".json")
	if err != nil {
		return nil, fmt.Errorf("reference: no schema for account type %q", accountType)
	}
	var s Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("reference: schema_%s.json: %w", accountType, err)
	}
	// Stamp each field with its own item id (the map key) for convenience.
	for _, items := range s.Pages {
		for id, f := range items {
			f.Item = id
			items[id] = f
		}
	}
	cache[accountType] = &s
	return &s, nil
}

// PageIDs returns the schema's page ids in sorted order (e.g. "50.4","52.1",...).
func (s *Schema) PageIDs() []string {
	ids := make([]string, 0, len(s.Pages))
	for id := range s.Pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// FieldsFor returns a page's fields sorted by item id.
func (s *Schema) FieldsFor(pageID string) []Field {
	items := s.Pages[pageID]
	out := make([]Field, 0, len(items))
	for _, f := range items {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out
}
