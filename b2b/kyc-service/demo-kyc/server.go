// Command demo-kyc serves the local KYC demo UI and, by default, the KYC API
// plus its worker in the SAME process. That is what makes the identity warm
// session actually run: a job accepted by an API-only process (cmd/server)
// stays PENDING forever.
//
//	go run .
//	open http://localhost:8099
//
// Optional: -api http://localhost:8088 proxies to an already-running
// cmd/devservice instead of embedding the engine.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", ":8099", "demo listen address")
	api := flag.String("api", "", "if set, proxy /v1 and /readyz to this KYC API (e.g. http://localhost:8088). empty = embed API+worker here")
	flag.Parse()

	root, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	logDir := filepath.Join(root, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		log.Fatal(err)
	}
	// The worker's own log (render/submit timings, [live] lines) goes to a file too,
	// so a slow step can be diagnosed after the run: logs/worker-<time>.log.
	if wf, err := os.OpenFile(filepath.Join(logDir, "worker-"+time.Now().Format("2006-01-02T15-04-05")+".log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, wf))
		defer wf.Close()
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var kyc http.Handler
	if strings.TrimSpace(*api) == "" {
		kyc = startEmbeddedKYC(ctx)
		log.Println("kyc: embedded in this process (jobs are claimed here — do not also run cmd/server on :8088 for this demo)")
	} else {
		target, err := url.Parse(strings.TrimRight(*api, "/"))
		if err != nil {
			log.Fatalf("api url: %v", err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) {
			log.Printf("proxy error %s: %v", r.URL.Path, e)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"code":   "DEMO-API-DOWN",
				"detail": fmt.Sprintf("KYC API at %s is unreachable: %v", target.String(), e),
			})
		}
		kyc = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxy.ServeHTTP(w, r)
		})
		log.Printf("kyc: proxy → %s  (that process MUST run a worker, e.g. cmd/devservice)", target)
	}

	var logMu sync.Mutex
	mux := http.NewServeMux()
	mux.Handle("/kyc/hosted/", kyc)
	mux.HandleFunc("/demo-log", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		session := strings.TrimSpace(r.Header.Get("X-Demo-Session"))
		if session == "" || strings.ContainsAny(session, `/\`) {
			session = "session"
		}
		path := filepath.Join(logDir, session+".jsonl")
		logMu.Lock()
		defer logMu.Unlock()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		line := strings.TrimSpace(string(body))
		if line == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if _, err := f.WriteString(line + "\n"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("/readyz", kyc)
	mux.Handle("/healthz", kyc)
	mux.Handle("/v1/", kyc)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		http.ServeFile(w, r, filepath.Join(root, strings.TrimPrefix(path, "/")))
	})

	log.Printf("demo-kyc on http://localhost%s", *addr)
	log.Printf("logs → %s", logDir)
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
