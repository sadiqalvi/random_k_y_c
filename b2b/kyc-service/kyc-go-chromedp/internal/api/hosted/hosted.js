const $ = (id) => document.getElementById(id);
// Codes: one box per digit (owner, 2026-11-02), on the same card, not a popup.
// The original input stays in the form as the value holder (its .value reads and
// writes the boxes), so every call below and the browser tests are unchanged.
// Typing moves on, Backspace moves back, a pasted or autofilled code fills all.
// CDC's codes: 6 boxes (cmd/disposable's "6-digit OTP"); the length is not in
// CDC's map, so a longer pasted code adds boxes up to max instead of being cut.
function otpBoxes(input, n, max = n) {
  const proto = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value'),
    label = document.querySelector('label[for="' + input.id + '"]'),
    name = label ? label.textContent : 'Code';
  const wrap = document.createElement('div'),
    boxes = [],
    shown = [],
    fills = input.autocomplete === 'one-time-code';
  wrap.className = 'otp'; // a phone fills an SMS code into one-time-code boxes: never into CDC's email code
  wrap.setAttribute('role', 'group');
  wrap.setAttribute('aria-label', name);
  const read = () => shown.join(''),
    changed = () => input.dispatchEvent(new Event('input', { bubbles: true }));
  const add = () => {
    const i = boxes.length,
      b = document.createElement('input');
    b.type = 'text';
    b.inputMode = 'numeric';
    b.spellcheck = false;
    b.autocomplete = i === 0 && fills ? 'one-time-code' : 'off';
    if (i === 0 && input.required) b.required = true;
    boxes.push(b);
    shown.push('');
    wrap.append(b);
    boxes.forEach((x, k) => x.setAttribute('aria-label', name + ', digit ' + (k + 1) + ' of ' + boxes.length));
    b.addEventListener('focus', () => b.select());
    b.addEventListener('input', () => {
      let v = proto.get.call(b).replace(/\D/g, '');
      if (v.length === 2 && shown[i] && v.includes(shown[i])) v = v[0] === shown[i] ? v[1] : v[0];
      if (v) {
        fill(i, v);
        return;
      }
      shown[i] = '';
      write(read());
      changed();
    });
    b.addEventListener('paste', (e) => {
      e.preventDefault();
      const t = (e.clipboardData || window.clipboardData).getData('text').replace(/\D/g, '');
      if (t) fill(i, t);
    });
    b.addEventListener('keydown', (e) => {
      if (e.key === 'Backspace' && !shown[i] && i > 0) {
        e.preventDefault();
        shown[i - 1] = '';
        write(read());
        boxes[Math.min(read().length, i - 1)].focus();
        changed();
      } else if (e.key === 'ArrowLeft' && i > 0) {
        e.preventDefault();
        boxes[i - 1].focus();
      } else if (e.key === 'ArrowRight' && i < boxes.length - 1) {
        e.preventDefault();
        boxes[i + 1].focus();
      }
    });
  };
  const write = (v) => {
    const d = String(v ?? '')
      .replace(/\D/g, '')
      .slice(0, max);
    while (boxes.length < d.length) add();
    boxes.forEach((b, i) => {
      shown[i] = d[i] || '';
      proto.set.call(b, shown[i]);
    });
  };
  const fill = (i, typed) => {
    const at = Math.min(i, read().length),
      cells = shown.slice();
    for (let k = 0; k < typed.length && at + k < max; k++) cells[at + k] = typed[k];
    write(cells.join(''));
    boxes[Math.min(at + typed.length, boxes.length - 1)].focus();
    changed();
  };
  for (let i = 0; i < n; i++) add();
  Object.defineProperty(input, 'value', { configurable: true, get: read, set: write });
  input.focus = () => boxes[Math.min(read().length, boxes.length - 1)].focus();
  input.type = 'hidden';
  input.after(wrap);
  if (label) {
    label.htmlFor = '';
    label.addEventListener('click', () => input.focus());
  }
}
otpBoxes($('code'), 6);
for (const id of ['emailOTP', 'smsOTP', 'identityEmailCode', 'identitySMSCode']) otpBoxes($(id), 6, 8);
// One tick at sign-up covers pyPSX's terms and every CDC agreement before the final declaration
// (owner, 2026-10-27; wording shortened 2026-10-29). Must equal bundledTermsVersion in hosted_consent.go.
const TERMS_VERSION = 'pypsx-cdc-terms-2026-10-29';
let busy = false,
  formModel = {},
  appState = {},
  consentVersions = {},
  mobileVersion = '',
  autoReused = false,
  intake = null;

// ---- The no-redirect mode (owner, 2026-12-04, Stage 2) ----
// Opened in a partner's frame (pypsx-embed.js), the page's address carries ?embed=<tenant>
// and ?parent=<origin>. kyc-api has already checked that pair (CSP frame-ancestors names
// only that origin), so the page talks to its parent there and nowhere else. The session
// token from the exchange is kept in this variable only (never stored), and sent as a
// header: the frame works where the browser blocks third-party cookies.
const EMBED = (() => {
  const q = new URLSearchParams(location.search),
    tenant = q.get('embed') || '',
    parent = q.get('parent') || '';
  return tenant && parent && window.parent !== window ? { tenant, parent } : null;
})();
let embedSession = '';
// Lifecycle events to the parent: an allow-list of types and step names, never a value.
// 'application' (option (a), 2026-12-05): the id the CNIC typed here belongs to, which may be an
// earlier application of the same person; an id, not a value about the person.
const EMBED_EVENTS = ['ready', 'step_changed', 'submitted', 'close', 'application'];
const EMBED_STEPS = ['account', 'profile', 'extra', 'documents', 'review', 'sent', 'status', 'broker'];
let embedStep = '',
  embedSubmitted = false;
function tellSubmitted() {
  if (embedSubmitted) return;
  embedSubmitted = true;
  tellParent('submitted');
}
// The top of the page (a new form page, owner 2026-12-06): in a partner's inline frame that follows
// the page's height nothing scrolls in here, so the loader brings the frame's top into view.
function toTop() {
  window.scrollTo({ top: 0, behavior: 'smooth' });
  if (EMBED) window.parent.postMessage({ source: 'pypsx-kyc', type: 'top' }, EMBED.parent);
}
function tellParent(type, extra = {}) {
  if (!EMBED || !EMBED_EVENTS.includes(type)) return;
  const msg = { source: 'pypsx-kyc', type };
  if (type === 'step_changed') {
    if (!EMBED_STEPS.includes(extra.step) || extra.step === embedStep) return;
    embedStep = msg.step = extra.step;
  }
  if (type === 'close' && ['submitted', 'later'].includes(extra.result)) msg.result = extra.result;
  if (type === 'application') {
    if (!/^[A-Za-z0-9-]{8,64}$/.test(extra.application_id || '')) return;
    msg.application_id = extra.application_id;
  }
  window.parent.postMessage(msg, EMBED.parent);
}
// The page's height to the parent (owner, 2026-12-05): an inline frame (PyPSXKyc.mount, height
// 'auto') and a modal sized to its page (open, height 'auto') follow it, so the page reads as part
// of the partner's app. A number of pixels only. Measured from the page's own blocks, not the
// frame's height, so it can shrink as well as grow.
let embedHeightSent = 0;
function embedPageHeight() {
  let bottom = 0;
  for (const el of document.body.children) {
    if (el.tagName === 'SCRIPT' || el.tagName === 'DIALOG') continue;
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.position === 'fixed') continue;
    bottom = Math.max(bottom, el.getBoundingClientRect().bottom + window.scrollY + (parseFloat(cs.marginBottom) || 0));
  }
  return Math.ceil(bottom);
}
function tellHeight() {
  if (!EMBED) return;
  const height = embedPageHeight();
  if (height <= 0 || Math.abs(height - embedHeightSent) < 2) return;
  embedHeightSent = height;
  window.parent.postMessage({ source: 'pypsx-kyc', type: 'resize', height }, EMBED.parent);
}
if (EMBED) {
  // In a partner's page the first screen is compact (hosted.css, html.embedded).
  document.documentElement.classList.add('embedded');
  let queued = false;
  const queue = () => {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => {
      queued = false;
      tellHeight();
    });
  };
  new ResizeObserver(queue).observe(document.body);
  window.addEventListener('load', queue);
  // A frame that grows with the page (embed-sized) is scrolled by the partner's page only. While
  // it is still shorter than a new screen, a focus could scroll this page inside it, and the
  // screen then showed from its middle with its top cut off (owner, 2026-12-06): back to the top.
  window.addEventListener('scroll', () => {
    if (document.documentElement.classList.contains('embed-sized') && window.scrollY) window.scrollTo(0, 0);
  });
  // A frame that grows with the page never scrolls, so the loader says which part of it the
  // person can see; the dialogs (the Verify panel, the type confirmation) open there.
  window.addEventListener('message', (e) => {
    const d = e.data;
    if (e.source !== window.parent || e.origin !== EMBED.parent || !d || d.source !== 'pypsx-kyc-host') return;
    if (d.type !== 'viewport') return;
    const top = Number(d.top),
      height = Number(d.height);
    if (!(top >= 0 && top < 1e5 && height > 0 && height < 1e5)) return;
    const root = document.documentElement;
    root.classList.add('embed-sized');
    root.style.setProperty('--embed-view-top', Math.round(top) + 'px');
    root.style.setProperty('--embed-view-height', Math.round(height) + 'px');
  });
}
// One request to kyc-api's hosted actions, with the frame's headers when embedded.
async function hostedFetch(action, body) {
  const headers = { 'Content-Type': 'application/json' };
  if (EMBED) {
    headers['X-PyPSX-Embed'] = EMBED.tenant;
    if (embedSession) headers['X-PyPSX-Session'] = embedSession;
  }
  const r = await fetch('/kyc/hosted/' + action, { method: 'POST', headers, body });
  // A remembered device opened a new session (resumeOnDevice): keep its token.
  if (EMBED && r.headers.get('X-PyPSX-Session')) embedSession = r.headers.get('X-PyPSX-Session');
  return r;
}
async function call(action, body = {}) {
  const r = await hostedFetch(action, JSON.stringify(body));
  const data = await r.json();
  if (EMBED && action === 'exchange' && data.session_token) {
    embedSession = data.session_token;
    delete data.session_token;
  }
  // Closed (PYPSX-2427): no partner link in this browser, a used or expired link, too many wrong
  // CNICs, or the session ended. Only the reason is shown; no form (owner, 2026-11-07).
  if (r.status === 403 && data.code === 'PYPSX-2427') {
    for (const id of ['entry', 'verification', 'work']) $(id).hidden = true;
    throw Error(data.detail);
  }
  if (r.status === 403 && !['verify', 'email', 'exchange'].includes(action)) {
    $('work').hidden = true;
    $('entry').hidden = false;
    $('verification').hidden = true;
    $('consent').checked = false;
    loadEntry();
  }
  if (!r.ok)
    throw Error(
      (data.detail || data.message || data.error?.message || 'Could not continue. Please check your details.') +
        (data.problems?.length ? ' ' + data.problems.map((p) => p.section + ': ' + p.message).join('; ') : ''),
    );
  if (data.job_id && !['state', 'journey', 'forms', 'submit', 'correct', 'prefill'].includes(action))
    await waitForCDC(data.job_id, action, body.operation); // submit runs on: the page moves on (owner, 2026-10-29)
  return data;
}
// ---- The waiting screen (owner, 2026-11-12) ----
// While CDC works, one screen covers the card: what is happening, a line that
// changes every few seconds, and a bar paced to how long the step usually takes
// (kyc_run_log, read 2026-11-12: sign-in 16 s, reading CDC's home 9 s, reading the
// form 28 s). The bar slows near 90% and fills only when CDC has answered.
// The lines are calm and plain, and never sound like a security problem: the person has
// just typed a CNIC and a CDC password (owner H5, 2026-12-02: the playful lines went).
// Owner, 2026-11-13: the lines went by too fast (every 3 s) and each wait started
// from the first line, so the second wait repeated the first. Now each line stays
// LINE_SECS, and a wait of the same kind goes on from the line the last one
// reached (waitSeen), so the person sees new lines until the list runs out.
const LINE_SECS = 7;
const WAIT = {
  sign_in: {
    title: 'Signing you in to CDC',
    secs: 16,
    lines: ['Connecting to CDC securely…', 'Checking your sign-in with CDC…', 'Opening your CDC account…'],
  },
  checking: {
    title: 'Reading your CDC account',
    secs: 9,
    lines: [
      'Checking for applications you have already sent…',
      'Checking which broker your account is with…',
      'Finding where you left off…',
    ],
  },
  form: {
    title: 'Preparing your form',
    secs: 28,
    lines: [
      'Loading your form…',
      'Adding the details CDC already holds…',
      'Arranging the questions in CDC’s order…',
      'Checking that nothing is missing…',
    ],
  },
  register: {
    title: 'Creating your CDC account',
    secs: 15,
    lines: ['Creating your CDC account securely…', 'Asking CDC to send your verification codes…'],
  },
  account_type: {
    title: 'Changing your account type',
    secs: 30,
    lines: ['Asking CDC to change your account type…', 'Checking what CDC needs from you next…'],
  },
  cdc: {
    title: 'Working with CDC',
    secs: 12,
    lines: ['Sending your answer to CDC…', 'Waiting for CDC’s reply…', 'Checking CDC’s reply…'],
  },
};
const WAIT_FOR = {
  sign_in: 'sign_in',
  reuse: 'sign_in',
  reset: 'sign_in',
  register: 'register',
  password: 'register',
  account_type: 'account_type',
};
let waitKind = '',
  waitTimer = 0,
  waitStart = 0,
  pageWait = '';
