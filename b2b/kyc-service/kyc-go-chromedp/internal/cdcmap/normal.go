package cdcmap

import (
	"context"
	"regexp"
	"strings"
)

// The Normal account in the map (owner, 2026-11-06: "we need to include the
// normal account as well"). CDC draws the same pages for both account types, so
// a Normal account is not a second map. What differs is kept beside the Sahulat
// shape, never over it:
//
//   - a control's shape on a Normal account is a variant under "NOR:<step>"
//     (VariantKey); a Sahulat reading never looks at those;
//   - the documents CDC asks for by account type are Page.Documents on page 56;
//   - a change seen only on a Normal account carries Change.Account and holds
//     nobody: pyPSX opens Sahulat accounts only, so no job can be on that path.
//
// Read live 2026-11-06, test account 9899 switched from Sahulat to Normal with
// the same answers: page 50 then showed biometric and mobile as needed (both were
// verified as Sahulat), page 52.1 the place of birth, page 54.1 the industry and
// another income list, 55.1 the Next_FATCA button, and the hub a required page 73.

// WalkCannotRead says why the read-only walk does not open a page (owner,
// 2026-11-02: the coverage table listed them as "not read" with no reason). Reaching
// them means sending something to CDC, or a test account whose answers make CDC show
// them. Sources: CDC_PROTECTED.md D7/D8 and AI_REWORK_BUILD_LOG.md (2026-10-30 walk).
var WalkCannotRead = map[string]string{
	"65":  "Read by the sign-up walk (a fresh test account, KYC_CDC_SIGNUP_WALK_DAYS) or a live sign-up.",
	"66":  "Read by the sign-up walk (a fresh test account, KYC_CDC_SIGNUP_WALK_DAYS) or a live sign-up. The walk stops here: it never enters the codes or presses Register.",
	"139": "Opens only when a new CDC account presses Create Profile, which needs a finished sign-up: both codes entered and Register pressed. Read by a live job for a new account.",
	"86":  "Opens from page 62's Submit Profile, which records a broker request on CDC, or for an application reopened for a correction. The walk does not press it.",
	"90":  "Opens from page 86 on an application in that state. CDC's hub has not linked it since 2026-10-30.",
	"73":  "CDC lists this document only on a Normal account whose occupation needs proof. Read on the Normal test account.",
	"74":  "CDC lists this document only on a Normal account of a retired applicant. Read when the Normal test account has the profile retired.",
	"76":  "CDC lists this document only after a FATCA US person Yes, on both account types. Read on an account with that answer.",
	"81":  "CDC lists this CZ-50 form only for zakat non-deductible. Read on an account with that answer.",
	"82":  "CDC lists this affidavit only for zakat not applicable. Read on an account with that answer.",
	"146": "CDC links this affidavit from 54.4 only for zakat not applicable. Read on an account with that answer.",
}

// AccountNormal is CDC's code for a Normal account (P113_ACCOUNT_TYPE).
const AccountNormal = "NOR"

const normalPrefix = AccountNormal + ":"

// VariantKey is where Field.Variants keeps a control's shape for an account
// type at a step. Only Normal has its own key; "" and ASN use the step itself, so
// every variant the map held before 2026-11-06 stays as it was.
func VariantKey(account, step string) string {
	if strings.EqualFold(strings.TrimSpace(account), AccountNormal) && step != "" {
		return normalPrefix + step
	}
	return step
}

// PlainStep is a variant key without its account type.
func PlainStep(key string) string { return strings.TrimPrefix(key, normalPrefix) }

// IsNormalStep reports a variant key on a Normal account.
func IsNormalStep(key string) bool { return strings.HasPrefix(key, normalPrefix) }

var variantKeyFormat = regexp.MustCompile(`^(?:NOR:)?[0-9]+(?:\.[0-9]+)?$`)

// Document rule values: what CDC does with a document on an account type.
const (
	DocumentRequired = "required" // listed and required when it applies
	DocumentOptional = "optional" // listed, not required
	DocumentAbsent   = "absent"   // never listed on this account type
)

