// Request and refusal helpers every route uses (strict JSON bodies, fixed refusals) and
// privateResponse, which holds a hosted command's answer inside pyPSX (verify_chain.go).
// Moved out of partner_flow.go in HOSTED_ROADMAP Step 2a (2026-12-08).
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// privateResponse holds shared-command output inside pyPSX. No raw handler
// body/header is copied into an authenticated partner response.
type privateResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *privateResponse) Header() http.Header {
	if c.header == nil {
		c.header = make(http.Header)
	}
	return c.header
}
func (c *privateResponse) WriteHeader(n int) {
	if c.status == 0 {
		c.status = n
	}
}
func (c *privateResponse) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = 200
	}
	return c.body.Write(b)
}
func decodeUI(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if r.Body == nil {
		r.Body = http.NoBody
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err == io.EOF {
		return true
	} else if err != nil {
		badRequestBody(w, err)
		return false
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		badRequestBody(w, nil)
		return false
	}
	return true
}

// badRequestBody is decodeUI's refusal, saying which field (partner report
// 2026-11-29: a sealed create with "broker_code" answered only "invalid request"
// six times, and the partner could not tell what to remove). Field names are the
// request's own keys, never a value. state: unknown_field (a key this call does
// not take), invalid_body (not one JSON object of the right types).
func badRequestBody(w http.ResponseWriter, err error) {
	if err != nil {
		if f, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			field := strings.Trim(f, `"`)
			if len(field) > 64 || strings.ContainsAny(field, " \\\r\n") {
				field = ""
			}
			writeJSON(w, 422, map[string]any{"code": "PYPSX-2431", "detail": "invalid request: this call does not take " + strconvQuote(field), "state": "unknown_field", "field": field, "complete": false})
			return
		}
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			writeJSON(w, 422, map[string]any{"code": "PYPSX-2431", "detail": "invalid request: " + te.Field + " has the wrong type", "state": "invalid_body", "field": te.Field, "complete": false})
			return
		}
	}
	writeJSON(w, 422, map[string]any{"code": "PYPSX-2431", "detail": "invalid request: the body must be one JSON object", "state": "invalid_body", "complete": false})
}

func strconvQuote(s string) string {
	if s == "" {
		return "that field"
	}
	return `"` + s + `"`
}
func rawValue(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// refuseUI is a PYPSX-2431 refusal with a fixed state, the request field it is
// about (or ""), and words that say what to send instead (owner D2, 2026-11-29).
func refuseUI(w http.ResponseWriter, status int, state, detail, field string) {
	out := map[string]any{"code": "PYPSX-2431", "detail": detail, "state": state, "complete": false}
	if field != "" {
		out["field"] = field
	}
	writeJSON(w, status, out)
}

// refuse is writeErr with the reason as a fixed state, for a step refused before
// anything reaches CDC (partner report H35, 2026-11-20: the issue date was refused
// with PYPSX-2425 and no state, so the partner's page could only say "not
// accepted"). The secure fields pass the state on (uiRefusalDetail lists them).
func refuse(w http.ResponseWriter, status int, code, state, detail string) {
	writeJSON(w, status, map[string]string{"code": code, "detail": detail, "state": state})
}