const waitSeen = {};
function showWait(kind) {
  const w = WAIT[kind] || WAIT.cdc;
  if (waitKind === kind && !$('wait').hidden) return;
  waitKind = kind;
  waitStart = Date.now();
  clearInterval(waitTimer);
  const key = WAIT[kind] ? kind : 'cdc',
    first = waitSeen[key] || 0;
  waitSeen[key] = first + 1;
  $('waitTitle').textContent = w.title;
  $('message').textContent = '';
  let n = 0;
  $('waitLine').textContent = w.lines[first % w.lines.length];
  $('waitBar').firstChild.style.width = '4%';
  $('wait').hidden = false;
  waitTimer = setInterval(() => {
    const t = (Date.now() - waitStart) / 1000;
    $('waitBar').firstChild.style.width = Math.min(92, 90 * (1 - Math.exp(-t / w.secs)) + 4) + '%';
    if (t > w.secs * 2.5) $('waitNote').textContent = 'CDC is slower than usual today. Keep this page open.';
    if (Math.floor(t / LINE_SECS) > n) {
      n = Math.floor(t / LINE_SECS);
      waitSeen[key] = first + n + 1;
      $('waitLine').classList.add('fade');
      setTimeout(() => {
        $('waitLine').textContent = w.lines[(first + n) % w.lines.length];
        $('waitLine').classList.remove('fade');
      }, 250);
    }
  }, 500);
}
function hideWait() {
  if ($('wait').hidden) return;
  clearInterval(waitTimer);
  waitKind = '';
  $('waitBar').firstChild.style.width = '100%';
  $('waitNote').textContent = 'Keep this page open.';
  $('wait').hidden = true;
}
// A queued CDC step is done only when CDC answered (owner, 2026-10-28: on success the
// page moves on by itself; on a refusal CDC's reason is shown). Polls state, 90 s.
// The covering screen is only for connecting to CDC (owner, 2026-11-13): signing in,
// recovery, registration (WAIT_FOR), reading the account and loading the form
// (pageWait). Quicker steps (issue date, liveness, email, mobile, bank, documents)
// keep the page and fade the button that was pressed (run, pressedButton).
// The IBAN's job tries CDC's bank lookup up to three times (about 50 s a try), so it is
// waited for up to 4 minutes, as in the secure fields (H41, 2026-11-22: here too it said
// "still working" at 90 s); every other step 90 s.
async function waitForCDC(id, action, operation) {
  if (WAIT_FOR[action]) showWait(WAIT_FOR[action]);
  for (let i = 0, n = operation === 'iban_verify' ? 120 : 45; i < n; i++) {
    await new Promise((r) => setTimeout(r, 2000));
    const r = await hostedFetch('state', '{}');
    const s = await r.json().catch(() => ({}));
    const j = (s.jobs || []).find((x) => x.job_id === id);
    // Held for a CDC page change: say so now instead of waiting out the 90 s.
    if (j?.status === 'WAITING_CDC')
      throw Error(
        'CDC has changed this page. pyPSX is adjusting; this step continues by itself, and you can come back later.',
      );
    if (!j || !j.done) continue;
    if (j.succeeded) return;
    throw Error(j.result?.detail || j.error || 'CDC did not accept this step. Check it and try again.');
  }
  throw Error('CDC is still working on this. Refresh in a moment.');
}

// The button (or the form's button) that started this step: faded, and not pressable
// until CDC answers, so it cannot be pressed twice.
// Safari does not focus a clicked button, so the click (or the form's submitter)
// is recorded as it happens; the focused element is the fallback.
let lastPressed = null,
  lastPressedAt = 0;
document.addEventListener(
  'click',
  (e) => {
    const b = e.target.closest?.('button');
    if (b) {
      lastPressed = b;
      lastPressedAt = Date.now();
    }
  },
  true,
);
document.addEventListener(
  'submit',
  (e) => {
    const b = e.submitter || e.target.querySelector('button');
    if (b) {
      lastPressed = b;
      lastPressedAt = Date.now();
    }
  },
  true,
);
function pressedButton() {
  if (lastPressed && Date.now() - lastPressedAt < 1500) return lastPressed;
  const el = document.activeElement;
  if (el?.tagName === 'BUTTON') return el;
  return el?.form?.querySelector('button') || null;
}
// busyBackground: what holds the page is the page's own background work (whenFree: a redraw after
// CDC's form read, a poll, an automatic sign-in), not a press. A person's press then waits for it
// and runs, instead of being dropped (known issue #521, 2026-12-07: Continue on "Change to a
// Normal account?" closed the dialog while the form was being redrawn, and the switch was never
// sent). A second press while one waits, or any press while another press runs, is still refused,
// so nothing is sent twice.
let busyBackground = false,
  pressWaiting = false;
async function run(fn, background = false) {
  if (busy && !background && busyBackground && !pressWaiting) {
    pressWaiting = true;
    try {
      for (let i = 0; busy && i < 300; i++) await new Promise((r) => setTimeout(r, 100));
    } finally {
      pressWaiting = false;
    }
  }
  if (busy) {
    $('message').textContent = 'Still working with CDC. One moment…';
    return;
  }
  busy = true;
  busyBackground = background;
  const pressed = background ? null : pressedButton(); // background work never marks the person's button
  if (pressed) pressed.classList.add('pending');
  // A form inside an open dialog (the Verify panel) shows its own reason: #message is behind
  // the dialog, so a refused date looked like nothing happened (owner, 2026-12-06).
  const inDialog = pressed?.closest('dialog[open]') ? pressed.closest('form') : null;
  if (inDialog) codeError(inDialog, '');
  $('message').textContent = 'Working with CDC…';
  // The waiting screen stays up through the refresh that follows a CDC step, so the
  // old step is never painted again before the page knows where to go (2026-11-12:
  // the password box, then "continue or change password", flashed by).
  try {
    await fn();
    $('message').textContent = '';
  } catch (e) {
    $('message').textContent = e.message;
    if (inDialog) codeError(inDialog, e.message);
    pageWait = '';
  } finally {
    busy = false;
    busyBackground = false;
    pressed?.classList.remove('pending');
    if (!pageWait) hideWait();
  }
}

// The CDC account step: which of its parts shows. Also drawn when the server registers in
// the background (verifyTick), so CDC's code form appears by itself.
function renderAccount(s) {
  const registered =
    s.path !== 'new' || s.application.current_page === 'signup:complete' || !!s.application.credential_linked_at;
  // The Verify panel's words for this step (Create on the new-to-CDC path, else Verify), and
  // codes_coming: pyPSX is registering in the background, so CDC's two code boxes are open
  // at once, before the codes arrive (owner, 2026-12-06).
  const acct = (s.canonical?.verification?.items || []).find((i) => i.key === 'account');
  if (acct?.label) $('accountTitle').textContent = acct.label;
  const coming = !!acct?.codes_coming && s.application.current_page !== 'signup:awaiting_otp';
  $('registration').hidden = registered || coming;
  $('existing').hidden = !registered;
  // pyPSX holds the sign-in (owner, 2026-12-06: "we should be doing this in the background"):
  // it signs in by itself (refresh), so the person is never asked to choose. The password box
  // and recovery show only when pyPSX has no sign-in or CDC refused the kept one.
  const linked = !!s.application.credential_linked_at;
  const auto = registered && !s.reconnect_required && (linked || !!s.credential_available);
  $('autoSignIn').hidden = !auto;
  $('autoSignIn').textContent = linked
    ? 'pyPSX is signed in to your CDC account. Nothing to do here.'
    : 'pyPSX is signing in to your CDC account with the sign-in it saved. Nothing to do here.';
  $('login').hidden = auto || !!s.credential_available;
  $('reuse').hidden = true; // the saved sign-in is used without asking
  $('recover').hidden = auto;
  $('existingBack').hidden = auto;
  $('identity').hidden =
    s.application.current_page === 'signup:awaiting_password' || s.application.current_page === 'signup:awaiting_otp';
  $('kycContactFields').hidden = $('identity').hidden;
  $('password').hidden = s.application.current_page !== 'signup:awaiting_password';
  const last = s.jobs?.[0];
  const next = last?.result?.next;
  $('codes').hidden = s.application.current_page !== 'signup:awaiting_otp' && next !== 'reset' && !coming;
  $('codesComing').hidden = !coming;
  $('register').disabled = coming; // nothing to send to CDC until it has sent the codes
  codesComing = coming;
  $('register').hidden = next === 'reset';
  $('reset').hidden = next !== 'reset';
  if (next === 'reset') {
    $('login').hidden = true;
    $('reuse').hidden = true;
  } // recovery codes replace the password box
  // Recovery stays open until Back or until the account is done: a refused code (a failed reset
  // job, no "next") keeps the codes on screen to correct.
  if (acct?.status === 'done') recoverPressed = false;
  renderRecovery(registered && !recoverLeft && (recoverPressed || next === 'reset'));
  renderCodes(s);
}
// Password recovery is the whole Verify panel (owner, 2026-12-07: "it should become the whole page
// of the popup rather than scroll down version"): the list, the drawer and the sign-in are hidden,
// only the two codes, Resend and Back show, from the top. recoverPressed: "I forgot my CDC password"
// was pressed (until Back, or the account is done); recoverLeft: Back was pressed (the last job
// still says reset, so the page remembers).
let recoverPressed = false,
  recoverLeft = false;
function renderRecovery(on) {
  const panel = $('verifyPanel'),
    was = panel.classList.contains('recovering');
  panel.classList.toggle('recovering', on);
  $('recoverIntro').hidden = $('recoverBack').hidden = !on;
  $('codesIntro').hidden = on;
  if (on) {
    $('accountTitle').textContent = 'Reset your CDC password';
    $('existing').hidden = true;
    $('codes').hidden = false;
    $('register').hidden = true;
    $('reset').hidden = false;
  }
  if (on && !was) panel.scrollTop = 0;
}
$('recoverBack').onclick = () => {
  recoverPressed = false;
  recoverLeft = true;
  codeError($('codes'), '');
  $('emailOTP').value = $('smsOTP').value = '';
  renderAccount(appState);
};
async function refresh() {
  const s = await call('state');
  appState = s;
  if (s.verify_inputs) prefillVerify(s.verify_inputs); // what was given is never asked again (owner, 2026-12-06)
  renderDrawer();
  renderVerify(); // the server-driven drawer (overhaul 4.4) and the Verify panel (B1)
  $('appReturn').hidden = !((s.return_url || EMBED) && s.stage !== 'review'); // D8: a hosted handoff's return_url; in a partner's frame, its close
  const acct = s.application?.account_type;
  $('brandLine').textContent =
    'PYPSX · SECURE ONBOARDING' + (acct === 'NOR' ? ' · NORMAL ACCOUNT' : acct === 'ASN' ? ' · SAHULAT ACCOUNT' : '');
  // The step buttons are shown by showStepInner, not here: refresh awaits the
  // journey before showStep, and while CDC's home was still being read (polled
  // every 2 s) Next appeared during each await and vanished again (2026-10-30).
  // A person pyPSX registered: their saved sign-in is used without asking (owner, 2026-10-28),
  // on every path since 2026-12-06 (a new person right after registration was shown "Continue
  // using saved sign-in"). Once per page: a refusal shows the password box and recovery.
  if (s.credential_available && !s.reconnect_required && !s.application.credential_linked_at && !autoReused) {
    autoReused = true;
    whenFree(async () => {
      await call('reuse');
      await refresh();
    });
  }
  // Ask only what CDC's page 50 still needs (cdc_checks); fill the person's own number.
  const c = s.cdc_checks || {};
  $('verifyEmail').hidden = c.email === 'verified';
  $('verifyMobile').hidden = $('verifySMS').hidden = c.mobile === 'verified';
  $('bank').hidden = c.iban === 'verified';
  const done = [
    ['email', 'Email'],
    ['mobile', 'Mobile number'],
    ['iban', 'Bank account'],
  ]
    .filter(([k]) => c[k] === 'verified')
    .map(([, l]) => l);
  $('cdcVerified').hidden = true; // verified steps show green on the step bar instead (owner, 2026-10-28)
  // The KYC contact: typed by the applicant, never filled from the first email step; once CDC
  // confirmed it, it is the contact of record (owner, 2026-11-13).
  const kc = s.kyc_contact || {};
  $('kycContact').hidden = !kc.confirmed;
  if (kc.confirmed)
    $('kycContact').textContent =
      'CDC confirmed your email (' +
      kc.email +
      ') and mobile number (' +
      kc.mobile +
      '). Use them when you come back to pyPSX. CDC and your broker contact you there.';
  ownerFields();
  renderAccount(s);
  $('route').textContent = s.reconnect_required
    ? 'Your CDC sign-in may have changed. Reconnect below.'
    : 'Your answers are saved as you go.';
  const last = s.jobs?.[0];
  $('progress').textContent = last && !last.done ? 'Working with CDC…' : ''; // only while CDC is working; results show where they belong
  const j = await call('journey');
  $('requirements').replaceChildren();
  for (const snap of j.requirements || []) {
    const form = document.createElement('form');
    const fields = [];
    for (const f of snap.items || []) {
      const p = document.createElement('p');
      p.textContent =
        f.label +
        (f.review
          ? ' · support review required'
          : f.answer_saved
            ? ' · saved; portal confirmation pending'
            : f.needs_input
              ? ' · answer required'
              : '');
      form.append(p);
      if (
        f.needs_input &&
        !f.answer_saved &&
        !f.readonly &&
        !f.review &&
        !['otp', 'password', 'document'].includes(f.kind)
      ) {
        const input = document.createElement(f.options?.length ? 'select' : 'input');
        if (f.options?.length) {
          for (const o of f.options) {
            const option = document.createElement('option');
            option.value = o.code;
            option.textContent = o.label;
            input.append(option);
          }
        }
        input.required = f.required;
        input.setAttribute('aria-label', f.label);
        fields.push([f.id, input]);
        form.append(input);
      }
    }
    if (fields.length) {
      const save = document.createElement('button');
      save.textContent = 'Save additional answers';
      form.append(save);
      form.onsubmit = (e) => {
        e.preventDefault();
        const answers = Object.fromEntries(fields.map(([id, input]) => [id, input.value]));
        run(async () => {
          await call('answers', { source: snap.source, version: snap.version, answers });
          await refresh();
        });
      };
    }
    $('requirements').append(form);
  }
  await renderForms();
  if (s.stage === 'review') renderSealedReview();
  showStep();
  // CDC's status is being read because this page was opened (status_check.go): look again
  // every 5 s until the read ends (about a minute; at most 40 looks), then show it.
  if (s.status_check?.checking) {
    if (!statusPoll && statusPolls < 40) {
      statusPolls++;
      statusPoll = setTimeout(() => {
        statusPoll = 0;
        whenFree(refresh);
      }, 5000);
    }
  } else statusPolls = 0;
}

