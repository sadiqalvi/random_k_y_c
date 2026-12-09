package cgp

import (
	"context"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// The embedded baseline defines page 50's stable logical keys. The transport
// boundary then resolves them through the executing job's immutable version.
var identityMap = cdcmap.Baseline()
var identityPageMap = func() cdcmap.Page {
	p, ok := identityMap.Page("50")
	if !ok {
		panic("CDC map lacks identity page")
	}
	return p
}()

func identityField(key string) string {
	f, ok := identityPageMap.Fields[key]
	if !ok {
		panic("CDC map lacks identity field: " + key)
	}
	return f.Name
}

func identityAction(key string) cdcmap.Action {
	a, ok := identityPageMap.Actions[key]
	if !ok {
		panic("CDC map lacks identity action: " + key)
	}
	return a
}

func (f IdentityFlow) submit(ctx context.Context, spec SubmitSpec) (SubmitResult, error) {
	// Refuse drift between the flow and map before dispatch. Guards such as
	// AwaitChangeRequests and FireChangeFor remain in reviewed Go (plan 3.10).
	for _, a := range identityPageMap.Actions {
		if a.Request == spec.Request && a.Success == spec.Expect && a.Redirect == spec.ExpectRedirect {
			spec.CDCMapVersion = identityMap.Version()
			return mappedSubmit(ctx, f.S, spec)
		}
	}
	return SubmitResult{}, errors.New("identity action differs from reviewed CDC map")
}
