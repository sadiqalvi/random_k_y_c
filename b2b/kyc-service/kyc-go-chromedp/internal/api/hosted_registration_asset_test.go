package api

import (
	"strings"
	"testing"
)

// HOSTED_ROADMAP Step 2a (2026-12-08): the hosted page's CDC sign-up script is its own
// hashed file under /kyc/hosted/assets/, so the page loads nothing from the secure
// fields' /v1/kyc-elements/ (removed in Step 2b) and the new-to-CDC path keeps working.
func TestRegistrationScriptIsAHostedAsset(t *testing.T) {
	_, h, _, _, _ := embedServer(t)
	page := get(h, "/kyc/hosted/").Body.String()
	if !strings.Contains(page, `<script src="`+registrationJSPath+`"></script>`) {
		t.Fatalf("the page does not load %s", registrationJSPath)
	}
	if strings.Contains(page, "/v1/kyc-elements/") {
		t.Fatal("the hosted page still loads something from /v1/kyc-elements/")
	}
	// Before hosted.js, which calls PyPSXKycRegistration.
	if strings.Index(page, registrationJSPath) > strings.Index(page, hostedJSPath) {
		t.Fatal("registration.js is loaded after hosted.js")
	}
	name := strings.TrimPrefix(registrationJSPath, hostedAssetPrefix)
	if !strings.HasPrefix(name, "registration.") || len(strings.TrimSuffix(strings.TrimPrefix(name, "registration."), ".js")) != 12 {
		t.Fatalf("hash name: %s", registrationJSPath)
	}
	w := get(h, registrationJSPath)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") ||
		w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || !strings.Contains(w.Body.String(), "PyPSXKycRegistration") {
		t.Fatalf("%s: %d %v", registrationJSPath, w.Code, w.Header())
	}
}
