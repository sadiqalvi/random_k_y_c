# SOP-13 — Autonomous KYC Schema & Self-Healing Engine (Zero Human Intervention)

This document defines the complete, standalone architecture for the CDC Centralized Gateway Portal (CGP) KYC Onboarding Service. It covers the end-to-end user flow, the internal Go engine mechanics, and introduces the **Autonomous Self-Healing Engine**. This engine completely eliminates human intervention, utilizing AI reasoning (DeepSeek/Gemini) to detect, diagnose, and autonomously repair breaking changes to the CDC portal in real-time.

---

## 1. End-to-End Onboarding Flow

To maximize conversion and minimize failure rates, the system standardizes on the **Sahulat (Asaan) Account (ASN)**, which bypasses mandatory biometric liveness checks and heavy document proofs.

### 1.1 The Fintech Partner's View (B2B Integration)
Partners interact entirely via REST APIs, authenticated with tenant-scoped keys, remaining shielded from headless browser complexities and CDC changes.
1. **Dynamic Form Rendering:** On app load, the partner calls `GET /v1/kyc/field-rules?account_type=ASN`. This returns the live, AI-updated JSON schema of the CDC portal. The partner uses this to render their UI dynamically.
2. **Application Initialization:** The partner creates a session via `POST /v1/kyc/applications` with the user's `cnic` and `account_type: "ASN"`.
3. **Credential Stashing:** The user's CDC password is submitted via `PUT /v1/kyc/applications/{id}/credentials`. It is encrypted via KMS envelope encryption and parked in a transient vault with a strict TTL.
4. **Asynchronous Polling:** Mutating endpoints (e.g., verifying an OTP) queue durably and return `202 Accepted` with a `job_id`. The partner polls `GET /v1/kyc/applications/{id}/jobs/{job_id}` until `done == true`, reading success or failure payloads.

### 1.2 The End-User's View (Instant UX)
1. **Sign-In & Identity (Live Session):** The user enters their CNIC and password. Because it is an ASN account, they simply input the Date of Issuance printed on their physical CNIC to bypass the CDC Access App requirement. The user requests and enters OTPs for unverified channels (Email/Mobile) and enters their IBAN for instant 1-Link resolution.
2. **Instant Offline Form Filling:** Once identity is cleared, the user fills out Personal, Address, Profession, and FATCA questionnaires offline. As they type, the app fires `PUT /v1/kyc/applications/{id}/draft/{section}`. These return `<10ms` because they save to the local Postgres draft state without touching CDC. Document requirements are minimal (CNIC Front, CNIC Back, Signature).
3. **Final Submission:** The user reviews the declarations and taps "Submit". They can close the app while the system finalizes the submission in the background.

### 1.3 The Internal Go Engine Mechanics
Behind the API, the Go service orchestrates a robust browser automation sequence.
1. **Single Shared Chrome:** The system runs one `chromedp` process, spawning isolated `BrowserContexts` for each applicant to ensure distinct cookie jars and network identities while consuming only ~90 MB of memory per session.
2. **Submit Replay Transport:** To prevent CDC 30-second hang timeouts and duplicate POSTs, the Go engine captures the `wwv_flow.accept` POST before it leaves the browser, aborts it, and replays it using an in-page `fetch()` injected with a marker header.
3. **Single-Shot Background Submission:** When `POST /submit` is called, a background worker claims the job, launches a fresh browser, iterates through the saved Postgres draft, dynamically maps the key-value pairs to the APEX DOM, uploads documents, and confirms the final Page 86 declaration.

---

## 2. The Autonomous Self-Healing Engine

When CDC introduces a **breaking change** (e.g., a new mandatory page, a renamed submit button, a changed OTP authentication flow, or an altered sequence), the system must repair itself without triggering a human alert. 

To achieve this, the architecture shifts from hardcoded Go handlers to a **Dual-Tier Self-Healing Pipeline**. 

### Tier 1: The Dynamic Workflow DAG (Directed Acyclic Graph)
**Handles 90% of breaking changes instantly without recompiling code.**
Instead of hardcoding navigation (e.g., `click("#btn_Next")`), the Go engine reads its navigation instructions from a Postgres table (`kyc_workflow_edges`). 

*   *Example State:* `from_page: 52`, `action: click`, `target_selector: #btn_Next`, `expected_url: /page=54`.
*   *The Break:* CDC renames the button to `#btn_Proceed_Step2`. The Go engine fails to find `#btn_Next`.
*   *The Autonomous Repair:* The Canary AI Agent reads the new DOM, identifies the new button, executes an `UPDATE kyc_workflow_edges SET target_selector = '#btn_Proceed_Step2'`, and the flow resumes instantly.

