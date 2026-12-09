package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// D10: every /v1/kyc/ route registered on the router, and every route of the
// sealed table, is in the OpenAPI description, and the description names no route
// that does not exist.
func TestOpenAPICoversEveryRoute(t *testing.T) {
	f := newUIFixture(t)
	documented := map[string]bool{}
	for _, op := range openAPIOps {
		k := op.Method + " " + op.Path
		if documented[k] {
			t.Errorf("documented twice: %s", k)
		}
		documented[k] = true
	}
	served := map[string]bool{}
	catchAll := map[string]bool{"/v1/kyc/elements-session": true, "/v1/kyc/applications/{id}/documents": true}
	_ = chi.Walk(f.s.Router().(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/v1/kyc/") || strings.HasSuffix(route, "/*") {
			return nil
		}
		k := method + " " + route
		served[k] = true
		if !documented[k] && !catchAll[route] {
			t.Errorf("registered but not in openAPIOps: %s", k)
		}
		return nil
	})
	for _, op := range openAPIOps {
		if k := op.Method + " " + op.Path; !served[k] {
			t.Errorf("openAPIOps names %s, which no route serves", k)
		}
	}
}

func hasKey(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// D10: docs/openapi.json is the generated description, and the Broker API's
// b2b-openapi.json (brokerapi.pypsx.com/openapi.json, the API reference) has every
// KYC operation exactly as generated. KYC_OPENAPI_UPDATE=1 rewrites docs/openapi.json;
// then run tools/dev/kyc_openapi_merge.py.
func TestOpenAPIFilesAreCurrent(t *testing.T) {
	gen := OpenAPIJSON()
	golden := filepath.Join("..", "..", "docs", "openapi.json")
	if os.Getenv("KYC_OPENAPI_UPDATE") == "1" {
		if err := os.WriteFile(golden, gen, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(golden)
	if err != nil || !bytes.Equal(bytes.ReplaceAll(have, []byte("\r\n"), []byte("\n")), gen) {
		t.Fatalf("docs/openapi.json is not the generated description (%v): run with KYC_OPENAPI_UPDATE=1, then tools/dev/kyc_openapi_merge.py", err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "broker-api", "internal", "webui", "assets", "b2b-openapi.json"))
	if err != nil {
		t.Skip("the Broker API's b2b-openapi.json is not in this checkout")
	}
	var b2b, kyc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if json.Unmarshal(raw, &b2b) != nil || json.Unmarshal(gen, &kyc) != nil {
		t.Fatal("unreadable OpenAPI")
	}
	for path, ops := range kyc.Paths {
		for m, op := range ops {
			got, ok := b2b.Paths[path][m]
			if !ok || !jsonEqual(got, op) {
				t.Errorf("b2b-openapi.json lacks or differs on %s %s: run tools/dev/kyc_openapi_merge.py", strings.ToUpper(m), path)
			}
		}
	}
	// The other way too: a KYC operation kyc-api no longer has must leave the Broker API's
	// reference. Only the check above existed, and 44 operations of the routes Step 2b removed
	// stayed on brokerapi.pypsx.com/openapi.json (known-issues #523, 2026-12-09).
	for path, ops := range b2b.Paths {
		if path != "/v1/kyc" && !strings.HasPrefix(path, "/v1/kyc/") {
			continue
		}
		for m := range ops {
			if _, ok := kyc.Paths[path][m]; !ok {
				t.Errorf("b2b-openapi.json still has %s %s, which kyc-api no longer serves: run tools/dev/kyc_openapi_merge.py", strings.ToUpper(m), path)
			}
		}
	}
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return bytes.Equal(ja, jb)
}

// The served description is the generated one, without a key.
func TestOpenAPIIsServed(t *testing.T) {
	f := newUIFixture(t)
	rec := do(t, f.h, "GET", "/v1/kyc/openapi.json", "", "", "")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), OpenAPIJSON()) {
		t.Fatalf("%d", rec.Code)
	}
}
