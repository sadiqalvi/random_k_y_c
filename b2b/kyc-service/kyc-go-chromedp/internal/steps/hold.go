package steps

import (
	"os"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Two holds for test identities, both lists of CNICs (comma-separated) kept in
// the laptop's local settings, never in git, and read on each call:
//
//   - KYC_HOLD_SUBMIT_CNICS: never submitted. Answers and documents are saved on
//     CDC; CDC's declaration (page 86, the final submit) and the broker request
//     (page 62) are never sent. The identity stays at the form_saved stage.
//   - KYC_HOLD_BROKER_CNICS: the broker request (page 62) is never sent. Where
//     CDC still offers its declaration first (the old order) the application is
//     submitted and stops at page 62; since 2026-10-30 CDC takes the broker request
//     with the submit (page 62's "Submit Profile"), so there it is not submitted.
//
// Owner, 2026-10-29: first page 62 only, then "only this cnic should not be
// submitted"; 2026-10-30: back to page 62 only, so the identity reaches
// "approved" for the repair plan's page 62 proofs.

// Held reports whether this CNIC is never submitted (KYC_HOLD_SUBMIT_CNICS).
func Held(cnic string) bool { return listed("KYC_HOLD_SUBMIT_CNICS", cnic) }

// BrokerHeld reports whether this CNIC's broker request (page 62) is never sent:
// a broker-only hold, or a never-submitted one.
func BrokerHeld(cnic string) bool { return Held(cnic) || listed("KYC_HOLD_BROKER_CNICS", cnic) }

func listed(env, cnic string) bool {
	want := cgp.Digits(cnic)
	if want == "" {
		return false
	}
	for _, c := range strings.Split(os.Getenv(env), ",") {
		if cgp.Digits(c) == want {
			return true
		}
	}
	return false
}

// heldDetail is what a never-submitted identity's steps report (no CNIC in it).
const heldDetail = "Held for testing (KYC_HOLD_SUBMIT_CNICS): the answers and documents are saved on CDC; the application is not submitted and no broker request is sent."

// brokerHeldDetail is what a held broker request reports (no CNIC in it).
const brokerHeldDetail = "Held for testing (KYC_HOLD_BROKER_CNICS): no broker request is sent. CDC now takes the broker request with the submit, so the application is saved on CDC but not submitted."

// HeldCount is how many CNICs are never submitted (logged at start, never the CNICs).
func HeldCount() int { return count("KYC_HOLD_SUBMIT_CNICS") }

// BrokerHeldCount is how many CNICs are held at page 62 only.
func BrokerHeldCount() int { return count("KYC_HOLD_BROKER_CNICS") }

func count(env string) int {
	n := 0
	for _, c := range strings.Split(os.Getenv(env), ",") {
		if len(cgp.Digits(c)) == 13 {
			n++
		}
	}
	return n
}
