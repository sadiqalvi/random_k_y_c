package main

import "testing"

// "Map yes, walk no" (owner, 2026-12-01): KYC_RELEASE_WALK=off skips only the walk
// right after a map release; anything else (unset included) keeps it.
func TestReleaseWalkSwitch(t *testing.T) {
	for v, want := range map[string]bool{"": true, "on": true, "true": true, "off": false, "OFF": false, " off ": false} {
		t.Setenv("KYC_RELEASE_WALK", v)
		if got := releaseWalkOn(); got != want {
			t.Errorf("KYC_RELEASE_WALK=%q: %v, want %v", v, got, want)
		}
	}
}
