//go:build rehearsal

package rehearsal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
)

// Real KYC keys for the journeys, minted on kyc-api's internal route as the Broker API
// does, and calls without a key. In journey10_test.go until Step 2b (2026-12-08) removed
// journeys 10, 10a and 10b with the secure fields.

const partnerTenant = "REHEARSAL_PARTNER"

type mintedKey struct{ ID, Secret, Broker string }

// mint makes a KYC key on kyc-api's internal route (not public at nginx). ownApp asks
// for a key for the partner's own app, which kyc-api refuses since Step 0 (403
// own_app_keys_closed), so mint fails the test for it: every journey mints hosted keys.
func (s *stack) mint(t *testing.T, ownApp bool) mintedKey {
	t.Helper()
	broker := s.firstBroker(t)
	body := map[string]any{"partner_id": partnerTenant, "label": fmt.Sprintf("journey10 own_app=%v", ownApp)}
	if ownApp {
		body["partner_ui"], body["trading_key_id"], body["trading_key_label"], body["broker_code"] = true, "rehearsal-trading-key", "testing3", broker
	}
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", env("REHEARSAL_INTERNAL", "http://kyc-api:8088")+"/v1/internal/kyc/keys", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", os.Getenv("REHEARSAL_INTERNAL_TOKEN"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	defer res.Body.Close()
	var k struct {
		KeyID  string `json:"key_id"`
		Secret string `json:"secret"`
	}
	b, _ := io.ReadAll(res.Body)
	if json.Unmarshal(b, &k) != nil || k.KeyID == "" || res.StatusCode >= 300 {
		t.Fatalf("mint own_app=%v: %d %.300s", ownApp, res.StatusCode, b)
	}
	return mintedKey{k.KeyID, k.Secret, broker}
}

func (s *stack) firstBroker(t *testing.T) string {
	t.Helper()
	r := s.call(t, "GET", "/v1/kyc/brokers", nil)
	var b struct {
		Brokers []struct {
			Code string `json:"code"`
		} `json:"brokers"`
	}
	_ = json.Unmarshal(r.Body, &b)
	if len(b.Brokers) == 0 {
		var list []struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(r.Body, &list)
		for _, x := range list {
			return x.Code
		}
		t.Fatalf("no broker: %d %.200s", r.Code, r.Body)
	}
	return b.Brokers[0].Code
}

func (s *stack) withKey(k mintedKey) *stack {
	c := *s
	c.keyID, c.secret = k.ID, k.Secret
	return &c
}

// get without a key, on any host (the OpenAPI description, scripts).
func (s *stack) rawGet(t *testing.T, url string) resp {
	t.Helper()
	res, err := s.http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, b}
}