// Back to the details (another email, mobile or path).
function changePath() {
  $('work').hidden = true;
  $('entry').hidden = false;
  $('verification').hidden = true;
  $('consent').checked = false;
  $('cdcPassword').value = '';
  $('code').value = '';
}

// Two paths (owner, 2026-10-28). pyPSX checks the CNIC, email and mobile: a person it
// registered gets its code and goes on with the saved sign-in; anyone else signs in
// with the CDC password after the code. Both ask for the mobile number.

// New to CDC: Sahulat or Normal (owner, 2026-11-12). An existing account keeps the
// type it has on CDC, so the choice is not shown for it.
const chosenType = () => (document.querySelector('input[name=accountType]:checked') || {}).value || 'ASN';
// The chosen card is marked by a class as well as by CSS :has() (PR 2): without :has() the
// card a person picked looked like the others.
function markChoices() {
  document.querySelectorAll('.choice').forEach((l) => l.classList.toggle('on', !!l.querySelector('input')?.checked));
}
document.addEventListener('change', (e) => {
  if (e.target?.closest?.('.choice')) markChoices();
});
markChoices();
// The first screen (owner, 2026-12-01): the server's descriptor says which paths there
// are and which boxes each asks. "I already have a CDC account" asks no date of issue
// and no IBAN (CDC's sign-in comes next, not registration); an application whose
// intake is saved is never asked it again (Case A: a new browser on a fresh link).
let entryModel = null;
const ENTRY_BOX = { email: 'email', mobile: 'mobile', issue_date: 'intakeIssueDate', iban: 'intakeIBAN' };
function entryPath() {
  return (entryModel?.paths || []).find((p) => p.key === $('path').value);
}
function applyEntry(e) {
  if (!e?.paths?.length) return;
  entryModel = e;
  const was = $('path').value;
  $('path').replaceChildren();
  for (const p of e.paths) option($('path'), p.key, p.label);
  if (e.paths.some((p) => p.key === was)) $('path').value = was;
  showEntryBoxes();
}
function showEntryBoxes() {
  const p = entryPath();
  if (!p) {
    $('typeChoice').hidden = $('path').value !== 'new';
    return;
  }
  $('typeChoice').hidden = !p.account_type;
  for (const [k, id] of Object.entries(ENTRY_BOX)) {
    const on = p.fields.includes(k),
      lab = document.querySelector('label[for="' + id + '"]');
    $(id).hidden = !on;
    $(id).required = on;
    if (lab) lab.hidden = !on;
  }
}
async function loadEntry() {
  try {
    applyEntry((await call('entry')).entry);
  } catch (e) {}
}
$('path').onchange = showEntryBoxes;
// The start screen checks what it asks before the email code is sent, with the server's own
// rules (cgp.ParseIssueDate, cgp.CheckPakistanIBAN, custody.ValidKYCEmail/Mobile), so a
// wrong value is fixed here, not found after the code (owner, 2026-12-06: a refused value
// made the Verify panel ask for everything again). The server checks again.
function intakeProblem(id) {
  const v = $(id).value.trim();
  if (id === 'intakeIssueDate') {
    const m = /^(\d{2})\/(\d{2})\/(\d{4})$/.exec(v);
    const d = m && new Date(+m[3], +m[2] - 1, +m[1]);
    if (!d || d.getDate() !== +m[1] || d.getMonth() !== +m[2] - 1 || +m[3] < 1900)
      return 'Enter the date of issue printed on your CNIC as DD/MM/YYYY.';
    if (d > new Date()) return 'The date of issue cannot be in the future.';
  }
  if (id === 'intakeIBAN' && !/^PK\d{2}[A-Z]{4}\d{16}$/.test(v.toUpperCase().replace(/\s+/g, '')))
    return 'Enter a Pakistani IBAN: PK, 2 digits, the 4-letter bank code and 16 digits (24 characters).';
  if (id === 'mobile' && !/^03\d{9}$/.test(v.replace(/\D/g, '').replace(/^92(\d{10})$/, '0$1')))
    return 'Enter the mobile number registered to your CNIC (03XXXXXXXXX).';
  return '';
}
for (const id of ['intakeIssueDate', 'intakeIBAN', 'mobile'])
  $(id).addEventListener('input', () => $(id).setCustomValidity(''));
function intakeChecked() {
  for (const id of ['mobile', 'intakeIssueDate', 'intakeIBAN']) {
    if ($(id).hidden) continue;
    const p = intakeProblem(id);
    $(id).setCustomValidity(p);
    if (p) {
      $(id).reportValidity();
      return false;
    }
  }
  return true;
}
$('entry').onsubmit = (e) => {
  e.preventDefault();
  if (!intakeChecked()) return;
  // The intake (Phase B1): kept here until the email code proves the owner (Q3), then saved.
  // Only when this path asks it (not on an existing account, not when it is saved).
  const asks = entryPath()?.fields;
  intake =
    !asks || asks.includes('issue_date')
      ? {
          issue_date: $('intakeIssueDate').value,
          iban: $('intakeIBAN').value,
          email: $('email').value,
          mobile: $('mobile').value,
        }
      : null;
  run(async () => {
    const sent = await call('email', {
      cnic: $('cnic').value,
      path: $('path').value,
      account_type: $('path').value === 'new' ? chosenType() : '',
      email: $('email').value,
      mobile: $('mobile').value,
    });
    // The partner's app sent no CNIC: the one typed here chose the application (option (a)).
    if (sent.application_id) tellParent('application', { application_id: sent.application_id });
    $('verification').hidden = false;
  });
};
$('intakeIssueDate').oninput = () => {
  const d = $('intakeIssueDate').value.replace(/\D/g, '').slice(0, 8);
  $('intakeIssueDate').value =
    d.length > 4
      ? d.slice(0, 2) + '/' + d.slice(2, 4) + '/' + d.slice(4)
      : d.length > 2
        ? d.slice(0, 2) + '/' + d.slice(2)
        : d;
};
$('intakeIBAN').oninput = () => {
  $('intakeIBAN').value = $('intakeIBAN').value.toUpperCase().replace(/\s+/g, '');
};

// One tick at the end (owner, 2026-10-27): the CDC declaration (page 86) and the broker's terms, profile
// sharing and documents (page 62). Each is still recorded by the version of the text shown.
// The only tick after sign-up: CDC's declaration (page 86). Broker terms (62) are covered by the sign-up tick.
function syncFinal() {
  const ready = !$('declarationAccepted').disabled;
  $('finalAccepted').disabled = !ready;
  if (!ready) $('finalAccepted').checked = false;
  $('declarationAccepted').checked = ready && $('finalAccepted').checked;
  if (typeof submitState === 'function') submitState();
}
$('finalAccepted').onchange = syncFinal;
$('verification').onsubmit = (e) => {
  e.preventDefault();
  run(async () => {
    await call('verify', { code: $('code').value, consent: $('consent').checked, terms_version: TERMS_VERSION });
    $('code').value = '';
    // The intake goes once the owner is proved; the server starts CDC's checks from it.
    // A refused intake value (say a mobile that is not a KYC contact) never holds the person
    // on this card: the form opens, the reason is shown, and the Verify panel asks again.
    let intakeRefused = '';
    if (intake) {
      const i = intake;
      intake = null;
      prefillVerify(i); // the boxes keep what was typed, a refused value too, to be corrected
      try {
        await call('intake', i);
      } catch (e) {
        intakeRefused = e.message;
      }
    }
    $('entry').hidden = true;
    $('verification').hidden = true;
    $('work').hidden = false;
    await refresh();
    if (appState.path === 'new' && !canon()) $('kycEmail').focus(); // registration starts when they send their KYC email and mobile (canonical: from the intake)
    if (intakeRefused) throw Error(intakeRefused + ' Correct it in Verify; the rest is saved.');
  });
};

// Registration sends the KYC email and mobile the applicant typed here (owner, 2026-11-13).
async function startRegistration() {
  await PyPSXKycRegistration(
    () => call('register', { email: $('kycEmail').value, mobile: $('kycMobile').value }),
    () => call('state'),
  );
  await refresh();
}
$('identity').onclick = () => run(startRegistration);

for (const a of ['password', 'reuse', 'recover'])
  $(a).onclick = () =>
    run(async () => {
      if (a === 'recover') {
        // The recovery view opens at once, while CDC sends its codes (owner, 2026-12-07).
        recoverPressed = true;
        recoverLeft = false;
        renderRecovery(true);
      }
      try {
        await call(a);
      } catch (e) {
        if (a === 'recover') {
          recoverPressed = false;
          renderAccount(appState);
        }
        throw e;
      }
      await refresh();
    });

$('login').onsubmit = (e) => {
  e.preventDefault();
  const password = $('cdcPassword').value;
  $('cdcPassword').value = '';
  run(async () => {
    await call('sign_in', { password });
    await refresh();
  });
};

// A code form keeps what was typed until CDC took it: a wrong digit can be corrected
// (owner, 2026-12-03; the boxes were emptied before CDC answered). The button says what is
// happening, and the reason is shown in the form too: the Verify panel covers the page's own.
function codeForm(form, button, ids, send) {
  run(async () => {
    const words = button.textContent;
    codeError(form, '');
    form.classList.add('verifying');
    button.textContent = 'Verifying…';
    try {
      await send();
    } catch (e) {
      codeError(form, e.message);
      throw e;
    } finally {
      button.textContent = words;
      form.classList.remove('verifying');
    }
    for (const id of ids) $(id).value = '';
    await refresh();
  });
}
function codeError(form, text) {
  let p = form.querySelector('.codeError');
  if (!p) {
    p = node('p');
    p.className = 'codeError';
    p.setAttribute('role', 'alert');
    form.append(p);
  }
  p.textContent = text;
  p.hidden = !text;
  form.classList.toggle('bad', !!text);
}
function codes() {
  return {
    email_otp: $('emailOTP').value,
    sms_otp: $('smsOTP').value,
    agreement_accepted: false,
    agreement_version: '',
  };
} // CDC's agreement: covered by the sign-up tick

$('codes').onsubmit = (e) => {
  e.preventDefault();
  if ($('register').disabled) return; // CDC has not sent the codes yet
  codeForm($('codes'), $('register'), ['emailOTP', 'smsOTP'], () => call('otp', codes()));
};
// CDC's two codes: until when they are taken and when new ones may be asked for, from the
// server (state.codes). Typing stays open after the time is up: CDC decides.
let codeInfo = null,
  codeAt = 0,
  codeTick = 0,
  codesComing = false;
function renderCodes(s) {
  codeInfo = s.codes || null;
  codeAt = Date.now();
  paintCodes();
}
function paintCodes() {
  clearTimeout(codeTick);
  const c = codeInfo,
    b = $('resendCodes'),
    p = $('codeTimer');
  b.hidden = p.hidden = !c;
  if (!c) {
    // The codes are on their way: Resend shows, and works once CDC has sent them.
    if (codesComing) {
      b.hidden = false;
      b.disabled = true;
      b.textContent = 'Resend codes';
    }
    return;
  }
  const gone = Math.floor((Date.now() - codeAt) / 1000),
    wait = c.resend_wait_seconds - gone,
    left = c.expires_in_seconds == null ? null : c.expires_in_seconds - gone;
  p.hidden = left == null;
  if (left != null)
    p.textContent =
      left > 0
        ? 'These codes work for ' + Math.floor(left / 60) + ':' + String(left % 60).padStart(2, '0') + ' more.'
        : 'These codes may have expired. Press Resend codes to get new ones.';
  b.disabled = wait > 0;
  b.textContent = wait > 0 ? 'Resend codes in ' + wait + ' s' : 'Resend codes';
  if (wait > 0 || left > 0) codeTick = setTimeout(paintCodes, 1000);
}
$('resendCodes').onclick = () =>
  run(async () => {
    const form = $('codes');
    codeError(form, '');
    try {
      await call(codeInfo?.kind === 'recovery' ? 'recover' : 'resend_codes');
    } catch (e) {
      codeError(form, e.message);
      throw e;
    }
    $('emailOTP').value = '';
    $('smsOTP').value = '';
    await refresh();
  }); // the old codes no longer work
// Back on the CDC password page (owner, 2026-10-29: only "forgot password" and
// "reconnect" were offered): from the recovery codes, back to the password; from
// the password, back to the details (another email, mobile or path).
$('existingBack').onclick = () => {
  if (!$('codes').hidden && !$('reset').hidden) {
    $('codes').hidden = true;
    $('login').hidden = false;
    $('message').textContent = '';
    return;
  }
  changePath();
};
// In recovery, Enter in a code box completes the recovery, not a registration.
$('codes').addEventListener(
  'submit',
  (e) => {
    if (!$('reset').hidden) {
      e.preventDefault();
      e.stopImmediatePropagation();
      $('reset').click();
    }
  },
  true,
);
$('reset').onclick = () => codeForm($('codes'), $('reset'), ['emailOTP', 'smsOTP'], () => call('reset', codes()));
$('date').onsubmit = (e) => {
  e.preventDefault();
  run(async () => {
    await call('issue_date', { issue_date: $('issueDate').value });
    await refresh();
  });
};