// DocumentRule is one row of CDC's document list (page 56). When says which
// answers make CDC list it; empty means every applicant of that account type, so
// a missing row is a change. Unknown ("") is no rule yet: nothing is compared.
//
// The fields after When are pyPSX's own reading of it, for the person's page
// (owner, 2026-11-30, Phase A3: one rule source, reference.DocumentRules). They are
// not compared with CDC's hub (documentChanges reads the four above only).
//   - Label: the document's name on pyPSX's pages.
//   - Ask "required": pyPSX asks for it on both types whatever the type's word
//     (the signature: CDC makes it optional on Sahulat until page 50 is done).
//   - RequiredWhen: When as answers: required when any group holds, every
//     condition in a group holding. Keys are section.group.key of the form (or
//     mobile_owner.belongs_to); values compare as text, as a field's show_if.
//   - NormalRequiredWhen, RequiredLabel: pyPSX's named documents in CDC's optional
//     "other" slots on a Normal account (fund provider, student card).
type DocumentRule struct {
	Kind               string         `json:"kind,omitempty"`
	Sahulat            string         `json:"sahulat,omitempty"`
	Normal             string         `json:"normal,omitempty"`
	When               string         `json:"when,omitempty"`
	Label              string         `json:"label,omitempty"`
	Ask                string         `json:"ask,omitempty"`
	RequiredWhen       [][]AnswerCond `json:"required_when,omitempty"`
	NormalRequiredWhen [][]AnswerCond `json:"normal_required_when,omitempty"`
	RequiredLabel      string         `json:"required_label,omitempty"`
}

// AnswerCond holds when the answer named Key is one of In (or none of NotIn).
type AnswerCond struct {
	Key   string   `json:"key"`
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

// ForAccount is the rule's word for an account type (required, optional, absent, "").
func (r DocumentRule) ForAccount(account string) string { return r.forAccount(account) }

func (r DocumentRule) forAccount(account string) string {
	if strings.EqualFold(account, AccountNormal) {
		return r.Normal
	}
	return r.Sahulat
}

// ObservedDocument is one row of the hub's document list: its page, whether CDC
// requires it, and CDC's label with digits and emails masked. Never a file name.
type ObservedDocument struct {
	Page     string `json:"page"`
	Required bool   `json:"required"`
	Label    string `json:"label,omitempty"`
}

// documentChanges compares the hub's list with the map (owner, 2026-11-06: a
// Normal account means more proofs, and the agents must see when CDC changes
// them). A row with no page id is CDC's own (a heading); it is not compared.
func documentChanges(p Page, o Observation) []Change {
	if len(p.Documents) == 0 || len(o.Documents) == 0 {
		return nil
	}
	var out []Change
	seen := map[string]bool{}
	for _, d := range o.Documents {
		if d.Page == "" {
			continue
		}
		seen[d.Page] = true
		rule, ok := p.Documents[d.Page]
		if !ok {
			out = append(out, Change{Kind: "document_added", Control: d.Page})
			continue
		}
		switch rule.forAccount(o.AccountType) {
		case DocumentAbsent:
			out = append(out, Change{Kind: "document_rule_changed", Control: d.Page})
		case DocumentRequired:
			if !d.Required {
				out = append(out, Change{Kind: "document_rule_changed", Control: d.Page})
			}
		case DocumentOptional:
			if d.Required {
				out = append(out, Change{Kind: "document_rule_changed", Control: d.Page})
			}
		}
	}
	for page, rule := range p.Documents {
		if !seen[page] && rule.When == "" && rule.forAccount(o.AccountType) == DocumentRequired {
			out = append(out, Change{Kind: "document_rule_changed", Control: page})
		}
	}
	return out
}

type accountTypeKey struct{}

// WithAccountType tells the observer which account type CDC showed for this
// session, so its readings are compared with that type's shape. Unset: Sahulat,
// the only type a live job can be on.
func WithAccountType(ctx context.Context, account string) context.Context {
	return context.WithValue(ctx, accountTypeKey{}, strings.ToUpper(strings.TrimSpace(account)))
}

// AccountTypeFrom is the account type WithAccountType set, "" when none.
func AccountTypeFrom(ctx context.Context) string {
	v, _ := ctx.Value(accountTypeKey{}).(string)
	return v
}

type submittedKey struct{}

// WithSubmitted tells the observer that CDC's home shows a submitted application
// for this session (Observation.Submitted). Unset: not submitted.
func WithSubmitted(ctx context.Context, submitted bool) context.Context {
	return context.WithValue(ctx, submittedKey{}, submitted)
}

// SubmittedFrom is what WithSubmitted set, false when nothing did.
func SubmittedFrom(ctx context.Context) bool {
	v, _ := ctx.Value(submittedKey{}).(bool)
	return v
}
