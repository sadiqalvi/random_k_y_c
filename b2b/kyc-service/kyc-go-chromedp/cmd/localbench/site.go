package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// siteHandler serves a page shaped like a CGP (Oracle APEX) form page: a large
// server-rendered form, three blocking scripts that define apex.*, a stylesheet,
// images, web fonts, and one stalled resource standing in for the reCAPTCHA frame
// or a slow CDN asset. Every response carries a simulated round trip (rtt) so the
// numbers are not pure loopback.
func siteHandler() http.Handler {
	const rtt = 80 * time.Millisecond
	mux := http.NewServeMux()
	filler := strings.Repeat("/* apex runtime filler */ function f(){return 1}\n", 6000) // ~300 KB

	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond) // server think time for a page render
		var b strings.Builder
		b.WriteString(`<!doctype html><html><head><title>CGP</title>
<link rel="stylesheet" href="/static/app.css">
<style>@font-face{font-family:A;src:url(/static/a.woff2)}@font-face{font-family:B;src:url(/static/b.woff2)}body{font-family:A,B}</style>
<script src="/static/jquery.js"></script><script src="/static/apex_desktop.js"></script><script src="/static/apex_items.js"></script>
</head><body><form id="wwvFlowForm" action="/wwv_flow.accept" method="post">`)
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&b, `<div class="t-Form-fieldContainer"><label for="P52_F%d">Field %d</label><input id="P52_F%d" name="P52_F%d" value="v%d" data-protected="abcdef0123456789"></div>`, i, i, i, i, i)
		}
		for i := 0; i < 15; i++ {
			fmt.Fprintf(&b, `<img src="/static/img%d.png">`, i)
		}
		b.WriteString(`<img src="/static/stalled.png"><input type="hidden" id="pSalt" value="123"><input type="hidden" id="pPageItemsProtected" value="xyz"></form></body></html>`)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	})
	mux.HandleFunc("/static/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/static/")
		switch {
		case name == "stalled.png":
			time.Sleep(4 * time.Second)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, 100))
			return
		case strings.HasSuffix(name, ".js"):
			time.Sleep(rtt)
			w.Header().Set("Content-Type", "application/javascript")
			body := filler
			if name == "apex_items.js" {
				body += `window.apex={item:function(n){return{getValue:function(){var e=document.getElementById(n);return e?e.value:''}}},submit:function(){}};`
			}
			_, _ = w.Write([]byte(body))
		case strings.HasSuffix(name, ".css"):
			time.Sleep(rtt)
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(strings.Repeat(".t-Form-fieldContainer{margin:2px;padding:1px}\n", 2000)))
		case strings.HasSuffix(name, ".woff2"):
			time.Sleep(rtt)
			w.Header().Set("Content-Type", "font/woff2")
			_, _ = w.Write(make([]byte, 60<<10))
		default: // images
			time.Sleep(rtt)
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(20<<10))
			_, _ = w.Write(make([]byte, 20<<10))
		}
	})
	// No caching: every render refetches, as a fresh CDC render would.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