// The verification drawer (KYC overhaul 4.4, G4d), drawn only from the server's canonical
// descriptor (appState.canonical, kycstate.Evaluate): Normal's liveness confirmation and
// mobile questions, the step due, CDC's errors, inside the Verify panel; CDC's remarks on
// the form (#urgent). No rule of its own: what CDC asks next comes through the API.
const DRAWER_STEPS = {
  email_code: 'Verify your email',
  register: 'Create your CDC account',
  register_codes: "Enter CDC's email and SMS codes",
  sign_in: 'Sign in to CDC',
  reuse: 'Signing in to your CDC account for you',
  recover: 'Reset your CDC password',
  issue_date: "Enter your CNIC's date of issue",
  biometric: 'Complete the liveness check',
  identity: 'Verify your email, mobile and IBAN on CDC',
};
// The account's own steps: their section in the panel has its own title (PR 2).
const ACCOUNT_STEPS = ['register', 'register_codes', 'sign_in', 'recover', 'reuse'];
// The account type: the server's switch_account_type action (offered while it is enabled,
// else its reason in words); a change to Normal shows the action's confirm words first
// (owner, 2026-11-30, Q10), with Continue and Cancel.
const TYPE_NAMES = { ASN: 'Sahulat account', NOR: 'Normal account' };
// Issue #4 (Step 1b, owner 2026-12-04): one pill with the type in use. Pressed, it opens a
// choice of the two types; a choice the server's action does not allow is never drawn, and
// a locked type says why in plain words under the pill. Normal asks first (Q10).
const TYPE_SHORT = { ASN: 'Sahulat', NOR: 'Normal' };
function renderAccountType() {
  const box = $('accountType'),
    c = appState.canonical,
    sw = (c?.actions || []).find((a) => a.key === 'switch_account_type');
  box.replaceChildren();
  box.hidden = !c;
  if (!c) return;
  const now = sw?.current || c.account_type,
    pill = node('button', TYPE_SHORT[now] || TYPE_NAMES[now] || now);
  pill.type = 'button';
  pill.className = 'type-pill';
  pill.dataset.current = now || '';
  pill.setAttribute('aria-label', 'Account type: ' + (TYPE_NAMES[now] || now));
  box.append(pill);
  box.dataset.enabled = sw?.enabled ? '1' : '';
  if (!sw?.enabled) {
    pill.disabled = true;
    if (sw?.reason) {
      const why = node('small', sw.reason);
      why.className = 'type-reason';
      box.append(why);
    }
    return;
  }
  const menu = node('div');
  menu.className = 'type-menu';
  menu.setAttribute('role', 'menu');
  menu.hidden = true;
  const shut = () => {
    menu.hidden = true;
    pill.setAttribute('aria-expanded', 'false');
  };
  for (const ty of sw.choices || []) {
    const b = node('button', TYPE_SHORT[ty] || ty);
    b.type = 'button';
    b.dataset.type = ty;
    b.setAttribute('role', 'menuitemradio');
    b.setAttribute('aria-checked', String(ty === now));
    b.disabled = ty === now;
    b.onclick = () => {
      shut();
      switchType(ty, sw.confirm?.[ty]);
    };
    menu.append(b);
  }
  pill.setAttribute('aria-haspopup', 'menu');
  pill.setAttribute('aria-expanded', 'false');
  pill.onclick = () => {
    menu.hidden = !menu.hidden;
    pill.setAttribute('aria-expanded', String(!menu.hidden));
    if (!menu.hidden) menu.querySelector('button:not(:disabled)')?.focus();
  };
  menu.onkeydown = (e) => {
    if (e.key === 'Escape') {
      shut();
      pill.focus();
    }
  };
  box.append(menu);
}
// A press anywhere else closes the type choice.
document.addEventListener('click', (e) => {
  const box = $('accountType');
  if (box && !box.contains(e.target)) box.querySelectorAll('.type-menu').forEach((m) => (m.hidden = true));
});
function switchType(ty, words) {
  const send = () =>
    run(async () => {
      await call('account_type', { account_type: ty });
      await refresh();
    });
  if (!words) {
    send();
    return;
  }
  const d = $('typeConfirm');
  $('typeConfirmText').textContent = words;
  $('typeConfirmGo').onclick = () => {
    d.close();
    send();
  };
  $('typeConfirmCancel').onclick = () => d.close();
  d.showModal();
}
function renderDrawer() {
  renderAccountType();
  const box = $('drawer'),
    c = appState.canonical;
  box.replaceChildren();
  if (!c) {
    box.hidden = true;
    return;
  }
  const d = c.drawer || {};
  box.dataset.mode = d.mode || 'NONE';
  // Issue #5 (Step 1b, owner 2026-12-04): the gate pills ("Codes: Not started" ...) are
  // gone; the Verify panel's list already says each check's status. What the drawer still
  // holds (the step due, CDC's errors, the liveness confirmation, Normal's mobile
  // questions) is drawn inside the Verify panel, not on the form.
  // The step's instruction ("Enter your CNIC's date of issue") only while the person has
  // something to do: while pyPSX does it (status auto) the list already says so (owner,
  // 2026-12-06: "only if there is an issue should i be shown the text field").
  const yours = (c.verification?.items || []).some((i) => i.status === 'due' || i.status === 'failed');
  // The account's steps have their own title in the panel ("Create your CDC account", ...):
  // the same words here were shown twice, one above the other (PR 2).
  if (d.step && (yours || !c.verification) && !ACCOUNT_STEPS.includes(d.step)) {
    const p = node('p', DRAWER_STEPS[d.step] || '');
    p.dataset.step = d.step;
    box.append(p);
  }
  if (c.checking_cdc) box.append(node('p', 'Checking your CDC account…'));
  for (const e of d.actionable_errors || []) {
    const p = node('p', e.message);
    p.className = 'error';
    p.dataset.item = e.item || '';
    box.append(p);
  }
  if (d.biometric_required && d.biometric_help) {
    const h = d.biometric_help,
      bio = node('details'),
      ol = node('ol'),
      b = node('button', 'I have completed the liveness check');
    bio.id = 'biometricDrawer';
    bio.append(node('summary', 'Verify Biometric'), node('p', h.status_message || ''));
    for (const s of h.instructions || []) ol.append(node('li', s));
    bio.append(ol);
    b.type = 'button';
    b.id = 'confirmBiometric';
    b.disabled = !h.can_confirm_now;
    b.onclick = () => $('biometric').onclick();
    bio.append(b);
    box.append(bio);
  }
  if (d.mobile_scrutiny_form && d.mobile_fields?.length) {
    const m = node('div');
    m.id = 'mobileScrutiny';
    m.append(node('b', 'Your mobile number (Normal account)'));
    for (const f of d.mobile_fields) {
      const p = node('p', (f.label || f.item) + (f.required ? ' (required)' : ''));
      p.dataset.item = f.item;
      m.append(p);
    }
    box.append(m);
  }
  box.hidden = !box.children.length;
  // CDC's remarks (needs_correction) are the one thing kept on the form's canvas: the
  // person must act on them there.
  const urgent = $('urgent');
  if (urgent) {
    urgent.replaceChildren();
    const remarks = c.remarks || [];
    if (remarks.length) {
      urgent.append(node('b', 'CDC asked for these changes'));
      const ul = node('ul');
      for (const r of remarks) {
        const li = node('li', [r.section, r.field].filter(Boolean).join(' · ') + (r.note ? ': ' + r.note : ''));
        li.className = 'remark';
        li.dataset.step = r.step || '';
        ul.append(li);
      }
      urgent.append(ul);
    }
    urgent.hidden = !remarks.length;
  }
}

// The header Verify button (Phase B1, owner 2026-11-30, ERRATA §4i): drawn only from the
// server's descriptor (canonical.verify_badge, canonical.verification), as the Elements
// group 'verification' is. The panel holds the verification steps (the CDC account, the
// date, the liveness check, the email and SMS codes, the IBAN); the one due is shown.
const VERIFY_STEP = {
  account: 'account',
  issue_date: 'issue',
  biometric: 'biometric',
  email: 'email',
  mobile: 'mobile',
  iban: 'bank',
};
// auto: pyPSX does it in the background; failed: CDC refused it, with the reason (owner, 2026-12-06).
const VERIFY_WORDS = {
  done: 'Done',
  due: 'To do now',
  later: 'After the step above',
  pending: 'CDC is still checking it. pyPSX looks again every few minutes', // the IBAN: CDC answers late (2026-12-07)
  auto: 'pyPSX is checking this with CDC',
  failed: 'Not accepted',
};
let verifyMoved = false;
function renderVerify() {
  const c = canon(),
    bar = $('verifyBar');
  bar.hidden = !c;
  if (!c) return;
  if (!verifyMoved) {
    verifyMoved = true;
    for (const k of Object.values(VERIFY_STEP)) {
      const el = [...$('work').children].find((x) => x.classList.contains('step') && x.dataset.step === k);
      if (el) $('verifySteps').append(el);
    }
  }
  const v = c.verification || {},
    items = v.items || [],
    n = c.verify_badge || 0;
  bar.dataset.count = String(n);
  $('verifyBadge').textContent = String(n);
  $('verifyOpen').setAttribute('aria-label', 'Verify, ' + n + ' to do');
  $('verifyNotice').textContent = v.notice || '';
  $('verifyItems').replaceChildren();
  for (const it of items) {
    const li = node('li');
    li.dataset.key = it.key;
    li.dataset.status = it.status;
    li.append(node('b', it.label), node('span', VERIFY_WORDS[it.status] || ''));
    $('verifyItems').append(li);
  }
  // The step shown: a code to type (due), or a refused value to correct (failed).
  const due = items.find((i) => i.status === 'due') || items.find((i) => i.status === 'failed');
  $('verifySteps')
    .querySelectorAll('.step')
    .forEach((el) => el.classList.toggle('on', !!due && el.dataset.step === VERIFY_STEP[due.key]));
  if (due?.key === 'iban' && $('iban').value === '' && verifyKnown.iban) $('iban').value = verifyKnown.iban;
  // Also while CDC's form read is pending (nadra_not_read): it finishes by itself after the checks.
  const reading = (c.submit_blockers || []).includes('nadra_not_read') && c.form_open;
  // pyPSX's own items (auto) move on only when the state is read (the chain runs there), so the
  // page reads it while any is left, even with nothing for the person to do (owner, 2026-12-06).
  // Also while CDC has not answered the IBAN (pending): the chain's re-checks run on these reads
  // (verify_chain.go ibanRecheck, 2026-12-07).
  const working = items.some((i) => i.status === 'auto' || i.status === 'pending');
  if (!verifyPoll && (n || reading || working) && !['submitting', 'waiting_for_cdc_update'].includes(c.next))
    verifyPoll = setTimeout(function tick() {
      // Another step running: try again shortly. Dropping the tick stopped the polling for good
      // and the panel froze after an automatic sign-in (2026-12-06).
      if (busy) {
        verifyPoll = setTimeout(tick, 1000);
        return;
      }
      verifyPoll = 0;
      verifyTick();
    }, 5000);
}
// While anything is left to verify the page reads the state every 5 s (the chain runs
// on the server); only the Verify bar, the drawer and the badge are drawn again, so
// nothing typed on the form is lost.
let verifyPoll = 0;
const verifyKnown = {};
async function verifyTick() {
  try {
    const s = await call('state');
    const before = appState.canonical?.stage,
      page = appState.application?.current_page,
      acctBefore = accountSig(appState),
      wasReading = (appState.canonical?.submit_blockers || []).includes('nadra_not_read');
    appState = s;
    if (s.verify_inputs) prefillVerify(s.verify_inputs);
    renderDrawer();
    renderVerify();
    // The account step follows its page and the Verify panel's account item (its words, and
    // whether CDC's codes are on their way, which opens the code boxes).
    if (s.application?.current_page !== page || accountSig(s) !== acctBefore) renderAccount(s);
    else renderCodes(s);
    // CDC's form read ended: the form is drawn again from it, keeping what was typed (renderForms).
    // Only the to-do list followed before (2026-12-07, a live ID): a form drawn before the read kept
    // its old questions, so CDC's values and locks never reached it and a save was refused for a
    // question the page had drawn locked ("Please answer: Date of Expiry").
    if (wasReading && !(s.canonical?.submit_blockers || []).includes('nadra_not_read'))
      whenFree(async () => {
        await renderForms();
        showStep();
      });
    if (s.canonical?.stage !== before && !busy) showStep();
  } catch (e) {}
}
function accountSig(s) {
  const a = (s?.canonical?.verification?.items || []).find((i) => i.key === 'account');
  return (a?.label || '') + '|' + !!a?.codes_coming;
}
function prefillVerify(i) {
  Object.assign(verifyKnown, i);
  if (i.email && !$('identityEmail').value) $('identityEmail').value = i.email;
  if (i.mobile && !$('verifyPhone').value) $('verifyPhone').value = i.mobile;
  if (i.issue_date && !$('issueDate').value) $('issueDate').value = i.issue_date;
  if (i.email && !$('kycEmail').value) $('kycEmail').value = i.email;
  if (i.mobile && !$('kycMobile').value) $('kycMobile').value = i.mobile;
  if (i.iban && !$('iban').value) $('iban').value = i.iban;
}

