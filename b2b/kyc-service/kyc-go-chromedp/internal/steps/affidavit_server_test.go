package steps

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
)

type affidavitServer struct {
	religion atomic.Value
	accepts  atomic.Int32
}

func newAffidavitServer() *affidavitServer {
	a := &affidavitServer{}
	a.religion.Store("")
	return a
}

func (a *affidavitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	switch {
	case strings.HasSuffix(r.URL.Path, "wwv_flow.accept"):
		a.accepts.Add(1)
	case strings.HasSuffix(r.URL.Path, "wwv_flow.ajax"):
		_ = r.ParseForm()
		a.religion.Store(r.PostForm.Get("religion"))
	case strings.HasPrefix(r.URL.Path, "/affidavit"):
		fmt.Fprintf(w, `<input id="pFlowStepId" value="146"><p>I am a Non-Muslim (Religion: %s) and</p>`, a.religion.Load())
	default:
		class := "run-da-link"
		if r.URL.Path == "/54-other" {
			class = "another-link"
		}
		fmt.Fprint(w, `<!doctype html><input id="pFlowStepId" value="54"><input id="P54_ZAKAT_RELIGION" name="P54_ZAKAT_RELIGION">
<a class="`+class+`" href="javascript:apex.navigation.dialog('/affidavit-solemn-affirmation-form?cs=x',{})">here</a>
<script>window.apex={jQuery:{active:0},item:function(n){var e=document.getElementById(n);return {setValue:function(v){e.value=v},getValue:function(){return e.value}}},navigation:{dialog:function(){}},submit:function(){}};
document.querySelectorAll('.run-da-link').forEach(function(l){l.addEventListener('click',function(){apex.jQuery.active++;fetch('/wwv_flow.ajax',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'religion='+encodeURIComponent(document.getElementById('P54_ZAKAT_RELIGION').value)}).then(function(){apex.jQuery.active--})})});</script>`)
	}
}
