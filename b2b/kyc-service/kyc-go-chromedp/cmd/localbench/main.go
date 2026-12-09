// Command localbench compares the Go worker's browser machinery with the Python
// worker's, on this machine, against a local CDC-like test site — no CDC traffic.
//
// It measures what the designs actually differ in (the page logic is a port, so
// CDC's own response time is the same for all of them):
//
//   - opening a session for a new applicant,
//   - memory per applicant,
//   - rendering a page (DOM-ready; and the full `load` the Go code used to wait for),
//   - reading a page (Go now: an in-page fetch(); before: a render; Python: an
//     HTTP GET through the context).
//
// The Go rows use the real code paths: browser.Pool (both isolation modes),
// cgp.NavigateReady and cgp.FetchHTML. Run the site, then both benches
// (python_bench.py sits next to this file):
//
//	go run ./cmd/localbench -serve 127.0.0.1:8765
//	go run ./cmd/localbench -site http://127.0.0.1:8765 -n 4
//	python cmd/localbench/python_bench.py --site http://127.0.0.1:8765 -n 4
//
// Each prints one JSON object of results.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

func main() {
	serve := flag.String("serve", "", "serve the test site on this address and block")
	site := flag.String("site", "http://127.0.0.1:8765", "test site base URL")
	n := flag.Int("n", 4, "concurrent applicants")
	reps := flag.Int("reps", 3, "renders/reads per applicant")
	flag.Parse()

	if *serve != "" {
		log.Printf("test site on http://%s/page", *serve)
		log.Fatal(http.ListenAndServe(*serve, siteHandler()))
	}

	res := map[string]any{"impl": "go", "n": *n, "reps": *reps}
	url := *site + "/page"

	// A. Now: one shared Chrome, a BrowserContext per applicant, reads by fetch().
	now := measure(browser.IsolationContext, *n, *reps, url, false)
	res["go_now"] = now
	res["go_worker_process_mem_mb"] = procMB(os.Getpid())

	// B. Before: a Chrome process per applicant, reads by render — plus the full
	// `load` wait the code used before the earlier fix.
	res["go_before"] = measure(browser.IsolationProcess, *n, *reps, url, true)

	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
}

// measure opens n sessions at once in a pool of the given isolation, then per
// session renders the page reps times and reads it reps times.
func measure(iso string, n, reps int, url string, before bool) map[string]any {
	base := chromePIDs()
	pool := browser.NewPool(n, browser.Config{Headless: true, Isolation: iso})
	defer func() { pool.Close(); time.Sleep(2 * time.Second) }()
	// Started at boot in production (StartRuntime -> Pool.Warm), as Python does.
	t0 := time.Now()
	if err := pool.Warm(context.Background()); err != nil {
		log.Fatalf("warm: %v", err)
	}
	warm := time.Since(t0)

	sessions := make([]*browser.Session, n)
	opens := make([]time.Duration, n)
	wall := time.Now()
	parallel(n, func(i int) {
		t := time.Now()
		s, err := pool.Acquire(context.Background(), fmt.Sprintf("cnic-%d", i), 10*time.Minute)
		if err != nil {
			log.Fatalf("%s acquire: %v", iso, err)
		}
		sessions[i], opens[i] = s, time.Since(t)
	})
	out := map[string]any{"isolation": iso, "chrome_launch_ms": ms(warm), "open_all_ms": ms(time.Since(wall)), "open_each_ms": stats(opens)}

	var mu sync.Mutex
	var renders, reads, fullLoads []time.Duration
	add := func(dst *[]time.Duration, d time.Duration) { mu.Lock(); *dst = append(*dst, d); mu.Unlock() }
	parallel(n, func(i int) {
		ctx := sessions[i].Ctx
		for r := 0; r < reps; r++ {
			t := time.Now()
			if err := renderNow(ctx, url); err != nil {
				log.Fatalf("render: %v", err)
			}
			add(&renders, time.Since(t))
		}
		for r := 0; r < reps; r++ {
			t := time.Now()
			if before {
				if err := renderNow(ctx, url); err != nil { // reads used to be renders
					log.Fatalf("read: %v", err)
				}
			} else {
				_, ok, reason, err := cgp.FetchHTML(ctx, url)
				if err != nil || !ok {
					log.Fatalf("fetch read: ok=%v reason=%s err=%v", ok, reason, err)
				}
			}
			add(&reads, time.Since(t))
		}
	})
	out["render_ms"] = stats(renders)
	out["read_ms"] = stats(reads)
	out["mem"] = memSince(base)
	if before {
		parallel(n, func(i int) {
			for r := 0; r < reps; r++ {
				t := time.Now()
				if err := renderOld(sessions[i].Ctx, url); err != nil {
					log.Fatalf("full-load render: %v", err)
				}
				add(&fullLoads, time.Since(t))
			}
		})
		out["render_full_load_ms"] = stats(fullLoads)
	}
	for _, s := range sessions {
		s.Release()
	}
	return out
}

func renderNow(ctx context.Context, url string) error {
	if err := cgp.NavigateReady(ctx, url, cgp.DefaultNavTimeout); err != nil {
		return err
	}
	_ = cgp.WaitAPEXReady(ctx, 15*time.Second)
	var html string
	return chromedp.Run(ctx, chromex.Evaluate(`document.documentElement.outerHTML`, &html))
}

func renderOld(ctx context.Context, url string) error {
	c, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var html string
	return chromedp.Run(c, chromedp.Navigate(url), chromex.Evaluate(`document.documentElement.outerHTML`, &html))
}

func parallel(n int, f func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); f(i) }(i)
	}
	wg.Wait()
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func stats(ds []time.Duration) map[string]float64 {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	var sum time.Duration
	for _, d := range s {
		sum += d
	}
	return map[string]float64{
		"avg": ms(sum / time.Duration(len(s))), "p50": ms(s[len(s)/2]), "max": ms(s[len(s)-1]),
	}
}

// --- memory (Windows: private bytes of chrome.exe processes started after base) ---

func chromePIDs() map[int]bool {
	pids := map[int]bool{}
	for _, row := range psRows(`Get-Process chrome -ErrorAction SilentlyContinue | ForEach-Object { "$($_.Id) $($_.PrivateMemorySize64)" }`) {
		pids[row[0]] = true
	}
	return pids
}

func memSince(base map[int]bool) map[string]float64 {
	var total, count int
	for _, row := range psRows(`Get-Process chrome -ErrorAction SilentlyContinue | ForEach-Object { "$($_.Id) $($_.PrivateMemorySize64)" }`) {
		if !base[row[0]] {
			total += row[1]
			count++
		}
	}
	return map[string]float64{"chrome_private_mb": float64(total) / (1 << 20), "chrome_processes": float64(count)}
}

func procMB(pid int) float64 {
	rows := psRows(fmt.Sprintf(`$p = Get-Process -Id %d; "%d $($p.PrivateMemorySize64)"`, pid, pid))
	if len(rows) == 0 {
		return 0
	}
	return float64(rows[0][1]) / (1 << 20)
}

func psRows(script string) [][2]int {
	out, err := exec.Command("powershell", "-NoProfile", "-Command", script).Output()
	if err != nil {
		return nil
	}
	var rows [][2]int
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		a, e1 := strconv.Atoi(f[0])
		b, e2 := strconv.ParseInt(f[1], 10, 64)
		if e1 == nil && e2 == nil {
			rows = append(rows, [2]int{a, int(b)})
		}
	}
	return rows
}
