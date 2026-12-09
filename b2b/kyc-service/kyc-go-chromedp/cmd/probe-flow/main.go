// Command probe-flow is a READ-ONLY capture of what a logged-in applicant sees:
// the page login lands on, home, and every page-50 sub-step. It only navigates
// (GET) — no submit, no Dynamic Action is fired by it — and writes each page's
// HTML plus a summary (items, buttons, Dynamic Actions, visible text) to OUT_DIR.
// The captures hold the test applicant's details: keep them off the repo.
//
//	CGP_USER / CGP_PASS  test CNIC + password (never logged)
//	OUT_DIR              where to write (default ./probe-out)
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

const summaryJS = `(function(){
  function lab(e){var l=document.querySelector('label[for="'+e.id+'"]');return l?l.innerText.trim():''}
  function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
  var items=[].slice.call(document.querySelectorAll('input,select,textarea')).filter(function(e){return e.id&&!/^p[A-Z]/.test(e.id)}).map(function(e){
    return {id:e.id,type:e.type,visible:vis(e),label:lab(e),value:(e.type==='password'?'':String(e.value||'').slice(0,120)),
      options:e.tagName==='SELECT'?[].slice.call(e.options).map(function(o){return o.value+'='+o.text}).slice(0,20):undefined}});
  var buttons=[].slice.call(document.querySelectorAll('button,a.t-Button,input[type=button]')).map(function(b){
    return {id:b.id,text:(b.innerText||b.value||'').trim().slice(0,80),visible:vis(b),onclick:(b.getAttribute('onclick')||b.getAttribute('href')||'').slice(0,300)}}).filter(function(b){return b.text||b.onclick});
  var da=(window.apex&&apex.da&&apex.da.gEventList)?apex.da.gEventList.map(function(e){return {name:e.name,trig:e.triggeringElement,ev:e.bindEventType,
    cond:e.triggeringConditionType,expr:e.triggeringExpression,actions:(e.actionList||[]).map(function(a){return {action:a.action,name:a.name,
      a1:String(a.attribute01||'').slice(0,600),a2:String(a.attribute02||'').slice(0,300),a3:String(a.attribute03||'').slice(0,300),
      affected:a.affectedElements,ajax:!!a.ajaxIdentifier}})}}):null;
  var regions=[].slice.call(document.querySelectorAll('.t-Region,.t-Alert,.t-Wizard,.a-Dialog')).filter(vis).map(function(r){
    var h=r.querySelector('.t-Region-title,.t-Alert-title,h1,h2,h3');return {id:r.id,title:h?h.innerText.trim():'',text:r.innerText.trim().slice(0,800)}}).slice(0,30);
  return JSON.stringify({url:location.href,title:document.title,text:document.body.innerText.slice(0,6000),items:items,buttons:buttons,da:da,regions:regions},null,1);
})()`

func main() {
	user, pass := os.Getenv("CGP_USER"), os.Getenv("CGP_PASS")
	if user == "" || pass == "" {
		log.Fatal("set CGP_USER and CGP_PASS")
	}
	out := os.Getenv("OUT_DIR")
	if out == "" {
		out = "probe-out"
	}
	_ = os.MkdirAll(out, 0o755)

	ctx, cancel, err := browser.Launch(context.Background(), browser.Config{
		Headless: true, UserAgent: os.Getenv("CGP_UA"), ChromePath: os.Getenv("CHROME_PATH"),
	})
	if err != nil {
		log.Fatalf("launch: %v", err)
	}
	defer cancel()
	ctx, cancelT := context.WithTimeout(ctx, 4*time.Minute)
	defer cancelT()

	e := cgp.DefaultEndpoints()
	res, err := cgp.Login(ctx, e, user, pass)
	if err != nil {
		log.Fatalf("login: %v", err)
	}
	log.Printf("login ok=%v final=%s accept=%d detail=%s", res.OK, res.FinalURL, res.AcceptStatus, res.Detail)
	time.Sleep(3 * time.Second)
	capture(ctx, out, "00_after_login")

	instance := ""
	if u, err := url.Parse(res.FinalURL); err == nil {
		instance = u.Query().Get("session")
	}
	if instance == "" {
		var loc string
		_ = chromedp.Run(ctx, chromedp.Location(&loc))
		if u, err := url.Parse(loc); err == nil {
			instance = u.Query().Get("session")
		}
	}
	log.Printf("instance=%s", instance)
	if !res.OK || instance == "" {
		log.Printf("not on home; captured the landing page only")
		return
	}

	visit(ctx, out, "01_home", e.BaseURL+cgp.HomeURL(instance))
	for _, step := range []string{"1", "2", "3", "4"} {
		c := cgp.IdentityContext{CNIC: cgp.Digits(user), Instance: instance, CurrentStep: step}
		visit(ctx, out, "02_p50_step"+step, e.BaseURL+c.URL())
	}
}

func visit(ctx context.Context, out, name, u string) {
	if err := cgp.NavigateReady(ctx, u, 40*time.Second); err != nil {
		log.Printf("%s: navigate: %v", name, err)
	}
	time.Sleep(2500 * time.Millisecond)
	capture(ctx, out, name)
}

func capture(ctx context.Context, out, name string) {
	var html, sum string
	_ = chromedp.Run(ctx, chromedp.OuterHTML("html", &html))
	if err := chromedp.Run(ctx, chromex.Evaluate(summaryJS, &sum)); err != nil {
		sum = fmt.Sprintf(`{"err":%q}`, err.Error())
	}
	_ = os.WriteFile(filepath.Join(out, name+".html"), []byte(html), 0o600)
	_ = os.WriteFile(filepath.Join(out, name+".json"), []byte(sum), 0o600)
	var s struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal([]byte(sum), &s)
	log.Printf("%s: %s (%s) %d bytes", name, s.Title, s.URL, len(html))
}
