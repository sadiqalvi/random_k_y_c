package steps

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The page 50 check needs a browser and a signed-up test account; without them
// it refuses before anything reaches CDC.
func TestPage50ContactCheckRefusesWithoutAnAccount(t *testing.T) {
	if _, err := CheckPage50Contact(context.Background(), RuntimeConfig{Store: store.NewMemory()}, "form-saved"); err == nil {
		t.Fatal("no browser pool")
	}
}
