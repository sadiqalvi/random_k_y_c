package api

// The API's path table helpers: what is a route (openAPIOps), and the JSON 404 for what is
// not. (sealed_routes.go until Step 2b, 2026-12-08, which removed its sealed route table.)

import (
	"net/http"
	"strings"
)

// routeNotFound is the JSON 404 for a /v1/kyc/ path that does not exist, on every
// key (owner D3, 2026-11-29): it was 403 signed_out for a key for the partner's own
// app and chi's plain-text "404 page not found" for the others. PYPSX-2205 is only
// this; an unknown application is still PYPSX-2201.
func routeNotFound(w http.ResponseWriter) {
	writeJSON(w, 404, map[string]any{"code": "PYPSX-2205", "detail": "no such KYC route; see /v1/kyc/openapi.json", "state": "unknown_route"})
}

func jsonNotFound(w http.ResponseWriter, _ *http.Request) { routeNotFound(w) }

// apiPathKnown: path is one of openAPIOps' paths, {x} matching one segment.
func apiPathKnown(path string) bool {
	want := strings.Split(path, "/")
	for _, op := range openAPIOps {
		if samePattern(strings.Split(op.Path, "/"), want) {
			return true
		}
	}
	return false
}

func samePattern(pattern, path []string) bool {
	if len(pattern) != len(path) {
		return false
	}
	for i := range pattern {
		if pattern[i] != path[i] && !strings.HasPrefix(pattern[i], "{") {
			return false
		}
	}
	return true
}
