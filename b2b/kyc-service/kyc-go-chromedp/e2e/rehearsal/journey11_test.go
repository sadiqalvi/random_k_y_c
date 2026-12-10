//go:build rehearsal

package rehearsal

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// ---- 11. Phase A's UI contract in Chromium, on both pages (owner, 2026-11-30) ------
//
// One server contract, drawn the same by test1 (the partner's own page with the real
// SDK) and test2 (pyPSX's hosted page), as a person meets them:
//
//   - #11  email-code/start says signed_in false; the SDK's 'session' event says
//     signed_in true only after the code is verified (frame protocol and SDK).
//   - #8   the renew answer names the scripts' version, the same as the frame's ?v=;
//     a renewal with the same scripts stays in place.
//   - #7   the documents follow an answer while it is typed, with no reload:
//     required ones first, the rest under "Add more documents (Optional)".
//   - #6   the account type is a badge of its own (hosted: outside the drawer); a
//     switch to Normal shows the owner's words first (Q10); Cancel changes nothing.
//   - #5   after the CDC sign-in, no identity step is drawn while page 50 is read
//     (checking_cdc), and the journey never says issue_date before page 50 is known.
//   - #9   no answer a page shows names an issue, the errata, a CDC page or item.
//   - #10  CDC's corrections are worded for the mode (sealed: the remarks; hosted:
//     pyPSX's page), and never as if they could be sent.
//   - #500 the family-owner declaration has no acceptance token while a name is blank.

var phaseARef = regexp.MustCompile(`#\d+|ERRATA|(?i:\bpage \d+)|\bP\d+_`)

var phaseAShown = map[string]bool{"reason": true, "message": true, "detail": true, "label": true, "note": true, "text": true, "hint": true,
	"status_message": true, "instructions": true, "required_label": true, "optional_label": true, "title": true, "heading": true,
	"paragraphs": true, "checkbox_label": true, "confirm": true, "words": true}

// plainLeaks: every string a page shows (by key) that names an internal reference.
func plainLeaks(raw []byte) []string {
	var doc any
	_ = json.Unmarshal(raw, &doc)
	var out []string
	var walk func(x any, shown bool, path string)
	walk = func(x any, shown bool, path string) {
		switch v := x.(type) {
		case map[string]any:
			for k, y := range v {
				walk(y, shown || phaseAShown[k], path+"."+k)
			}
		case []any:
			for _, y := range v {
				walk(y, shown, path+"[]")
			}
		case string:
			if shown && phaseARef.MatchString(v) {
				out = append(out, path+": "+v)
			}
		}
	}
	walk(doc, false, "")
	return out
}

const normalNotice = "You are switching to a Normal account. To complete your application, you will need to complete biometric verification in the CDC Access app, verify your mobile number ownership, and provide proof of your income or profession. All details you have already entered will remain saved."

// browser11 is Chromium in the KYC image with the partner's page on https://partner.test:8443.
type browser11 struct {
	t        *testing.T
	ctx      context.Context
	mu       sync.Mutex
	page     string
	cmu      sync.Mutex
	contexts map[runtime.ExecutionContextID]bool
	errs     []string
	close    func()
}

func newBrowser11(t *testing.T) *browser11 {
	t.Helper()
	b := &browser11{t: t, contexts: map[runtime.ExecutionContextID]bool{}}
	ln, err := net.Listen("tcp", "127.0.0.1:8443")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, b.page)
	}))
	srv.Listener = ln
	srv.StartTLS()
	nginx := strings.Split(env("REHEARSAL_NGINX", "nginx:443"), ":")[0]
	ips, err := net.LookupHost(nginx)
	if err != nil || len(ips) == 0 {
		t.Fatalf("resolve %s: %v", nginx, err)
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(env("CHROME_PATH", "/usr/bin/chromium")), chromedp.NoSandbox, chromedp.Flag("ignore-certificate-errors", true),
		chromedp.Flag("disable-site-isolation-trials", true), chromedp.Flag("disable-features", "IsolateOrigins,site-per-process"),
		chromedp.Flag("host-resolver-rules", "MAP partner.test 127.0.0.1, MAP kyc.pypsx.com "+ips[0]))
	actx, cancelA := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(actx)
	ctx, cancelT := context.WithTimeout(ctx, 20*time.Minute)
	b.ctx = ctx
	b.close = func() { cancelT(); cancel(); cancelA(); srv.Close() }
	chromedp.ListenTarget(ctx, func(ev any) {
		b.cmu.Lock()
		defer b.cmu.Unlock()
		switch v := ev.(type) {
		case *runtime.EventExecutionContextCreated:
			b.contexts[v.Context.ID] = true
		case *runtime.EventExceptionThrown:
			b.errs = append(b.errs, v.ExceptionDetails.Text)
		}
	})
	return b
}

