package cgp

import (
	"context"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

type readObservationSink struct{ observations []cdcmap.Observation }

func (s *readObservationSink) Observe(_ context.Context, o cdcmap.Observation) error {
	s.observations = append(s.observations, o)
	return nil
}
func (*readObservationSink) BeforeWrite(context.Context, string) error { return nil }

func TestReadObservationUsesActualAndUnknownPage(t *testing.T) {
	for _, page := range []string{"56", "7777"} {
		sink := &readObservationSink{}
		ctx := cdcmap.WithObserver(context.Background(), sink)
		body := `<input id="pFlowStepId" value="` + page + `"><input id="P` + page + `_FIELD" value="private-applicant-value">`
		if err := observeRead(ctx, body, HubPath); err != nil {
			t.Fatal(err)
		}
		if len(sink.observations) != 1 || sink.observations[0].Page != page {
			t.Fatal("observed stale alias or skipped unknown page")
		}
		if page == "7777" {
			changes, err := cdcmap.Detect(cdcmap.Baseline(), sink.observations[0])
			if err != nil || len(changes) != 1 || changes[0].Kind != "new_page" {
				t.Fatal("unknown page not detected")
			}
		}
	}
}
