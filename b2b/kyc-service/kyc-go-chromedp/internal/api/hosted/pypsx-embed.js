/*
 * pyPSX KYC: the no-redirect loader (owner, 2026-12-04, Stage 2).
 *
 * A partner's web page shows the hosted KYC page in one iframe instead of sending the
 * person away:
 *
 *   <script src="https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js"></script>
 *   PyPSXKyc.open({ handoffUrl, onEvent, width, height })   // a modal over the partner's page
 *   PyPSXKyc.mount('#kyc', { handoffUrl, onEvent, height }) // inline, in the partner's element
 *
 * Sizes (owner, 2026-12-05). height 'auto' (the default for both) follows the page: an inline
 * frame grows and shrinks with it, so the partner's own page scrolls and the onboarding reads as
 * part of it; a modal is as tall as the page, up to the window. Or a CSS length ('640px', '80vh',
 * a number is pixels). open's width is the modal's widest (default '720px'); on a phone it is the
 * whole screen. mount's minHeight (default 480) is the inline frame's least height.
 * On a new step or form page an inline frame's top is brought into view; under a fixed header,
 * give the frame (handle.frame) a CSS scroll-margin-top as tall as the header.
 *
 * handoffUrl is the embed_url of POST /v1/kyc/applications/{id}/handoff, made by the
 * partner's server for this person (it holds the one-time token after "#"). The partner's
 * origin must be registered for its KYC key; otherwise the page refuses to be framed.
 *
 * Events (onEvent, and handle.on(type, fn)) carry no personal data: ready, step_changed
 * ({ step }), submitted, close ({ result }), application ({ application_id }: sent once the
 * person typed their CNIC on an application made without one; keep this id, it may be an
 * earlier application of the same person). Each is accepted only from the frame this
 * loader made, from pyPSX's origin.
 */
