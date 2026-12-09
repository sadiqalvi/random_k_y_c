package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// PR 2 audit B4: a partner's journey carries no CDC item id and no contract name; the errors
// keep their gate and code, a mobile field gets our key. The hosted page's own route keeps them.
func TestPartnerJourneyHasNoInternalNames(t *testing.T) {
	j := &kycstate.Journey{
		Gates:   []kycstate.Gate{{Key: "iban", Contract: "50/next: iban_verified"}},
		Actions: []kycstate.Action{{Key: "switch_account_type", Enabled: true, Contract: "113/Save"}},
		Drawer: kycstate.FloatingDrawerState{
			BiometricHelp:    &kycstate.BiometricPrompt{StatusMessage: "x", Contract: "50/next: step_advanced"},
			ActionableErrors: []kycstate.FieldError{{Gate: "iban", Code: "iban_refused", Message: "CDC did not accept this IBAN.", Item: "P50_IBAN"}},
			MobileFields:     []kycstate.FieldDescriptor{{Key: "belong_to", Item: "P50_BELONG_TO", Label: "Belongs to", Step: "50.3", Kind: "select"}},
		},
	}
	out := map[string]any{"next": "form", "canonical": j}
	partnerView(out)
	raw, _ := json.Marshal(out)
	s := string(raw)
	for _, bad := range []string{"P50_", "contract", "113/Save", `"step":"50.3"`} {
		if strings.Contains(s, bad) {
			t.Errorf("the partner's journey has %q: %s", bad, s)
		}
	}
	for _, want := range []string{`"gate":"iban"`, `"code":"iban_refused"`, `"key":"belong_to"`, `"label":"Belongs to"`, `"key":"switch_account_type"`} {
		if !strings.Contains(s, want) {
			t.Errorf("the partner's journey lost %s: %s", want, s)
		}
	}
	// The struct itself (what the hosted page reads) is untouched.
	if j.Drawer.ActionableErrors[0].Item != "P50_IBAN" || j.Actions[0].Contract != "113/Save" {
		t.Fatal("partnerView changed the descriptor it was given")
	}
}

// PR 2 audit B7: GET /v1/kyc/brokers never says "0001-01-01T00:00:00Z": a broker recorded
// without a time leaves updated_at out, and one recorded now carries the time.
func TestBrokersUpdatedAtIsRealOrLeftOut(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	b := reference.ConfiguredBrokers()[0]
	raw, _ := json.Marshal(map[string]any{"items": map[string]custody.Broker{b.Code: {Broker: b, Enabled: true}}})
	if err := st.ManagedUpdate(ctx, "brokers", func(r *json.RawMessage) error { *r = raw; return nil }); err != nil {
		t.Fatal(err)
	}
	srv := New(st, stubAuth{})
	w := httptest.NewRecorder()
	srv.availableBrokers(w, httptest.NewRequest("GET", "/v1/kyc/brokers", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "updated_at") || !strings.Contains(w.Body.String(), b.Code) {
		t.Fatalf("a broker stored without a time: %d %s", w.Code, w.Body)
	}
	fresh := New(store.NewMemory(), stubAuth{})
	w = httptest.NewRecorder()
	fresh.availableBrokers(w, httptest.NewRequest("GET", "/v1/kyc/brokers", nil))
	if !strings.Contains(w.Body.String(), `"updated_at":"20`) || strings.Contains(w.Body.String(), "0001-01-01") {
		t.Fatalf("a broker seeded now: %s", w.Body)
	}
}
