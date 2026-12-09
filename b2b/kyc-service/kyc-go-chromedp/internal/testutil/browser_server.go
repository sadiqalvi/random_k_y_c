// Package testutil provides local-only browser test infrastructure.
package testutil

import (
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// BrowserServer avoids an actual ERR_UNSAFE_PORT failure seen on Windows on
// 2026-10-23. Chromium's restricted list reaches 10080 (net/base/port_util.cc).
// Choose a free high loopback port; do not disable Chrome's port guard.
func BrowserServer(t testing.TB, handler http.Handler) *httptest.Server {
	t.Helper()
	var listener net.Listener
	// Concurrent Go package tests can occupy a chosen port. Bound local bind
	// attempts instead of sleeping or making browser/network/provider retries.
	for i := 0; i < 32; i++ {
		var b [2]byte
		if _, e := rand.Read(b[:]); e != nil {
			t.Fatal(e)
		}
		port := 49152 + int(binary.BigEndian.Uint16(b[:])>>2)
		l, e := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if e == nil {
			listener = l
			break
		}
	}
	if listener == nil {
		t.Fatal("no high loopback test port available")
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return server
}
