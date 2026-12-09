package contracts

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func p50(step string, items map[string]string) Reading {
	return Reading{Page: "50", Step: step, Items: items}
}

func checkStatus(r Result, name string) string {
	for _, c := range r.Checks {
		if c.Name == name {
			return c.Status
		}
	}
	return ""
}

// step_advanced: Sahulat step 1 is proven by CDC moving the applicant to step 2,
// and only by that (E1/D5).
func TestEvaluateStepAdvanced(t *testing.T) {
	s := Baseline()
	moved := s.Evaluate("50", "next", Evidence{AccountType: "ASN", Answered: true, Redirect: &Location{Page: "50", Step: "50.2"}})
	if moved.Verdict != VerdictProven || moved.BlocksSubmit || !reflect.DeepEqual(moved.Next, []string{"50.2"}) {
		t.Fatalf("moved: %+v", moved)
	}
	kept := s.Evaluate("50", "next", Evidence{AccountType: "ASN", Answered: true, Redirect: &Location{Page: "50", Step: "50.1"}})
	if kept.Verdict != VerdictFailed || !kept.BlocksSubmit {
		t.Fatalf("kept on step 1: %+v", kept)
	}
	// A redirect to the login page (session ended) or none at all says nothing.
	for _, loc := range []*Location{{Page: "9999"}, nil} {
		if r := s.Evaluate("50", "next", Evidence{Answered: true, Redirect: loc}); r.Verdict != VerdictUnread {
			t.Fatalf("redirect %+v: %+v", loc, r)
		}
	}
	// A Sahulat account needs no flag: a step-1 reading with the liveness flag N
	// does not change its verdict.
	r := s.Evaluate("50", "next", Evidence{Answered: true, Redirect: &Location{Page: "50", Step: "50.2"},
		After: []Reading{p50("50.1", map[string]string{"P50_NADRA_VERIFIED_1": "N"})}})
	if r.Verdict != VerdictProven {
		t.Fatalf("Sahulat with N: %+v", r)
	}
}

// item_value: Normal step 1 needs CDC to have moved on, the date locked and the
// liveness flag Y. Each missing part is named.
func TestEvaluateNormalStep1(t *testing.T) {
	s := Baseline()
	ev := func(bio, live string) Evidence {
		items := map[string]string{"P50_ACC_TYPE_CODE": "NOR"}
		if bio != "" {
			items["P50_BIO_CHECK_NADRA_TABLE"] = bio
		}
		if live != "" {
			items["P50_NADRA_VERIFIED_1"] = live
		}
		return Evidence{AccountType: "NOR", Answered: true, Redirect: &Location{Page: "50", Step: "50.2"}, After: []Reading{p50("50.1", items)}}
	}
	if r := s.Evaluate("50", "next", ev("disabled", "Y")); r.Verdict != VerdictProven {
		t.Fatalf("all three: %+v", r)
	}
	r := s.Evaluate("50", "next", ev("disabled", "N"))
	if r.Verdict != VerdictFailed || checkStatus(r, "liveness_done") != StatusFailed || checkStatus(r, "date_locked") != StatusProven {
		t.Fatalf("no liveness: %+v", r)
	}
	r = s.Evaluate("50", "next", ev("enabled", "Y"))
	if r.Verdict != VerdictFailed || checkStatus(r, "date_locked") != StatusFailed {
		t.Fatalf("date open: %+v", r)
	}
	// The flag not drawn on a step-1 reading: missing, so unread, never proven.
	r = s.Evaluate("50", "next", ev("disabled", ""))
	if r.Verdict != VerdictUnread || checkStatus(r, "liveness_done") != StatusMissing {
		t.Fatalf("flag missing: %+v", r)
	}
	// No step-1 reading after the press at all.
	r = s.Evaluate("50", "next", Evidence{AccountType: "NOR", Answered: true, Redirect: &Location{Page: "50", Step: "50.2"}})
	if r.Verdict != VerdictUnread || checkStatus(r, "step_advanced") != StatusProven {
		t.Fatalf("unread: %+v", r)
	}
}