### Tier 2: Agentic CI/CD (Autonomous Code Generation)
**Handles 10% of core structural changes that require backend logic rewrites.**
If CDC changes a cryptographic token generation method or introduces a radically new authentication gate, updating the DAG is insufficient. The AI must write new Go code.

*   *The Break:* CDC adds a new client-side JavaScript hashing requirement before login.
*   *The Autonomous Repair:* The AI generates a `git patch` for `internal/cgp/login.go`. A local CI worker applies the patch, compiles the Go binary, and runs the automated test suite against a staging CNIC. If tests pass, the binary is hot-reloaded automatically.

---

## 3. The Self-Healing Execution Pipeline

The execution loop triggers either during the Daily Scheduled Canary Run (04:00 PKT) or dynamically if an active user's job fails due to an unexpected APEX mismatch.

### Step 1: Context Extraction (The Crash Dump)
When the Go engine encounters an unknown state, it halts the workflow and generates a deterministic crash payload containing:
1. `current_url` and `expected_url`.
2. `page_dom.html` (The full HTML structure of the unknown CDC page).
3. `network_har.json` (The network traffic log to identify new API calls).
4. `baseline_dag.json` (The current expected workflow step).

### Step 2: AI Reasoning & Diagnosis (DeepSeek API)
The crash payload is sent to an advanced reasoning model (e.g., DeepSeek). The prompt instructs the model to act as an autonomous repair agent:
> *"The CGP portal flow broke at Step X. The expected button was not found, or the page redirected unexpectedly. Analyze the provided DOM and Network logs. Diagnose the change. If it is a routing/selector change, output a JSON patch for the Workflow DAG. If it requires custom logic, output a Go code patch for the `internal/cgp` package."*

### Step 3: Automated Sandbox Verification
Before any fix reaches production, it must be proven.
1. **DAG Patch:** The CI worker applies the JSON update to an isolated staging database.
2. **Code Patch:** The CI worker applies the Go patch to a temporary Git branch and runs `go build`.
3. **Execution:** The CI worker runs the `cmd/disposable` test suite using Profile 1 (`4210100000011`). 
4. **Validation:** If Profile 1 successfully reaches the `COMPLETED` onboarding state without errors, the fix is verified.

### Step 4: Autonomous Deployment (Zero-Downtime)
*   If a DAG update is verified, it is committed to the live Postgres database. Active user sessions are automatically retried and will seamlessly succeed on the next loop.
*   If a Code update is verified, the CI agent merges the branch to `main`, builds a new Docker image, and executes a rolling restart of the Go worker nodes. No active application states are lost due to the durable `kyc_jobs` queue.

---

## 4. AI Model Strategy & Reasoning Sandbox

To optimize for cost and capability, the system utilizes a multi-model approach.

### 4.1 Cost-Optimized Routing (Gemini vs. DeepSeek)
*   **Daily Schema Diffing (Gemini 2.5 Flash):** For the scheduled daily extraction of dropdown lists, label changes, and non-breaking schema updates, the system uses Gemini 2.5 Flash. It is highly efficient and offers a generous free tier via Google AI Studio, easily covering daily sweeps.
*   **Complex Break Resolution (DeepSeek-V4-Pro / DeepSeek-R1):** When a true breaking change occurs (requiring DOM reverse-engineering or Go code generation), the system routes the crash payload to DeepSeek. DeepSeek excels at complex reasoning and coding tasks (via its "thinking" mode) and is highly cost-effective, with API usage costing mere pennies per resolution (e.g., $0.15 - $0.66 per 1M input tokens off-peak). 

### 4.2 Sandboxing & Testing the AI's "Thinking Logic"
To ensure the chosen LLM can actually handle real-world CDC portal mutations before trusting it in production, you can test its reasoning capabilities using a deliberate mutation strategy:

1. **The Mock APEX Environment:** Create a local HTML file mimicking a CGP Step (e.g., Page 52). 
2. **Injecting the Mutation:** Manually introduce a breaking change. For example, change the ID of the submit button from `P52_SUBMIT` to `P52_PROCEED_NEXT`, or add a new mandatory checkbox (`P52_TERMS_ACCEPTED`) that must be clicked before the button enables.
3. **Triggering the Agent:** Feed the baseline HTML and the mutated HTML to the DeepSeek API.
4. **Evaluating the Output:** Observe DeepSeek's Chain-of-Thought (DeepThink). Ensure the model correctly identifies the new checkbox, realizes it blocks the submit action, and outputs a DAG patch instructing the Go engine to `click("#P52_TERMS_ACCEPTED")` prior to executing the submit request.

This sandbox approach validates the AI's logic deterministically, ensuring that when the real CDC portal breaks at 3:00 AM, the autonomous engine will diagnose, patch, and deploy the fix perfectly before human engineers ever wake up.