package steps

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// CDC reading hook (owner, 2026-11-08): after recordCDC stores what CDC says about an application, the
// worker's hook (internal/eventmail) may email the applicant: CDC's status changed, or CDC raised
// discrepancies. It runs in its own goroutine, so it adds no wait to the CDC lane and nothing it does
// is sent to CDC. before is the application as it was before this reading.
var cdcReading struct {
	sync.Mutex
	fn func(ctx context.Context, before store.Application, status, ref string, disc json.RawMessage)
}

// SetCDCReadingHook sets the hook (nil: none).
func SetCDCReadingHook(fn func(ctx context.Context, before store.Application, status, ref string, disc json.RawMessage)) {
	cdcReading.Lock()
	cdcReading.fn = fn
	cdcReading.Unlock()
}

func afterCDCReading(ctx context.Context, before store.Application, status, ref string, disc json.RawMessage) {
	cdcReading.Lock()
	fn := cdcReading.fn
	cdcReading.Unlock()
	if fn != nil {
		go fn(context.WithoutCancel(ctx), before, status, ref, append(json.RawMessage(nil), disc...))
	}
}
