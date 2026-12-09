// Package workflow validates immutable, content-addressed repair candidates.
// It is deliberately separate from live CDC execution during shadow evaluation.
package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// A Rule identifies one existing Go handler action. Repairs cannot add actions,
// alter account policy, or remove the expected success condition.
type Rule struct {
	ID       string `json:"id"`
	Page     string `json:"page"`
	Selector string `json:"selector"`
	Success  string `json:"success"`
}
type Definition struct {
	AccountType string `json:"account_type"`
	Rules       []Rule `json:"rules"`
}

var token = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_:-]{0,95}$`)
var selector = regexp.MustCompile(`^#[A-Za-z][A-Za-z0-9_-]{0,95}$`)

func (d Definition) Validate() error {
	if d.AccountType != "ASN" || len(d.Rules) == 0 || len(d.Rules) > 100 {
		return errors.New("invalid Sahulat workflow")
	}
	seen := map[string]bool{}
	for _, r := range d.Rules {
		if !token.MatchString(r.ID) || !token.MatchString(r.Page) || !selector.MatchString(r.Selector) || !token.MatchString(r.Success) || seen[r.ID] {
			return errors.New("invalid or duplicate workflow rule")
		}
		seen[r.ID] = true
	}
	return nil
}
func (d Definition) Version() string {
	b, _ := json.Marshal(d)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Patch can only change an existing selector. Workflow/consent/verification
// changes require a code PR, never a model-generated arbitrary JSON patch.
type Patch struct {
	BaseVersion string `json:"base_version"`
	RuleID      string `json:"rule_id"`
	Selector    string `json:"selector"`
}

func DecodePatch(raw []byte) (Patch, error) {
	var p Patch
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return p, errors.New("trailing patch data")
	}
	return p, nil
}
func Apply(base Definition, p Patch) (Definition, error) {
	if err := base.Validate(); err != nil {
		return Definition{}, err
	}
	if p.BaseVersion != base.Version() {
		return Definition{}, errors.New("stale patch base")
	}
	if !selector.MatchString(p.Selector) {
		return Definition{}, errors.New("only a single ID selector can be repaired")
	}
	out := base
	out.Rules = append([]Rule(nil), base.Rules...)
	for i := range out.Rules {
		if out.Rules[i].ID == p.RuleID {
			out.Rules[i].Selector = p.Selector
			return out, out.Validate()
		}
	}
	return Definition{}, fmt.Errorf("unknown rule %q", p.RuleID)
}

// Evidence contains structural identifiers only. Do not add raw HTML, free-form
// portal text, values, URLs, network bodies or applicant answers to this type.
type Evidence struct {
	BaseVersion string   `json:"base_version"`
	RuleID      string   `json:"rule_id"`
	ControlIDs  []string `json:"control_ids"`
}

func (e Evidence) Validate(d Definition) error {
	if e.BaseVersion != d.Version() || len(e.ControlIDs) == 0 || len(e.ControlIDs) > 100 {
		return errors.New("invalid evidence")
	}
	found := false
	for _, r := range d.Rules {
		if r.ID == e.RuleID {
			found = true
		}
	}
	if !found {
		return errors.New("unknown evidence rule")
	}
	for _, id := range e.ControlIDs {
		if !token.MatchString(id) {
			return errors.New("invalid control identifier")
		}
	}
	return nil
}

// Verify must execute the candidate against an independent fixture/canary and
// check postconditions. A model's own claim of success is never verification.
type Verify func(Definition) error

func Propose(base Definition, e Evidence, raw []byte) (Definition, error) {
	if err := e.Validate(base); err != nil {
		return Definition{}, err
	}
	p, err := DecodePatch(raw)
	if err != nil {
		return Definition{}, err
	}
	if p.RuleID != e.RuleID {
		return Definition{}, errors.New("repair targets a different incident")
	}
	allowed := false
	for _, id := range e.ControlIDs {
		if p.Selector == "#"+id {
			allowed = true
		}
	}
	if !allowed {
		return Definition{}, errors.New("selector absent from observed controls")
	}
	d, err := Apply(base, p)
	if err != nil {
		return Definition{}, err
	}
	return d, nil
}
func Candidate(base Definition, e Evidence, raw []byte, verify Verify) (Definition, error) {
	d, err := Propose(base, e, raw)
	if err != nil {
		return Definition{}, err
	}
	if verify == nil {
		return Definition{}, errors.New("independent verifier required")
	}
	if err := verify(d); err != nil {
		return Definition{}, fmt.Errorf("candidate verification: %w", err)
	}
	return d, nil
}
