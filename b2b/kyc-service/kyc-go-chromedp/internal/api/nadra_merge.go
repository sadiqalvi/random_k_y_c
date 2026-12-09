package api

import (
	"fmt"
	"strings"
)

// mergeCDCValue is the form-first merge (KYC overhaul 4.3, refined at Gate 6 by the
// owner, 2026-11-27). CDC's value for an item (NADRA's prefill on 52.1, or an item
// CDC's own page draws) arrives after the person may already have typed an answer:
//
//   - an item CDC does NOT lock: what the person typed is kept, untouched; an empty
//     field takes CDC's value;
//   - an item CDC locks (P52_UIN, P52_MOTHER_NAME, a locked name or date…): CDC's
//     value is what CDC will hold, so it is the value in the read-only box. A
//     different answer the person typed is shown beside it (draft_value: "Updated
//     from NADRA — you previously entered …"), so nobody sees a frozen typo as
//     what is sent. kyc_drafts itself is never written here.
//
// Gate 5 kept the typed answer in a locked box with CDC's beside it; the owner
// reversed that at Gate 6 (a typo in a read-only box looked like the submitted value).
func mergeCDCValue(f *hostedField, cdc any, locked bool) {
	if !locked {
		if !answered(f.Value) {
			f.Value = cdc
		}
		return
	}
	f.Readonly, f.CDCLocked = true, true
	if !answered(cdc) {
		if !answered(f.Value) {
			f.Value = cdc
		}
		return // CDC locks an empty box: nothing better to show than what was typed
	}
	if answered(f.Value) && !sameAnswer(f.Value, cdc) {
		f.DraftValue = f.Value
	}
	f.Value = cdc
}

// answered: a value the person gave (an empty or blank string is not one).
func answered(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(x) != ""
	}
	return true
}

func sameAnswer(a, b any) bool {
	norm := func(v any) string { return strings.ToUpper(strings.Join(strings.Fields(fmt.Sprint(v)), " ")) }
	return norm(a) == norm(b)
}
