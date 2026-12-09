package webhooks

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// ErrBlockedAddress: the webhook's host is (or resolves to) an address a partner may not
// make pyPSX call: this machine, a private network, the cloud's metadata service.
var ErrBlockedAddress = errors.New("webhook address is not a public address")

// blocked are the ranges a webhook never reaches outside the dev toggle.
var blocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
		"192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "100::/64", "2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// PublicAddr reports whether ip is outside every blocked range (an IPv4-mapped IPv6 address
// is judged as its IPv4 address).
func PublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// DevAllowPrivate is the dev-only toggle (KYC_WEBHOOK_DEV_ALLOW_PRIVATE=on): webhooks may go
// to localhost and private addresses, over http. It is honoured only when this kyc-api or
// kyc-worker names a hosted page on a machine's own address (KYC_HOSTED_ORIGIN http://
// localhost, 127.0.0.1 or [::1]): never on kyc.pypsx.com, and never when the origin is unset
// (kyc-worker needs no origin otherwise, so a production worker env file that copied the
// toggle line without one still blocks them).
func DevAllowPrivate() bool {
	if os.Getenv("KYC_WEBHOOK_DEV_ALLOW_PRIVATE") != "on" {
		return false
	}
	origin := os.Getenv("KYC_HOSTED_ORIGIN")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// CheckURL is the rule a webhook address is saved by: https (http only with the dev toggle),
// a host name, no user name or password in it, no fragment, at most 2048 characters. An IP
// literal must be public. A host name is judged again by the address it resolves to at each
// delivery (Client), so a name pointed at a private address later is still refused.
func CheckURL(raw string, allowPrivate bool) error {
	if len(raw) > 2048 {
		return errors.New("at most 2048 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return errors.New("an absolute https address")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && allowPrivate:
	default:
		return errors.New("an https address")
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowPrivate && !PublicAddr(ip) {
			return ErrBlockedAddress
		}
		return nil
	}
	if !allowPrivate && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") || !strings.Contains(host, ".")) {
		return ErrBlockedAddress
	}
	return nil
}

// Client is the delivery client: 10-second timeout, no redirects (a 3xx is a failed
// attempt), no proxy from the environment, and a dialer that refuses a blocked address after
// resolution, at connect time (no DNS rebinding between a check and the connection).
func Client(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return ErrBlockedAddress
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !PublicAddr(ip) {
			return ErrBlockedAddress
		}
		return nil
	}}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           func(ctx context.Context, n, a string) (net.Conn, error) { return d.DialContext(ctx, n, a) },
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
