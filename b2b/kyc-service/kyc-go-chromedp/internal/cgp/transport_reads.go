package cgp

// Transport-read types for live DOM inspection (port of transport.read_page_schema,
// read_page_prompts, read_dom_diagnostics). Static JSON under internal/reference/data
// is only the dropdown catalog — these structs carry what the browser actually renders.

// PageSchemaOption is one <select>/radio/checkbox choice as the live DOM shows it.
type PageSchemaOption struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// PageSchemaItem is one rendered form item (kind, value, options, visibility, lock, required).
// Port of each object returned by transport._SCHEMA_JS / read_page_schema.
type PageSchemaItem struct {
	ID        string             `json:"id"`
	Kind      string             `json:"kind"`
	Value     string             `json:"value"`
	Options   []PageSchemaOption `json:"options"`
	Visible   bool               `json:"visible"`
	Readonly  bool               `json:"readonly"`
	Required  bool               `json:"required"`
	Label     string             `json:"label"`
	MaxLength *int               `json:"max_length"`
	// Display: the text a display-only item shows (kind "display"), e.g. a city
	// name where Value holds its code.
	Display string `json:"display,omitempty"`
}

// PagePrompt is one CDC *_LABEL prompt item as the wrapper presents it.
// Port of transport._PROMPT_JS. A nil map entry (or Present=false from diagnostics)
// means the id is absent from this render's markup — expected for most prompts on
// most occupations (server-rendered per saved occupation).
type PagePrompt struct {
	Present bool   `json:"present"`
	Visible bool   `json:"visible"`
	Text    string `json:"text"`
}

// DomAncestor is one node in the visibility chain for DomDiagnostic.
type DomAncestor struct {
	Tag              string  `json:"tag"`
	ID               *string `json:"id"`
	Cls              *string `json:"cls"`
	Display          string  `json:"display"`
	Visibility       string  `json:"visibility"`
	Opacity          string  `json:"opacity"`
	HiddenAttr       bool    `json:"hidden_attr"`
	AriaHidden       *string `json:"aria_hidden"`
	OffsetParentNull bool    `json:"offset_parent_null"`
	Rects            int     `json:"rects"`
}

// DomHider names the ancestor (if any) that took the item out of layout.
type DomHider struct {
	Tag        string  `json:"tag"`
	ID         *string `json:"id"`
	Cls        *string `json:"cls"`
	Display    string  `json:"display"`
	Visibility string  `json:"visibility"`
}

// DomDiagnostic is every visibility measure for one item, side by side — no verdict.
// Port of transport._DOM_DIAG_JS / read_dom_diagnostics.
type DomDiagnostic struct {
	Present               bool          `json:"present"`
	Tag                   string        `json:"tag,omitempty"`
	Type                  *string       `json:"type,omitempty"`
	Cls                   *string       `json:"cls,omitempty"`
	OwnText               string        `json:"own_text,omitempty"`
	Value                 string        `json:"value,omitempty"`
	LabelText             string        `json:"label_text,omitempty"`
	LabelPresent          bool          `json:"label_present,omitempty"`
	SelfOffsetParentNull  bool          `json:"self_offset_parent_null,omitempty"`
	SelfRects             int           `json:"self_rects,omitempty"`
	WrapperFound          bool          `json:"wrapper_found,omitempty"`
	WrapperTag            *string       `json:"wrapper_tag,omitempty"`
	WrapperCls            *string       `json:"wrapper_cls,omitempty"`
	WrapperOffsetParentNull *bool       `json:"wrapper_offset_parent_null,omitempty"`
	WrapperRects          *int          `json:"wrapper_rects,omitempty"`
	PromptJSVerdict       bool          `json:"prompt_js_verdict,omitempty"`
	HiddenBy              *DomHider     `json:"hidden_by,omitempty"`
	Chain                 []DomAncestor `json:"chain,omitempty"`
}