function node(tag, text) {
  const n = document.createElement(tag);
  if (text !== undefined) n.textContent = text;
  return n;
}
function option(select, value, label) {
  const o = node('option', label);
  o.value = value;
  select.append(o);
}
// The form (owner, 2026-10-28): the API's model says which questions to show
// (show_if), which pyPSX fills (hidden), which lists are searched (search) and the
// skip ticks (keys starting "_"). The partner's secure fields read the same model.
const SECTION_TITLES = {
  'broker.answers': 'Your investment profile',
  'personal.details': 'Personal information',
  'personal.address': 'Address',
  'profession.answers': 'Occupation and income',
  'nominee.answers': 'Nominee',
  'zakat.answers': 'Zakat',
  'fatca.answers': 'Tax residence (FATCA)',
  'sdd.answers': 'Due diligence',
};
const condText = (v) => (v === true ? 'true' : v === false ? 'false' : v == null ? '' : String(v).trim());
function combo(f) {
  const wrap = node('div'),
    input = node('input'),
    list = node('div');
  wrap.className = 'combo';
  list.className = 'combo-list';
  list.hidden = true;
  input.autocomplete = 'off';
  input.placeholder = f.placeholder || 'Type to search';
  input.setAttribute('aria-label', f.label);
  input.setAttribute('role', 'combobox');
  wrap.append(input, list);
  let cur = f.value ?? '',
    shownList = [],
    active = 0;
  const label = (v) => (f.options.find((o) => o.value === v) || {}).label || '';
  input.value = label(cur);
  const pick = (o) => {
    cur = o.value;
    input.value = o.label;
    list.hidden = true;
    wrap.dispatchEvent(new Event('input', { bubbles: true }));
  };
  const paint = () => [...list.children].forEach((c, i) => c.classList.toggle('active', i === active));
  const show = (q) => {
    list.replaceChildren();
    q = q.trim().toLowerCase();
    shownList = f.options.filter((o) => !q || o.label.toLowerCase().includes(q));
    active = Math.max(
      0,
      shownList.findIndex((o) => o.value === cur),
    );
    if (!shownList.length) {
      const none = node('div', 'No matches');
      none.className = 'combo-none';
      list.append(none);
    }
    for (const o of shownList.slice(0, 80)) {
      const b = node('div', o.label);
      b.className = 'combo-item' + (o.value === cur ? ' chosen' : '');
      b.onmousedown = (e) => {
        e.preventDefault();
        pick(o);
      };
      list.append(b);
    }
    list.hidden = false;
    paint();
  };
  input.onfocus = () => {
    input.select();
    show('');
  };
  input.oninput = (e) => {
    e.stopPropagation();
    show(input.value);
  };
  input.onblur = () => {
    list.hidden = true;
    input.value = label(cur);
  };
  input.onkeydown = (e) => {
    if (list.hidden && e.key === 'ArrowDown') {
      show('');
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      active = Math.min(active + 1, shownList.length - 1);
      paint();
      list.children[active]?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      active = Math.max(active - 1, 0);
      paint();
      list.children[active]?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter' && !list.hidden && shownList[active]) {
      e.preventDefault();
      pick(shownList[active]);
    } else if (e.key === 'Escape') {
      list.hidden = true;
      input.value = label(cur);
    }
  };
  Object.defineProperty(wrap, 'value', {
    get: () => cur,
    set: (v) => {
      cur = v;
      input.value = label(v);
    },
  });
  return wrap;
}
const TEL_FIELDS = ['nominee.answers.ContactNo', 'fatca.answers.USATelephone'];
function control(f) {
  let input;
  if (f.kind === 'checkbox') {
    input = node('input');
    input.type = 'checkbox';
    input.checked = f.value === true;
  } else if (f.kind === 'boolean') {
    input = node('select');
    option(input, '', 'Select');
    option(input, 'true', 'Yes');
    option(input, 'false', 'No');
    input.value = f.value == null ? '' : String(f.value);
  } else if (f.options?.length && f.search) {
    input = combo(f);
  } else if (f.options?.length) {
    input = node('select');
    option(input, '', 'Select');
    for (const o of f.options) option(input, o.value, o.label);
    input.value = f.value ?? '';
  } else {
    input = node('input');
    input.value = f.value ?? '';
    // Digits only, never a number field (a wheel or arrow key would change the value; PR 2):
    // a phone number gets the phone keypad.
    if (TEL_FIELDS.includes(f.key)) {
      input.type = 'tel';
      input.inputMode = 'tel';
      input.autocomplete = 'off';
    }
    if (f.kind === 'date') {
      input.placeholder = 'DD/MM/YYYY';
      input.inputMode = 'numeric';
      input.maxLength = 10;
      input.addEventListener('input', () => {
        const d = input.value.replace(/\D/g, '').slice(0, 8);
        input.value =
          d.length > 4
            ? d.slice(0, 2) + '/' + d.slice(2, 4) + '/' + d.slice(4)
            : d.length > 2
              ? d.slice(0, 2) + '/' + d.slice(2)
              : d;
      });
    }
  }
  if (input.tagName !== 'DIV') input.setAttribute('aria-label', f.label);
  return input;
}
function read(f, input) {
  if (f.kind === 'checkbox') return input.checked;
  if (f.kind === 'boolean') return input.value === '' ? null : input.value === 'true';
  return input.value;
}
async function renderForms() {
  formModel = await call('forms');
  $('downstream').hidden = !canon() && $('existing').hidden; // form-first (B1): the form is never hidden behind the CDC account
  // What the person typed and has not saved yet survives a redraw (Phase B1: the page is
  // drawn again after a step in the Verify panel while the form is half filled).
  const typedBefore = {};
  for (const p of $('profileForms').querySelectorAll('section[data-form]'))
    if (p.values && p.orig) {
      const now = p.values(),
        o = {};
      for (const k of Object.keys(now)) if (String(now[k] ?? '') !== String(p.orig[k] ?? '')) o[k] = now[k];
      typedBefore[p.dataset.form] = o;
    }
  $('profileForms').replaceChildren();
  const sectionPanels = {};
  for (const f of formModel.forms || []) {
    const name = f.section + '.' + f.group,
      panel = node('section'),
      form = node('form'),
      rows = [];
    panel.dataset.form = name;
    const kept = typedBefore[name] || {};
    for (const field of f.fields)
      if (!field.hidden && !field.readonly && field.key in kept) field.value = kept[field.key];
    for (const field of f.fields) {
      if (field.hidden) continue;
      let row;
      if (field.readonly) {
        row = node('div');
        row.className = 'q';
        row.append(node('label', field.label));
        const shown = field.display || (field.options || []).find((o) => o.value === field.value)?.label || field.value;
        const p = node('p', String(shown ?? ''));
        p.className = 'locked';
        row.append(p);
        if (field.draft_value != null && field.draft_value !== '') {
          const n = node('small', 'Updated from NADRA — you previously entered ' + field.draft_value);
          n.className = 'draft-value';
          row.append(n);
        }
        form.append(row);
        continue;
      }
      const input = control(field);
      if (field.kind === 'checkbox') {
        row = node('label');
        row.className = 'tick';
        row.append(input, node('span', field.label));
      } else {
        row = node('div');
        row.className = 'q';
        const l = node('label', field.label + (field.required ? ' *' : ''));
        row.append(l, input);
        if (field.hint) row.append(node('small', field.hint));
      }
      form.append(row);
      rows.push([field, input, row]);
    }
    const values = () => {
      const out = {};
      for (const field of f.fields) if (field.hidden || field.readonly) out[field.key] = field.value;
      for (const [field, input] of rows) out[field.key] = read(field, input);
      return out;
    };
    panel.values = values; // the documents read the answers being typed (renderDocs)
    panel.orig = values();
    for (const k of Object.keys(kept)) panel.orig[k] = undefined; // a value kept above still counts as typed
    const apply = () => {
      const v = values();
      for (const [field, , row] of rows)
        row.hidden = !(field.show_if || []).every((c) => {
          const x = condText(v[c.key]);
          return (!c.in || c.in.includes(x)) && (!c.not_in || !c.not_in.includes(x));
        });
    };
    form.addEventListener('input', apply);
    form.addEventListener('change', apply);
    apply();
    // What is saved: the shown questions and the ticks; the API fills the rest.
    panel.collect = () => {
      const out = {},
        missing = [];
      for (const [field, input, row] of rows) {
        row.classList.remove('bad');
        if (row.hidden) continue;
        const v = read(field, input);
        out[field.key] = v;
        if (field.required && field.kind !== 'checkbox' && (v === '' || v == null)) {
          missing.push(field.label);
          row.classList.add('bad');
        }
      }
      if (missing.length) throw Error('Please answer: ' + missing.join(', ') + '.');
      return out;
    };
    panel.save = () =>
      call('save_form', {
        section: f.section,
        group: f.group,
        fields: panel.collect(),
        income_declaration_version: '',
      });
    form.onsubmit = (e) => e.preventDefault();
    panel.append(form);
    if (rows.length) sectionPanels[name] = panel;
  } // a section with nothing to ask (the broker questions) has no page
  // One page can hold several sections (owner, 2026-10-28: address, nominee, zakat and
  // the declarations together; the broker's questions on their own page).
  const pageList = [...(formModel.pages || [])];
  const placed = new Set(pageList.flatMap((g) => g.forms));
  for (const name of Object.keys(sectionPanels))
    if (!placed.has(name)) pageList.push({ title: SECTION_TITLES[name] || name, forms: [name] });
  for (const g of pageList) {
    const pagePanels = g.forms.map((n) => sectionPanels[n]).filter(Boolean);
    if (!pagePanels.length) continue;
    const page = node('div');
    page.dataset.title = g.title;
    for (const panel of pagePanels) {
      if (pagePanels.length > 1) panel.prepend(node('h3', SECTION_TITLES[panel.dataset.form] || ''));
      page.append(panel);
    }
    // Check every section on the page first, then save them in order.
    page.save = async () => {
      for (const panel of pagePanels) panel.collect();
      for (const panel of pagePanels) await panel.save();
    };
    page.check = () => {
      for (const panel of pagePanels)
        try {
          panel.collect();
        } catch (e) {}
    }; // marks the empty lines
    $('profileForms').append(page);
  }
  docRows.clear();
  $('requiredDocs').replaceChildren();
  $('optionalDocs').replaceChildren();
  renderDocs();
  $('documentKind').replaceChildren();
  option($('documentKind'), '', 'Select a document');
  for (const kind of formModel.document_kinds || [])
    option(
      $('documentKind'),
      kind,
      (formModel.document_slots || []).find((s) => s.kind === kind)?.optional_label || kind.replaceAll('_', ' '),
    );
  $('savedDocuments').replaceChildren();
  for (const d of formModel.documents || []) {
    const row = node('p', d.kind.replaceAll('_', ' ') + ': ' + d.filename + ' (' + Math.ceil(d.size / 1024) + ' KB)');
    const remove = node('button', 'Remove');
    remove.onclick = () =>
      run(async () => {
        await call('delete_document', { kind: d.kind });
        await renderForms();
      });
    row.append(remove);
    $('savedDocuments').append(row);
  }
  for (const [page, textID, check] of [['86', 'declarationText', 'declarationAccepted']]) {
    const c = formModel.consents?.[page];
    if (consentVersions[page] !== c?.version) $(check).checked = false;
    consentVersions[page] = c?.version || '';
    $(textID).textContent = c?.text || '';
    $(check).disabled = !c?.version;
  }
  syncFinal();
  $('riskQuestions').replaceChildren();
  for (const q of formModel.risk_questions || []) {
    const label = node('label', q.label),
      input = node('select');
    input.dataset.risk = q.item;
    option(input, '', 'Select');
    for (const o of q.options || []) option(input, o.value, o.label);
    input.disabled = !(q.options || []).length;
    label.append(input);
    $('riskQuestions').append(label);
  }
  const a = appState.application || {};
  const corrections = Array.isArray(a.discrepancies) ? a.discrepancies : Object.values(a.discrepancies || {});
  // CDC's request in words: "Professional Details, Occupation: <CDC's note>" (2026-10-30: the raw record was shown).
  $('correctionNotes').textContent = corrections.length
    ? 'CDC requested corrections: ' +
      corrections
        .map((x) =>
          typeof x === 'string'
            ? x
            : [[x.section, x.field_name].filter(Boolean).join(', '), x.note].filter(Boolean).join(': '),
        )
        .join('; ')
    : '';
  $('submitCorrection').hidden =
    (appState.canonical &&
      !(appState.canonical.actions || []).some((x) => x.key === 'submit_corrections' && x.enabled)) ||
    (!corrections.length &&
      !String(a.cdc_status || '')
        .toLowerCase()
        .includes('tbr')); // D11: drawn from Evaluate's action, enabled while CDC asks for corrections (#531)
  statusPanel($('cdcStatus'));
  statusPanel($('reviewStatus'));
  if ((a.remarks || []).length) $('correctionNotes').textContent = ''; // the panel lists them

  if (!$('mobileDeclaration').textContent)
    $('mobileDeclaration').textContent =
      'For a family number, load and review the authorization declaration before accepting.';
}
function reviewReturn(result, section) {
  const target = appState.return_url;
  if (!target) return;
  const u = new URL(target);
  u.searchParams.set('application_id', appState.application.id);
  u.searchParams.set('result', result);
  if (section) u.searchParams.set('section', section);
  location.assign(u.href);
}
function renderSealedReview() {
  $('reviewApplication').hidden = true; // the whole application is shown below
  for (const id of ['registration', 'existing', 'codes', 'date', 'requirements', 'verifyIdentity', 'documentUpload']) {
    const el = $(id);
    if (el) el.hidden = true;
  }
  $('downstream').hidden = false;
  $('profileForms').replaceChildren();
  const details = formModel.review_details || {},
    identity = details.identity || {},
    card = node('section');
  card.append(node('h2', 'Identity and bank details'));
  for (const [key, label] of [
    ['cnic', 'CNIC'],
    ['email', 'Email'],
    ['mobile', 'Mobile'],
    ['iban', 'IBAN entered'],
    ['bank_name', 'Bank resolved for entered IBAN'],
    ['belongs_to', 'Phone owner'],
    ['relative_name', 'Relative name'],
    ['relative_cnic', 'Relative CNIC'],
  ])
    if (identity[key]) card.append(node('p', label + ': ' + identity[key]));
  card.append(node('small', 'Entered bank details are shown for review. CDC verification is a separate check.'));
  for (const question of details.extra_questions || [])
    card.append(
      node(
        'p',
        question.label +
          ': ' +
          (question.value || 'Not provided') +
          (question.review_required ? ' · support review needed' : ''),
      ),
    );
  if (appState.return_url) {
    const identityChange = node('button', 'Change identity details');
    identityChange.onclick = () => reviewReturn('change', 'identity');
    const extraChange = node('button', 'Change additional answers');
    extraChange.onclick = () => reviewReturn('change', 'extra_questions');
    card.append(identityChange, extraChange);
  }
  $('profileForms').append(card);
  for (const f of formModel.forms || []) {
    const panel = node('section'),
      title = node('h2', SECTION_TITLES[f.section + '.' + f.group] || f.section);
    panel.append(title);
    for (const field of f.fields) {
      if (field.hidden || field.key.startsWith('_')) continue;
      const value = field.options?.find((o) => String(o.value) === String(field.value))?.label ?? field.value;
      panel.append(
        node(
          'p',
          field.label + ': ' + (value === null || value === undefined || value === '' ? 'Not provided' : String(value)),
        ),
      );
    }
    if (appState.return_url) {
      const b = node('button', 'Change ' + f.section + ' ' + f.group);
      b.onclick = () => reviewReturn('change', f.section + '.' + f.group);
      panel.append(b);
    }
    $('profileForms').append(panel);
  }
  for (const id of ['documentFile', 'documentKind', 'uploadDocument', 'deleteDocument', 'saveMobileOwner']) {
    const el = $(id);
    if (el) el.hidden = true;
  }
  $('savedDocuments')
    .querySelectorAll('button')
    .forEach((b) => (b.hidden = true));
  if (appState.return_url) {
    const b = node('button', 'Change documents');
    b.onclick = () => reviewReturn('change', 'documents');
    $('profileForms').append(b);
  }
  $('reviewReturn').hidden = !appState.return_url;
}
// The header Verify button (Phase B1).
$('verifyOpen').onclick = () => {
  renderVerify();
  $('verifyPanel').showModal();
};
$('verifyClose').onclick = () => $('verifyPanel').close();
// In a partner's frame the way back is the frame's close event, never a navigation.
const leaveResult = () => (['SUBMITTED', 'COMPLETED'].includes(appState.application?.status) ? 'submitted' : 'later');
$('backToApp').onclick = () => (EMBED ? tellParent('close', { result: leaveResult() }) : reviewReturn(leaveResult()));
$('finishReview').onclick = () =>
  reviewReturn(['SUBMITTED', 'COMPLETED'].includes(appState.application?.status) ? 'submitted' : 'later');
