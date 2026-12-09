/* fake-cdc's stand-in for Oracle APEX's page script (internal/fakecdc). It does
   what the worker relies on, nothing more: apex.item get/set, apex.submit as an
   XHR POST of the page to wwv_flow.accept (CDC's signup pages answer the XHR and
   the page follows redirectURL itself, steps/live_session.go awaitOutcome),
   apex.server.process to wwv_flow.ajax, dialogs, and jQuery.active. */
(function () {
  var ctx = window.__fake || {};
  function arr(x) { return Array.prototype.slice.call(x || []); }
  function jq(sel) {
    var els = [];
    if (typeof sel === 'string') { try { els = arr(document.querySelectorAll(sel)); } catch (e) { els = []; } }
    else if (sel && sel.nodeType) els = [sel];
    else if (sel === document || sel === window) els = [sel];
    else if (sel && sel.length !== undefined) els = arr(sel);
    var o = {
      length: els.length,
      trigger: function (ev) { els.forEach(function (e) { if (e.dispatchEvent) e.dispatchEvent(new Event(ev, { bubbles: true })); }); return o; },
      on: function (ev, fn) { els.forEach(function (e) { e.addEventListener(ev, fn); }); return o; },
      val: function (v) { if (v === undefined) return els[0] ? els[0].value : undefined; els.forEach(function (e) { e.value = v; }); return o; },
      each: function (fn) { els.forEach(function (e, i) { fn.call(e, i, e); }); return o; },
      show: function () { return o; }, hide: function () { return o; }, ready: function (fn) { fn(); return o; }
    };
    return o;
  }
  jq.active = 0;
  window.jQuery = window.$ = jq;

  function group(n) { return arr(document.getElementsByName(n)).filter(function (e) { return e.type === 'radio' || e.type === 'checkbox'; }); }
  function item(n) {
    var el = document.getElementById(n);
    var g = group(n);
    if (!el && !g.length) throw new Error('fake apex: no item ' + n);
    return {
      node: el || g[0],
      getValue: function () {
        if (g.length && (!el || el.tagName === 'DIV' || el.tagName === 'FIELDSET' || el.type === 'radio')) {
          var c = g.filter(function (e) { return e.checked; });
          if (!c.length) return '';
          return c[0].type === 'checkbox' && g.length === 1 ? c[0].value : c.map(function (e) { return e.value; }).join(':');
        }
        if (el.type === 'checkbox') return el.checked ? (el.value || 'Y') : '';
        return el.value == null ? '' : String(el.value);
      },
      setValue: function (v, d, suppress) {
        v = v == null ? '' : String(v);
        if (g.length && (!el || el.tagName === 'DIV' || el.tagName === 'FIELDSET' || el.type === 'radio' || el.type === 'checkbox')) {
          g.forEach(function (e) { e.checked = (e.value === v) || (g.length === 1 && (v === 'Y' || v === e.value)); });
        } else if (el.tagName === 'SELECT') {
          var hit = arr(el.options).some(function (o) { return o.value === v; });
          if (!hit && v !== '') { var o = document.createElement('option'); o.value = v; o.text = v; el.appendChild(o); }
          el.value = v;
        } else { el.value = v; }
        if (!suppress) (el || g[0]).dispatchEvent(new Event('change', { bubbles: true }));
      },
      isEmpty: function () { return this.getValue() === ''; },
      enable: function () { if (el) el.disabled = false; }, disable: function () { if (el) el.disabled = true; },
      show: function () {}, hide: function () {}
    };
  }

  function pageItems() {
    var out = [], seen = {};
    arr(document.querySelectorAll('#wwvFlowForm input, #wwvFlowForm select, #wwvFlowForm textarea')).forEach(function (e) {
      var n = (e.type === 'radio' || e.type === 'checkbox') && e.name ? e.name : e.id;
      if (!n || !/^P\d+_/.test(n) || e.type === 'file' || seen[n]) return;
      seen[n] = true;
      var v;
      try { v = item(n).getValue(); } catch (x) { v = e.value; }
      out.push({ n: n, v: v });
    });
    return out;
  }

  function showErrors(errors) {
    var box = document.getElementById('APEX_ERROR_MESSAGE');
    if (!box) return;
    box.innerHTML = '<div class="a-Notification a-Notification--error"><ul class="a-Notification-list htmldbUlErr">' +
      errors.map(function (e) { var li = document.createElement('li'); li.className = 'a-Notification-item htmldbStdErr'; li.textContent = e.message || String(e); return li.outerHTML; }).join('') + '</ul></div>';
    box.style.display = 'block';
  }

  function follow(j) {
    if (j.errors && j.errors.length) { showErrors(j.errors); return; }
    var u = j.redirectURL || '';
    if (!u) return;
    if (u.indexOf('javascript:') === 0) { try { (new Function(u.slice(11)))(); } catch (e) {} return; }
    location.href = u;
  }

  var submitting = false;
  function submit(o) {
    var req = typeof o === 'string' ? o : ((o && o.request) || '');
    var json = { pageItems: { itemsToSubmit: pageItems(), protected: ctx.protected || '', rowVersion: '', formRegionChecksums: [] }, salt: ctx.salt || '' };
    var body = new URLSearchParams();
    body.set('p_flow_id', '101');
    body.set('p_flow_step_id', String(ctx.page || ''));
    body.set('p_instance', String(ctx.instance || ''));
    body.set('p_debug', '');
    body.set('p_request', req);
    body.set('p_reload_on_submit', 'S');
    body.set('p_page_submission_id', ctx.psid || '');
    body.set('p_json', JSON.stringify(json));
    if (submitting && req === '') return;
    submitting = true;
    jq.active++;
    return fetch('/cdc/wwv_flow.accept?p_context=' + encodeURIComponent(ctx.context || ''), {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8' },
      body: body.toString()
    }).then(function (r) { return r.json(); }).then(function (j) { submitting = false; jq.active--; follow(j); })
      .catch(function () { submitting = false; jq.active--; });
  }

  function process(name, data, opts) {
    data = data || {};
    var body = new URLSearchParams();
    body.set('p_flow_id', '101');
    body.set('p_flow_step_id', String(ctx.page || ''));
    body.set('p_instance', String(ctx.instance || ''));
    body.set('p_request', 'APPLICATION_PROCESS=' + name);
    (data.pageItems || []).forEach(function (sel) {
      var id = String(sel).replace(/^#/, '');
      try { body.append('p_arg_names', id); body.append('p_arg_values', item(id).getValue()); } catch (e) {}
    });
    ['x01', 'x02', 'x03'].forEach(function (k) { if (data[k] !== undefined) body.set(k, data[k]); });
    jq.active++;
    var p = fetch('/cdc/wwv_flow.ajax', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: body.toString() })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        jq.active--;
        (j.item || []).forEach(function (it) { try { item(it.id).setValue(it.value, null, true); } catch (e) {} });
        if (opts && opts.success) opts.success(j);
        return j;
      }, function (e) { jq.active--; throw e; });
    return p;
  }

  window.apex = {
    jQuery: jq,
    item: item,
    submit: submit,
    page: { submit: submit },
    server: { process: process },
    message: { alert: function (m, cb) { window.__alerts = (window.__alerts || []).concat([String(m)]); if (cb) cb(); }, confirm: function (m, cb) { if (cb) cb(true); }, showErrors: showErrors, clearErrors: function () {} },
    navigation: {
      redirect: function (u) { location.href = u; },
      dialog: Object.assign(function (u) { window.__dialog = u; }, { close: function (ok, u) { if (typeof u === 'string' && u) location.href = u; } })
    },
    da: { gEventList: [] },
    gPageContext$: jq(document)
  };

  /* Dynamic actions the fake page declares (window.__fake.das): on a change of
     item, call an ajax process (bank name, province) or submit the page with no
     request (page 50's mobile number, CDC_PROTECTED I4/I12). */
  document.addEventListener('change', function (ev) {
    var t = ev.target;
    var n = t && ((t.type === 'radio' || t.type === 'checkbox') && t.name ? t.name : t.id);
    (ctx.das || []).forEach(function (da) {
      if (da.item !== n) return;
      if (da.kind === 'ajax') process(da.process, { pageItems: ['#' + n] });
      else if (da.kind === 'submit') window.apex.submit({ request: '' });
      else if (da.kind === 'upload') upload(t);
    });
  }, true);

  /* A link whose click sends items first (54.4's affidavit, read live 2026-12-03). */
  document.addEventListener('click', function (ev) {
    (ctx.das || []).forEach(function (da) {
      if (da.kind === 'click' && ev.target.closest && ev.target.closest('.' + da.item)) process(da.process, { pageItems: ['#P54_ZAKAT_RELIGION'] });
    });
  }, true);

  /* A document dialog's file item: CDC stages the file with a multipart accept,
     then its dynamic action commits with request Upload (two accepts,
     steps/live_session.go Upload). */
  function upload(input) {
    var f = input.files && input.files[0];
    if (!f || input.__sent === f) return; /* one stage per chosen file (the worker's own change event repeats it) */
    input.__sent = f;
    var fd = new FormData();
    fd.set('p_flow_id', '101'); fd.set('p_flow_step_id', String(ctx.page)); fd.set('p_instance', String(ctx.instance));
    fd.set('p_request', ''); fd.set('p_page_submission_id', ctx.psid || ''); fd.set('p_item', input.id);
    fd.set('p_files', f, f.name);
    jq.active++;
    fetch('/cdc/wwv_flow.accept?p_context=' + encodeURIComponent(ctx.context || '') + '&p_upload=1', { method: 'POST', credentials: 'same-origin', body: fd })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        jq.active--;
        if (j.errors && j.errors.length) { showErrors(j.errors); return; }
        if (j.staged) { var h = document.getElementById(input.id + '_STAGED'); if (h) h.value = j.staged; ctx.psid = j.psid || ctx.psid; window.apex.submit({ request: 'Upload' }); }
      }, function () { jq.active--; });
  }
})();
