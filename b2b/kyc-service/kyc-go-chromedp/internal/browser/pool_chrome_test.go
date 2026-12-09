package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// These tests drive a real Chrome. They skip when none is installed, or when
// KYC_SKIP_CHROME_TESTS is set.
func needChrome(t *testing.T) {
	t.Helper()
	if os.Getenv("KYC_SKIP_CHROME_TESTS") != "" {
		t.Skip("KYC_SKIP_CHROME_TESTS set")
	}
	for _, name := range []string{"google-chrome", "chrome", "chromium", "chromium-browser"} {
		if _, err := exec.LookPath(name); err == nil {
			return
		}
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		} {
			if _, err := os.Stat(p); err == nil {
				return
			}
		}
	}
	t.Skip("no Chrome installed")
}

func testPool(t *testing.T, n int) *Pool {
	t.Helper()
	p := NewPool(n, Config{Headless: true, Isolation: IsolationContext})
	t.Cleanup(p.Close)
	return p
}

func acquire(t *testing.T, p *Pool, key string, lifetime time.Duration) *Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := p.Acquire(ctx, key, lifetime)
	if err != nil {
		t.Fatalf("acquire %s: %v", key, err)
	}
	return s
}

func run(t *testing.T, s *Session, actions ...chromedp.Action) {
	t.Helper()
	ctx, cancel := context.WithTimeout(s.Ctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, actions...); err != nil {
		t.Fatalf("run: %v", err)
	}
}

// Two applicants share ONE Chrome process but never a cookie jar — the property
// CGP's single-identity binding needs.
func TestPool_ContextsShareChromeNotCookies(t *testing.T) {
	needChrome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "ORA_WWV_APP", Value: "applicant-a", Path: "/"})
		}
		c, _ := r.Cookie("ORA_WWV_APP")
		v := "none"
		if c != nil {
			v = c.Value
		}
		_, _ = w.Write([]byte("<html><body><p id=v>" + v + "</p></body></html>"))
	}))
	defer srv.Close()

	p := testPool(t, 2)
	a := acquire(t, p, "cnic-a", time.Minute)
	defer a.Release()
	b := acquire(t, p, "cnic-b", time.Minute)
	defer b.Release()

	var va, vb string
	run(t, a, chromedp.Navigate(srv.URL+"/set"), chromedp.Navigate(srv.URL+"/echo"), chromedp.Text("#v", &va))
	run(t, b, chromedp.Navigate(srv.URL+"/echo"), chromedp.Text("#v", &vb))
	if va != "applicant-a" {
		t.Fatalf("applicant A lost its own cookie: %q", va)
	}
	if vb != "none" {
		t.Fatalf("applicant B saw applicant A's cookie: %q", vb)
	}
	if got := p.ChromeLaunches(); got != 1 {
		t.Fatalf("want one shared Chrome, launched %d", got)
	}
}

// Release frees the slot and disposes the context; the next applicant gets a
// clean one straight away.
func TestPool_ReleaseFreesSlot(t *testing.T) {
	needChrome(t)
	p := testPool(t, 1)
	s := acquire(t, p, "one", time.Minute)
	s.Release()
	s.Release() // idempotent
	if p.InUse() != 0 {
		t.Fatalf("slot not freed: %d in use", p.InUse())
	}
	start := time.Now()
	s2 := acquire(t, p, "two", time.Minute)
	defer s2.Release()
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("second session took %s", d)
	}
}

// A session ends at its lifetime even if nobody releases it.
func TestPool_SessionLifetime(t *testing.T) {
	needChrome(t)
	p := testPool(t, 1)
	s := acquire(t, p, "short", 1500*time.Millisecond)
	defer s.Release()
	select {
	case <-s.Ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("session outlived its lifetime")
	}
}

// If the shared Chrome dies, the next Acquire relaunches it.
func TestPool_RelaunchesDeadChrome(t *testing.T) {
	needChrome(t)
	p := testPool(t, 2)
	s := acquire(t, p, "before", time.Minute)
	p.bmu.Lock()
	p.rootCancel() // simulate Chrome going away
	p.bmu.Unlock()
	s.Release()
	s2 := acquire(t, p, "after", time.Minute)
	defer s2.Release()
	run(t, s2, chromedp.Navigate("about:blank"))
	if got := p.ChromeLaunches(); got != 2 {
		t.Fatalf("want a relaunch (2 launches), got %d", got)
	}
}

// Fonts are blocked (render weight nothing reads); images are not (a document
// "View" is fetched as an image).
func TestPool_BlocksFontsNotImages(t *testing.T) {
	needChrome(t)
	var fonts, images int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".woff2"):
			atomic.AddInt32(&fonts, 1)
		case strings.HasSuffix(r.URL.Path, ".png"):
			atomic.AddInt32(&images, 1)
		default:
			_, _ = w.Write([]byte(`<html><head><style>@font-face{font-family:X;src:url(/f.woff2?v=3)}body{font-family:X}</style></head>
<body>text<img src="/i.png"></body></html>`))
		}
	}))
	defer srv.Close()
	p := testPool(t, 1)
	s := acquire(t, p, "fonts", time.Minute)
	defer s.Release()
	run(t, s, chromedp.Navigate(srv.URL+"/"), chromedp.Sleep(500*time.Millisecond))
	if n := atomic.LoadInt32(&fonts); n != 0 {
		t.Fatalf("font requests reached the server: %d", n)
	}
	if n := atomic.LoadInt32(&images); n == 0 {
		t.Fatal("images must not be blocked")
	}
}

// KYC_BROWSER_ISOLATION=process (a Chrome per session) still works as a fallback.
func TestPool_ProcessIsolationFallback(t *testing.T) {
	needChrome(t)
	p := NewPool(1, Config{Headless: true, Isolation: IsolationProcess})
	defer p.Close()
	if p.Isolation() != IsolationProcess {
		t.Fatalf("isolation = %s", p.Isolation())
	}
	s := acquire(t, p, "proc", time.Minute)
	defer s.Release()
	var title string
	run(t, s, chromedp.Navigate("about:blank"), chromedp.Title(&title))
	if p.ChromeLaunches() != 0 {
		t.Fatal("process mode must not start the shared Chrome")
	}
}
