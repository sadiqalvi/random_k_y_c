package steps

// JS fill functions, ported from services/onboarding_worker/transport.py
// (_FILL_ITEMS_JS and _FILL_ITEMS_LIVE_JS). Each takes an array of [name,value]
// pairs and sets them through apex.item() so APEX's own item model serialises the
// value the page submits (a raw el.value= can diverge for select/date/checkbox
// widgets — not a risk worth taking on a regulator's form).
//
// cityCodeFn gives a city's code as the page lists it now. CDC writes one city's code
// (Tandlianwala) with or without its leading zero, 401 or 0401, and changed it back and
// forth between 2026-12-08 and 12-22 (known-issues #546). A code the list has is never
// touched; one it has not is matched to the single code that is the same number.
const cityCodeFn = `(n, v) => {
    const el = document.getElementById(n), want = String(v == null ? '' : v).trim();
    if (!/_CITY$/.test(n) || !el || el.tagName !== 'SELECT' || !/^[0-9]+$/.test(want)) return v;
    const codes = Array.from(el.options).map(o => o.value.trim());
    if (codes.includes(want)) return v;
    const same = codes.filter(c => /^[0-9]+$/.test(c) && Number(c) === Number(want));
    return same.length === 1 ? same[0] : v;
  }`

// fillQuietFn suppresses the change event (assembling a submit payload — no Dynamic
// Action should mutate the page under us). fillLiveFn fires it (a live read/derive
// wants the DA to run; that IS the thing being read).

const fillQuietFn = `(pairs) => {
  const missing = [];
  const cityCode = ` + cityCodeFn + `;
  for (const [n, given] of pairs) {
    const v = cityCode(n, given);
    let found = false;
    const el = document.getElementById(n);
    if (el) {
      found = true;
      if (el.tagName === 'SELECT') {
        let setVal = v, matched = false;
        for (let i = 0; i < el.options.length; i++) {
          const opt = el.options[i];
          const ov = (opt.value||'').trim(), ot = (opt.text||'').trim();
          if (ov.toLowerCase()===String(v).toLowerCase() ||
              (v && ot.toLowerCase()===String(v).toLowerCase()) ||
              (v && ot.toLowerCase().includes(String(v).toLowerCase())) ||
              (v && ov.toLowerCase().includes(String(v).toLowerCase()))) {
            el.selectedIndex = i; setVal = opt.value; matched = true; break;
          }
        }
        if (!matched && v && String(v).trim()) {
          const o = document.createElement('option');
          o.value = String(v); o.text = String(v); o.selected = true;
          el.appendChild(o); el.value = String(v); setVal = String(v);
        } else { el.value = setVal; }
        try { if (window.apex && apex.item(n)) apex.item(n).setValue(setVal, null, true); } catch(e){}
      } else if (el.type === 'checkbox') {
        el.checked = (v === 'Y' || v === true || v === 'true');
        try { if (window.apex && apex.item(n)) apex.item(n).setValue(el.checked ? (el.value||'Y') : '', null, true); } catch(e){}
      } else if (el.type === 'radio') {
        const rs = document.querySelectorAll('input[type="radio"][name="'+(el.name||n)+'"]');
        for (const r of rs) { if (r.value === v) r.checked = true; }
        try { if (window.apex && apex.item(n)) apex.item(n).setValue(v, null, true); } catch(e){}
      } else {
        const radios = el.querySelectorAll ? el.querySelectorAll('input[type="radio"]') : [];
        if (radios.length > 0) {
          for (const r of radios) { if (r.value === v || r.value.trim().toLowerCase() === String(v).trim().toLowerCase()) r.checked = true; }
        }
        const docRadios = document.querySelectorAll('input[type="radio"][name="'+n+'"]');
        if (docRadios.length > 0) {
          for (const r of docRadios) { if (r.value === v || r.value.trim().toLowerCase() === String(v).trim().toLowerCase()) r.checked = true; }
        }
        el.value = v;
        try { if (window.apex && apex.item(n)) apex.item(n).setValue(v, null, true); } catch(e){}
      }
    } else {
      const rs = document.querySelectorAll('input[type="radio"][name="'+n+'"]');
      if (rs.length > 0) {
        found = true;
        for (const r of rs) { if (r.value === v || r.value.trim().toLowerCase() === String(v).trim().toLowerCase()) r.checked = true; }
        try { if (window.apex && apex.item(n)) apex.item(n).setValue(v, null, true); } catch(e){}
      } else {
        try { if (window.apex && apex.item(n)) { apex.item(n).setValue(v, null, true); found = true; } } catch(e){}
      }
    }
    if (!found) missing.push(n);
  }
  return missing;
}`