func (b *browser11) setPage(p string) { b.mu.Lock(); b.page = p; b.mu.Unlock() }

func (b *browser11) navigate(url, ready string) {
	b.t.Helper()
	b.cmu.Lock()
	b.contexts = map[runtime.ExecutionContextID]bool{}
	b.cmu.Unlock()
	if err := chromedp.Run(b.ctx, chromedp.Navigate(url), chromedp.Poll(ready, nil, chromedp.WithPollingTimeout(30*time.Second))); err != nil {
		b.t.Fatalf("%s: %v (script errors %v)", url, err, b.errs)
	}
}

// inFrame runs expr in pyPSX's frame whose key is key; "" when none answers.
func (b *browser11) inFrame(key, expr string) string {
	b.cmu.Lock()
	ids := []runtime.ExecutionContextID{}
	for id := range b.contexts {
		ids = append(ids, id)
	}
	b.cmu.Unlock()
	for _, id := range ids {
		var out string
		_ = chromedp.Run(b.ctx, chromedp.ActionFunc(func(c context.Context) error {
			v, ex, e := runtime.Evaluate(`(()=>{if(new URLSearchParams(location.search).get('key')!==` + fmt.Sprintf("%q", key) + `)return '';` + expr + `})()`).WithContextID(id).WithReturnByValue(true).Do(c)
			if e == nil && ex == nil {
				_ = json.Unmarshal(v.Value, &out)
			}
			return nil
		}))
		if out != "" {
			return out
		}
	}
	return ""
}

