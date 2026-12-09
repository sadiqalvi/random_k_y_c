package cgp

import "encoding/json"

// Session-blob codec — a port of ledger.pack_session_blob / unpack_session_blob.
//
// A CGP session is identified across a restart by two values it mints: the APEX
// instance id (ORA_WWV_APP_101, here "ora") and the flow session id ("instance").
// Persisting them lets a later run restore the cookie and skip a fresh ~15-20s
// Cloudflare/reCAPTCHA login when CGP's own session is still valid (the durability
// fix; live-measured a reused window at ~2-3s vs ~15-20s fresh).
//
// The one invariant that matters for robustness: **UnpackSessionBlob never fails.**
// A corrupt or empty stored value degrades to ("", "") — "nothing usable, log in
// fresh" — instead of taking the whole request down. A stored session blob is the
// last thing that should ever crash a verify.

// PackSessionBlob encodes the two session ids into a stored string.
func PackSessionBlob(ora, instance string) string {
	b, _ := json.Marshal(map[string]string{"ora": ora, "instance": instance})
	return string(b)
}

// UnpackSessionBlob decodes a blob from PackSessionBlob. Any garbage — malformed
// JSON, the empty string, the wrong shape — degrades to ("", ""), never an error.
func UnpackSessionBlob(blob string) (ora, instance string) {
	var d map[string]string
	if err := json.Unmarshal([]byte(blob), &d); err != nil {
		return "", ""
	}
	return d["ora"], d["instance"]
}
