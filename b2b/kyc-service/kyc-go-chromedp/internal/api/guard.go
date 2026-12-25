package api

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What every request and answer of the KYC API gets, and the limit on wrong API keys (security checklist,
// 2026-12-25; the Broker API's twins are internal/httpguard and internal/partner/auth_guard.go).

// maxAnyBody is the largest request any route takes: a document, base64-encoded (maxStepBody), and its JSON.
// Routes that read less say so themselves. Without it the plain JSON routes read whatever nginx let through.
const maxAnyBody = maxStepBody + 1<<20

// smallBody is for the routes whose body is a few fields.
const smallBody = 64 << 10

func baseline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), payment=(), usb=()") // the camera is for liveness
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			h.Set("Cache-Control", "no-store") // a person's application: no browser or proxy keeps it
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxAnyBody)
		}
		next.ServeHTTP(w, r)
	})
}

// ── the visitor's address ──────────────────────────────────────────────────

// edge is nginx on the Docker network, this machine, and Cloudflare (https://www.cloudflare.com/ips-v4 and
// -v6; the same list as the Broker API's internal/config/proxies.go).
var edge = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7",
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18",
		"190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
		"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22", "2400:cb00::/32", "2606:4700::/32", "2803:f800::/32",
		"2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func fromEdge(ip netip.Addr) bool {
	for _, p := range edge {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// visitor is the address a request came from: X-Forwarded-For read from the right, past our own proxies, to the
// first address that is not one of them. What the caller wrote in the header itself is further left and never
// reached. (chi's RealIP, used until 2026-12-25, believed True-Client-IP and X-Real-IP from anybody; nothing
// read its answer then.)
func visitor(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && fromEdge(ip.Unmap()); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = next
	}
	return ip.Unmap().String()
}

// ── wrong API keys ─────────────────────────────────────────────────────────

// A wrong or unknown key costs a bcrypt check (50 to 100 ms), and nothing counted them: one address could try
// secrets without end, or keep the CPU busy. 30 in 5 minutes from one address, then 429 before any work, for
// a right key from there too. A partner whose key is right is never counted.
const (
	wrongKeyMax    = 30
	wrongKeyWindow = 5 * time.Minute
)

type wrongKeys struct {
	mu sync.Mutex
	m  map[string][]time.Time
	n  int
}

// wait is how long the address must wait; 0 when it may go on.
func (k *wrongKeys) wait(ip string, now time.Time) time.Duration {
	k.mu.Lock()
	defer k.mu.Unlock()
	var keep []time.Time
	for _, t := range k.m[ip] {
		if now.Sub(t) < wrongKeyWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(k.m, ip)
		return 0
	}
	k.m[ip] = keep
	if len(keep) < wrongKeyMax {
		return 0
	}
	return keep[0].Add(wrongKeyWindow).Sub(now)
}

func (k *wrongKeys) add(ip string, now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string][]time.Time{}
	}
	k.m[ip] = append(k.m[ip], now)
	if k.n++; k.n%1000 == 0 { // drop addresses that went quiet
		for a, ts := range k.m {
			if now.Sub(ts[len(ts)-1]) >= wrongKeyWindow {
				delete(k.m, a)
			}
		}
	}
}

// refused answers 429 and returns true when the address has tried too many wrong keys.
func (k *wrongKeys) refused(w http.ResponseWriter, ip string) bool {
	wait := k.wait(ip, time.Now())
	if wait <= 0 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	writeErr(w, http.StatusTooManyRequests, "PYPSX-2904", "Too many requests with a wrong or unknown API key from this address. Try again later.")
	return true
}