// async_policy: the IBAN flag Y is proven; N is pending, never blocks the submit
// (D4) and goes on to 52.1; a hard-failure pattern would make it failed.
func TestEvaluateIBANAsync(t *testing.T) {
	s := Baseline()
	pre := []Reading{p50("50.4", map[string]string{"P50_BANK_NAME": "Meezan Bank"})}
	after := func(flag string) []Reading {
		return []Reading{p50("50.4", map[string]string{"P50_RAAST_CHECK": flag, "P50_IBAN_STATUS_NON_VER": "IBAN has not been verified. Please input correct IBAN"})}
	}
	for _, acct := range []string{"ASN", "NOR", ""} {
		y := s.Evaluate("50", "verify_iban", Evidence{AccountType: acct, Before: pre, Answered: true, After: after("Y")})
		if y.Verdict != VerdictProven || y.BlocksSubmit {
			t.Fatalf("%s Y: %+v", acct, y)
		}
		n := s.Evaluate("50", "verify_iban", Evidence{AccountType: acct, Before: pre, Answered: true, After: after("N")})
		if n.Verdict != VerdictPending || n.PendingState != "IBAN_PENDING" || n.BlocksSubmit || !reflect.DeepEqual(n.Next, []string{"52.1"}) {
			t.Fatalf("%s N: %+v", acct, n)
		}
		// Not answered yet on the refresh: still does not block (D4).
		u := s.Evaluate("50", "verify_iban", Evidence{AccountType: acct, Before: pre, Answered: true})
		if u.Verdict != VerdictUnread || u.BlocksSubmit {
			t.Fatalf("%s unread: %+v", acct, u)
		}
	}
	// A value other than Y or N is failed, not pending, and a failure blocks: the
	// async rule never softens it (cross-gate audit fix 1, owner 2026-11-27; this
	// asserted BlocksSubmit false until then).
	odd := s.Evaluate("50", "verify_iban", Evidence{Before: pre, Answered: true, After: after("X")})
	if odd.Verdict != VerdictFailed || !odd.BlocksSubmit {
		t.Fatalf("odd flag: %+v", odd)
	}
	// A hard-failure pattern turns N into failed.
	set := mustSet(t, `{"page": "50", "reviewed": "2026-11-26", "actions": {"verify_iban": {"request": "Proceed_RAAST_Verification", "source": "map", "method": "POST", "account_types": ["ASN"],
	  "proof": {"ASN": {"all_of": [{"name": "raast_flag", "mode": "item_value", "read_page": "50", "read_step": "50.4", "item": "P50_RAAST_CHECK", "expected_values": ["Y"], "hard_failure_items": ["P50_IBAN_STATUS_NON_VER"], "hard_failure_patterns": ["does not match"]}],
	  "async_policy": {"check": "raast_flag", "pending_when": "N", "pending_state": "IBAN_PENDING", "blocks_submit": false}}}, "why": "test"}}}`)
	hard := set.Evaluate("50", "verify_iban", Evidence{Answered: true, After: []Reading{p50("50.4", map[string]string{"P50_RAAST_CHECK": "N", "P50_IBAN_STATUS_NON_VER": "Title does NOT MATCH"})}})
	if hard.Verdict != VerdictFailed || !hard.Checks[0].HardFailure || !hard.BlocksSubmit { // a hard failure blocks (audit fix 1)
		t.Fatalf("hard failure: %+v", hard)
	}
}

// preconditions: an empty bank name stops the press; an unknown fact does not.
func TestEvaluatePreconditions(t *testing.T) {
	s := Baseline()
	empty := s.Evaluate("50", "verify_iban", Evidence{Before: []Reading{p50("50.4", map[string]string{"P50_BANK_NAME": " "})}})
	if empty.Verdict != VerdictPreconditionFailed || !empty.BlocksSubmit {
		t.Fatalf("empty bank: %+v", empty)
	}
	noProfile := s.Evaluate("50", "verify_iban", Evidence{State: map[string]bool{"cdc_profile_exists": false}})
	if noProfile.Verdict != VerdictPreconditionFailed {
		t.Fatalf("no profile: %+v", noProfile)
	}
	unknown := s.Evaluate("50", "verify_iban", Evidence{Answered: true, After: []Reading{p50("50.4", map[string]string{"P50_RAAST_CHECK": "Y"})}})
	if unknown.Verdict != VerdictProven || unknown.Preconditions[0].Status != StatusUnknown {
		t.Fatalf("unknown facts: %+v", unknown)
	}
	// A refusal is not a proof of anything.
	if r := s.Evaluate("50", "verify_iban", Evidence{Answered: true, Refused: true}); r.Verdict != VerdictRefused || !r.BlocksSubmit {
		t.Fatalf("refused: %+v", r)
	}
}

