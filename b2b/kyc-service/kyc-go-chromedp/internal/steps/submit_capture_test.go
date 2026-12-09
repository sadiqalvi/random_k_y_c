package steps

import (
	"context"
	"encoding/base64"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// apexStubPage renders a page whose apex.submit does what APEX does: POST the
// form to wwv_flow.accept (as a full-page form post, or as an XHR/fetch for
// "ajax" pages).
func apexStubPage(mode string) string {
	submit := `var f=document.createElement('form');f.method='post';f.action='/wwv_flow.accept?p_context=x';
		var i=document.createElement('input');i.name='p_request';i.value=o.request;f.appendChild(i);document.body.appendChild(f);f.submit();`
	if mode == "fetch" {
		submit = `fetch('/wwv_flow.accept?p_context=x',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'p_request='+encodeURIComponent(o.request)})
			.then(function(r){return r.json()}).then(function(j){if(j.redirectURL){location.href=j.redirectURL}});`
	}
	return `<!doctype html><html><head><script>
window.apex={item:function(n){return{getValue:function(){return ''},setValue:function(){}}},
  submit:function(o){` + submit + `}};
</script></head><body><input id="P50_EMAIL_ADDRESS"><div id="msg"></div>
</body></html>`
}

// Submit must notice CDC's answer as soon as it arrives, not at the end of the
// 30 s reply timer. Both answer shapes CDC uses are covered: a 302 to the next
// page, and a 200 JSON body.
func TestSubmit_CapturesReplyPromptly(t *testing.T) {
	if !haveChrome() {
		t.Skip("no Chrome installed")
	}
	for _, tc := range []struct{ name, mode, answer string }{
		{"form-post-302", "form", "302"},
		{"fetch-200-json", "fetch", "json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/wwv_flow.accept"):
					// CDC base64-encodes success_msg (see cgp.DecodeRedirectParam).
					next := "/page?success_msg=" + base64.StdEncoding.EncodeToString([]byte("OTP has been sent to your email"))
					if tc.answer == "302" {
						http.Redirect(w, r, next, http.StatusFound)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"redirectURL":"` + next + `"}`))
				default:
					w.Header().Set("Content-Type", "text/html")
					page := apexStubPage(tc.mode)
					if m := r.URL.Query().Get("success_msg"); m != "" {
						// APEX renders the success message into the page server-side.
						b, _ := base64.StdEncoding.DecodeString(m)
						page = strings.Replace(page, `<div id="msg"></div>`, `<div id="APEX_SUCCESS_MESSAGE" class="a-Notification">`+string(b)+`</div>`, 1)
					}
					_, _ = w.Write([]byte(page))
				}
			}))
			defer srv.Close()

			pool := browser.NewPool(1, browser.Config{Headless: true})
			defer pool.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			sess, err := pool.Acquire(ctx, "cnic", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Release()
			s := newLiveSession(sess.Ctx, srv.URL)

			start := time.Now()
			res, err := s.Submit(ctx, cgp.SubmitSpec{PageID: "50", Request: "EMAIL_OTP", URL: "/page", Expect: "OTP has been sent"})
			took := time.Since(start)
			t.Logf("%s: took %s ok=%v msg=%q err=%v", tc.name, took, res.OK, res.SuccessMessage, err)
			if err != nil || !res.OK {
				t.Fatalf("submit failed: %v", err)
			}
			if took > 8*time.Second {
				t.Fatalf("reply noticed only after %s — the capture missed CDC's answer and waited out the timer", took)
			}
		})
	}
}

// CDC's page 50: changing P50_EMAIL_ADDRESS runs a Dynamic Action whose AJAX
// success handler calls apex.submit() itself — a real POST with a BLANK p_request,
// ~0.6–1.2 s later (Python transport.py, check.saz frame 213). Our EMAIL_OTP must be
// the only submit CDC receives, and its reply must be read promptly.
func TestSubmit_StraySubmitNeverReachesCDC(t *testing.T) {
	if !haveChrome() {
		t.Skip("no Chrome installed")
	}
	var mu sync.Mutex
	posts := map[string]int{}
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/wwv_flow.accept") {
			_ = r.ParseForm()
			mu.Lock()
			posts[r.PostForm.Get("p_request")]++
			mu.Unlock()
			msg := ""
			if r.PostForm.Get("p_request") != "" {
				msg = "?success_msg=" + base64.StdEncoding.EncodeToString([]byte("OTP has been sent to your email"))
			}
			http.Redirect(w, r, "/page"+msg, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		page := apexStubPage("form")
		// The field's change DA: AJAX first, then CGP's own apex.submit via a
		// reference taken at load (so a later apex.submit swap does not stop it).
		page = strings.Replace(page, `</body>`, `<script>
var cgpSubmit = window.apex.submit;
document.getElementById('P50_EMAIL_ADDRESS').addEventListener('change', function(){
  setTimeout(function(){ cgpSubmit({request: ''}); }, 1200);
});
</script></body>`, 1)
		if m := r.URL.Query().Get("success_msg"); m != "" {
			b, _ := base64.StdEncoding.DecodeString(m)
			page = strings.Replace(page, `<div id="msg"></div>`, `<div class="a-Notification">`+string(b)+`</div>`, 1)
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := pool.Acquire(ctx, "cnic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Release()
	s := newLiveSession(sess.Ctx, srv.URL)

	start := time.Now()
	res, err := s.Submit(ctx, cgp.SubmitSpec{
		PageID: "50", Request: "EMAIL_OTP", URL: "/page", Expect: "OTP has been sent",
		Items: map[string]string{"P50_EMAIL_ADDRESS": "a@b.com"}, FireChangeFor: []string{"P50_EMAIL_ADDRESS"},
	})
	took := time.Since(start)
	time.Sleep(2 * time.Second) // let the stray fire
	mu.Lock()
	defer mu.Unlock()
	t.Logf("took %s ok=%v err=%v posts=%v", took, res.OK, err, posts)
	if err != nil || !res.OK {
		t.Fatalf("submit failed: %v", err)
	}
	if posts["EMAIL_OTP"] != 1 || posts[""] != 0 {
		t.Fatalf("CDC must receive exactly our EMAIL_OTP and no stray submit, got %v", posts)
	}
	if took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
}

// Live 2026-09-25, page 50.3: after the SMS_OTP submit we capture, the page fires
// the same accept again. Let through, each duplicate reached CDC (one more SMS
// code, voiding the last) and navigated the tab mid-replay. CDC must receive
// exactly one SMS_OTP, and never see our replay marker.
func TestSubmit_DuplicatePageSubmitNeverReachesCDC(t *testing.T) {
	if !haveChrome() {
		t.Skip("no Chrome installed")
	}
	var mu sync.Mutex
	posts := map[string]int{}
	marker := 0
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/wwv_flow.accept") {
			_ = r.ParseForm()
			mu.Lock()
			posts[r.PostForm.Get("p_request")]++
			if r.Header.Get(replayHeader) != "" {
				marker++
			}
			mu.Unlock()
			msg := "?success_msg=" + base64.StdEncoding.EncodeToString([]byte("OTP has been sent on your provided Mobile Number"))
			http.Redirect(w, r, "/page"+msg, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		page := apexStubPage("form")
		// apex.submit posts the form, then (as page 50.3 does) posts it again.
		page = strings.Replace(page, `f.submit();`, `f.submit();setTimeout(function(){f.submit()},30);setTimeout(function(){f.submit()},300);`, 1)
		if m := r.URL.Query().Get("success_msg"); m != "" {
			b, _ := base64.StdEncoding.DecodeString(m)
			page = strings.Replace(page, `<div id="msg"></div>`, `<div class="a-Notification">`+string(b)+`</div>`, 1)
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := pool.Acquire(ctx, "cnic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Release()
	s := newLiveSession(sess.Ctx, srv.URL)

	res, err := s.Submit(ctx, cgp.SubmitSpec{PageID: "50", Request: "SMS_OTP", URL: "/page", Expect: "OTP has been sent"})
	time.Sleep(time.Second) // let any late duplicate fire
	mu.Lock()
	defer mu.Unlock()
	t.Logf("ok=%v err=%v posts=%v marker=%d", res.OK, err, posts, marker)
	if err != nil || !res.OK {
		t.Fatalf("submit failed: %v", err)
	}
	if posts["SMS_OTP"] != 1 || len(posts) != 1 {
		t.Fatalf("CDC must receive exactly one SMS_OTP, got %v", posts)
	}
	if marker != 0 {
		t.Fatalf("the replay marker header reached CDC")
	}
}
