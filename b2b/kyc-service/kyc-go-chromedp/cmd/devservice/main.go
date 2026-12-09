// Command devservice is an all-in-one KYC service for local dev: HTTP API and
// job worker in one process on a shared in-memory store.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pypsx/kyc-go-chromedp/pkg/devengine"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	addr := ":8088"
	if v := strings.TrimSpace(os.Getenv("KYC_ADDR")); v != "" {
		addr = v
	}
	h := &http.Server{Addr: addr, Handler: devengine.Handler(ctx), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.Shutdown(shutCtx)
	}()
	log.Printf("KYC dev service (API + worker) listening on %s", addr)
	if err := h.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