// page_opened and login_probe.
func TestEvaluatePageOpened(t *testing.T) {
	s := Baseline()
	home := Reading{Page: "1", Items: map[string]string{}}
	login := Reading{Page: "1", Items: map[string]string{"P9999_USERNAME": ""}}
	if r := s.Evaluate("9999", "LOGIN", Evidence{Answered: true, After: []Reading{home}}); r.Verdict != VerdictProven {
		t.Fatalf("home: %+v", r)
	}
	if r := s.Evaluate("9999", "LOGIN", Evidence{Answered: true, After: []Reading{login}}); r.Verdict != VerdictFailed {
		t.Fatalf("login box on home: %+v", r)
	}
	if r := s.Evaluate("9999", "LOGIN", Evidence{Answered: true, Redirect: &Location{Page: "9999"}}); r.Verdict != VerdictFailed {
		t.Fatalf("back on login: %+v", r)
	}
	if r := s.Evaluate("94", "Submit", Evidence{Answered: true, After: []Reading{home}}); r.Verdict != VerdictProven {
		t.Fatalf("login probe: %+v", r)
	}
	// Required items: page 139's start must draw page 50 with the CNIC.
	if r := s.Evaluate("139", "start", Evidence{Answered: true, After: []Reading{p50("50.1", map[string]string{"P50_UIN": "x"})}}); r.Verdict != VerdictProven {
		t.Fatalf("start: %+v", r)
	}
	if r := s.Evaluate("139", "start", Evidence{Answered: true, After: []Reading{p50("50.1", map[string]string{})}}); r.Verdict != VerdictFailed {
		t.Fatalf("start without the CNIC: %+v", r)
	}
}

// home_row_status: 86 needs page 87 and a submitted row with its reference.
func TestEvaluateHomeRowStatus(t *testing.T) {
	s := Baseline()
	ok := Evidence{Answered: true, Redirect: &Location{Page: "87"}, Home: []HomeRow{{Status: "Approval Pending at Intermediary", HasTransactionID: true}}}
	if r := s.Evaluate("86", "Submit", ok); r.Verdict != VerdictProven || r.BlocksSubmit {
		t.Fatalf("submitted: %+v", r)
	}
	draft := ok
	draft.Home = []HomeRow{{Status: "Draft", HasTransactionID: true}}
	if r := s.Evaluate("86", "Submit", draft); r.Verdict != VerdictFailed {
		t.Fatalf("draft row: %+v", r)
	}
	noRef := ok
	noRef.Home = []HomeRow{{Status: "Approval Pending at Intermediary"}}
	if r := s.Evaluate("86", "Submit", noRef); r.Verdict != VerdictFailed {
		t.Fatalf("no reference: %+v", r)
	}
	elsewhere := ok
	elsewhere.Redirect = &Location{Page: "86"}
	if r := s.Evaluate("87", "congratulation", elsewhere); r.Verdict != VerdictFailed {
		t.Fatalf("no congratulation: %+v", r)
	}
	if r := s.Evaluate("86", "Submit", Evidence{Answered: true, Redirect: &Location{Page: "87"}}); r.Verdict != VerdictUnread {
		t.Fatalf("home not read: %+v", r)
	}
	// Idempotency: a submission CDC already holds stops the press.
	if r := s.Evaluate("86", "Submit", Evidence{State: map[string]bool{"no_active_submission": false}}); r.Verdict != VerdictPreconditionFailed {
		t.Fatalf("second submit: %+v", r)
	}
}

