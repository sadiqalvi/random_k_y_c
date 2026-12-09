// Package proxy provides egress-IP diversity (SOP-12 §8.2). CDC blocks by IP, so
// spreading driving sessions across distinct egresses is the higher-priority
// scale lever (the browser pool only spends each IP's budget efficiently).
//
// The one hard rule: a session must NOT change egress IP mid-flow — CGP binds a
// session to more than the cookie, and a mid-flow IP change risks the same hijack
// bounce as handing the cookie to another client. So the Pool assigns a STABLE
// egress per session key (the applicant/CNIC) and only rotates ACROSS sessions.
package proxy

import (
	"hash/fnv"
	"sync"
)

// Pool hands out a stable proxy server per session. An empty pool means "no
// proxy" (direct egress) — valid for single-IP dev or customer-hosted workers
// that already run behind their own egress.
type Pool struct {
	mu       sync.Mutex
	proxies  []string          // e.g. "http://user:pass@host:port", "socks5://host:port"
	assigned map[string]string // sessionKey -> proxy (sticky for the session's life)
	rr       int               // round-robin cursor for first-time assignment
}

// NewPool builds a pool over the given proxy server URLs (order preserved).
func NewPool(proxies []string) *Pool {
	cp := append([]string(nil), proxies...)
	return &Pool{proxies: cp, assigned: map[string]string{}}
}

// Empty reports whether there are no proxies (direct egress).
func (p *Pool) Empty() bool { return p == nil || len(p.proxies) == 0 }

// For returns the stable egress for a session key. The first call for a key picks
// the next proxy round-robin (so sessions spread across egresses); every later
// call for the same key returns the same proxy (never changes mid-flow). Returns
// "" when the pool is empty (direct egress).
func (p *Pool) For(sessionKey string) string {
	if p.Empty() {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, ok := p.assigned[sessionKey]; ok {
		return cur
	}
	// Seed the starting point from the key hash so restarts are stable-ish, then
	// advance round-robin so concurrent new sessions don't all land on one egress.
	if len(p.assigned) == 0 && p.rr == 0 {
		p.rr = int(hashKey(sessionKey) % uint32(len(p.proxies)))
	}
	proxy := p.proxies[p.rr%len(p.proxies)]
	p.rr++
	p.assigned[sessionKey] = proxy
	return proxy
}

// Release forgets a session's assignment (call when the application is done, so
// the map does not grow unbounded). Safe on unknown keys.
func (p *Pool) Release(sessionKey string) {
	if p.Empty() {
		return
	}
	p.mu.Lock()
	delete(p.assigned, sessionKey)
	p.mu.Unlock()
}

func hashKey(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return h.Sum32()
}