// until waits for inFrame(key, expr) to answer "ok".
func (b *browser11) until(what, key, expr string, wait time.Duration) {
	b.t.Helper()
	end := time.Now().Add(wait)
	for b.inFrame(key, expr) != "ok" {
		if time.Now().After(end) {
			b.t.Fatalf("%s: not seen in %s (frame %q; script errors %v)", what, wait, key, b.errs)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (b *browser11) typeIn(key, value string, checked bool) {
	b.t.Helper()
	b.until("field "+key, key, fmt.Sprintf(`const el=document.querySelector('input');if(!el)return '';el.value=%q;el.checked=%v;el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));return 'ok'`, value, checked), 30*time.Second)
}

func (b *browser11) eval(expr string, out any) {
	b.t.Helper()
	if err := chromedp.Run(b.ctx, chromedp.Evaluate(expr, out, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); err != nil {
		b.t.Fatalf("%.120s: %v", expr, err)
	}
}

func (b *browser11) poll(what, expr string, wait time.Duration) {
	b.t.Helper()
	if err := chromedp.Run(b.ctx, chromedp.Poll(expr, nil, chromedp.WithPollingTimeout(wait))); err != nil {
		var dbg string
		_ = chromedp.Run(b.ctx, chromedp.Evaluate(`JSON.stringify({current:typeof current!=='undefined'?current:'',next:typeof appState!=='undefined'?appState.canonical?.next:'',msg:document.querySelector('#message')?.textContent||''})`, &dbg))
		b.t.Fatalf("%s: %v (%s; script errors %v)", what, err, dbg, b.errs)
	}
}

func TestJourney11PhaseAUIContract(t *testing.T) {
	if os.Getenv("REHEARSAL_BROWSER") != "1" {
		t.Skip("runs in the journeys-browser service (Chromium)")
	}
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443"))
	s := newStack(t)
	start := time.Now()
	b := newBrowser11(t)
	defer b.close()
	// The secure fields' half (test1's page, the frames) was removed with them in Step 2b
	// (2026-12-08); the hosted page keeps every rule above that is its own.
	journey11Hosted(t, s, b)
	t.Logf("JOURNEY 11 PASS (%s)", fmtDur(time.Since(start)))
}

// test2: pyPSX's hosted page, as the person uses it.
func journey11Hosted(t *testing.T, s *stack, b *browser11) {
	a := newApplicant(133, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if r.Code != 201 {
		t.Fatalf("handoff: %d %s", r.Code, r.Body)
	}
	b.navigate(str(r.json(t), "url"), `typeof call==='function'&&!document.querySelector('#entry').hidden`)
	b.eval(`window.__page=1`, nil)

	// #11 on the hosted page: the email step says signed_in false; the verify, true.
	var out string
	b.eval(fmt.Sprintf(`call('email',{cnic:%q,path:'new',account_type:'ASN',email:%q,mobile:%q}).then(r=>JSON.stringify(r))`, a.CNIC, a.Email, a.Mobile), &out)
	if !strings.Contains(out, `"signed_in":false`) {
		t.Fatalf("#11 hosted email: %s", out)
	}
	b.eval(fmt.Sprintf(`call('verify',{code:%q,consent:true,terms_version:'pypsx-cdc-terms-2026-10-29'}).then(r=>JSON.stringify(r))`, s.mailCode(t, a.Email)), &out)
	if !strings.Contains(out, `"signed_in":true`) {
		t.Fatalf("#11 hosted verify: %s", out)
	}
	// As the page's own verify does.
	b.eval(`(async()=>{$('entry').hidden=true;$('verification').hidden=true;$('work').hidden=false;await refresh();return 1})()`, nil)

	// #6: the type outside the drawer; Normal asks first; Cancel changes nothing. Step 1b
	// (owner, 2026-12-04, issue #4) made the badge one pill that opens a two-way choice:
	// the same presses, through the pill's menu.
	// The page takes no press while a step runs (run(), busy): each press waits for it.
	pick := func(ty string) string {
		return `(()=>{const box=$('accountType');box.querySelector('button.type-pill').click();box.querySelector('.type-menu button[data-type="` + ty + `"]').click();return 1})()`
	}
	pill := func(name string) string {
		return `$('accountType').querySelectorAll('button.type-pill').length===1&&$('accountType').querySelector('button.type-pill').textContent==='` + name + `'`
	}
	b.poll("#6 the hosted type", `!busy&&!$('accountType').hidden&&`+pill("Sahulat")+`&&!$('drawer').contains($('accountType'))`, 30*time.Second)
	b.eval(pick("NOR"), nil)
	b.poll("#6 the hosted dialog", fmt.Sprintf(`$('typeConfirm').open&&$('typeConfirmText').textContent===%q`, normalNotice), 10*time.Second)
	b.eval(`$('typeConfirmCancel').click()`, nil)
	time.Sleep(2 * time.Second)
	if sw := switchAction(s.canonicalAPI(t, app)); sw.Current != "ASN" {
		t.Fatalf("#6 hosted Cancel switched: %+v", sw)
	}
	b.poll("#6 the page free after Cancel", `!busy`, 30*time.Second)
	b.eval(pick("NOR"), nil)
	b.poll("#6 the dialog again", `$('typeConfirm').open`, 10*time.Second)
	b.eval(`$('typeConfirmGo').click()`, nil)
	b.poll("#6 Normal after Continue", `!busy&&`+pill("Normal"), 60*time.Second)
	// Back to Sahulat: no words before it (only Normal has them).
	b.eval(pick("ASN"), nil)
	b.poll("#6 Sahulat again", `!$('typeConfirm').open&&`+pill("Sahulat"), 60*time.Second)
	t.Log("#6 hosted: one type pill outside the drawer, the owner's words, Cancel kept ASN, Continue switched, back to ASN")

	// #7: the documents follow the zakat answer typed on the profile page, no reload.
	b.poll("#7 the profile forms", `!!$('profileForms').querySelector('section[data-form="zakat.answers"] select')`, 60*time.Second)
	zakat := func(v string) {
		b.eval(fmt.Sprintf(`(()=>{const s=[...$('profileForms').querySelectorAll('section[data-form="zakat.answers"] select')].find(x=>[...x.options].some(o=>o.value==='6'));s.value=%q;s.dispatchEvent(new Event('change',{bubbles:true}));return 1})()`, v), nil)
	}
	has := `[...$('requiredDocs').children].some(r=>r.dataset.kind==='zakat_cz50')`
	b.poll("#7 the optional documents", `!$('optionalDocsBox').hidden&&$('optionalDocsBox').querySelector('summary').textContent==='Add more documents (Optional)'&&!!$('optionalDocs').querySelector('[data-kind="other1"]')`, 30*time.Second)
	zakat("6")
	b.poll("#7 the CZ-50 with zakat 6", has, 10*time.Second)
	zakat("5")
	b.poll("#7 the CZ-50 gone with 5", "!"+has+"&&window.__page===1", 10*time.Second)
	t.Log("#7 hosted: CZ-50 required with zakat 6 and gone with 5, optional documents grouped, no reload")

	// #5: registration on CDC, then the kept sign-in. While page 50 is read no identity
	// step is drawn, and the journey never says issue_date before page 50 is known.
	b.eval(`window.__seen=[];window.__rec=setInterval(()=>__seen.push(current+'|'+(appState.canonical?.next||'')),50)`, nil)
	press := func(action string, body any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		var res string
		for end := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			b.eval(fmt.Sprintf(`call(%q,%s).then(r=>JSON.stringify(r)).catch(e=>'ERR '+e.message)`, action, raw), &res)
			if !strings.HasPrefix(res, "ERR ") || !strings.Contains(strings.ToLower(res), "still running") || time.Now().After(end) {
				break
			}
		}
		if strings.HasPrefix(res, "ERR ") {
			t.Fatalf("hosted %s: %s", action, res)
		}
		var j struct {
			ID string `json:"job_id"`
		}
		if json.Unmarshal([]byte(res), &j) == nil && j.ID != "" {
			mustOK(t, "hosted "+action, s.wait(t, app, j.ID, 4*time.Minute))
		}
		b.eval(`refresh().then(()=>1)`, nil)
	}
	press("register", map[string]string{"email": a.Email, "mobile": a.Mobile})
	fs := s.fakeState(t, a.CNIC)
	press("otp", map[string]string{"email_otp": fs.EmailCode, "sms_otp": fs.SMSCode})
	checked := 0
	done := make(chan struct{})
	go func() { // the journey as every client reads it, while the page works
		defer close(done)
		for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
			j, truth, _, ok := s.canonOK(t, app)
			if !ok {
				continue
			}
			checked++
			if j.Next == "issue_date" && kycstate.Page50Unread(truth) {
				t.Errorf("#5: the journey says issue_date before page 50 is read (truth %+v)", truth.Page50)
				return
			}
			if gateOf(j, "issue_date") != "" {
				return
			}
		}
	}()
	press("reuse", map[string]any{})
	b.poll("#5 an identity step after CDC's page 50", `appState.canonical?.next&&appState.canonical.next!=='checking_cdc'&&!busy`, 3*time.Minute)
	<-done
	var seen string
	b.eval(`clearInterval(__rec),JSON.stringify([...new Set(__seen)])`, &seen)
	if strings.Contains(seen, `issue|checking_cdc`) || strings.Contains(seen, `biometric|checking_cdc`) {
		t.Fatalf("#5: an identity step was drawn while CDC was checked: %s", seen)
	}
	t.Logf("#5 hosted: steps drawn %s; %d journey reads, none said issue_date before page 50", seen, checked)

	// #9 and #10 on the hosted application.
	b.eval(`Promise.all([call('state'),call('forms')]).then(x=>JSON.stringify(x))`, &out)
	if leaks := plainLeaks([]byte(out)); len(leaks) > 0 {
		t.Fatalf("#9 hosted state and forms: %v", leaks)
	}
	disc := json.RawMessage(`[{"section":"Documents","field_name":"CNIC Back","note":"blurry image"}]`)
	if err := s.canonStore(t).RecordCDCStatus(context.Background(), s.storeApp(t, app).Tenant, app, "TBR", "TRAN-J11H", disc, time.Now()); err != nil {
		t.Fatal(err)
	}
	e := s.call(t, "GET", "/v1/kyc/applications/"+app+"/errors", nil)
	// White-label since Step 1b (issue #8, owner 2026-12-04): the hosted sentence names the
	// hosted verification page, never pyPSX's.
	// Since 2026-12-09 (owner, known-issues #531) corrections are sent from the hosted page.
	if !strings.Contains(string(e.Body), "on the hosted verification page") || strings.Contains(string(e.Body), "pyPSX's page") || strings.Contains(string(e.Body), "not open yet") || !strings.Contains(string(e.Body), "sends them to CDC") {
		t.Fatalf("#10 hosted /errors: %d %.500s", e.Code, e.Body)
	}
	t.Log("#9 hosted answers plain; #10 hosted: the corrections point at the hosted verification page, where they are sent")
}

// gateOf is a gate's status in a journey ("" when the gate is not known yet).
func gateOf(j kycstate.Journey, key string) kycstate.GateStatus {
	for _, g := range j.Gates {
		if g.Key == key && g.Status != kycstate.GateUnknown {
			return g.Status
		}
	}
	return ""
}