const fillLiveFn = `(pairs) => {
  const missing = [];
  const cityCode = ` + cityCodeFn + `;
  for (const [n, given] of pairs) {
    const v = cityCode(n, given);
    let el = document.getElementById(n);
    let matchedRadio = false;
    const docRadios = document.querySelectorAll('input[type="radio"][name="'+n+'"]');
    if (docRadios.length > 0) {
      for (const r of docRadios) {
        if (r.value === v || r.value.trim().toLowerCase() === String(v).trim().toLowerCase()) {
          r.checked = true;
          matchedRadio = true;
          try { r.click(); } catch(e){}
        }
      }
    }
    if (el) {
      const radios = el.querySelectorAll ? el.querySelectorAll('input[type="radio"]') : [];
      if (radios.length > 0) {
        for (const r of radios) {
          if (r.value === v || r.value.trim().toLowerCase() === String(v).trim().toLowerCase()) {
            r.checked = true;
            matchedRadio = true;
            try { r.click(); } catch(e){}
          }
        }
      }
    }
    try { apex.item(n).setValue(v, null, false); }
    catch (e) { if (el) { el.value = v; } else if (!matchedRadio) { missing.push(n); continue; } }
    if (el) {
      el.dispatchEvent(new Event('input', { bubbles: true }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      try { if (window.apex && apex.jQuery) apex.jQuery(el).trigger('change'); } catch(e2){}
    }
  }
  return missing;
}`

// schemaJS — port of transport._SCHEMA_JS. Reports each form item as CGP presents
// it (visibility via offsetParent, select lock via disabled, required via
// aria-required / wrapper classes).
const schemaJS = `(prefix) => {
  const wrapperOf = (el) => el.closest('.t-Form-fieldContainer, .apex-item-wrapper, .t-Form-field') || el.parentElement;
  const labelOf = (el) => {
    const w = wrapperOf(el);
    const lab = (w && w.querySelector('label')) || document.querySelector('label[for="' + el.id + '"]');
    if (!lab) return '';
    return lab.textContent
      .replace(/\((?:required|value required)\)/gi, '')
      .trim().replace(/\s+/g, ' ');
  };
  const out = {};
  const nodes = document.querySelectorAll('#wwvFlowForm input, #wwvFlowForm select, #wwvFlowForm textarea');
  for (const el of nodes) {
    const type = (el.type || el.tagName).toLowerCase();
    if (type === 'hidden' || type === 'submit' || type === 'button') continue;
    const key = ((type === 'radio' || type === 'checkbox') && el.name) ? el.name : el.id;
    if (!key) continue;
    if (prefix && key.indexOf(prefix) !== 0) continue;

    const wrap = wrapperOf(el);
    const requiredMarked =
      el.required === true ||
      el.getAttribute('aria-required') === 'true' ||
      !!(wrap && (wrap.classList.contains('is-required') ||
                  wrap.classList.contains('u-Field--required') ||
                  wrap.querySelector('.u-Field--required, .a-Form-requiredIndicator, .t-Form-itemRequired')));

    if (type === 'radio' || type === 'checkbox') {
      const spec = out[key] || (out[key] = {
        id: key, kind: type, value: '', options: [], visible: false,
        readonly: true, required: requiredMarked, label: labelOf(el), max_length: null,
      });
      spec.options.push({ code: el.value, label: labelOf(el) || el.value });
      if (el.checked) spec.value = type === 'checkbox' ? (el.value || 'Y') : el.value;
      if (el.offsetParent !== null) spec.visible = true;
      if (!el.disabled && !el.readOnly) spec.readonly = false;
      if (requiredMarked) spec.required = true;
      continue;
    }
    if (out[key]) continue;

    const options = [];
    if (el.tagName.toLowerCase() === 'select') {
      for (const o of el.options) options.push({ code: o.value, label: (o.text || '').trim() });
    }
    out[key] = {
      id: key,
      kind: el.tagName.toLowerCase() === 'select' ? 'select'
          : el.tagName.toLowerCase() === 'textarea' ? 'textarea' : type,
      value: el.value == null ? '' : String(el.value),
      options: options,
      visible: el.offsetParent !== null,
      readonly: el.disabled === true || el.readOnly === true,
      required: requiredMarked,
      label: labelOf(el),
      max_length: el.maxLength && el.maxLength > 0 ? el.maxLength : null,
    };
  }
  // CDC's display-only items (2026-10-28: the Sahulat permanent address on 52.2,
  // salutation on 52.1): a hidden input holding the value and a *_DISPLAY span with
  // the text shown. Recorded as kind "display", read only, never typed into.
  for (const el of document.querySelectorAll('#wwvFlowForm input[type="hidden"]')) {
    const key = el.id;
    if (!key || out[key] || (prefix && key.indexOf(prefix) !== 0)) continue;
    const shown = document.getElementById(key + '_DISPLAY');
    if (!shown) continue;
    out[key] = {
      id: key, kind: 'display', value: el.value == null ? '' : String(el.value),
      display: (shown.textContent || '').trim().replace(/\s+/g, ' '), options: [],
      visible: shown.offsetParent !== null, readonly: true, required: false,
      label: labelOf(shown), max_length: null,
    };
  }
  return Object.values(out);
}`

