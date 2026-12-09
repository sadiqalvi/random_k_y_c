package custody

import (
	"net/url"
	"os"
)

// DevAcceptAnyCode is a local-testing switch (owner, 2026-12-05: "make it so that i can enter any
// random value and it works ... this is for test only"): any six digits pass as the pyPSX email
// code, so the hosted page can be walked on a laptop without reading the code from the mail sink.
// Honoured only with KYC_DEV_ACCEPT_ANY_CODE=on and a hosted page on this machine's own address
// (KYC_HOSTED_ORIGIN http://localhost, 127.0.0.1 or [::1]), the same guard as the webhook dev
// toggle (webhooks.DevAllowPrivate): never on kyc.pypsx.com, never with the origin unset. Read at
// each check, so a test can set it.
func DevAcceptAnyCode() bool {
	if os.Getenv("KYC_DEV_ACCEPT_ANY_CODE") != "on" {
		return false
	}
	u, err := url.Parse(os.Getenv("KYC_HOSTED_ORIGIN"))
	if err != nil || u.Scheme != "http" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func sixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