function actionButton(id, action, body = {}) {
  $(id).onclick = () =>
    run(async () => {
      await call(action, body);
      await refresh();
    });
}
actionButton('loadAgreement', 'consent', { page: '66' });
actionButton('loadBroker', 'consent', { page: '62' });
actionButton('loadRisk', 'schema', { page: '62', step: '1' });
actionButton('prefill', 'prefill');
actionButton('readDocuments', 'documents');
actionButton('biometric', 'verify_identity', { operation: 'bio_ack' });
$('sendEmail').onclick = () =>
  run(async () => {
    await call('verify_identity', { operation: 'email_send', email: $('identityEmail').value });
    await refresh();
  });

$('bank').onsubmit = (e) => {
  e.preventDefault();
  run(async () => {
    await call('verify_identity', { operation: 'iban_verify', iban: $('iban').value });
    await refresh();
  });
};

for (const [form, input, operation] of [
  ['verifyEmail', 'identityEmailCode', 'email_verify'],
  ['verifySMS', 'identitySMSCode', 'sms_verify'],
])
  $(form).onsubmit = (e) => {
    e.preventDefault();
    codeForm($(form), $(form).querySelector('button:not([type=button])'), [input], () =>
      call('verify_identity', { operation, otp: $(input).value }),
    );
  };

function mobileBody() {
  return {
    mobile: $('verifyPhone').value,
    belongs_to: $('belongsTo').value,
    relative_name: $('relativeName').value,
    relative_cnic: $('relativeCNIC').value,
  };
}
$('loadMobileDeclaration').onclick = () =>
  run(async () => {
    const d = await call('mobile_declaration', mobileBody());
    $('mobileDeclaration').textContent = d.text;
    mobileVersion = d.version || '';
    $('mobileAcceptance').checked = false;
    $('mobileAcceptance').disabled = !d.complete;
  });

for (const id of ['verifyPhone', 'belongsTo', 'relativeName', 'relativeCNIC'])
  $(id).oninput = () => {
    mobileVersion = '';
    $('mobileAcceptance').checked = false;
    $('mobileAcceptance').disabled = true;
  };

function smsSendBody() {
  return {
    operation: 'sms_send',
    mobile: $('verifyPhone').value,
    belongs_to: $('belongsTo').value,
    relative_name: $('relativeName').value,
    relative_cnic: $('relativeCNIC').value,
    declaration_accepted: false,
    mobile_declaration_version: '',
  };
}
// A new SMS code at most once a minute (CDC's own resend on page 66 is once a
// minute too); the link counts down meanwhile.
let smsResendAt = 0;
function smsResendTick() {
  const left = Math.ceil((smsResendAt - Date.now()) / 1000),
    b = $('resendSMS');
  if (left > 0) {
    b.disabled = true;
    b.textContent = 'Send a new code in ' + left + ' s';
    setTimeout(smsResendTick, 1000);
  } else {
    b.disabled = false;
    b.textContent = "Didn't get the code? Send a new one";
  }
}
$('resendSMS').onclick = () =>
  run(async () => {
    await call('verify_identity', smsSendBody());
    smsResendAt = Date.now() + 60000;
    smsResendTick();
    await refresh();
  });
$('verifyMobile').onsubmit = (e) => {
  e.preventDefault();
  smsResendAt = Date.now() + 60000;
  smsResendTick();
  run(async () => {
    await call('verify_identity', smsSendBody()); // family declaration: covered by the sign-up tick
    await refresh();
  });
};

// One document row: chosen file + Upload (live only with a file), or "Uploaded: name"
// + Change (owner, 2026-10-29: a CNIC front uploaded as the back could not be changed).
// The documents (Phase A3, owner 2026-11-30, Q5): the forms model's document_slots,
// each with its rule as data. Required ones first; the rest under "Add more documents
// (Optional)". Decided again from the answers being typed (the saved document_answers
// under the profile's own inputs and the phone owner), so the list follows an answer
// with no reload (#7). A row is kept while its kind stays, so a chosen file is not lost.
const docRows = new Map();
function docAnswers() {
  const v = { ...(formModel.document_answers || {}) };
  for (const panel of $('profileForms').querySelectorAll('section[data-form]'))
    if (panel.values) {
      for (const [k, x] of Object.entries(panel.values())) v[panel.dataset.form + '.' + k] = condText(x);
    }
  if ($('belongsTo').value) v['mobile_owner.belongs_to'] = $('belongsTo').value;
  return v;
}
function slotRequired(s, v) {
  return (
    !!s.always ||
    (s.required_when || []).some((g) =>
      g.every((c) => {
        const x = condText(v[c.key]);
        return (!c.in || c.in.includes(x)) && (!c.not_in || !c.not_in.includes(x));
      }),
    )
  );
}
function liveDocs() {
  const v = docAnswers(),
    out = [];
  for (const s of formModel.document_slots || []) {
    const req = slotRequired(s, v);
    if (req || s.optional)
      out.push({ ...s, required: req, label: req ? s.required_label || s.label : s.optional_label || s.label });
  }
  if (!formModel.document_slots) for (const d of formModel.required_documents || []) out.push({ ...d, required: true }); // an older model
  return out;
}
function renderDocs() {
  const docs = liveDocs(),
    req = $('requiredDocs'),
    opt = $('optionalDocs'),
    keep = new Set();
  for (const d of docs) {
    keep.add(d.kind);
    let row = docRows.get(d.kind);
    const old = row?.dataset.label;
    if (!row) {
      row = node('div');
      row.className = 'doc';
      row.dataset.kind = d.kind;
      docRows.set(d.kind, row);
      docRow(row, d);
    } else if (old !== d.label) {
      const b = row.querySelector('b');
      if (b) b.textContent = d.label;
    }
    row.dataset.label = d.label;
    row.dataset.required = d.required ? '1' : '';
    (d.required ? req : opt).append(row);
  }
  for (const [k, row] of docRows)
    if (!keep.has(k)) {
      row.remove();
      docRows.delete(k);
    }
  $('optionalDocsBox').hidden = !opt.children.length;
}
let docsQueued = false;
function renderDocsSoon() {
  if (docsQueued) return;
  docsQueued = true;
  requestAnimationFrame(() => {
    docsQueued = false;
    renderDocs();
  });
}
$('profileForms').addEventListener('input', renderDocsSoon);
$('profileForms').addEventListener('change', renderDocsSoon);
$('belongsTo').addEventListener('change', renderDocsSoon);
function docRow(row, d) {
  row.replaceChildren(
    node('b', d.label + (['cnic_front', 'cnic_back', 'signature'].includes(d.kind) ? ' (PNG or JPEG)' : '')),
  );
  if (d.template_url) {
    const blank = node('a', 'Download the blank form');
    blank.href = d.template_url;
    blank.target = '_blank';
    blank.rel = 'noopener';
    blank.style.display = 'block';
    row.append(blank);
  }
  if (d.uploaded) {
    const ok = node('span', 'Uploaded: ' + d.filename);
    ok.className = 'ok';
    const change = node('button', 'Change');
    change.type = 'button';
    change.onclick = () =>
      run(async () => {
        await call('delete_document', { kind: d.kind });
        d.uploaded = false;
        d.filename = '';
        docRow(row, d);
      });
    row.append(ok, change);
    return;
  }
  // What CDC takes for this document, from the model (cgp.DocumentAccept, DocumentMaxBytes;
  // partner report H50, 2026-11-22: up to 15 MB was taken, CDC's cap is 2.5 MB).
  const file = node('input');
  file.type = 'file';
  file.accept = d.accept || 'application/pdf,image/png,image/jpeg';
  const up = node('button', 'Upload');
  up.type = 'button';
  up.disabled = true;
  file.onchange = () => {
    up.disabled = !file.files.length;
  };
  up.onclick = () =>
    run(async () => {
      const chosen = file.files[0];
      await uploadFile(d.kind, chosen, d);
      d.uploaded = true;
      d.filename = chosen.name;
      docRow(row, d);
    });
  row.append(file, up);
}
function fileProblem(file, rule) {
  const max = Number(rule?.max_bytes) || 2559 * 1024,
    accept = String(rule?.accept || 'application/pdf,image/png,image/jpeg').split(','),
    type = String(file.type || '')
      .toLowerCase()
      .replace('image/jpg', 'image/jpeg');
  if (type && !accept.includes(type))
    return accept.length === 1 && accept[0] === 'application/pdf'
      ? 'CDC takes this form only as a PDF.'
      : accept.includes('application/pdf')
        ? 'Upload a PDF, PNG or JPEG.'
        : 'CDC takes this document only as a PNG or JPEG image.';
  if (file.size > max)
    return max < 1024 * 1024
      ? 'CDC takes this form up to ' + Math.round(max / 1024) + ' KB. Choose a smaller file.'
      : 'CDC takes this document up to 2.5 MB. Choose a smaller file.';
  return '';
}
async function uploadFile(kind, file, rule) {
  if (!file) throw Error('Choose a file.');
  const why = fileProblem(file, rule);
  if (why) throw Error(why);
  const file_base64 = await new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(Error('Could not read file.'));
    reader.onload = () => resolve(String(reader.result).split(',')[1]);
    reader.readAsDataURL(file);
  });
  await call('document', { kind, filename: file.name, file_base64 });
}
$('documentFile').onchange = () => {
  $('saveDocument').disabled = !$('documentFile').files.length;
};
$('uploadDocument').onsubmit = (e) => {
  e.preventDefault();
  run(async () => {
    const file = $('documentFile').files[0];
    if (!file) throw Error('Choose a file.');
    const why = fileProblem(
      file,
      (formModel.required_documents || []).find((d) => d.kind === $('documentKind').value),
    );
    if (why) throw Error(why);
    const file_base64 = await new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onerror = () => reject(Error('Could not read file.'));
      reader.onload = () => resolve(String(reader.result).split(',')[1]);
      reader.readAsDataURL(file);
    });
    await call('document', { kind: $('documentKind').value, filename: file.name, file_base64 });
    $('documentFile').value = '';
    await renderForms();
  });
};

function reviewBody() {
  const risk_answers = {};
  for (const input of $('riskQuestions').querySelectorAll('select')) risk_answers[input.dataset.risk] = input.value;
  return {
    declaration_version: consentVersions['86'],
    broker_terms_version: '',
    declaration_accepted: $('declarationAccepted').checked,
    terms_accepted: false,
    consent_share_profile: false,
    intermediary_docs_accepted: false,
    risk_answers,
  };
} // broker terms: the sign-up tick
for (const [id, action] of [
  ['submitProfile', 'submit'],
  ['submitCorrection', 'correct'],
])
  $(id).onclick = () =>
    run(async () => {
      await call(action, reviewBody());
      await refresh();
    });
$('linkBroker').onclick = () => {
  if (confirm('Send your details to CDC for this broker?'))
    run(async () => {
      await call('broker', reviewBody());
      await refresh();
    });
};

// Review my application (optional): the saved answers page by page, each with a
// Change link back to its page, and the documents.
const shownBy = (field, v) =>
  (field.show_if || []).every((c) => {
    const x = condText(v[c.key]);
    return (!c.in || c.in.includes(x)) && (!c.not_in || !c.not_in.includes(x));
  });
function answerText(field) {
  const v = field.value;
  if (field.kind === 'checkbox') return v === true ? 'Yes' : '';
  if (field.kind === 'boolean') return v === true ? 'Yes' : v === false ? 'No' : '';
  return String(field.display || (field.options || []).find((o) => o.value === v)?.label || (v ?? '')).trim();
}
function reviewSummary() {
  const box = $('applicationSummary');
  box.replaceChildren();
  [...$('profileForms').children].forEach((page, i) => {
    const h = node('h3', page.dataset.title || 'Your details'),
      dl = node('dl'),
      edit = node('button', 'Change');
    edit.type = 'button';
    edit.onclick = () => goTo({ step: 'profile', page: i });
    h.append(edit);
    for (const panel of page.querySelectorAll('section[data-form]')) {
      const f = (formModel.forms || []).find((x) => x.section + '.' + x.group === panel.dataset.form);
      if (!f) continue;
      const v = {};
      for (const field of f.fields) v[field.key] = field.value;
      for (const field of f.fields) {
        if (field.hidden || !shownBy(field, v)) continue;
        const t = answerText(field);
        if (!t) continue;
        dl.append(node('dt', field.label), node('dd', t));
      }
    }
    box.append(h, dl);
  });
  const docs = formModel.required_documents || [];
  if (docs.length) {
    const h = node('h3', 'Documents'),
      dl = node('dl'),
      edit = node('button', 'Change');
    edit.type = 'button';
    edit.onclick = () => goTo({ step: 'documents' });
    h.append(edit);
    for (const d of docs) dl.append(node('dt', d.label), node('dd', d.uploaded ? d.filename : 'Not uploaded'));
    box.append(h, dl);
  }
}
$('reviewApplication').onclick = () => {
  const box = $('applicationSummary');
  if (box.hidden) reviewSummary();
  box.hidden = !box.hidden;
  $('reviewApplication').textContent = box.hidden ? 'Review my application' : 'Hide my application';
};

