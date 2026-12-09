/* KYC local demo — proxies through demo server; logs every request + poll. */
(() => {
  const PROFILES = {
    p1: { cnic: "4210100000011", password: "TestPass@CDC12", label: "Profile 1 draft" },
    p2: { cnic: "4210100000029", password: "TestPass@CDC34", label: "Profile 2 submitted" },
  };

  // Two dev brokers (tenants) share the same people: KYC_DEV and KYC_DEV2.
  const keyId = () => el("broker").value || "KYC_DEV";
  const KEY_SECRET = "dev-secret";
  // Registration routes: their "password" is the NEW CDC password, so it is always
  // sent, even with "send steps without the password" ticked.
  const SIGNUP_PATHS = new Set(["/warm", "/identity", "/password", "/otp", "/otp/resend"]);
  const POLL_MS = 500;
  // Worker lanes cap a job at 4–6 minutes (cold CDC login + the page's own work),
  // so the UI waits a little longer than that for the job's own verdict.
  const STEP_TIMEOUT_MS = 330_000;
  const IDENTITY_TIMEOUT_MS = STEP_TIMEOUT_MS;
  const PENDING_WARN_MS = 10_000;
  const DEFAULT_TIMEOUT_MS = STEP_TIMEOUT_MS;

  const DOC_KINDS = [
    "cnic_front",
    "cnic_back",
    "signature",
    "mailing_address_proof",
    "permanent_address_proof",
    "zakat_declaration",
    "zakat_cz50",
    "business_pmd_letter",
    "profession_income_proof",
    "retirement_proof",
    "fatca_w9",
    "other1",
    "other2",
    "other3",
    "other4",
    "other5",
  ];

  const P52_TO_FORM = {
    P52_SALUTATION: "pSalutation",
    P52_FULL_NAME: "pFullName",
    P52_FATHER_HUSBAND_RELATIONSHIP: "pFhRel",
    P52_FATHER_HUSBAND_NAME: "pFhName",
    P52_UIN_DOC_TYPE: "pDocType",
    P52_COUNTRY_OF_BIRTH: "pCob",
    P52_DATE_OF_BIRTH: "pDob",
    P52_GENDER: "pGender",
    P52_MARITAL_STATUS: "pMarital",
    P52_PLACE_OF_BIRTH: "pPob",
    P52_PERMANENT_ADDRESS: "pAddr",
    P52_PERMANENT_CITY: "pCity",
    P52_PERMANENT_COUNTRY: "pCountry",
  };

  const sessionId =
    "demo-" +
    new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19) +
    "-" +
    Math.random().toString(36).slice(2, 8);

  const el = (id) => document.getElementById(id);
  el("sessionId").textContent = sessionId;

  let appId = null;
  let lastLinks = {};
  const logLines = [];

  function redact(obj) {
    if (obj == null || typeof obj !== "object") return obj;
    if (Array.isArray(obj)) return obj.map(redact);
    const out = {};
    for (const [k, v] of Object.entries(obj)) {
      if (/password|secret|otp|file_base64/i.test(k) && typeof v === "string" && v.length) {
        out[k] = k.toLowerCase().includes("base64")
          ? `***REDACTED ${v.length} chars***`
          : "***REDACTED***";
      } else if (v && typeof v === "object") {
        out[k] = redact(v);
      } else {
        out[k] = v;
      }
    }
    return out;
  }

  function resultSummary(result) {
    if (result == null) return null;
    if (typeof result === "string") return result.slice(0, 200);
    try {
      const s = JSON.stringify(result);
      return s.length > 400 ? s.slice(0, 400) + "…" : s;
    } catch {
      return String(result);
    }
  }

  async function persist(entry) {
    try {
      await fetch("/demo-log", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Demo-Session": sessionId,
        },
        body: JSON.stringify(entry),
      });
    } catch (_) {
      /* disk log best-effort */
    }
  }

  function appendLog(entry, cls) {
    logLines.push(entry);
    const panel = el("logPanel");
    const line = document.createElement("div");
    if (cls) line.className = cls;
    line.textContent = JSON.stringify(entry);
    panel.appendChild(line);
    panel.scrollTop = panel.scrollHeight;
    void persist(entry);
  }

  function log(level, msg, extra) {
    const entry = {
      ts: new Date().toISOString(),
      level,
      msg,
      ...(extra || {}),
    };
    const cls =
      level === "error" ? "log-err" : level === "warn" ? "log-warn" : level === "ok" ? "log-ok" : "";
    appendLog(entry, cls);
  }

  function setStatus(status, meta) {
    const pill = el("statusPill");
    pill.textContent = status || "—";
    pill.className = "status-pill" + (status ? " st-" + status : "");
    el("statusMeta").textContent = meta || "";
    setPipeline(status);
  }

  function setPipeline(status) {
    const rank = { PENDING: 1, RETRY: 1, CLAIMED: 2, COMPLETED: 3 };
    const r = rank[status] || 0;
    [
      ["PENDING", 1],
      ["CLAIMED", 2],
      ["COMPLETED", 3],
    ].forEach(([name, need]) => {
      const node = el("pipe" + name);
      if (!node) return;
      node.className = r >= need ? "on on-" + name : "";
    });
  }

  function setIdentityUnlocked(ready, detail) {
    const box = el("identityActions");
    if (box) box.disabled = !ready;
    const gate = el("identityGate");
    if (!gate) return;
    if (ready) {
      gate.className = "ready";
      gate.textContent =
        detail ||
        "Warm session COMPLETED — you can enter your email, then mobile, then IBAN.";
    } else {
      gate.className = "";
      gate.textContent =
        detail ||
        "Open the warm session first. Watch PENDING → CLAIMED → COMPLETED, then email unlocks.";
    }
  }

  function showResult(obj) {
    el("resultBox").textContent =
      typeof obj === "string" ? obj : JSON.stringify(obj, null, 2);
  }

  /** Visible success/fail for the user; also logged. */
  function setOutcome(id, ok, text, extra) {
    const node = el(id);
    if (!node) return;
    const msg = text || (ok ? "succeeded" : "failed");
    node.textContent = (ok ? "succeeded" : "failed") + " — " + msg;
    node.className = "outcome " + (ok ? "ok" : "fail");
    log(ok ? "ok" : "error", "ui outcome", {
      outcome_id: id,
      succeeded: ok,
      text: msg,
      ...(extra || {}),
    });
  }

  // In progress: neither succeeded nor failed yet (the job is queued or running).
  function setWorking(id, text) {
    const node = el(id);
    if (!node) return;
    node.textContent = "working — " + text;
    node.className = "outcome idle";
    log("info", "ui working", { outcome_id: id, text });
  }

  function outcomeFromJob(id, job) {
    if (!job) {
      setOutcome(id, false, "no job result");
      return;
    }
    if (job.succeeded) {
      const detail =
        (job.result && (job.result.detail || job.result.message)) ||
        resultSummary(job.result) ||
        "ok";
      setOutcome(id, true, String(detail), { job_id: job.job_id || job.id, status: job.status });
    } else {
      setOutcome(id, false, job.error || job.status || "failed", {
        job_id: job.job_id || job.id,
        status: job.status,
      });
    }
    if (job.result) showResult(job.result);
    else if (job.error) showResult({ error: job.error, status: job.status });
  }

  function activeCreds() {
    const mode = el("mode").value;
    if (mode === "new") {
      return {
        cnic: el("newCnic").value.trim(),
        password: el("newPassword").value,
      };
    }
    return PROFILES[mode];
  }

  function syncProfileUI() {
    const mode = el("mode").value;
    const existing = mode !== "new";
    el("existingFields").classList.toggle("hidden", !existing);
    el("newFields").classList.toggle("hidden", existing);
    el("signupSection").classList.toggle("hidden", existing);
    if (existing) {
      const p = PROFILES[mode];
      el("cnic").value = p.cnic;
      el("password").value = p.password;
    }
    appId = null;
    setIdentityUnlocked(false);
    setPipeline("");
    setStatus("", "");
  }

  // Family-only relative identity (matches mobile_owners.FAMILY_BELONGS_TO / KYC_REFERENCE).
  // Business is mobile+OTP only; letterhead is uploaded later as business_pmd_letter.
  const FAMILY_BELONGS_TO = new Set([
    "Father",
    "Husband",
    "Mother",
    "Son",
    "Daughter",
  ]);

  function syncBelongsTo() {
    const v = el("belongsTo").value;
    const family = FAMILY_BELONGS_TO.has(v);
    el("relativeFields").classList.toggle("hidden", !family);
    el("businessMobileHint").classList.toggle("hidden", v !== "Business");
  }

  function syncNominee() {
    el("nomineeFields").classList.toggle("hidden", el("nomOptOut").checked);
  }

  function syncZakatDate() {
    const s = el("zakStatus").value;
    el("zakDateWrap").classList.toggle("hidden", s === "5");
  }

  function syncSddReasons() {
    el("sddPepReasonWrap").classList.toggle("hidden", !el("sddPep").checked);
    el("sddRefusedReasonWrap").classList.toggle("hidden", !el("sddRefused").checked);
    el("sddOffshoreReasonWrap").classList.toggle("hidden", !el("sddOffshore").checked);
    el("sddPreciousReasonWrap").classList.toggle("hidden", !el("sddPrecious").checked);
    el("sddDualWrap").classList.toggle("hidden", !el("sddDual").checked);
  }

  function mobileExtra() {
    const belongs_to = el("belongsTo").value;
    const body = { belongs_to };
    // Relative CNIC / name / family declaration are FAMILY only — not Business.
    if (FAMILY_BELONGS_TO.has(belongs_to)) {
      body.relative_cnic = el("relativeCnic").value.trim();
      body.relative_name = el("relativeName").value.trim();
      body.declaration_accepted = el("mobileDecl").checked;
    }
    return body;
  }

  function toDateInput(v) {
    if (!v) return "";
    const s = String(v).trim();
    const m = s.match(/^(\d{2})\/(\d{2})\/(\d{4})$/);
    if (m) return `${m[3]}-${m[2]}-${m[1]}`;
    if (/^\d{4}-\d{2}-\d{2}/.test(s)) return s.slice(0, 10);
    return s;
  }

  function applyNadraToPersonal(result) {
    const nadra = (result && result.nadra) || result || {};
    const personal = nadra.personal || {};
    if (nadra.full_name && !el("pFullName").value) el("pFullName").value = nadra.full_name;
    if (nadra.father_husband_name && !el("pFhName").value)
      el("pFhName").value = nadra.father_husband_name;
    if (nadra.permanent_address && !el("pAddr").value)
      el("pAddr").value = nadra.permanent_address;
    if (nadra.birthplace && !el("pPob").value) el("pPob").value = nadra.birthplace;
    if (nadra.current_address && !el("pAddr").value) el("pAddr").value = nadra.current_address;

    for (const [apex, formId] of Object.entries(P52_TO_FORM)) {
      const val = personal[apex];
      if (val == null || val === "") continue;
      const node = el(formId);
      if (!node) continue;
      if (formId === "pDob") node.value = toDateInput(val);
      else node.value = val;
    }
    if (nadra.full_name) el("declName").value = nadra.full_name;
    else if (el("pFullName").value) el("declName").value = el("pFullName").value;
    if (el("cnic").value && !el("faTin").value) el("faTin").value = el("cnic").value;
    if (el("newCnic").value && !el("faTin").value) el("faTin").value = el("newCnic").value;
  }

  function fillIdentityState(result) {
    if (!result) return;
    el("stEmail").textContent = result.email_value || "—";
    el("stMobile").textContent = result.mobile_value || "—";
    el("stIban").textContent = result.iban_value || "—";
    el("stEmailV").textContent = result.email || "—";
    el("stMobileV").textContent = result.mobile || "—";
    el("stIbanV").textContent = result.iban || "—";
    el("stNext").textContent = result.next_step != null ? String(result.next_step) : "—";
    if (result.email_value && !el("otpEmail").value) el("otpEmail").value = result.email_value;
    if (result.mobile_value && !el("mobileNumber").value) el("mobileNumber").value = result.mobile_value;
    if (result.iban_value && !el("iban").value) el("iban").value = result.iban_value;
  }

  async function api(method, path, body) {
    const t0 = performance.now();
    const url = path;
    const headers = {
      "PYPSX-ORG-API-KEY-ID": keyId(),
      "PYPSX-ORG-API-SECRET-KEY": KEY_SECRET,
    };
    let bodyText;
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      bodyText = JSON.stringify(body);
    }
    let parsedBody = null;
    try {
      parsedBody = bodyText ? JSON.parse(bodyText) : null;
    } catch (_) {}

    log("info", "request", {
      method,
      url,
      body: redact(parsedBody),
    });

    let res;
    try {
      res = await fetch(url, { method, headers, body: bodyText });
    } catch (e) {
      const elapsed_ms = Math.round(performance.now() - t0);
      log("error", "network failure — is demo server / KYC API up?", {
        method,
        url,
        error: String(e),
        elapsed_ms,
      });
      throw e;
    }

    const text = await res.text();
    let json = null;
    try {
      json = text ? JSON.parse(text) : null;
    } catch (_) {
      json = { raw: text.slice(0, 500) };
    }
    const elapsed_ms = Math.round(performance.now() - t0);
    log(res.ok ? "info" : "error", "response", {
      method,
      url,
      status: res.status,
      elapsed_ms,
      body: redact(json),
    });
    if (!res.ok) {
      const detail = (json && (json.detail || json.code)) || text.slice(0, 200);
      const err = new Error(`${res.status} ${detail}`);
      err.status = res.status;
      err.body = json;
      throw err;
    }
    return json;
  }

  async function ensureApp() {
    if (appId) return appId;
    const { cnic } = activeCreds();
    if (!cnic) throw new Error("CNIC required");
    const acct =
      el("mode").value === "new"
        ? el("accountType").value
        : el("accountType")
          ? el("accountType").value
          : "ASN";
    const app = await api("POST", "/v1/kyc/applications", {
      cnic,
      account_type: acct || "ASN",
    });
    appId = app.id;
    log("ok", "application created", { application_id: appId, cnic });
    return appId;
  }

  async function pollJob(applicationId, jobId, opts = {}) {
    const timeoutMs = opts.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    const warnPendingMs = opts.warnPendingMs ?? PENDING_WARN_MS;
    const t0 = performance.now();
    let warned = false;

    for (;;) {
      const job = await api(
        "GET",
        `/v1/kyc/applications/${applicationId}/jobs/${jobId}`
      );
      const elapsed_ms = Math.round(performance.now() - t0);
      const snap = {
        job_id: jobId,
        status: job.status,
        attempts: job.attempts,
        done: job.done,
        succeeded: job.succeeded,
        error: job.error || "",
        result_summary: resultSummary(job.result),
        elapsed_ms,
      };
      log("info", "poll", snap);
      if (opts.onPoll) opts.onPoll(job);
      setStatus(
        job.status,
        `attempts=${job.attempts ?? 0} elapsed=${elapsed_ms}ms` +
          (job.error ? ` err=${job.error}` : "")
      );
      if (job.result) showResult(job.result);
      else if (job.error) showResult({ error: job.error, status: job.status });

      if (opts.pendingRestartMs && job.status === "PENDING" && elapsed_ms >= opts.pendingRestartMs) {
        const msg = `timed out waiting for ${job.step || "job"} (PENDING)`;
        log("error", msg, snap);
        throw new Error(msg);
      }

      if (!warned && job.status === "PENDING" && elapsed_ms >= warnPendingMs) {
        warned = true;
        log(
          "warn",
          "still PENDING after ~10s — waiting for this applicant's previous step to finish (one CDC session, one step at a time). Not re-sending.",
          { job_id: jobId, elapsed_ms }
        );
      }

      if (job.done) {
        if (job.succeeded) log("ok", "job completed", snap);
        else log("error", "job failed / superseded", snap);
        return job;
      }
      if (elapsed_ms >= timeoutMs) {
        const msg = `timed out waiting for ${job.step || "job"} (${job.status})`;
        log("error", msg, snap);
        throw new Error(msg);
      }
      await new Promise((r) => setTimeout(r, POLL_MS));
    }
  }

  // Draft mode (default): a section is SAVED on our side and nothing goes to CDC
  // until "Submit application" sends the whole thing in one job. "Live mode"
  // (checkbox) keeps the old behaviour: each section is sent to CDC at once.
  const liveMode = () => el("liveMode").checked;

  async function saveSection(section, body, outcomeId) {
    await ensureApp();
    if (liveMode()) {
      const { password } = activeCreds();
      const job = await runStep(`/steps/${section}`, { password, ...body }, { timeoutMs: IDENTITY_TIMEOUT_MS });
      outcomeFromJob(outcomeId, job);
      return;
    }
    await api("PUT", `/v1/kyc/applications/${appId}/draft/${section}`, body);
    setOutcome(outcomeId, true, "saved to draft — sent to CDC when you press Submit application");
    void refreshDraft();
  }

  async function refreshDraft() {
    if (!appId) return;
    try {
      const d = await api("GET", `/v1/kyc/applications/${appId}/draft`);
      const secs = Object.keys(d.sections || {}).sort();
      const docs = (d.documents || []).map((x) => `${x.kind} (${Math.round(x.size / 1024)} KB)`);
      el("draftSummary").textContent =
        `sections saved: ${secs.join(", ") || "none"} · documents saved: ${docs.join(", ") || "none"}`;
    } catch (_) {}
  }

  async function runStep(stepPath, body, pollOpts) {
    await ensureApp();
    if (el("useVault").checked && body && "password" in body && !SIGNUP_PATHS.has(stepPath)) {
      body = { ...body };
      delete body.password;
      log("info", "password not sent — the worker injects the saved one", { step: stepPath });
    }
    const enq = await api("POST", `/v1/kyc/applications/${appId}${stepPath}`, body);
    log("info", "enqueued", { job_id: enq.job_id, step: enq.step, status: enq.status });
    setStatus(enq.status || "PENDING", `job ${enq.job_id}`);
    return pollJob(appId, enq.job_id, pollOpts);
  }

  // Email / mobile / IBAN: ONE job per click, never re-enqueued automatically.
  //
  // This used to re-enqueue the step every 15s while it sat PENDING (up to 8 times)
  // and call /nudge. A PENDING job is not lost — it is waiting its turn behind the
  // applicant's previous step (one CDC session, one step at a time) — so every
  // re-enqueue of a SEND became another OTP request to CDC once the queue moved:
  // CDC then rate-limits the address/number ("Maximum Email OTP limit reached",
  // ~30 min lockout) and the codes arrive late or not at all. A re-sent VERIFY
  // after CDC already accepted the first reads as "wrong OTP". The worker now has
  // hard per-page timeouts, so waiting for the job's own verdict is always bounded.
  async function runVerifyStep(stepPath, body, outcomeId) {
    log("info", "verify attempt", { body: redact(body) });
    setWorking(outcomeId, "sent to CDC, waiting for its answer…");
    return runStep(stepPath, body, {
      timeoutMs: STEP_TIMEOUT_MS,
      warnPendingMs: PENDING_WARN_MS,
    });
  }

  async function checkHealth() {
    const t0 = performance.now();
    try {
      const res = await fetch("/readyz");
      const text = await res.text();
      const elapsed_ms = Math.round(performance.now() - t0);
      if (!res.ok) {
        log("error", "KYC API not ready", { status: res.status, body: text, elapsed_ms });
        setOutcome("outHealth", false, `API not ready (${res.status})`);
        showResult({ error: "API down or not ready", status: res.status, body: text });
        return false;
      }
      log("ok", "KYC API ready (worker is in this demo process unless you passed -api)", { elapsed_ms, body: text.slice(0, 200) });
      setOutcome("outHealth", true, "API + worker ready");
      return true;
    } catch (e) {
      log("error", "cannot reach KYC API — restart: cd demo-kyc && go run .", {
        error: String(e),
        elapsed_ms: Math.round(performance.now() - t0),
      });
      setOutcome("outHealth", false, "KYC API unreachable — restart go run . in demo-kyc");
      showResult({
        error: "KYC API unreachable",
        hint: "cd demo-kyc && go run .",
      });
      return false;
    }
  }

  async function withApiGuard(fn, outcomeId) {
    const ok = await checkHealth();
    if (!ok) {
      if (outcomeId) setOutcome(outcomeId, false, "API not ready");
      return;
    }
    try {
      await fn();
    } catch (e) {
      log("error", String(e.message || e), { error: String(e) });
      showResult({ error: String(e.message || e) });
      if (outcomeId) setOutcome(outcomeId, false, String(e.message || e));
    }
  }

  function fileToBase64(file) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const dataUrl = String(reader.result || "");
        const i = dataUrl.indexOf(",");
        resolve(i >= 0 ? dataUrl.slice(i + 1) : dataUrl);
      };
      reader.onerror = () => reject(reader.error || new Error("read failed"));
      reader.readAsDataURL(file);
    });
  }

  function renderDocs(result) {
    const list = el("docsList");
    list.innerHTML = "";
    const docs = (result && result.documents) || [];

    const byKind = {};
    for (const d of docs) {
      if (d.kind) byKind[d.kind] = d;
    }

    const kinds = DOC_KINDS.slice();
    for (const d of docs) {
      if (d.kind && !kinds.includes(d.kind)) kinds.push(d.kind);
    }

    for (const kind of kinds) {
      const d = byKind[kind] || { kind, label: kind, required: false, status: "(not in CDC list)" };
      const row = document.createElement("div");
      row.className = "doc-row";
      row.innerHTML = `
        <div><strong>${d.kind || kind}</strong> — ${d.label || kind}</div>
        <div class="meta">required=${!!d.required} · status=${d.status || "—"} · file=${d.file_name || "—"}</div>
        <div class="doc-actions">
          <button type="button" class="secondary" data-act="view">View</button>
          <button type="button" class="secondary" data-act="upload">Upload</button>
          <button type="button" class="danger" data-act="delete">Delete</button>
        </div>
        <input type="file" class="hidden" data-file />
        <div class="outcome idle" data-out>—</div>
      `;
      const fileInput = row.querySelector("[data-file]");
      const out = row.querySelector("[data-out]");
      const setLocal = (ok, text) => {
        out.textContent = (ok ? "succeeded" : "failed") + " — " + text;
        out.className = "outcome " + (ok ? "ok" : "fail");
        setOutcome("outDocsAction", ok, `${kind}: ${text}`);
      };

      row.querySelector('[data-act="view"]').onclick = () =>
        withApiGuard(async () => {
          const { password } = activeCreds();
          const job = await runStep(
            `/documents/${kind}/view`,
            { password },
            { timeoutMs: IDENTITY_TIMEOUT_MS }
          );
          if (job.succeeded) {
            const detail =
              (job.result && job.result.content_type) ||
              (job.result && job.result.file_base64
                ? `file_base64 ${String(job.result.file_base64).length} chars`
                : resultSummary(job.result));
            setLocal(true, String(detail));
            showResult({
              kind,
              content_type: job.result && job.result.content_type,
              file_base64_len:
                job.result && job.result.file_base64
                  ? String(job.result.file_base64).length
                  : 0,
            });
          } else {
            setLocal(false, job.error || "view failed");
          }
        }, "outDocsAction");

      row.querySelector('[data-act="upload"]').onclick = () => fileInput.click();
      fileInput.onchange = () =>
        withApiGuard(async () => {
          const file = fileInput.files && fileInput.files[0];
          if (!file) throw new Error("no file selected");
          const { password } = activeCreds();
          const file_base64 = await fileToBase64(file);
          if (!liveMode()) {
            await ensureApp();
            await api("PUT", `/v1/kyc/applications/${appId}/draft/documents/${kind}`, {
              file_base64,
              filename: file.name,
              content_type: file.type || "application/octet-stream",
            });
            setLocal(true, `saved ${file.name} to draft — uploaded to CDC on submit`);
            fileInput.value = "";
            void refreshDraft();
            return;
          }
          const job = await runStep(
            `/documents/${kind}/upload`,
            {
              password,
              kind,
              file_base64,
              filename: file.name,
              content_type: file.type || "application/octet-stream",
            },
            { timeoutMs: IDENTITY_TIMEOUT_MS }
          );
          if (job.succeeded) {
            setLocal(true, (job.result && job.result.detail) || "uploaded");
          } else {
            setLocal(false, job.error || "upload failed");
          }
          fileInput.value = "";
        }, "outDocsAction");

      row.querySelector('[data-act="delete"]').onclick = () =>
        withApiGuard(async () => {
          if (!liveMode()) {
            // Draft mode: forget the saved file; CDC is not touched.
            await ensureApp();
            try {
              await api("DELETE", `/v1/kyc/applications/${appId}/draft/documents/${kind}`);
              setLocal(true, "removed from draft (CDC not touched)");
            } catch (e) {
              setLocal(false, e.status === 404 ? "no saved file for this document" : String(e.message || e));
            }
            void refreshDraft();
            return;
          }
          const { password } = activeCreds();
          const job = await runStep(
            `/documents/${kind}/delete`,
            { password },
            { timeoutMs: IDENTITY_TIMEOUT_MS }
          );
          if (job.succeeded) {
            setLocal(true, (job.result && job.result.detail) || "deleted");
          } else {
            setLocal(false, job.error || "delete failed");
          }
        }, "outDocsAction");

      list.appendChild(row);
    }
  }

  // --- Saved CDC password (vault) ---
  const credPath = () => `/v1/kyc/applications/${appId}/credentials`;

  el("btnVaultSave").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      const { password } = activeCreds();
      if (!password) throw new Error("enter the CDC password in Profile first");
      await api("PUT", credPath(), { password });
      const app = await api("GET", `/v1/kyc/applications/${appId}`);
      setOutcome(
        "outVault",
        true,
        app.credential_linked_at
          ? "saved — and it matches the password already kept for this person, so this application is now linked"
          : "saved (encrypted, 30 min) for this application"
      );
      showResult(app);
    }, "outVault");

  el("btnVaultLink").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      const { password } = activeCreds();
      const res = await api("POST", `${credPath()}/link`, { password });
      setOutcome("outVault", true, `linked at ${res.credential_linked_at} — steps can now run on the saved password`);
      showResult(res);
    }, "outVault");

  el("btnVaultRetain").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      const res = await api("POST", `/v1/dev/kyc/applications/${appId}/retain-credential`);
      setOutcome("outVault", true, "kept for this person, as after an accepted declaration; this application is linked");
      showResult(res);
    }, "outVault");

  el("btnVaultShow").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      const app = await api("GET", `/v1/kyc/applications/${appId}`);
      setOutcome(
        "outVault",
        true,
        `${keyId()} · application ${app.id} · status ${app.status} · ` +
          (app.credential_linked_at ? `linked since ${app.credential_linked_at}` : "not linked to a saved password")
      );
      showResult(app);
    }, "outVault");

  el("btnVaultUnlink").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      await api("DELETE", credPath());
      setOutcome("outVault", true, "parked copy removed and this application unlinked (the person's saved password is kept)");
    }, "outVault");

  el("btnVaultErase").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      await api("DELETE", `${credPath()}?scope=retained`);
      setOutcome("outVault", true, "the person's saved password is erased (for every broker)");
    }, "outVault");

  // --- UI wiring ---
  el("mode").addEventListener("change", () => {
    appId = null;
    syncProfileUI();
  });
  el("broker").addEventListener("change", () => {
    appId = null; // each broker has its own application for the same CNIC
    setIdentityUnlocked(false);
    log("info", "broker switched", { key: keyId() });
    setOutcome("outVault", true, `now acting as ${keyId()}`);
  });
  el("belongsTo").addEventListener("change", syncBelongsTo);
  el("nomOptOut").addEventListener("change", syncNominee);
  el("zakStatus").addEventListener("change", syncZakatDate);
  ["sddPep", "sddRefused", "sddOffshore", "sddPrecious", "sddDual"].forEach((id) =>
    el(id).addEventListener("change", syncSddReasons)
  );
  syncProfileUI();
  setIdentityUnlocked(false);
  syncBelongsTo();
  syncNominee();
  syncZakatDate();
  syncSddReasons();

  el("btnHealth").onclick = () => checkHealth();
  el("btnClearLog").onclick = () => {
    el("logPanel").innerHTML = "";
  };

  el("btnWarm").onclick = () =>
    withApiGuard(async () => {
      setIdentityUnlocked(false, "Warm session starting — wait for PENDING → CLAIMED → COMPLETED.");
      const { password } = activeCreds();
      const job = await runStep(
        "/steps/identity",
        { password, sub_step: "read_state" },
        { timeoutMs: IDENTITY_TIMEOUT_MS, warnPendingMs: PENDING_WARN_MS }
      );
      fillIdentityState(job.result);
      outcomeFromJob("outReadState", job);
      if (job.succeeded) {
        setStatus("COMPLETED", "warm session ready — enter your email");
        setIdentityUnlocked(true);
        setOutcome(
          "outReadState",
          true,
          "Warm session COMPLETED. You can enter your email now."
        );
      } else {
        setIdentityUnlocked(false, "Warm session did not complete. Press Open warm session again.");
      }
    }, "outReadState");

  el("btnEmailSend").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const email = el("otpEmail").value.trim();
      if (!email) throw new Error("email required");
      const job = await runVerifyStep(
        "/steps/identity",
        { password, sub_step: "email_send", email },
        "outEmailSend"
      );
      outcomeFromJob("outEmailSend", job);
    }, "outEmailSend");

  el("btnEmailVerify").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const otp = el("otpCode").value.trim();
      if (!otp) throw new Error("otp required");
      const job = await runVerifyStep(
        "/steps/identity",
        { password, sub_step: "email_verify", otp },
        "outEmailVerify"
      );
      outcomeFromJob("outEmailVerify", job);
    }, "outEmailVerify");

  el("btnMobileSend").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const mobile = el("mobileNumber").value.trim();
      if (!mobile) throw new Error("mobile required");
      const job = await runVerifyStep(
        "/steps/identity",
        { password, sub_step: "sms_send", mobile, ...mobileExtra() },
        "outMobileSend"
      );
      outcomeFromJob("outMobileSend", job);
    }, "outMobileSend");

  el("btnMobileVerify").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const otp = el("mobileOtp").value.trim();
      if (!otp) throw new Error("otp required");
      const job = await runVerifyStep(
        "/steps/identity",
        {
          password,
          sub_step: "sms_verify",
          otp,
          mobile: el("mobileNumber").value.trim(),
          ...mobileExtra(),
        },
        "outMobileVerify"
      );
      outcomeFromJob("outMobileVerify", job);
    }, "outMobileVerify");

  el("btnIbanVerify").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const iban = el("iban").value.trim();
      if (!iban) throw new Error("iban required");
      const job = await runVerifyStep(
        "/steps/identity",
        { password, sub_step: "iban_verify", iban },
        "outIbanVerify"
      );
      outcomeFromJob("outIbanVerify", job);
    }, "outIbanVerify");

  el("btnRelease").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep(
        "/steps/identity",
        { password, sub_step: "release" },
        { timeoutMs: 30_000 }
      );
      outcomeFromJob("outRelease", job);
    }, "outRelease");

  el("btnResume").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep("/resume", { password }, { timeoutMs: IDENTITY_TIMEOUT_MS });
      outcomeFromJob("outResume", job);
      if (job.succeeded && job.result) {
        lastLinks = job.result.links || {};
        if (lastLinks["90"]) el("reviewUrl").value = lastLinks["90"];
        if (lastLinks["86"]) el("declUrl").value = lastLinks["86"];
      }
    }, "outResume");

  el("btnNadra").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep(
        "/schema",
        { password, sub_step: "nadra" },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outNadra", job);
      if (job.succeeded && job.result) applyNadraToPersonal(job.result);
    }, "outNadra");

  function loadDocs(outcomeId) {
    return withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep("/documents", { password }, { timeoutMs: IDENTITY_TIMEOUT_MS });
      outcomeFromJob(outcomeId, job);
      if (job.succeeded && job.result) renderDocs(job.result);
      else renderDocs({ documents: [] });
    }, outcomeId);
  }
  el("btnDocs").onclick = () => loadDocs("outDocsList");
  el("btnDocsRefresh").onclick = () => loadDocs("outDocsList");

  el("btnPersonal").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const personal = {
        salutation: el("pSalutation").value,
        full_name: el("pFullName").value.trim(),
        father_husband_relationship: el("pFhRel").value,
        father_husband_name: el("pFhName").value.trim(),
        cnic_doc_type: el("pDocType").value,
        country_of_birth: el("pCob").value.trim(),
        date_of_birth: el("pDob").value,
        gender: el("pGender").value,
        // CDC disables + clears marital status on Asaan accounts: never send it there.
        marital_status: isAsaan() ? "" : el("pMarital").value,
        place_of_birth: el("pPob").value.trim(),
      };
      const address = {
        permanent_address: el("pAddr").value.trim(),
        permanent_city: el("pCity").value,
        permanent_country: el("pCountry").value,
        mailing_differs: el("pMailDiff").checked,
        resident_status: "7", // RESIDENT PAKISTANI — CDC's only option
      };
      await saveSection("personal", { personal, address }, "outPersonal");
      if (personal.full_name) el("declName").value = personal.full_name;
    }, "outPersonal");

  el("btnProfession").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      // Guide uses snake_case; Go ProfessionAnswers has no json tags — send both.
      const employed = needsEmployer(el("prSource").value);
      const other = el("prIndustry").value === OTHER_INDUSTRY;
      // Only what CDC shows for this occupation: its Dynamic Action hides (and
      // does not save) the employer block for household/housewife/retired/student.
      const snake = {
        source_of_income: el("prSource").value,
        gross_annual_income: el("prIncome").value,
        profession_industry: employed ? el("prIndustry").value : "",
        industry_other: employed && other ? el("prIndustryOther").value.trim() : "",
        employer_or_business_name: employed ? el("prEmployer").value.trim() : "",
        job_title: employed ? el("prTitle").value.trim() : "",
        department: employed ? el("prDept").value.trim() : "",
        employer_address: employed ? el("prEmpAddr").value.trim() : "",
        employer_city: employed ? el("prEmpCity").value : "",
        employer_country: employed ? el("prEmpCountry").value : "",
        other_source: !employed ? el("prOtherSource").value.trim() : "",
        fund_provider: FUND_PROVIDER.has(snake_src()) ? el("prFundProvider").value : "",
      };
      const undertaking = FUND_PROVIDER.has(snake_src()) ? el("prUndertaking").checked : null;
      const answers = {
        ...snake,
        SourceOfIncome: snake.source_of_income,
        GrossAnnualIncome: snake.gross_annual_income,
        ProfessionIndustry: snake.profession_industry,
        IndustryOther: snake.industry_other,
        EmployerOrBusinessName: snake.employer_or_business_name,
        JobTitle: snake.job_title,
        Department: snake.department,
        EmployerAddress: snake.employer_address,
        EmployerCity: snake.employer_city,
        EmployerCountry: snake.employer_country,
        OtherSource: snake.other_source,
        FundProvider: snake.fund_provider,
        UndertakingAccepted: undertaking,
        AccountType: el("accountType").value,
      };
      await saveSection("profession", { answers }, "outProfession");
    }, "outProfession");

  el("btnNominee").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      let answers = null;
      if (!el("nomOptOut").checked) {
        const snake = {
          relation: el("nomRel").value.trim(),
          name: el("nomName").value.trim(),
          cnic_or_passport: el("nomCnic").value.trim(),
          doc_type: el("nomDoc").value,
          issue_date: el("nomIssue").value,
          lifetime: el("nomLife").checked,
          contact_no: el("nomContact").value.trim(),
        };
        answers = {
          ...snake,
          Relation: snake.relation,
          Name: snake.name,
          CNICOrPassport: snake.cnic_or_passport,
          DocType: snake.doc_type,
          IssueDate: snake.issue_date,
          Lifetime: snake.lifetime,
          ContactNo: snake.contact_no,
        };
      }
      await saveSection("nominee", { answers }, "outNominee");
    }, "outNominee");

  el("btnZakat").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const status = el("zakStatus").value;
      const answers = { status, Status: status };
      if (status === "6" || status === "7") {
        const d = el("zakDate").value;
        answers.declaration_date = d;
        answers.DeclarationDate = d;
      }
      await saveSection("zakat", { answers }, "outZakat");
    }, "outZakat");

  el("btnFatca").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const snake = {
        is_usa_person: el("faUsa").checked,
        born_in_usa: el("faBorn").checked,
        usa_mail_address: el("faMail").checked,
        tax_residence_country: el("faCountry").value.trim(),
        tin: el("faTin").value.trim(),
      };
      const answers = {
        ...snake,
        IsUSAPerson: snake.is_usa_person,
        BornInUSA: snake.born_in_usa,
        USAMailAddress: snake.usa_mail_address,
        TaxResidenceCountry: snake.tax_residence_country,
        TIN: snake.tin,
      };
      await saveSection("fatca", { answers }, "outFatca");
    }, "outFatca");

  el("btnSdd").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const snake = {
        is_pep: el("sddPep").checked,
        account_open_refused: el("sddRefused").checked,
        offshore_tax_links: el("sddOffshore").checked,
        deals_precious_items: el("sddPrecious").checked,
        is_dual_national: el("sddDual").checked,
      };
      if (snake.is_pep) snake.pep_reason = el("sddPepReason").value.trim();
      if (snake.account_open_refused)
        snake.account_open_refused_reason = el("sddRefusedReason").value.trim();
      if (snake.offshore_tax_links)
        snake.offshore_tax_reason = el("sddOffshoreReason").value.trim();
      if (snake.deals_precious_items)
        snake.precious_items_reason = el("sddPreciousReason").value.trim();
      if (snake.is_dual_national)
        snake.second_nationality = el("sddSecondNat").value.trim();

      const answers = {
        ...snake,
        IsPEP: snake.is_pep,
        PEPReason: snake.pep_reason || "",
        AccountOpenRefused: snake.account_open_refused,
        AccountOpenRefusedReason: snake.account_open_refused_reason || "",
        OffshoreTaxLinks: snake.offshore_tax_links,
        OffshoreTaxReason: snake.offshore_tax_reason || "",
        DealsPreciousItems: snake.deals_precious_items,
        PreciousItemsReason: snake.precious_items_reason || "",
        IsDualNational: snake.is_dual_national,
        SecondNationality: snake.second_nationality || "",
      };
      await saveSection("sdd", { answers }, "outSdd");
    }, "outSdd");

  el("btnSubmitApp").onclick = () =>
    withApiGuard(async () => {
      await ensureApp();
      const body = {
        declaration_accepted: el("declAccept").checked,
        applicant_name: el("declName").value.trim(),
        consent_share_profile: el("subConsent").checked,
        terms_accepted: el("subConsent").checked,
      };
      if (!el("useVault").checked) body.password = activeCreds().password;
      let enq;
      try {
        enq = await api("POST", `/v1/kyc/applications/${appId}/submit`, body);
      } catch (e) {
        const probs = (e.body && e.body.problems) || [];
        if (probs.length) {
          setOutcome("outSubmitApp", false,
            "not complete — " + probs.map((p) => `${p.section}${p.field ? "." + p.field : ""}: ${p.message}`).join(" | "));
          return;
        }
        throw e;
      }
      setWorking("outSubmitApp", "submitting to CDC — one job drives every page…");
      const job = await pollJob(appId, enq.job_id, {
        timeoutMs: 25 * 60 * 1000,
        onPoll: (j) => {
          const r = j.result || {};
          if (r.phase && !j.done) {
            setWorking("outSubmitApp", `now on: ${r.phase} · done: ${(r.completed || []).join(", ") || "—"}`);
          }
        },
      });
      const r = job.result || {};
      if (job.succeeded) {
        setOutcome("outSubmitApp", true,
          `${r.detail || "submitted"} · CDC reference ${r.reference_id || "—"} · status ${r.cgp_status || "—"} · ${r.took_seconds || "?"}s`);
      } else if (r.action_required) {
        setOutcome("outSubmitApp", false,
          `action required in ${r.section}: ` + (r.problems || []).map((p) => p.message).join(" | "));
      } else {
        outcomeFromJob("outSubmitApp", job);
      }
    }, "outSubmitApp");

  el("liveMode").addEventListener("change", () =>
    log("info", liveMode() ? "live mode: each section goes to CDC at once" : "draft mode: sections are saved; Submit sends them", {}));

  el("btnReview").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const dialog_url = el("reviewUrl").value.trim() || lastLinks["90"] || "";
      if (!dialog_url) throw new Error("dialog_url required — run Resume first");
      const job = await runStep(
        "/steps/review",
        { password, sub_step: "close", dialog_url },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outReview", job);
    }, "outReview");

  el("btnDeclaration").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const dialog_url = el("declUrl").value.trim() || lastLinks["86"] || "";
      if (!dialog_url) throw new Error("dialog_url required — run Resume first");
      const applicant_name = el("declName").value.trim();
      if (!applicant_name) throw new Error("applicant_name required");
      const documents_confirmed = el("declDocs").checked;
      const declaration_accepted = el("declAccept").checked;
      if (!documents_confirmed || !declaration_accepted) {
        throw new Error("both checkboxes required");
      }
      const job = await runStep(
        "/steps/declaration",
        {
          password,
          dialog_url,
          applicant_name,
          documents_confirmed,
          declaration_accepted,
        },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outDeclaration", job);
    }, "outDeclaration");

  // --- new CDC ID (signup routes) ---
  el("btnSignupWarm").onclick = () =>
    withApiGuard(async () => {
      appId = null;
      await ensureApp();
      const body = {
        cnic: el("newCnic").value.trim(),
        mobile: el("newMobile").value.trim(),
        email: el("newEmail").value.trim(),
      };
      const job = await runStep("/warm", body, { timeoutMs: IDENTITY_TIMEOUT_MS });
      outcomeFromJob("outSignup", job);
    }, "outSignup");

  el("btnSignupIdentity").onclick = () =>
    withApiGuard(async () => {
      const body = {
        cnic: el("newCnic").value.trim(),
        mobile: el("newMobile").value.trim(),
        email: el("newEmail").value.trim(),
      };
      const job = await runStep("/identity", body, { timeoutMs: IDENTITY_TIMEOUT_MS });
      outcomeFromJob("outSignup", job);
    }, "outSignup");

  el("btnSignupPassword").onclick = () =>
    withApiGuard(async () => {
      const job = await runStep(
        "/password",
        { password: el("newPassword").value },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outSignup", job);
    }, "outSignup");

  el("btnSignupOtp").onclick = () =>
    withApiGuard(async () => {
      const job = await runStep(
        "/otp",
        { email_otp: el("signupOtpEmail").value.trim(), sms_otp: el("signupOtpSms").value.trim() },
        { timeoutMs: DEFAULT_TIMEOUT_MS }
      );
      outcomeFromJob("outSignup", job);
      if (job.succeeded) await el("btnSignupAcct").onclick();
    }, "outSignup");

  el("btnSignupResend").onclick = () =>
    withApiGuard(async () => {
      const job = await runStep("/otp/resend", {}, { timeoutMs: DEFAULT_TIMEOUT_MS });
      outcomeFromJob("outSignup", job);
    }, "outSignup");

  el("btnSignupAcct").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep(
        "/steps/identity",
        { password, sub_step: "sign_in" },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outSignup", job);
      if (job.succeeded) {
        setOutcome(
          "outSignup",
          true,
          "Sahulat profile checked — continue with Identity (section 3) and forms below"
        );
        el("otpEmail").value = el("newEmail").value.trim();
        el("mobileNumber").value = el("newMobile").value.trim();
        el("btnWarm").scrollIntoView({ behavior: "smooth", block: "center" });
      }
    }, "outSignup");

  el("btnSignupBio").onclick = () =>
    withApiGuard(async () => {
      const { password } = activeCreds();
      const job = await runStep(
        "/biometric/check",
        { password },
        { timeoutMs: IDENTITY_TIMEOUT_MS }
      );
      outcomeFromJob("outSignup", job);
    }, "outSignup");

  // ---- CDC dropdowns: options (value = CDC's code, text = CDC's label) come from
  // GET /v1/kyc/catalogs/{name}, so the form never asks for raw codes.
  const OTHER_INDUSTRY = "Others (Please specify)";
  // Occupations whose CDC page shows no employer/industry block
  // (reference/data/schema_*.json occupation_conditionals).
  const NO_EMPLOYER = new Set(["P005", "P006", "P013", "P015"]);
  const needsEmployer = (code) => !!code && !NO_EMPLOYER.has(code);
  // Household / housewife / student: CDC asks who provides the funds + an undertaking.
  const FUND_PROVIDER = new Set(["P005", "P006", "P015"]);
  const snake_src = () => el("prSource").value;
  const isAsaan = () => el("accountType").value === "ASN";
  const catalogCache = {};

  async function catalog(name) {
    if (!catalogCache[name]) {
      catalogCache[name] = api("GET", `/v1/kyc/catalogs/${name}`).then((r) => r.options || []);
    }
    return catalogCache[name];
  }

  async function fillSelect(node, name) {
    const keep = node.value || node.dataset.default || "";
    const opts = await catalog(name);
    node.innerHTML = "";
    if (node.dataset.blank) node.append(new Option("— choose —", ""));
    for (const o of opts) {
      const text = o.label === o.value ? o.label : `${o.label}`;
      node.append(new Option(text, o.value));
    }
    if (keep && opts.some((o) => o.value === keep)) node.value = keep;
  }

  function applyAccountType() {
    el("maritalWrap").classList.toggle("hidden", isAsaan());
    const inc = el("prIncome");
    inc.dataset.catalog = isAsaan() ? "gross_annual_income" : "gross_annual_income_normal";
    inc.value = "";
    void fillSelect(inc, inc.dataset.catalog);
  }

  function applyOccupation() {
    const employed = needsEmployer(el("prSource").value);
    el("employerBlock").classList.toggle("hidden", !employed);
    el("noEmployerNote").classList.toggle("hidden", employed || !el("prSource").value);
    el("otherSourceWrap").classList.toggle("hidden", employed || !el("prSource").value);
    el("fundBlock").classList.toggle("hidden", !FUND_PROVIDER.has(el("prSource").value));
    el("industryOtherWrap").classList.toggle("hidden", el("prIndustry").value !== OTHER_INDUSTRY);
  }

  async function loadCatalogs() {
    try {
      await Promise.all(
        [...document.querySelectorAll("select[data-catalog]")].map((n) =>
          fillSelect(n, n.dataset.catalog)
        )
      );
      applyAccountType();
      applyOccupation();
      log("ok", "CDC dropdown options loaded", {});
    } catch (e) {
      log("error", "could not load CDC dropdown options", { error: String(e) });
    }
  }
  el("accountType").addEventListener("change", applyAccountType);
  el("prSource").addEventListener("change", applyOccupation);
  el("prIndustry").addEventListener("change", applyOccupation);
  void loadCatalogs();
  // Draft mode needs the document rows before any CDC read: show every kind.
  renderDocs({ documents: [] });

  log("info", "demo session started", {
    session_id: sessionId,
    api: "same-origin (embedded KYC engine)",
  });
  void checkHealth();
})();
