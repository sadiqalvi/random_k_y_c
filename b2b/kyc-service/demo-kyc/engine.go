package main

import (
	"context"
	"net/http"

	"github.com/pypsx/kyc-go-chromedp/pkg/devengine"
)

func startEmbeddedKYC(ctx context.Context) http.Handler {
	return devengine.Handler(ctx)
}