// ---- One page at a time, in CDC's order (owner, 2026-10-27) ----
// CDC's page 50 is sequential (issue date, liveness, email, mobile, IBAN) and the
// profile pages follow it. A step CDC has verified (cdc_checks) is skipped; the
// identity steps cannot be passed until CDC confirms them; profile sections
// show one at a time.
const ORDER = [
  'account',
  'issue',
  'biometric',
  'email',
  'mobile',
  'bank',
  'profile',
  'extra',
  'documents',
  'review',
  'broker',
];
const TITLES = {
  account: 'CDC account',
  issue: 'Issue date',
  biometric: 'Liveness',
  email: 'Email',
  mobile: 'Mobile',
  bank: 'Bank',
  profile: 'Your details',
  extra: 'Other questions',
  documents: 'Documents',
  review: 'Review',
  broker: 'Broker',
};
const IDENTITY = ['account', 'issue', 'biometric', 'email', 'mobile', 'bank'];
let current = '',
  profileIndex = 0;
// Automatic reads start from inside a refresh; run() ignores calls while busy, so wait (bounded).
function whenFree(fn) {
  let n = 0;
  const t = setInterval(() => {
    if (!busy || ++n > 100) {
      clearInterval(t);
      if (!busy) run(fn, true); // background: a person's press waits for it (run, #521)
    }
  }, 300);
}
function checks() {
  return appState.cdc_checks || null;
}
function accountDone() {
  const a = appState.application || {};
  return (
    !!a.credential_linked_at ||
    a.current_page === 'signup:complete' ||
    (!!appState.credential_available && appState.path !== 'new')
  );
}
// Step routing from the server (F22, overhaul 5.4): with appState.canonical_journey the
// steps follow kycstate.Evaluate (appState.canonical); the reading below is for an
// answer without one (the server always sends it since KYC_CANONICAL_JOURNEY=off was
// removed in Step 2b, 2026-12-08).
const CANON_STEP = {
  broker_connect: 'broker',
  pending_at_other_broker: 'status',
  email_code: 'account',
  register: 'account',
  register_codes: 'account',
  sign_in: 'account',
  reuse: 'account',
  recover: 'account',
  issue_date: 'issue',
  biometric: 'biometric',
  personal: 'profile',
  address: 'profile',
  profession: 'profile',
  nominee: 'profile',
  zakat: 'profile',
  fatca: 'profile',
  sdd: 'profile',
  extra_questions: 'extra',
  documents: 'documents',
  review: 'review',
  corrections: 'review',
  submitting: 'review',
  waiting_for_cdc_update: 'review',
};
function canon() {
  return (appState.canonical_journey && appState.canonical) || null;
}
function gateOf(key) {
  return (canon()?.gates || []).find((g) => g.key === key);
}
function gateDone(key) {
  const g = gateOf(key);
  return !g || !g.required || g.status === 'VERIFIED' || (key === 'iban' && g.status === 'PENDING');
} // D4: an IBAN CDC has not verified yet is a warning
function canonDone(k) {
  const c = canon(),
    a = appState.application || {};
  switch (k) {
    case 'account':
      return c.stage !== 'registration';
    case 'issue':
      return gateDone('issue_date');
    case 'biometric':
      return gateDone('liveness');
    case 'email':
      return gateDone('email');
    case 'mobile':
      return gateDone('mobile');
    case 'bank':
      return gateDone('iban');
    case 'review':
      return ['SUBMITTED', 'COMPLETED'].includes(a.status);
    default:
      return false;
  }
}
function done(k) {
  if (canon()) return canonDone(k);
  const c = checks() || {},
    a = appState.application || {};
  switch (k) {
    case 'account':
      return accountDone();
    case 'issue':
      return c.issue_date === 'verified';
    case 'biometric':
      return !!checks() && c.liveness !== 'needed';
    case 'email':
      return c.email === 'verified';
    case 'mobile':
      return c.mobile === 'verified';
    case 'bank':
      return c.iban === 'verified';
    case 'review':
      return ['SUBMITTED', 'COMPLETED'].includes(a.status);
    default:
      return false;
  }
}
function shown(k) {
  const c = canon();
  if (c && IDENTITY.includes(k)) return false; // Phase B1: verified from the header's panel, never a page of the wizard
  if (c?.next === 'broker_connect') return k === 'broker'; // #510: an approved CDC account connects to this broker
  if (k === 'broker' && c?.next === 'broker_connect') return true;
  if (k === 'biometric')
    return canon() ? !!gateOf('liveness')?.required && !gateDone('liveness') : checks()?.liveness === 'needed';
  if (k === 'extra') return !!$('requirements').querySelector('input,select');
  if (k === 'broker') return done('review');
  return true;
}
function firstOpen() {
  const c = canon();
  if (c) {
    const n =
      c.next === 'identity'
        ? ['email', 'mobile', 'bank'].find((k) => !done(k)) || 'profile'
        : CANON_STEP[c.next] || 'review';
    return IDENTITY.includes(n) ? 'profile' : n;
  } // the server's next step (F22); the form since B1
  for (const k of ORDER) {
    if (!shown(k)) continue;
    if (IDENTITY.includes(k) && !done(k)) return k;
    if (!IDENTITY.includes(k)) return k;
  }
  return 'review';
}
function allowed(k) {
  if (['corrections', 'submitted'].includes(appState.cdc_profile?.state)) return true; // CDC already has the application: its review and corrections are open
  if (appState.canonical?.form_open && !IDENTITY.includes(k)) return true; // form-first (F17, overhaul 4.4): the server opens the form; the drawer verifies meanwhile
  const i = ORDER.indexOf(k);
  return ORDER.slice(0, i).every((x) => !IDENTITY.includes(x) || !shown(x) || done(x));
}
// What is still missing (form model: incomplete, required_documents), shown on the
// step bar and on Review, each linked back to its page (owner, 2026-10-28).
// Submit: the tick and nothing missing; the newest submission job's progress
// (sending, held for testing, or what stopped it) shows under the tick.
function submitState() {
  const job = (appState.jobs || []).find((j) => j.step === 'submission'),
    sending = !!job && !job.done,
    missing = todoItems().length > 0;
  $('submitProfile').disabled = sending || missing || !$('finalAccepted').checked || !consentVersions['86'];
  $('finalNote').textContent = sending
    ? job.notice || 'Sending your application to CDC. This can take a few minutes; you can stay on this page.'
    : job?.result?.held
      ? job.result.detail
      : job && job.done && !job.succeeded
        ? job.message || 'Your application was not sent to CDC. Your answers are saved: submit again.'
        : missing
          ? 'Finish the items above first.'
          : '';
  return sending;
}
function todoItems() {
  const out = [];
  for (const it of formModel.incomplete || [])
    out.push({
      step: it.step || 'profile',
      form: it.form,
      title: it.page,
      page: it.page_index,
      text: it.page + (it.section && it.section !== it.page ? ' · ' + it.section : '') + ': ' + it.missing.join(', '),
    });
  const docs = liveDocs().filter((d) => d.required && !d.uploaded);
  if (docs.length) out.push({ step: 'documents', text: 'Documents: ' + docs.map((d) => d.label).join(', ') });
  return out;
}
function goTo(item) {
  if (appState.stage === 'review' && appState.return_url) {
    reviewReturn('change', item.step === 'documents' ? 'documents' : item.form);
    return;
  } // partner review: back to the partner's own page
  current = item.step;
  if (item.step === 'profile') {
    const pages = [...$('profileForms').children],
      at = pages.findIndex((p) => p.dataset.title === item.title);
    profileIndex = at >= 0 ? at : item.page || 0;
  }
  showStep();
  // Straight to what is missing: the empty boxes are outlined and the first one is focused.
  let target = null;
  if (item.step === 'profile') {
    const page = [...$('profileForms').children][profileIndex];
    page?.check?.();
    target = page?.querySelector('.q.bad') || page?.querySelector(`section[data-form="${item.form}"]`);
  } else if (item.step === 'extra') {
    target = $('requirements');
  } else {
    target = [...$('requiredDocs').children].find((r) => r.querySelector('input[type=file]'));
  }
  if (target) {
    target.scrollIntoView({ behavior: 'smooth', block: 'center' });
    target.querySelector('input,select')?.focus({ preventScroll: true });
  } else toTop();
}
let checkingPoll = 0,
  sentPoll = 0,
  formPoll = 0,
  statusPoll = 0,
  statusPolls = 0;
// The newest submission job, once Submit was pressed (not a prepare-only one).
function sentJob() {
  const j = (appState.jobs || []).find((j) => j.step === 'submission');
  if (!j || j.result?.next === 'declaration_consent' || j.result?.next === 'held') return null;
  return j;
} // a held test identity stays on Review (its note under the tick)
// CDC's status and every remark on the submission (owner, 2026-10-30), from the
// application's tracking: CDC's home status and reference, the broker request
// read off page 62, and remarks (CDC's home remark, correction notes, the broker
// request's), in words only.
function statusPanel(box) {
  const a = appState.application || {};
  box.replaceChildren();
  const rows = [];
  if (a.cdc_status) rows.push(['CDC status', a.cdc_status + (a.cdc_status_date ? ' (' + a.cdc_status_date + ')' : '')]);
  if (a.cdc_reference) rows.push(['CDC reference', a.cdc_reference]);
  if (a.broker_request_status)
    rows.push([
      'Broker request' + (a.broker_name ? ' (' + a.broker_name + ')' : ''),
      a.broker_request_status + (a.broker_request_status_date ? ' (' + a.broker_request_status_date + ')' : ''),
    ]);
  if (a.broker_request_reference && a.broker_request_reference !== a.cdc_reference)
    rows.push(['Broker request reference', a.broker_request_reference]);
  const at = a.broker_request_checked_at || a.cdc_checked_at;
  if (at) rows.push(['Last checked with CDC', new Date(at).toLocaleString()]);
  // Opening this page asks CDC for the latest (status_check.go, owner 2026-12-13): while that
  // read runs, say so; the rows above change when it ends.
  const checking = !!appState.status_check?.checking;
  if (rows.length || checking) {
    box.append(node('h3', 'Your application on CDC'));
    const dl = node('dl');
    for (const [k, v] of rows) dl.append(node('dt', k), node('dd', v));
    box.append(dl);
    if (checking) {
      const p = node('p', 'Checking with CDC for the latest status…');
      p.className = 'muted';
      p.setAttribute('role', 'status');
      box.append(p);
    }
  }
  const rem = (a.remarks || []).filter((r) => r && r.note);
  if (rem.length) {
    box.append(node('h3', 'Remarks'));
    const ul = node('ul');
    for (const r of rem) {
      const where = [r.section, r.field].filter(Boolean).join(', ');
      ul.append(
        node('li', (r.source === 'broker_request' ? 'Broker: ' : 'CDC: ') + (where ? where + ': ' : '') + r.note),
      );
    }
    box.append(ul);
  }
  box.hidden = !rows.length && !rem.length && !checking;
}
// What the "Application sent" page says about the background job, in words.
function sentText(j) {
  if (j.result?.held) return j.result.detail;
  if (j.succeeded)
    return 'Submitted to CDC' + (j.result?.reference_id ? ' (reference ' + j.result.reference_id + ')' : '') + '.';
  if (j.status === 'WAITING_CDC')
    return 'Status: being submitted. pyPSX is adjusting to a change CDC made; it continues by itself.';
  // A send still on its way after two hours (D4, owner 2026-12-14): the server's calm line.
  return 'Status: being submitted to CDC.' + (j.notice ? ' ' + j.notice : '');
}
function showStep() {
  const prof = appState.cdc_profile;
  // After Submit (owner, 2026-10-29): straight to "Application sent"; CDC's work
  // continues in the background. A submit that stopped returns to Review with why.
  const sent = sentJob();
  // A correction sent after CDC's last read of its home is shown as sent, not as
  // corrections still open (2026-10-30: after the correction went through, the
  // page offered "Submit requested corrections" again).
  const resent =
    !!sent &&
    sent.succeeded &&
    prof?.state === 'corrections' &&
    (!prof.read_at || new Date(sent.updated_at) >= new Date(prof.read_at));
  if (sent && !(sent.done && !sent.succeeded) && (prof?.state !== 'corrections' || resent)) {
    pageWait = '';
    current = 'sent';
    tellParent('step_changed', { step: 'sent' });
    if (sent.succeeded) tellSubmitted();
    wizardSteps().forEach((el) => el.classList.toggle('on', el.dataset.step === 'sent'));
    $('steps').replaceChildren();
    $('stepNav').hidden = true;
    $('message').textContent = '';
    $('progress').textContent = '';
    $('sentStatus').textContent = sentText(sent);
    if (!sent.done && !sentPoll)
      sentPoll = setTimeout(() => {
        sentPoll = 0;
        whenFree(refresh);
      }, 15000);
    return;
  }
  // CDC's home decides first (API cdc_profile). While it is still being read after
  // sign-in: the waiting screen (2026-10-29: no stepping through pages). An account
  // already opened with this broker stops here. (A Normal account stopped here too
  // until 2026-11-12, when Normal was opened.)
  // Signed in, CDC's page 50 being read (partner report #5, 2026-11-30): the server says
  // checking_cdc and queues the read itself, so no step flashes before CDC says which is due.
  if (prof?.state === 'checking' || canon()?.next === 'checking_cdc') {
    pageWait = 'checking';
    showWait('checking');
    current = 'blocked';
    if (!checkingPoll)
      checkingPoll = setTimeout(() => {
        checkingPoll = 0;
        whenFree(refresh);
      }, 2000);
    return;
  }
  // #510 (Phase B1): another broker's application waits for CDC's approval: the notice,
  // no form. An approved one connects (the broker step, below).
  // The existing-account path (owner, 2026-12-01): CDC's sign-in first; the form opens
  // after CDC's home is read (or #510 routes), never before.
  const c0 = canon();
  if (c0 && !c0.form_open && ['sign_in', 'recover', 'reuse'].includes(c0.next)) {
    pageWait = '';
    showSignInFirst(c0.next === 'reuse' && appState.credential_available && !appState.reconnect_required);
    return;
  }
  if (signInFirst) {
    signInFirst = false;
    $('route').textContent = '';
  }
  const notice = canon()?.notice;
  if (notice?.code === 'pending_at_other_broker') {
    pageWait = '';
    showStatusPage(prof, notice);
    return;
  }
  if (notice?.code === 'broker_connect') $('route').textContent = notice.message;
  if (prof?.state === 'opened') {
    pageWait = '';
    current = 'blocked';
    wizardSteps().forEach((el) => el.classList.remove('on'));
    $('steps').replaceChildren();
    $('stepNav').hidden = true;
    $('route').textContent = prof.detail;
    $('message').textContent = '';
    return;
  }
  // Straight to where the person belongs (2026-11-12: after the CDC check the page
  // showed nothing until a click, then the form's first page, then Review):
  // submitted and waiting on CDC or the broker → the status page; CDC asked for
  // corrections → Review, with CDC's notes on top.
  if (current === 'blocked') current = '';
  if (pageWait === 'checking') {
    pageWait = '';
    if (!busy) hideWait();
  }
  if (prof?.state === 'submitted') {
    pageWait = '';
    showStatusPage(prof);
    return;
  } // a CDC home reading exists only after sign-in
  if (prof?.state === 'corrections' && (!current || IDENTITY.includes(current)) && accountDone()) current = 'review';
  showStepInner();
}
// (No selector text with a hash in this script: a browser test's selector search, chromedp's default, would match the script itself.)
let signInFirst = false,
  signInOpened = false;
