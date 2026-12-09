package steps

import (
	"encoding/json"
	"fmt"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// parsePageSchemaJSON unmarshals the JSON array produced by schemaJS.
// Split from evaluate so unit tests cover parsing without a browser.
func parsePageSchemaJSON(raw json.RawMessage) ([]cgp.PageSchemaItem, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var items []cgp.PageSchemaItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse page schema: %w", err)
	}
	return items, nil
}

// parsePagePromptsJSON unmarshals {id: prompt|null} from promptJS.
func parsePagePromptsJSON(raw json.RawMessage) (map[string]*cgp.PagePrompt, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]*cgp.PagePrompt{}, nil
	}
	var out map[string]*cgp.PagePrompt
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("parse page prompts: %w", err)
	}
	if out == nil {
		out = map[string]*cgp.PagePrompt{}
	}
	return out, nil
}

// parseDomDiagnosticsJSON unmarshals {id: diagnostic} from domDiagJS.
func parseDomDiagnosticsJSON(raw json.RawMessage) (map[string]cgp.DomDiagnostic, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]cgp.DomDiagnostic{}, nil
	}
	var out map[string]cgp.DomDiagnostic
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("parse dom diagnostics: %w", err)
	}
	if out == nil {
		out = map[string]cgp.DomDiagnostic{}
	}
	return out, nil
}