(function () {
  'use strict';
  if (window.PyPSXKyc) {
    return;
  }
  var script = document.currentScript;
  var ORIGIN = script ? new URL(script.src).origin : '';
  var EVENTS = { ready: true, step_changed: true, submitted: true, close: true, application: true };
  var STEPS = {
    account: true,
    profile: true,
    extra: true,
    documents: true,
    review: true,
    sent: true,
    status: true,
    broker: true,
  };

  // A size the partner passes: 'auto', a number of pixels, or one CSS length.
  function size(v, fallback, name) {
    if (v === undefined || v === null || v === '') {
      return fallback;
    }
    if (typeof v === 'number' && isFinite(v) && v > 0) {
      return v + 'px';
    }
    if (v === 'auto' || (typeof v === 'string' && /^\d+(\.\d+)?(px|%|vh|vw|svh|dvh|rem|em)$/.test(v))) {
      return v;
    }
    throw new Error('PyPSXKyc: ' + name + " must be 'auto', a number of pixels or a CSS length like '640px'");
  }

  function frameSource(handoffUrl) {
    var u = new URL(handoffUrl, ORIGIN || undefined);
    if (!ORIGIN || u.origin !== ORIGIN || u.pathname !== '/kyc/hosted/') {
      throw new Error('PyPSXKyc: handoffUrl must be the embed_url from your handoff call');
    }
    if (!u.searchParams.get('embed') || u.hash.length < 2) {
      throw new Error('PyPSXKyc: handoffUrl has no embed tenant or no token');
    }
    u.searchParams.set('parent', window.location.origin);
    return u.href;
  }

  function makeFrame(handoffUrl) {
    var f = document.createElement('iframe');
    f.src = frameSource(handoffUrl);
    f.title = 'Account opening';
    f.setAttribute('referrerpolicy', 'no-referrer');
    // Links to the terms open in a new tab; nothing else leaves the frame.
    f.setAttribute(
      'sandbox',
      'allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-modals',
    );
    f.style.border = '0';
    f.style.width = '100%';
    f.style.display = 'block';
    return f;
  }

  // onSize(height) gets the page's height and onTop() a new page's start ('resize' and 'top',
  // never forwarded to onEvent).
  function handle(frame, options, onClose, onSize, onTop) {
    var listeners = {};
    var h = {
      frame: frame,
      on: function (type, fn) {
        (listeners[type] = listeners[type] || []).push(fn);
        return h;
      },
      close: function () {
        window.removeEventListener('message', receive);
        onClose();
      },
    };
    function receive(e) {
      if (e.origin !== ORIGIN || e.source !== frame.contentWindow) {
        return;
      }
      var d = e.data;
      if (d && d.source === 'pypsx-kyc' && d.type === 'top') {
        if (onTop) {
          onTop();
        }
        return;
      }
      if (d && d.source === 'pypsx-kyc' && d.type === 'resize') {
        var px = Number(d.height);
        if (onSize && px > 0 && px < 100000) {
          onSize(Math.ceil(px));
        }
        return;
      }
      if (!d || d.source !== 'pypsx-kyc' || !EVENTS[d.type]) {
        return;
      }
      var event = { type: d.type };
      if (d.type === 'step_changed' && STEPS[d.step]) {
        event.step = d.step;
      }
      if (d.type === 'close' && /^(submitted|later)$/.test(d.result || '')) {
        event.result = d.result;
      }
      if (d.type === 'application') {
        if (!/^[A-Za-z0-9-]{8,64}$/.test(d.application_id || '')) {
          return;
        }
        event.application_id = d.application_id;
      }
      if (typeof options.onEvent === 'function') {
        options.onEvent(event);
      }
      (listeners[d.type] || []).forEach(function (fn) {
        fn(event);
      });
      if (d.type === 'close') {
        h.close();
      }
    }
    window.addEventListener('message', receive);
    return h;
  }

  function open(options) {
    options = options || {};
    var width = size(options.width, '720px', 'width');
    var height = size(options.height, 'auto', 'height');
    var phone = window.innerWidth <= 680;
    var frame = makeFrame(options.handoffUrl);
    var overlay = document.createElement('div');
    overlay.setAttribute('role', 'dialog');
    overlay.setAttribute('aria-modal', 'true');
    overlay.setAttribute('aria-label', 'Account opening');
    overlay.style.cssText =
      'position:fixed;inset:0;z-index:2147483000;background:rgba(15,15,14,.55);display:flex;align-items:center;justify-content:center;box-sizing:border-box;padding:' +
      (phone ? '0' : '24px');
    var box = document.createElement('div');
    // Until the page says its height, an 'auto' modal is as tall as the window allows.
    box.style.cssText =
      'position:relative;width:' +
      (phone ? '100%' : 'min(' + width + ',100%)') +
      ';height:' +
      (phone || height === 'auto' ? '100%' : height) +
      ';max-height:100%;overflow:hidden;background:#fff;box-shadow:0 10px 40px rgba(0,0,0,.25);border-radius:' +
      (phone ? '0' : '10px');
    var shut = document.createElement('button');
    shut.type = 'button';
    shut.textContent = '×';
    shut.setAttribute('aria-label', 'Close');
    shut.style.cssText =
      'position:absolute;top:8px;right:8px;z-index:1;width:36px;height:36px;border:0;border-radius:18px;background:rgba(0,0,0,.06);font:22px/36px system-ui,sans-serif;cursor:pointer';
    frame.style.height = '100%';
    box.appendChild(frame);
    box.appendChild(shut);
    overlay.appendChild(box);
    var before = document.documentElement.style.overflow;
    document.documentElement.style.overflow = 'hidden';
    document.body.appendChild(overlay);
    var h = handle(
      frame,
      options,
      function () {
        document.documentElement.style.overflow = before;
        if (overlay.parentNode) {
          overlay.parentNode.removeChild(overlay);
        }
      },
      function (px) {
        if (height === 'auto' && !phone) {
          box.style.height = px + 'px';
        }
      },
    );
    shut.onclick = h.close;
    return h;
  }

  function mount(selector, options) {
    options = options || {};
    var host = typeof selector === 'string' ? document.querySelector(selector) : selector;
    if (!host) {
      throw new Error('PyPSXKyc: no element for ' + selector);
    }
    var height = size(options.height, 'auto', 'height');
    var least = size(options.minHeight, '480px', 'minHeight');
    var frame = makeFrame(options.handoffUrl);
    var auto = height === 'auto';
    frame.style.height = auto ? least : height;
    if (auto) {
      frame.style.minHeight = least;
      frame.setAttribute('scrolling', 'no');
    }
    host.appendChild(frame);
    // A frame that follows the page never scrolls: tell it which part the person can see, so its
    // dialogs open there (a position and a height, nothing else).
    var queued = false;
    function sendView() {
      queued = false;
      if (!frame.contentWindow) {
        return;
      }
      var r = frame.getBoundingClientRect();
      var top = Math.max(0, -r.top);
      var seen = Math.min(window.innerHeight, r.bottom) - Math.max(0, r.top);
      if (seen > 0) {
        frame.contentWindow.postMessage({ source: 'pypsx-kyc-host', type: 'viewport', top: top, height: seen }, ORIGIN);
      }
    }
    function view() {
      if (!queued) {
        queued = true;
        window.requestAnimationFrame(sendView);
      }
    }
    if (auto) {
      window.addEventListener('scroll', view, true);
      window.addEventListener('resize', view);
    }
    var h = handle(
      frame,
      options,
      function () {
        window.removeEventListener('scroll', view, true);
        window.removeEventListener('resize', view);
        if (frame.parentNode) {
          frame.parentNode.removeChild(frame);
        }
      },
      function (px) {
        if (auto) {
          frame.style.height = px + 'px';
          view();
        }
      },
      toTop,
    );
    // A new step or form page starts at its top: bring the frame's top into view when it is
    // above the window, or under the partner's fixed header (give the frame scroll-margin-top).
    function toTop() {
      var margin = parseFloat(window.getComputedStyle(frame).scrollMarginTop) || 0;
      if (auto && frame.getBoundingClientRect().top < margin) {
        frame.scrollIntoView({ block: 'start', behavior: 'smooth' });
      }
    }
    h.on('step_changed', toTop);
    h.on('ready', view);
    return h;
  }

  window.PyPSXKyc = Object.freeze({ open: open, mount: mount, version: '1.0.0' });
})();