// auto: pyPSX signs in with the sign-in it holds (refresh does it): nothing for the person to
// open, so the Verify panel is not opened for it (owner, 2026-12-06).
function showSignInFirst(auto) {
  signInFirst = true;
  current = 'blocked';
  wizardSteps().forEach((el) => el.classList.remove('on'));
  $('steps').replaceChildren();
  $('stepNav').hidden = true;
  $('message').textContent = '';
  $('route').textContent = auto
    ? 'Signing in to your CDC account with the sign-in pyPSX saved. Your form opens next.'
    : 'Sign in to your CDC account first, in Verify. pyPSX then reads your CDC account and opens your form, or shows where your application is.';
  if (!auto && !signInOpened && !$('verifyPanel').open) {
    signInOpened = true;
    $('verifyPanel').showModal();
  }
}
function wizardSteps() {
  return [...document.querySelectorAll('.step')].filter((el) => !$('verifyPanel').contains(el));
}
function showStatusPage(prof, notice) {
  current = 'status';
  tellParent('step_changed', { step: 'status' });
  if (!notice) tellSubmitted();
  $('pageTitle').textContent = 'Your CDC application';
  $('statusTitle').textContent = notice
    ? 'Your existing application is waiting for CDC'
    : 'Your application is with CDC';
  $('verifyBar').hidden = !!notice || $('verifyBar').hidden;
  wizardSteps().forEach((el) => el.classList.toggle('on', el.dataset.step === 'status'));
  $('steps').replaceChildren();
  $('stepNav').hidden = true;
  $('message').textContent = '';
  $('progress').textContent = '';
  const a = appState.application || {},
    broker = a.broker_name || 'your broker';
  $('route').textContent = '';
  $('statusLead').textContent = notice
    ? notice.message
    : 'Nothing more is needed from you right now. pyPSX asks CDC for the latest each time you open this page, and every 30 minutes on weekdays. CDC or ' +
      broker +
      ' will contact you by email or SMS. You can close this page.';
  statusPanel($('waitingStatus'));
  if (notice) $('waitingStatus').hidden = true;
}
function showStepInner() {
  $('stepNav').hidden = false;
  if (appState.stage === 'review') {
    current = 'review';
  }
  const atCDC = ['corrections', 'submitted'].includes(appState.cdc_profile?.state),
    need = atCDC ? 'review' : firstOpen();
  if (appState.cdc_profile?.state && current === 'review')
    $('correctionNotes').textContent =
      ($('correctionNotes').textContent ? $('correctionNotes').textContent + ' ' : '') +
      (appState.cdc_profile.state === 'submitted' ? appState.cdc_profile.detail : '');
  if (
    !current ||
    !shown(current) ||
    !allowed(current) ||
    (IDENTITY.includes(current) && done(current) && ORDER.indexOf(need) > ORDER.indexOf(current))
  )
    current = need;
  tellParent('step_changed', { step: current });
  wizardSteps().forEach((el) => el.classList.toggle('on', el.dataset.step === current));
  const vis = ORDER.filter(shown);
  $('steps').replaceChildren(
    ...vis.map((k) => {
      const li = node('li', TITLES[k]);
      const todo = todoItems().some((t) => t.step === k);
      li.className =
        k === current
          ? 'on'
          : todo && vis.indexOf(k) < vis.indexOf(current)
            ? 'todo'
            : (IDENTITY.includes(k) && done(k)) || vis.indexOf(k) < vis.indexOf(current)
              ? 'done'
              : '';
      if (k !== current && allowed(k) && !(IDENTITY.includes(k) && done(k))) {
        li.classList.add('go');
        li.tabIndex = 0;
        li.onclick = li.onkeydown = (e) => {
          if (e.type === 'keydown' && e.key !== 'Enter') return;
          const first = todoItems().find((t) => t.step === k);
          if (first) {
            goTo(first);
            return;
          }
          current = k;
          if (k === 'profile') profileIndex = 0;
          showStep();
        };
      }
      return li;
    }),
  ); // reachable steps can be opened (2026-10-28)
  // Profile sections: one at a time.
  const panels = [...$('profileForms').children];
  profileIndex = Math.min(profileIndex, Math.max(0, panels.length - 1));
  panels.forEach((p, i) => {
    p.hidden = i !== profileIndex;
    if (p.tagName === 'DETAILS') p.open = true;
  });
  const i = vis.indexOf(current);
  $('stepBack').disabled = i <= 0 && !(current === 'profile' && profileIndex > 0);
  $('stepBack').hidden = $('stepBack').disabled || current === 'account';
  $('stepNext').hidden = IDENTITY.includes(current) && !done(current);
  $('stepNext').textContent = current === 'profile' ? 'Save and continue' : 'Next';
  const loading = current === 'profile' && !canon() && !formModel.form_ready; // B1: never a wait before the form (the read is a submit prerequisite)
  $('loading').hidden = !loading;
  $('profileForms').hidden = loading;
  if (current === 'profile' && loading) $('stepNext').disabled = true;
  // The form's first read takes about half a minute: the waiting screen, not a small spinner (2026-11-12).
  if (loading) {
    pageWait = 'form';
    showWait('form');
  } else if (pageWait === 'form') {
    pageWait = '';
    if (!busy) hideWait();
  }
  if (current === 'profile' && !loading)
    $('profileTitle').textContent = panels[profileIndex]?.dataset.title || 'Your details';
  $('stepNext').disabled = i >= vis.length - 1 || (current === 'profile' && !canon() && !formModel.form_ready);
  const todoList = todoItems();
  $('todo').replaceChildren();
  $('todo').hidden = !todoList.length;
  if (todoList.length) {
    $('todo').append(node('b', 'Finish these before you send your application:'));
    for (const it of todoList) {
      const b = node('button', it.text);
      b.type = 'button';
      b.onclick = () => goTo(it);
      $('todo').append(b);
    }
  }
  if (current !== 'review') reviewFresh = false;
  else if (!reviewFresh) {
    reviewFresh = true;
    refreshModelSoon();
  } // Review always shows the saved state
  const sending = submitState();
  if (current === 'review' && !$('applicationSummary').hidden) reviewSummary();
  if (current === 'review' && sending && !reviewPoll) {
    reviewPoll = setTimeout(() => {
      reviewPoll = 0;
      whenFree(refresh);
    }, 5000);
  }
  // One read fills the whole form (2026-10-28). It no longer holds the page's busy
  // lock while CDC is read (2026-10-30: about 17 s of "Waiting for CDC…", a Next
  // pressed then was dropped); the loading panel shows and the page polls.
  if (current === 'profile' && !canon() && !formModel.form_ready) {
    if (!loadedNadra) {
      loadedNadra = true;
      call('prefill').catch((e) => {
        $('message').textContent = e.message;
      });
    }
    if (!formPoll)
      formPoll = setTimeout(() => {
        formPoll = 0;
        whenFree(refresh);
      }, 2000);
  }
  if (current === 'broker' && !$('riskQuestions').children.length && !loadedRisk) {
    loadedRisk = true;
    whenFree(async () => {
      await call('schema', { page: '62', step: '1' });
      await refresh();
    });
  }
}
let reviewFresh = false,
  reviewPoll = 0,
  loadedDeclaration = false,
  loadedRisk = false,
  loadedNadra = false;
// What is still missing comes from the API's model; after a save it is read
// again, so Review and the step bar never list a line already answered
// (2026-10-29: both still listed the mailing city and the fund provider).
// The model after a save: the list of documents is drawn again (partner report #7,
// 2026-11-30: required_documents changed in memory and the page kept the old list).
async function refreshModel() {
  const m = await call('forms');
  for (const k of ['incomplete', 'required_documents', 'forms', 'document_slots', 'document_answers', 'documents'])
    formModel[k] = m[k];
  renderDocs();
}
// In the background, outside the busy lock: the page moves on at once and the
// to-do list and step bar catch up (2026-10-30: awaited, it added a wait to every
// page and a click on Next during it was ignored).
function refreshModelSoon() {
  refreshModel()
    .then(() => {
      if (!busy) showStep();
    })
    .catch(() => {});
}
$('stepNext').onclick = () => {
  const panels = [...$('profileForms').children];
  if (current === 'profile' && panels[profileIndex]) {
    run(async () => {
      await panels[profileIndex].save();
      refreshModelSoon();
      if (profileIndex < panels.length - 1) {
        profileIndex++;
        showStep();
      } else {
        const vis = ORDER.filter(shown),
          i = vis.indexOf('profile');
        if (i < vis.length - 1) {
          current = vis[i + 1];
          showStep();
        }
      }
      toTop();
    });
    return;
  }
  const vis = ORDER.filter(shown),
    i = vis.indexOf(current);
  if (i < vis.length - 1 && allowed(vis[i + 1])) {
    current = vis[i + 1];
    showStep();
  }
};
$('stepBack').onclick = () => {
  if (current === 'profile' && profileIndex > 0) {
    profileIndex--;
    showStep();
    return;
  }
  const vis = ORDER.filter(shown),
    i = vis.indexOf(current);
  if (i > 0) {
    current = vis[i - 1];
    if (current === 'profile') profileIndex = Math.max(0, $('profileForms').children.length - 1);
    showStep();
  }
};
// The CNIC as printed, 12345-1234567-1, as it is typed (owner, 2026-12-06). The server reads
// the digits only (cgp.Digits). Only the person's own CNIC: a family member's goes to CDC as typed.
function cnicShape(v) {
  const d = v.replace(/\D/g, '').slice(0, 13);
  return d.length > 12
    ? d.slice(0, 5) + '-' + d.slice(5, 12) + '-' + d.slice(12)
    : d.length > 5
      ? d.slice(0, 5) + '-' + d.slice(5)
      : d;
}
$('cnic').addEventListener('input', () => {
  const v = cnicShape($('cnic').value);
  if (v !== $('cnic').value) $('cnic').value = v;
});
// DD/MM/YYYY as printed on the CNIC (owner, 2026-10-28: the browser's date picker showed month/day/year).
$('issueDate').oninput = () => {
  const d = $('issueDate').value.replace(/\D/g, '').slice(0, 8);
  $('issueDate').value =
    d.length > 4
      ? d.slice(0, 2) + '/' + d.slice(2, 4) + '/' + d.slice(4)
      : d.length > 2
        ? d.slice(0, 2) + '/' + d.slice(2)
        : d;
};
// IBAN: upper case, no spaces, as CDC takes it (the API enforces the same).
$('iban').oninput = () => {
  $('iban').value = $('iban').value.toUpperCase().replace(/\s+/g, '');
};
// Who the SIM belongs to decides what CDC asks on 50.3 (#498, read live on 9899,
// 2026-12-03, ERRATA L27): a family member's name and CNIC; for a business the company's
// name only (required, no declaration; its letter is a document, page 75); for the
// person nothing more.
function ownerFields() {
  const owner = $('belongsTo').value,
    business = owner === 'Business';
  $('familyFields').hidden = !owner || owner === 'Self';
  $('relativeNameLabel').textContent = business ? 'Company name' : 'Family member name';
  $('relativeCNICLabel').hidden = $('relativeCNIC').hidden = business;
  if (business) $('relativeCNIC').value = '';
}
$('belongsTo').onchange = ownerFields;
// Coming back (owner, 2026-11-12): a browser that verified this application before
// is let straight in by the server (a remembered device), whether from the
// partner's new link, the same tab after the idle limit, or the page opened again
// for the status. On a shared device the person can end that here.
$('forgetDevice').onclick = (e) => {
  e.preventDefault();
  if (!confirm('Sign out on this device? Next time you will be asked for your CNIC and a code again.')) return;
  run(async () => {
    await call('forget_device');
    for (const id of ['entry', 'verification', 'work']) $(id).hidden = true;
    $('message').textContent = 'Signed out on this device. To continue, open KYC again from your app.';
  });
};
(async () => {
  const token = location.hash.slice(1);
  // The token leaves the address at once; an embedded page keeps its ?embed and ?parent, so
  // a reload in the frame is still allowed there (and resumes on the remembered device).
  history.replaceState(null, '', location.pathname + (EMBED ? location.search : ''));
  if (token)
    await run(async () => {
      const transfer = await call('exchange', { token });
      applyEntry(transfer.entry);
      $('entry').hidden = transfer.verified;
      $('verification').hidden = true;
      $('work').hidden = !transfer.verified;
      if (transfer.verified) await refresh();
    });
  else
    await run(async () => {
      await refresh();
      $('entry').hidden = true;
      $('work').hidden = false;
    });
  tellParent('ready');
})();