// promptJS — port of transport._PROMPT_JS. *_LABEL prompts render as hidden inputs;
// visibility is read off the wrapper, never the item itself.
const promptJS = `(ids) => {
  const wrapperOf = (el) => el.closest('.t-Form-fieldContainer, .apex-item-wrapper, .t-Form-field') || el.parentElement;
  const out = {};
  for (const id of ids) {
    const el = document.getElementById(id);
    if (!el) { out[id] = null; continue; }
    const w = wrapperOf(el);
    const lab = document.querySelector('label[for="' + id + '"]') || (w && w.querySelector('label'));
    out[id] = {
      present: true,
      visible: !!(w && w.offsetParent !== null),
      text: lab ? lab.textContent.trim().replace(/\s+/g, ' ') : '',
    };
  }
  return out;
}`

// domDiagJS — port of transport._DOM_DIAG_JS. Every visibility measure, no verdict.
const domDiagJS = `(ids) => {
  const chainOf = (el) => {
    const out = [];
    let n = el, depth = 0;
    while (n && n.nodeType === 1 && depth < 25) {
      const cs = getComputedStyle(n);
      out.push({
        tag: n.tagName.toLowerCase(),
        id: n.id || null,
        cls: (typeof n.className === 'string' ? n.className : '') || null,
        display: cs.display,
        visibility: cs.visibility,
        opacity: cs.opacity,
        hidden_attr: n.hasAttribute('hidden'),
        aria_hidden: n.getAttribute('aria-hidden'),
        offset_parent_null: n.offsetParent === null,
        rects: n.getClientRects().length,
      });
      if (n.id === 'wwvFlowForm') break;
      n = n.parentElement;
      depth += 1;
    }
    return out;
  };
  const out = {};
  for (const id of ids) {
    const el = document.getElementById(id);
    if (!el) { out[id] = {present: false}; continue; }
    const chain = chainOf(el);
    const hider = chain.find((n) => n.display === 'none' || n.visibility === 'hidden'
                                     || n.hidden_attr === true) || null;
    const wrapper = el.closest('.t-Form-fieldContainer, .apex-item-wrapper, .t-Form-field');
    const lab = document.querySelector('label[for="' + (window.CSS && CSS.escape ? CSS.escape(id) : id) + '"]')
                || (wrapper && wrapper.querySelector('label'));
    const norm = (s) => (s || '').trim().replace(/\s+/g, ' ');
    out[id] = {
      present: true,
      tag: el.tagName.toLowerCase(),
      type: (el.getAttribute('type') || '').toLowerCase() || null,
      cls: (typeof el.className === 'string' ? el.className : '') || null,
      own_text: norm(el.textContent).slice(0, 400),
      value: norm(el.value == null ? '' : String(el.value)).slice(0, 200),
      label_text: norm(lab ? lab.textContent : '').slice(0, 400),
      label_present: !!lab,
      self_offset_parent_null: el.offsetParent === null,
      self_rects: el.getClientRects().length,
      wrapper_found: !!wrapper,
      wrapper_tag: wrapper ? wrapper.tagName.toLowerCase() : null,
      wrapper_cls: wrapper ? (typeof wrapper.className === 'string' ? wrapper.className : '') : null,
      wrapper_offset_parent_null: wrapper ? wrapper.offsetParent === null : null,
      wrapper_rects: wrapper ? wrapper.getClientRects().length : null,
      prompt_js_verdict: (() => {
        const w = wrapper || el.parentElement;
        return !!(w && w.offsetParent !== null);
      })(),
      hidden_by: hider ? {tag: hider.tag, id: hider.id, cls: hider.cls,
                          display: hider.display, visibility: hider.visibility} : null,
      chain: chain,
    };
  }
  return out;
}`

// schemaSetItemsFn — port of the set_items evaluate inside transport.read_page_schema.
// Drives radio/checkbox groups by name (they have no element whose id is the item
// name) and fires change so Dynamic Actions that control visibility can run.
const schemaSetItemsFn = `(pairs) => {
  const fire = (el) => {
    el.dispatchEvent(new Event('change', {bubbles: true}));
    el.dispatchEvent(new Event('input', {bubbles: true}));
  };
  for (const [n, v] of pairs) {
    try { apex.item(n).setValue(v, null, true); } catch (e) {}
    const group = Array.from(document.getElementsByName(n))
      .filter((e) => e.type === 'radio' || e.type === 'checkbox');
    if (group.length) {
      let hit = null;
      for (const e of group) {
        const on = (e.value === v);
        if (e.checked !== on) e.checked = on;
        if (on) hit = e;
      }
      fire(hit || group[0]);
      continue;
    }
    const el = document.getElementById(n);
    if (el) { if (el.value !== v) el.value = v; fire(el); }
  }
}`
