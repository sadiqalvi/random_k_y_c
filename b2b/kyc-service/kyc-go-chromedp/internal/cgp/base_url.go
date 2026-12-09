package cgp

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// DefaultBaseURL is CDC's portal. It is the only address a production worker
// ever uses: every other one must pass CDCBaseURL's two locks.
const DefaultBaseURL = "https://www.asaanconnect.com"

// DefaultHost is DefaultBaseURL's host (the cookie domain when a base URL has none).
const DefaultHost = "www.asaanconnect.com"

// The two settings of the override (ERRATA E20, owner 2026-11-27, Gate 3 item 3).
const (
	EnvCDCBaseURL   = "KYC_CDC_BASE_URL"
	EnvAllowFakeCDC = "KYC_ALLOW_FAKE_CDC"
)

// CDCBaseURL is the one place a worker learns where CDC is. Why it is locked
// twice (owner, 2026-11-27): before Phase 3 the address was only in the code, so
// a worker started anywhere, a rehearsal included, could only reach real CDC
// (E20). An override makes a fake possible, and also makes a typo or a stray
// environment file able to send real applicants' CNICs somewhere else. So:
//
//   - unset (or set to DefaultBaseURL itself): CDC, as before;
//   - anything else needs KYC_ALLOW_FAKE_CDC=true as well, and its host must be
//     loopback (127.0.0.0/8, ::1, localhost, *.localhost) or a one-label name
//     such as a compose service (fake-cdc), which no public resolver answers;
//   - no user, no query, no fragment, no path other than "/"; http or https.
//
// Any other combination is an error, and the worker stops at start on it
// (cmd/worker). KYC_ALLOW_FAKE_CDC alone, without an address, changes nothing.
func CDCBaseURL(getenv func(string) string) (string, error) {
	raw := strings.TrimSpace(getenv(EnvCDCBaseURL))
	allow := strings.TrimSpace(getenv(EnvAllowFakeCDC))
	if raw == "" || strings.TrimRight(raw, "/") == DefaultBaseURL {
		return DefaultBaseURL, nil
	}
	if allow != "true" {
		return "", fmt.Errorf("%s is set to another address but %s is not \"true\": refusing to start (a worker talks to CDC only, unless both are set for a rehearsal)", EnvCDCBaseURL, EnvAllowFakeCDC)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%s is not an absolute URL", EnvCDCBaseURL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%s must be http or https", EnvCDCBaseURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("%s must be scheme://host[:port] only", EnvCDCBaseURL)
	}
	if !localHost(u.Hostname()) {
		return "", fmt.Errorf("%s host is not loopback or a one-label local name: a fake CDC is never on a public host", EnvCDCBaseURL)
	}
	return strings.TrimRight(raw, "/"), nil
}

// localHost: loopback addresses, localhost, *.localhost, or a single DNS label
// (a compose service name). A dotted name or any other IP is refused, even a
// private one: a private address can still be someone else's machine.
func localHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if strings.Contains(h, ".") {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return !strings.HasPrefix(h, "-") && !strings.HasSuffix(h, "-")
}

// EndpointsFromEnv is DefaultEndpoints with CDCBaseURL's address.
func EndpointsFromEnv(getenv func(string) string) (Endpoints, error) {
	e := DefaultEndpoints()
	base, err := CDCBaseURL(getenv)
	if err != nil {
		return e, err
	}
	e.BaseURL = base
	return e, nil
}