// readback_match, the hub modes, success_message and no_refusal.
func TestEvaluateOtherModes(t *testing.T) {
	s := Baseline()
	read := Reading{Page: "52", Step: "52.1", Items: map[string]string{"P52_FULL_NAME": "NADRA NAME", "P52_GENDER": "M"}, Locked: map[string]bool{"P52_FULL_NAME": true}}
	sent := map[string]string{"P52_FULL_NAME": "typed name", "P52_GENDER": "M"}
	if r := s.Evaluate("52", "Save_as_Draft_Personal", Evidence{Answered: true, After: []Reading{read}, Sent: sent}); r.Verdict != VerdictProven {
		t.Fatalf("readback with a locked name: %+v", r)
	}
	sent["P52_GENDER"] = "F"
	r := s.Evaluate("52", "Save_as_Draft_Personal", Evidence{Answered: true, After: []Reading{read}, Sent: sent})
	if r.Verdict != VerdictFailed || r.Checks[0].Item != "P52_GENDER" || r.Checks[0].Got != "" {
		t.Fatalf("readback mismatch (and no value in the result): %+v", r)
	}
	if r := s.Evaluate("56", "upload_commit", Evidence{Answered: true, Slot: "69", Hub: map[string]bool{"69": true}}); r.Verdict != VerdictProven {
		t.Fatalf("listed: %+v", r)
	}
	if r := s.Evaluate("56", "upload_commit", Evidence{Answered: true, Slot: "69", Hub: map[string]bool{"69": false}}); r.Verdict != VerdictFailed {
		t.Fatalf("not listed: %+v", r)
	}
	if r := s.Evaluate("56", "upload_delete", Evidence{Answered: true, Slot: "69", Hub: map[string]bool{"69": false}}); r.Verdict != VerdictProven {
		t.Fatalf("deleted: %+v", r)
	}
	if r := s.Evaluate("50", "send_email", Evidence{Answered: true, Message: "OTP has been sent to your email"}); r.Verdict != VerdictProven {
		t.Fatalf("message: %+v", r)
	}
	if r := s.Evaluate("50", "send_email", Evidence{Answered: true}); r.Verdict != VerdictFailed {
		t.Fatalf("no message: %+v", r)
	}
	if r := s.Evaluate("56", "upload_attach", Evidence{Answered: true}); r.Verdict != VerdictProven {
		t.Fatalf("attached: %+v", r)
	}
	if r := s.Evaluate("56", "upload_attach", Evidence{}); r.Verdict != VerdictUnread {
		t.Fatalf("not answered: %+v", r)
	}
	if r := s.Evaluate("50", "no_such_action", Evidence{Answered: true}); r.Verdict != VerdictUnread || !r.BlocksSubmit {
		t.Fatalf("no contract: %+v", r)
	}
}

// A result carries CDC's flag codes, masked, and never a person's value.
func TestResultIsMasked(t *testing.T) {
	r := Baseline().Evaluate("113", "Save", Evidence{AccountType: "NOR", Answered: true,
		After: []Reading{p50("50.1", map[string]string{"P50_ACC_TYPE_CODE": "someone@example.com 4210112345678"})}})
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "example.com") || strings.Contains(string(b), "4210112345678") {
		t.Fatalf("unmasked: %s", b)
	}
}

func mustSet(t *testing.T, raw string) *Set {
	t.Helper()
	s, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Cross-gate audit fix 1: the async policy lets only pending and unread go on; an
// explicit failure blocks, on every account type.
func TestAsyncNeverSoftensAFailure(t *testing.T) {
	s := Baseline()
	pre := []Reading{p50("50.4", map[string]string{"P50_BANK_NAME": "Meezan Bank"})}
	for _, acct := range []string{"ASN", "NOR"} {
		f := s.Evaluate("50", "verify_iban", Evidence{AccountType: acct, Before: pre, Answered: true, After: []Reading{p50("50.4", map[string]string{"P50_RAAST_CHECK": "X"})}})
		if f.Verdict != VerdictFailed || !f.BlocksSubmit {
			t.Fatalf("%s failed must block: %+v", acct, f)
		}
		p := s.Evaluate("50", "verify_iban", Evidence{AccountType: acct, Before: pre, Answered: true, After: []Reading{p50("50.4", map[string]string{"P50_RAAST_CHECK": "N"})}})
		if p.Verdict != VerdictPending || p.BlocksSubmit {
			t.Fatalf("%s pending must not block (D4): %+v", acct, p)
		}
	}
}
