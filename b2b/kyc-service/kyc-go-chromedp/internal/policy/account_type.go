// Package policy holds product rules which workflow repairs cannot override.
package policy

import (
	"encoding/json"
	"errors"
	"strings"
)

// The two CDC account types pyPSX opens (owner, 2026-11-12: "allow the creation
// of normal account as well"; from 2026-10-22 to 2026-11-12 only Sahulat).
const (
	Sahulat = "ASN"
	Normal  = "NOR"
	// AccountType is the type an application gets when none is asked for.
	AccountType = Sahulat
)

var ErrAccountType = errors.New("account_type must be ASN (Sahulat) or NOR (Normal)")

// Normalize turns an account type as a partner or a person may write it into
// CDC's code: "" stays "" (not chosen), Sahulat/Asaan/ASN is ASN, Normal/NOR
// is NOR. Anything else is ErrAccountType.
func Normalize(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "":
		return "", nil
	case Sahulat, "SAHULAT", "ASAAN", "ASAAN/SAHULAT":
		return Sahulat, nil
	case Normal, "NORMAL":
		return Normal, nil
	}
	return "", ErrAccountType
}

// CheckType accepts an omitted type and the two CDC types.
func CheckType(value string) error {
	_, err := Normalize(value)
	return err
}

// Of is the type an application is opened as: its own, else the default.
func Of(stored string) string {
	if t, err := Normalize(stored); err == nil && t != "" {
		return t
	}
	return AccountType
}

// Label is the account type in words, as CDC and the hosted page name it.
func Label(t string) string {
	if Of(t) == Normal {
		return "Normal"
	}
	return "Sahulat"
}

// CheckPayload covers nested draft answers and Go-style AccountType spellings,
// including generic step endpoints: every account type named in a request must
// be one of the two. Invalid JSON is left to request validation.
func CheckPayload(raw []byte) error {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	var walk func(any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			for key, val := range x {
				k := strings.ToLower(strings.ReplaceAll(key, "_", ""))
				if strings.HasSuffix(k, "accounttype") {
					s, ok := val.(string)
					if !ok {
						return ErrAccountType
					}
					if err := CheckType(s); err != nil {
						return err
					}
				}
				if err := walk(val); err != nil {
					return err
				}
			}
		case []any:
			for _, val := range x {
				if err := walk(val); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(value)
}
