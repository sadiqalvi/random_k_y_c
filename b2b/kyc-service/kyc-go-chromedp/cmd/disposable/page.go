package main

import (
	"html/template"
	"net/http"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// pageView is the reference page's data model.
type pageView struct {
	Accounts  []accountView
	TestIDs   []map[string]string
	Live      bool
	FormPages []formPage
}

// formPage is one submittable page rendered as a fillable form (live panel).
type formPage struct {
	ID     string
	Title  string
	Fields []formField
}

type formField struct {
	Item     string
	Label    string
	Options  []string // non-empty → render a <select>
	ReadOnly bool     // NADRA-owned / locked → shown disabled, not submitted
	Required bool
	IsDate   bool
}

type accountView struct {
	Type    string
	Pages   []pageBlock
	Caveats map[string]string
}

type pageBlock struct {
	ID     string
	Fields []fieldRow
}

type fieldRow struct {
	Item      string
	Label     string
	Behaviour string
	Required  bool
	Visible   bool
	Options   string // compact preview of dropdown options
	Class     string // css class by behaviour
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	view := pageView{Live: s.live}
	for _, at := range []string{reference.AccountASN, reference.AccountNOR} {
		schema, err := reference.Load(at)
		if err != nil {
			continue
		}
		av := accountView{Type: at, Caveats: schema.Caveats}
		for _, pid := range schema.PageIDs() {
			pb := pageBlock{ID: pid}
			for _, f := range schema.FieldsFor(pid) {
				pb.Fields = append(pb.Fields, fieldRow{
					Item: f.Item, Label: f.Label, Behaviour: f.Behaviour(),
					Required: f.Required, Visible: f.Visible,
					Options: previewOptions(f.Options), Class: cssClass(f.Behaviour()),
				})
			}
			av.Pages = append(av.Pages, pb)
		}
		view.Accounts = append(view.Accounts, av)
	}
	for _, id := range s.testIDs {
		view.TestIDs = append(view.TestIDs, id.safe())
	}
	// Schema-driven fill forms for the submittable pages (live panel). ASN schema —
	// the field set is close enough for a test tool; the raw submit works regardless.
	if s.live {
		if schema, err := reference.Load(reference.AccountASN); err == nil {
			for _, pid := range submittablePageOrder {
				meta, ok := pageSubmit[pid]
				if !ok {
					continue
				}
				fp := formPage{ID: pid, Title: pageTitle(pid, meta.request)}
				for _, f := range schema.FieldsFor(pid) {
					if !f.Visible {
						continue
					}
					fp.Fields = append(fp.Fields, formField{
						Item: f.Item, Label: f.Label, Options: cleanOpts(f.Options),
						ReadOnly: f.ReadOnly, Required: f.Required,
						IsDate: strings.Contains(strings.ToLower(f.Label), "date"),
					})
				}
				view.FormPages = append(view.FormPages, fp)
			}
		}
	}
	sort.SliceStable(view.TestIDs, func(i, j int) bool { return view.TestIDs[i]["label"] < view.TestIDs[j]["label"] })

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := indexTmpl.Execute(w, view); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// submittablePageOrder is the flow order of the schema-driven fill forms.
var submittablePageOrder = []string{"52.1", "52.2", "54.1", "54.3", "54.4", "55.1", "55.2"}

func pageTitle(pid, request string) string {
	names := map[string]string{
		"52.1": "Personal details", "52.2": "Contact & address",
		"54.1": "Profession", "54.3": "Nominee", "54.4": "Zakat",
		"55.1": "FATCA / tax residence", "55.2": "AML / screening",
	}
	return names[pid] + " — page " + pid + " (" + request + ")"
}

func cleanOpts(opts []string) []string {
	var out []string
	for _, o := range opts {
		if strings.TrimSpace(o) != "" {
			out = append(out, o)
		}
	}
	return out
}

func previewOptions(opts []string) string {
	var real []string
	for _, o := range opts {
		if strings.TrimSpace(o) != "" {
			real = append(real, o)
		}
	}
	if len(real) == 0 {
		return ""
	}
	if len(real) > 8 {
		return strings.Join(real[:8], ", ") + " … (" + itoa(len(real)) + " total)"
	}
	return strings.Join(real, ", ")
}

func cssClass(behaviour string) string {
	switch behaviour {
	case "auto-filled (locked)":
		return "locked"
	case "dropdown":
		return "dropdown"
	case "hidden":
		return "hidden"
	default:
		return "text"
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

var indexTmpl = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>KYC Reference &amp; Self-Test</title>
<style>
 :root{color-scheme:light dark;--bg:#0f1216;--panel:#171b21;--ink:#e6e9ef;--muted:#9aa4b2;--line:#2a313b;--accent:#3b82f6;--accent-hover:#2563eb;--ok:#10b981;--warn:#f59e0b;--bad:#ef4444;--lock:#d97706;--drop:#60a5fa}
 @media (prefers-color-scheme:light){:root{--bg:#f8fafc;--panel:#fff;--ink:#0f172a;--muted:#64748b;--line:#e2e8f0;--accent:#2563eb;--accent-hover:#1d4ed8}}
 *{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--ink);font:14px/1.5 system-ui,Segoe UI,Roboto,sans-serif}
 header{padding:20px 24px;border-bottom:1px solid var(--line);background:var(--panel);display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:12px}
 h1{margin:0 0 4px;font-size:20px;font-weight:700}.sub{color:var(--muted);font-size:13px}
 main{max-width:1120px;margin:0 auto;padding:24px 16px}
 .panel{background:var(--panel);border:1px solid var(--line);border-radius:12px;padding:20px;margin:20px 0;box-shadow:0 1px 3px rgba(0,0,0,.08)}
 h2{font-size:16px;margin:0 0 8px;font-weight:600}h3{font-size:14px;margin:18px 0 6px;color:var(--muted);font-weight:600}
 table{width:100%;border-collapse:collapse;font-size:13px}
 th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--line);vertical-align:top}
 th{color:var(--muted);font-weight:600;background:rgba(127,127,127,.04)}
 .tag{display:inline-block;padding:2px 8px;border-radius:999px;font-size:11px;font-weight:600}
 .locked{background:rgba(217,119,6,.16);color:var(--lock)}
 .dropdown{background:rgba(59,130,246,.16);color:var(--drop)}
 .text{background:rgba(100,116,139,.16);color:var(--muted)}
 .hidden{background:rgba(100,116,139,.08);color:var(--muted);opacity:.7}
 .req{color:var(--bad);font-weight:700}
 .opts{color:var(--muted);font-size:12px}
 .tabs{display:flex;gap:8px;margin-bottom:12px}
 .tab{padding:7px 14px;border:1px solid var(--line);border-radius:8px;cursor:pointer;background:transparent;color:var(--ink);font-weight:500;transition:all .15s}
 .tab.on{background:var(--accent);color:#fff;border-color:var(--accent)}
 details{margin:10px 0;border:1px solid var(--line);border-radius:8px;background:rgba(127,127,127,.02)}
 summary{padding:10px 14px;cursor:pointer;font-weight:600;user-select:none}
 details[open] summary{border-bottom:1px solid var(--line)}
 .pad{padding:14px}
 button.run{background:var(--accent);color:#fff;border:0;border-radius:8px;padding:8px 16px;cursor:pointer;font-weight:600;transition:background .15s}
 button.run:hover{background:var(--accent-hover)}
 button.sec{background:rgba(127,127,127,.12);color:var(--ink);border:1px solid var(--line);border-radius:8px;padding:7px 12px;cursor:pointer;font-weight:500}
 button.sec:hover{background:rgba(127,127,127,.2)}
 button:disabled{opacity:.5;cursor:not-allowed}
 input,select{background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:6px;padding:7px 10px;font:inherit}
 input:focus,select:focus{outline:2px solid var(--accent);border-color:transparent}
 .idrow{display:flex;align-items:center;gap:12px;padding:10px 0;border-bottom:1px solid var(--line);flex-wrap:wrap}
 .note{color:var(--muted);font-size:12px}
 .result{margin-top:12px;font-size:13px;padding:12px;border-radius:8px;background:rgba(127,127,127,.05);border:1px solid var(--line);display:none}
 .stage{display:flex;justify-content:space-between;padding:4px 0;border-bottom:1px dashed var(--line)}
 .ok{color:var(--ok);font-weight:600}.bad{color:var(--bad);font-weight:600}.warn{color:var(--warn);font-weight:600}
 code{background:rgba(127,127,127,.14);padding:2px 6px;border-radius:4px;font-family:monospace;font-size:12px}
 .badge{padding:3px 8px;border-radius:6px;font-size:11px;font-weight:700;text-transform:uppercase}
 .b-live{background:rgba(239,68,68,.16);color:var(--bad);border:1px solid rgba(239,68,68,.3)}
 .b-safe{background:rgba(16,185,129,.16);color:var(--ok);border:1px solid rgba(16,185,129,.3)}
 .toast{position:fixed;top:20px;right:20px;z-index:9999;padding:12px 20px;border-radius:8px;background:#1e293b;color:#f8fafc;box-shadow:0 10px 25px rgba(0,0,0,.3);border-left:4px solid var(--accent);font-weight:500;display:none;max-width:400px;animation:slideIn .2s ease-out}
 @keyframes slideIn{from{transform:translateY(-10px);opacity:0}to{transform:translateY(0);opacity:1}}
 .card{background:rgba(127,127,127,.04);border:1px solid var(--line);border-radius:8px;padding:12px;margin:8px 0}
</style></head><body>
<div id="toast" class="toast"></div>
<header>
 <div>
  <h1>KYC Reference &amp; Self-Test</h1>
  <div class="sub">Pakistan Centralized Gateway Portal (CGP / CDC) Integration Harness</div>
 </div>
 <div>
  {{if .Live}}
   <span class="badge b-live">● LIVE MUTATING MODE (LIVE_SUBMIT=true)</span>
  {{else}}
   <span class="badge b-safe">● READ-ONLY MODE (SAFE)</span>
  {{end}}
 </div>
</header>
<main>

 <div class="panel">
  <h2>Live self-test</h2>
  <div class="note">Drives real Cloudflare + Oracle APEX login and reads back the full verification state &amp; post-submission discrepancy grid.</div>
  {{if .TestIDs}}
   {{range .TestIDs}}
   <div class="idrow">
    <div style="min-width:260px">
     <strong>{{.label}}</strong><br>
     <code>{{.cnic_mask}}</code>
    </div>
    <button class="run" onclick="selftest('{{.cnic}}', this)">⚡ Run self-test</button>
    <div class="note" style="flex:1">{{.note}}</div>
    <div class="result" id="r-{{.cnic}}" style="width:100%"></div>
   </div>
   {{end}}
  {{else}}
   <div class="note bad">No test IDs loaded — add <code>testdata/test_ids.json</code> and restart.</div>
  {{end}}
 </div>

 {{if .Live}}
 <div class="panel" style="border-color:rgba(239,68,68,.4)">
  <h2>⚠ Live Verify &amp; Form Submission Panel (Writes to CDC)</h2>
  <div class="note bad">Mutates real state on CDC portal. Use Profile 1 (Mid-Submission Draft) to test OTPs/Forms, and Profile 2 to inspect discrepancies.</div>
  {{range .TestIDs}}
  <details>
   <summary><strong>{{.label}}</strong> &middot; <code>{{.cnic_mask}}</code></summary>
   <div class="pad" data-cnic="{{.cnic}}">
    <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap">
     <button class="run" onclick="lvOpen(this,'{{.cnic}}')">🚀 Connect Live Session</button>
     <button class="sec" onclick="lvStatus(this)">📋 Review Objections / Discrepancies</button>
     <button class="sec" onclick="lvPrefill(this)">👤 Fetch NADRA Prefill (AKSA)</button>
     <span class="lv-tok note"></span>
    </div>

    <div class="lv-actions" style="display:none;margin-top:16px">
     <h3>1. Identity &amp; Channel Verifications (Page 50)</h3>
     <div class="card">
      <div class="idrow">
       <input class="lv-email" style="min-width:240px" placeholder="email address (e.g. name@example.com)">
       <button class="sec" onclick="lvAct(this,'send_email_otp')">Send Email OTP</button>
       <input class="lv-eotp" style="width:120px" placeholder="6-digit OTP">
       <button class="run" onclick="lvAct(this,'verify_email_otp')">Verify Email</button>
      </div>
      <div class="idrow">
       <input class="lv-mobile" style="min-width:240px" placeholder="mobile number (03xxxxxxxxx)">
       <button class="sec" onclick="lvAct(this,'send_sms_otp')">Send SMS OTP</button>
       <input class="lv-sotp" style="width:120px" placeholder="6-digit OTP">
       <button class="run" onclick="lvAct(this,'verify_sms_otp')">Verify Mobile</button>
      </div>
      <div class="idrow">
       <input class="lv-iban" style="min-width:280px" placeholder="IBAN (PK36SCBL0000001123456702)">
       <button class="sec" onclick="lvAct(this,'lookup_bank')">🔍 Lookup Bank Name</button>
       <button class="run" onclick="lvAct(this,'verify_iban')">Verify IBAN</button>
      </div>
     </div>

     <h3>2. Multi-Section Forms (Live Submits)</h3>
     <div class="note">Fill the fields below to submit directly into CDC's database. Auto-filled/NADRA fields are locked.</div>
     {{range $.FormPages}}
     <details class="fillpage" data-page="{{.ID}}">
      <summary>{{.Title}} &middot; {{len .Fields}} fields</summary>
      <div class="pad">
       {{range .Fields}}
       <div class="idrow">
        <label style="min-width:240px">{{.Label}}{{if .Required}} <span class="req">*</span>{{end}}<br><span class="note"><code>{{.Item}}</code></span></label>
        {{if .ReadOnly}}
         <input disabled placeholder="auto-filled by NADRA (locked)">
        {{else if .Options}}
         <select data-item="{{.Item}}"><option value="">— Select Option —</option>{{range .Options}}<option value="{{.}}">{{.}}</option>{{end}}</select>
        {{else}}
         <input data-item="{{.Item}}" placeholder="{{if .IsDate}}YYYY-MM-DD{{else}}Enter value{{end}}">
        {{end}}
       </div>
       {{end}}
       <button class="run" style="margin-top:10px" onclick="lvSubmitPage(this,'{{.ID}}')">Submit Page {{.ID}} to CDC</button>
      </div>
     </details>
     {{end}}

     <div style="margin-top:16px">
      <button class="sec" onclick="lvClose(this)">✕ Disconnect Session</button>
     </div>
    </div>
    <div class="result lv-result" style="width:100%"></div>
   </div>
  </details>
  {{end}}
 </div>
 {{end}}

 <div class="panel">
  <h2>Field schema reference</h2>
  <div class="legend note" style="margin-bottom:12px">
   <span><span class="tag dropdown">dropdown</span> pick from options</span> &nbsp;
   <span><span class="tag locked">auto-filled (locked)</span> NADRA-owned, not editable</span> &nbsp;
   <span><span class="tag text">free text</span></span> &nbsp;
   <span><span class="tag hidden">hidden</span> not shown for this account</span> &nbsp;
   <span><span class="req">*</span> required</span>
  </div>
  <div class="tabs">
   {{range $i, $a := .Accounts}}<button class="tab {{if eq $i 0}}on{{end}}" onclick="showAcct('{{$a.Type}}',this)">{{$a.Type}} Account Schema</button>{{end}}
  </div>
  {{range $i, $a := .Accounts}}
  <div class="acct" id="acct-{{$a.Type}}" style="{{if ne $i 0}}display:none{{end}}">
   {{range $a.Pages}}
   <details>
    <summary>Page {{.ID}} &middot; {{len .Fields}} fields</summary>
    <div class="pad"><table>
     <tr><th>Item</th><th>Label</th><th>Behaviour</th><th>Req</th><th>Options</th></tr>
     {{range .Fields}}
     <tr>
      <td><code>{{.Item}}</code></td>
      <td>{{.Label}}</td>
      <td><span class="tag {{.Class}}">{{.Behaviour}}</span></td>
      <td>{{if .Required}}<span class="req">*</span>{{end}}</td>
      <td class="opts">{{.Options}}</td>
     </tr>
     {{end}}
    </table></div>
   </details>
   {{end}}
  </div>
  {{end}}
 </div>

</main>
<script>
function toast(msg, type){
 var t=document.getElementById('toast');
 t.innerHTML=msg; t.style.display='block';
 t.style.borderLeftColor=type==='ok'?'var(--ok)':(type==='bad'?'var(--bad)':'var(--accent)');
 clearTimeout(window.__toastTimer);
 window.__toastTimer=setTimeout(function(){t.style.display='none';}, 6000);
}
function showAcct(t, btn){
 document.querySelectorAll('.acct').forEach(function(e){e.style.display='none'});
 document.getElementById('acct-'+t).style.display='';
 document.querySelectorAll('.tab').forEach(function(b){b.classList.remove('on')});
 btn.classList.add('on');
}
async function selftest(cnic, btn){
 var box=document.getElementById('r-'+cnic);
 btn.disabled=true; box.style.display='block';
 box.innerHTML='<span class="warn">⏳ Connecting to CGP &amp; logging in (Cloudflare + APEX ~15–20s)...</span>';
 toast('Initiating self-test for CNIC '+cnic+'...', 'info');
 try{
  var res=await fetch('/api/selftest',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({cnic:cnic})});
  var d=await res.json();
  box.innerHTML=render(d);
  if(d.login_ok) toast('✓ Self-test completed successfully in '+d.total_ms+'ms', 'ok');
  else toast('✗ Self-test failed: '+(d.error||'unknown error'), 'bad');
 }catch(e){
  box.innerHTML='<span class="bad">Request failed: '+e+'</span>';
  toast('✗ Network/Server error: '+e, 'bad');
 }
 btn.disabled=false;
}
function render(d){
 if(d.error && !d.login_ok){
  var kind=d.error_kind?(' ['+d.error_kind+']'):'';
  return '<span class="bad">✗ '+esc(d.error)+kind+'</span> <span class="note">('+d.total_ms+'ms)</span>';
 }
 var h='<div><span class="ok">✓ Login Successful</span> &middot; <span class="note">Session instance: <code>'+esc(d.instance||'none')+'</code> (Total: '+d.total_ms+'ms)</span></div>';
 (d.stages||[]).forEach(function(s){
  h+='<div class="stage"><span class="'+(s.ok?'ok':'bad')+'">'+(s.ok?'✓':'✗')+' '+s.name+(s.note?(' — '+esc(s.note)):'')+'</span><span>'+s.ms+'ms</span></div>';
 });
 if(d.verification){
  var v=d.verification;
  h+='<h3>Page 50 Verification State</h3><div class="card">Biometric: '+vtag(v.biometric)+' &middot; Email: '+vtag(v.email)+' &middot; Mobile: '+vtag(v.mobile)+' &middot; IBAN: '+vtag(v.iban)+' &middot; Overall Complete: '+(v.complete?'<span class="ok">YES</span>':'<span class="warn">NO (Draft)</span>')+'</div>';
  if(v.email_value||v.mobile_value||v.iban_value){
   h+='<div class="note" style="margin-top:4px">Verified values on CDC: Email: <code>'+esc(v.email_value||'—')+'</code> &middot; Mobile: <code>'+esc(v.mobile_value||'—')+'</code> &middot; IBAN: <code>'+esc(v.iban_value||'—')+'</code></div>';
  }
 }
 if(d.status){
  h+='<h3>CDC Compliance &amp; Discrepancy Status</h3>';
  if(d.status.has_discrepancy){
   h+='<div class="bad card" style="border-color:var(--bad)">⚠ CDC Reviewer Raised '+((d.status.discrepancies||[]).length||'')+' Discrepancy(ies) to Rectify:';
   (d.status.discrepancies||[]).forEach(function(x){
    h+='<div class="stage" style="margin-top:4px"><span><strong>Field: '+esc(x.field||'?')+'</strong> ('+esc(x.section||'')+')</span></div><div class="note" style="padding:2px 0 6px;color:var(--bad)">Reviewer Note: &ldquo;'+esc(x.note||'')+'&rdquo;</div>';
   });
   h+='</div>';
  } else {
   h+='<div class="ok card">✓ No objections / discrepancies raised by compliance</div>';
  }
 }
 if(d.hub_sections && d.hub_sections.length){
  h+='<h3>Accessible Hub Sections</h3><div class="note">';
  d.hub_sections.forEach(function(s){ h+=(s.disabled?'🔒 ':'✅ ')+esc(s.label)+' &nbsp; '; });
  h+='</div>';
 }
 return h;
}
function vtag(s){ if(s==='verified')return '<span class="ok">VERIFIED</span>'; if(s==='not verified')return '<span class="bad">NOT VERIFIED</span>'; return '<span class="note">'+esc(s).toUpperCase()+'</span>'; }
function esc(s){ return String(s).replace(/[&<>]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;'}[c];}); }

// --- live verify panel ---
function lvBox(el){ return el.closest('[data-cnic]'); }
function lvMsg(box,html,cls){
 var r=box.querySelector('.lv-result');
 r.style.display='block';
 r.innerHTML='<div class="'+(cls||'note')+'">'+html+'</div>';
}
async function lvOpen(btn,cnic){
 var box=lvBox(btn); btn.disabled=true;
 lvMsg(box,'⏳ Connecting to CGP &amp; opening live session (15–20s)...','warn');
 toast('Logging into CGP for CNIC '+cnic+'...', 'info');
 try{
  var d=await (await fetch('/api/live/open',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({cnic:cnic})})).json();
  if(d.error){ lvMsg(box,'✗ Login failed: '+esc(d.error),'bad'); toast('✗ Login failed: '+d.error, 'bad'); btn.disabled=false; return; }
  box.dataset.token=d.token;
  box.querySelector('.lv-tok').innerHTML=' &middot; <span class="ok">Connected (Instance: <code>'+esc(d.instance||'?')+'</code>, Wizard: '+esc(d.wizard||'?')+')</span>';
  box.querySelector('.lv-actions').style.display='block';
  lvMsg(box,'✓ Live session active! Wizard state: '+esc(d.wizard||'?')+'. You can now send OTPs, lookup IBAN, or submit forms.','ok');
  toast('✓ Live session open! Wizard '+d.wizard, 'ok');
 }catch(e){ lvMsg(box,'✗ Network Error: '+e,'bad'); toast('✗ Error: '+e, 'bad'); }
 btn.disabled=false;
}
async function lvStatus(btn){
 var box=lvBox(btn); var tok=box.dataset.token;
 if(!tok){ lvMsg(box,'Open a live session first before checking status','bad'); return; }
 lvMsg(box,'⏳ Reading CDC Home Reviewer Status...','warn');
 try{
  var d=await (await fetch('/api/live/status',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token:tok})})).json();
  if(d.error){ lvMsg(box,'✗ '+esc(d.error),'bad'); return; }
  var h='<h3>Compliance &amp; Review Status</h3>';
  if(d.has_discrepancy){
   h+='<div class="bad">⚠ Objections Found ('+(d.discrepancies||[]).length+' rows):</div>';
   (d.discrepancies||[]).forEach(function(x){
    h+='<div class="stage"><span><strong>'+esc(x.field_name||x.field||'?')+'</strong> ('+esc(x.section||'')+')</span><span><a href="'+esc(x.resolve_url||'#')+'" target="_blank">Rectify Link</a></span></div><div class="note">Note: '+esc(x.note||'')+'</div>';
   });
  } else {
   h+='<div class="ok">✓ No discrepancies on this profile</div>';
  }
  lvMsg(box, h, 'note');
  toast('✓ Fetched review status', 'ok');
 }catch(e){ lvMsg(box,'✗ Error: '+e,'bad'); }
}
async function lvPrefill(btn){
 var box=lvBox(btn); var tok=box.dataset.token;
 if(!tok){ lvMsg(box,'Open a live session first before fetching prefill','bad'); return; }
 lvMsg(box,'⏳ Fetching NADRA/AKSA prefill from Page 52...','warn');
 try{
  var d=await (await fetch('/api/live/prefill',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token:tok})})).json();
  if(d.error){ lvMsg(box,'✗ '+esc(d.error),'bad'); return; }
  var a=d.aksa||{};
  var h='<h3>Page 52 NADRA / AKSA Live Prefill</h3>'+
   '<div class="card">Full Name: <strong>'+esc(a.full_name||'—')+'</strong><br>'+
   'Father / Husband Name: <strong>'+esc(a.father_husband_name||'—')+'</strong><br>'+
   'Permanent Address: <code>'+esc(a.permanent_address||'—')+'</code><br>'+
   'Birthplace: <strong>'+esc(a.birthplace||'—')+'</strong><br>'+
   'Account Type: <strong>'+esc(d.account_type||'—')+'</strong><br>'+
   'Readonly fields from CDC: <code>'+(d.readonly||[]).join(', ')+'</code></div>';
  lvMsg(box, h, 'ok');
  toast('✓ NADRA prefill received', 'ok');
 }catch(e){ lvMsg(box,'✗ Error: '+e,'bad'); }
}
async function lvAct(btn,action){
 var box=lvBox(btn); var tok=box.dataset.token; if(!tok){ lvMsg(box,'Open a session first','bad'); return; }
 var body={token:tok,action:action,
  email:val(box,'.lv-email'),mobile:val(box,'.lv-mobile'),iban:val(box,'.lv-iban'),
  otp:action==='verify_email_otp'?val(box,'.lv-eotp'):val(box,'.lv-sotp'),
  belongs_to:'Self',declaration:false};
 lvMsg(box,'⏳ Executing '+action+' on CDC portal...','warn');
 toast('Executing '+action+'...', 'info');
 try{
  var d=await (await fetch('/api/live/verify',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)})).json();
  if(d.error){
   lvMsg(box,'✗ Rejection / Error: '+esc(d.error),'bad');
   toast('✗ '+d.error, 'bad');
  } else {
   var msg='✓ '+(d.ok||'Action completed')+(d.bank?(' — Bank Resolved: <strong>'+esc(d.bank)+'</strong>'):'');
   lvMsg(box, msg, 'ok');
   toast('✓ '+(d.ok||'Success'), 'ok');
  }
 }catch(e){ lvMsg(box,'✗ Network Error: '+e,'bad'); toast('✗ Network error', 'bad'); }
}
async function lvClose(btn){
 var box=lvBox(btn); var tok=box.dataset.token;
 if(tok){ await fetch('/api/live/close',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token:tok})}); }
 box.dataset.token=''; box.querySelector('.lv-actions').style.display='none';
 box.querySelector('.lv-tok').textContent='';
 lvMsg(box,'Session disconnected.','note');
 toast('Session closed', 'info');
}
function val(box,sel){ var e=box.querySelector(sel); return e?e.value.trim():''; }
async function lvSubmitPage(btn,page){
 var box=lvBox(btn); var tok=box.dataset.token; if(!tok){ lvMsg(box,'Open a session first','bad'); return; }
 var det=btn.closest('.fillpage'); var items={};
 det.querySelectorAll('[data-item]').forEach(function(el){ var v=(el.value||'').trim(); if(v) items[el.getAttribute('data-item')]=v; });
 lvMsg(box,'⏳ Submitting page '+page+' ('+Object.keys(items).length+' fields answered) to CDC...','warn');
 toast('Submitting page '+page+'...', 'info');
 try{
  var d=await (await fetch('/api/live/raw',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token:tok,page:page,items:items})})).json();
  if(d.error){ lvMsg(box,'✗ Submit Error: '+esc(d.error),'bad'); toast('✗ Submit error: '+d.error, 'bad'); }
  else { lvMsg(box,'✓ '+esc(d.ok||'Submitted successfully'),'ok'); toast('✓ Page '+page+' submitted', 'ok'); }
 }catch(e){ lvMsg(box,'✗ Network Error: '+e,'bad'); toast('✗ Network error', 'bad'); }
}
</script>
</body></html>`))
