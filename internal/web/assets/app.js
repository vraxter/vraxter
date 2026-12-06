// Vraxter Operations Console — Strictly gRPC-only BFF Client (Zero External CDNs, Zero Inline Styles)
// Security: All server data is escaped before DOM injection; all mutations carry X-CSRF-Token.

const OPS_VIEWS = new Set(["overview", "objectives", "workflows", "intelligence", "secops", "infrastructure", "evidence"]);
const CFG_VIEWS = new Set(["administration", "governance", "capabilities"]);

const VIEW_TITLES = {
  overview:       "Overview",
  objectives:     "Objectives",
  workflows:      "Workflows",
  intelligence:   "Intelligence",
  secops:         "Security Ops",
  infrastructure: "Infrastructure",
  evidence:       "Evidence & Audit",
  administration: "System Config",
  governance:     "Governance & RBAC",
  capabilities:   "Capabilities",
};

const state = {
  auth: null,
  mode: "operations", // "operations" | "configuration" (strictly isolated)
  view: "overview",
  theme: localStorage.getItem("vx_theme") || "dark",
  sse: null,
  sseConnected: false,
  liveEvents: [],
  health: null,
  config: null,
  auditVerify: null,
  auditEntries: [],
  objectives: [],
  selectedObjectiveId: null,
  objectiveDetail: null,
  objectiveTab: "overview",
  selectedPlanVersion: null,
  selectedDagNodeId: null,
  objectiveFilter: "all",
  objectiveSearch: "",
  approvals: [],
  capabilities: [],
  skills: [],
  revocations: [],
  configHistory: [],
  configDiffs: null,
  adminTab: "versions",       // versions | proposal | runtime
  govTab: "approvals",        // approvals | revocations | rbac
  evidenceTab: "explorer",    // explorer | ledger
  capTab: "installed",        // installed | hub
  hubCatalog: null,
  hubQuery: "",
  hubLoading: false,
  sessions: [],
  activeSessionId: null,
  activeSession: null,
  lastConverseResp: null,
  showIntelSessions: true,
  showIntelContext: true,
  playbooks: [],
  blastRadius: null,
  evidenceBundle: null,
  evidenceVerify: null,
  evidenceViewMode: "executive",
  auditKindFilter: "",
  // Context-Aware Vraxter Popup state (Direct Zero-LLM + Cognitive LLM)
  llmPopupOpen: false,
  llmPopupRoute: "direct",    // "direct" (Zero-LLM) | "llm" (Cognitive)
  llmPopupTurns: [],
  llmPopupPendingPlan: null,
  llmPopupSending: false,
};
let navAbort = null;
let sseRenderTimer = null;

// ---------- Helpers ----------
const $ = (id) => document.getElementById(id);

function esc(val) {
  return String(val ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function shortHash(s, n = 14) {
  if (!s) return "—";
  const str = String(s);
  return str.length > n ? `${str.slice(0, n)}…` : str;
}

function fmtTime(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleString(undefined, { hour12: false, month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit" });
}

function prettyJSON(v) {
  try {
    if (typeof v === "string") return JSON.stringify(JSON.parse(v), null, 2);
    return JSON.stringify(v ?? {}, null, 2);
  } catch {
    return String(v ?? "");
  }
}

function statusPill(status) {
  const s = String(status || "unknown").toLowerCase();
  let cls = "pill";
  if (["completed", "succeeded", "healthy", "valid", "ok", "approved", "closed", "verified"].includes(s)) cls += " pill-emerald";
  else if (["paused_hitl", "awaiting_approval", "pending", "running", "planning", "half_open", "reconciliation_required", "indeterminate"].includes(s)) cls += " pill-amber";
  else if (["failed", "aborted", "denied", "rejected", "error", "open", "revoked", "invalid"].includes(s)) cls += " pill-crimson";
  else cls += " pill-sapphire";
  return `<span class="${cls}">${esc(s.replace(/_/g, " "))}</span>`;
}

function rolePill(role) {
  const r = String(role || "").toLowerCase();
  let cls = "pill pill-sapphire";
  if (r === "security_admin" || r === "crypto_admin") cls = "pill pill-emerald";
  else if (r === "policy_admin" || r === "identity_admin") cls = "pill pill-copper";
  return `<span class="${cls}">${esc(r || "unknown")}</span>`;
}

let toastTimer = null;
function showToast(msg, tone = "info") {
  const el = $("toast");
  el.className = `toast ${tone === "error" ? "toast-error" : tone === "ok" ? "toast-ok" : ""}`;
  el.innerHTML = `<span>${esc(msg)}</span><button type="button" class="btn-icon" id="toast-close">✕</button>`;
  el.classList.remove("hidden");
  $("toast-close").onclick = () => el.classList.add("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), 5000);
}

async function apiGet(path, signal) {
  const r = await fetch(path, { credentials: "same-origin", signal });
  const text = await r.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text }; }
  if (r.status === 401) {
    handleUnauthorized();
    throw new Error(data?.error || "Session expired");
  }
  if (!r.ok) throw new Error(data?.error || `HTTP ${r.status}`);
  return data;
}

async function apiPost(path, body) {
  const headers = { "Content-Type": "application/json" };
  if (state.auth?.csrf_token) headers["X-CSRF-Token"] = state.auth.csrf_token;
  const r = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers,
    body: JSON.stringify(body ?? {}),
  });
  const text = await r.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text }; }
  if (r.status === 401) {
    handleUnauthorized();
    throw new Error(data?.error || "Session expired");
  }
  if (!r.ok) throw new Error(data?.error || `HTTP ${r.status}`);
  return data;
}

function parseObjectivesResponse(resp) {
  if (!resp) return [];
  if (Array.isArray(resp)) return resp;
  if (resp.objectives_json) {
    try { return JSON.parse(atob(resp.objectives_json)) || []; } catch {
      try { return JSON.parse(resp.objectives_json) || []; } catch { return []; }
    }
  }
  return [];
}

// ---------- Auth & SSE ----------
function handleUnauthorized() {
  disconnectSSE();
  state.auth = null;
  closeLLMPopup();
  $("btn-llm-fab").classList.add("hidden");
  $("console-shell").classList.add("hidden");
  $("auth-gate").classList.remove("hidden");
}

function applyTheme(t) {
  state.theme = t === "light" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", state.theme);
  localStorage.setItem("vx_theme", state.theme);
}

function connectSSE() {
  disconnectSSE();
  const dot = $("sse-dot");
  const lbl = $("sse-label");
  dot.className = "dot dot-amber";
  lbl.textContent = "Syncing";
  try {
    const es = new EventSource("/api/events/stream");
    state.sse = es;
    es.addEventListener("status", (ev) => {
      try {
        const d = JSON.parse(ev.data);
        state.sseConnected = !!d.connected;
        dot.className = d.connected ? "dot dot-emerald" : "dot dot-amber";
        lbl.textContent = d.connected ? "Live" : "Degraded";
      } catch {}
    });
    es.addEventListener("telemetry", (ev) => {
      try {
        const item = JSON.parse(ev.data);
        state.liveEvents.unshift(item);
        if (state.liveEvents.length > 50) state.liveEvents.pop();
        // Throttled non-disruptive refresh (never steal focus from active inputs)
        if (state.view === "overview" && !sseRenderTimer) {
          sseRenderTimer = setTimeout(() => {
            sseRenderTimer = null;
            const tag = document.activeElement?.tagName;
            if (state.view === "overview" && tag !== "INPUT" && tag !== "TEXTAREA") renderCurrentView();
          }, 600);
        }
      } catch {}
    });
    es.onerror = () => {
      state.sseConnected = false;
      dot.className = "dot dot-amber";
      lbl.textContent = "Offline";
    };
  } catch {
    dot.className = "dot dot-muted";
    lbl.textContent = "Polling";
  }
}

function disconnectSSE() {
  if (state.sse) { state.sse.close(); state.sse = null; }
  state.sseConnected = false;
}

// ---------- Core Data Sync ----------
async function syncCoreState() {
  const results = await Promise.allSettled([
    apiGet("/api/health"),
    apiGet("/api/config"),
    apiGet("/api/audit/verify"),
    apiGet("/api/operations/objectives?limit=100"),
    apiGet("/api/operations/approvals"),
    apiGet("/api/capabilities"),
    apiGet("/api/skills"),
    apiGet("/api/admin/revocations"),
    apiGet("/api/admin/config/history"),
    apiGet("/api/audit/query?limit=40"),
  ]);

  if (results[0].status === "fulfilled") state.health = results[0].value?.status || results[0].value;
  if (results[1].status === "fulfilled") state.config = results[1].value;
  if (results[2].status === "fulfilled") state.auditVerify = results[2].value;
  if (results[3].status === "fulfilled") state.objectives = parseObjectivesResponse(results[3].value);
  if (results[4].status === "fulfilled") state.approvals = results[4].value?.tickets || [];
  if (results[5].status === "fulfilled") state.capabilities = Array.isArray(results[5].value) ? results[5].value : [];
  if (results[6].status === "fulfilled") state.skills = results[6].value?.skills || [];
  if (results[7].status === "fulfilled") state.revocations = Array.isArray(results[7].value) ? results[7].value : [];
  if (results[8].status === "fulfilled") state.configHistory = Array.isArray(results[8].value) ? results[8].value : [];
  if (results[9].status === "fulfilled") state.auditEntries = results[9].value?.entries || [];

  updateChrome();
  updateLLMPopupContext();
}

function updateChrome() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  const running = h.running !== false;
  $("sb-conn-dot").className = `dot ${running ? "dot-emerald" : "dot-crimson"}`;
  $("sb-node-dot").className = `dot ${running && av.valid !== false ? "dot-emerald" : "dot-amber"}`;
  $("sb-scope").textContent = `${state.auth?.tenant_id || h.tenant_id || "default"} / ${state.auth?.vertical_id || h.vertical_id || "secops"}`;
  $("sb-operator").textContent = state.auth?.operator || "operator";

  const tip = av.last_seq || h.audit_entries || 0;
  $("sb-node-meta").textContent = `#${tip} · ${h.airgap_mode ? "Airgap" : "Hybrid"}`;

  $("badge-objectives").textContent = String(state.objectives.length);
  $("badge-capabilities").textContent = String(state.capabilities.length || state.skills.length);
  const appBadge = $("badge-approvals");
  appBadge.textContent = String(state.approvals.length);
  appBadge.classList.toggle("hidden", state.approvals.length === 0);
}

// ---------- Strict Mode Isolation & Navigation ----------
function setMode(mode) {
  state.mode = mode === "configuration" ? "configuration" : "operations";
  const isCfg = state.mode === "configuration";

  document.querySelectorAll(".mode-btn").forEach((b) => b.classList.toggle("active", b.dataset.mode === state.mode));
  $("nav-operations").classList.toggle("hidden", isCfg);
  $("nav-configuration").classList.toggle("hidden", !isCfg);
  $("btn-new-objective").classList.toggle("hidden", isCfg);
  $("topbar-mode-tag").textContent = isCfg ? "CONFIGURATION" : "OPERATIONS";
  $("btn-llm-expand").classList.toggle("hidden", isCfg);

  if (isCfg && !CFG_VIEWS.has(state.view)) {
    navigate("administration");
  } else if (!isCfg && !OPS_VIEWS.has(state.view)) {
    navigate("overview");
  } else {
    updateLLMPopupContext();
  }
}

function navigate(view) {
  // Strictly enforce mode boundary: cannot navigate to Operations views while in Configuration mode (or vice versa)
  if (state.mode === "configuration" && !CFG_VIEWS.has(view)) return;
  if (state.mode === "operations" && !OPS_VIEWS.has(view)) return;

  // Cancel any in-flight background fetch from the previous tab to prevent lag/races
  if (navAbort) navAbort.abort();
  navAbort = new AbortController();
  const { signal } = navAbort;

  state.view = view;
  document.querySelectorAll(".nav-item[data-view]").forEach((b) => {
    b.classList.toggle("active", b.dataset.view === view);
  });
  $("view-title").textContent = VIEW_TITLES[view] || "Overview";
  updateLLMPopupContext();

  // Instantaneous synchronous paint from cached state (< 2ms, zero UI freeze)
  renderCurrentView();

  // Background non-blocking hydration for view-specific resources
  if (view === "intelligence" && state.sessions.length === 0) {
    apiGet("/api/intelligence/sessions", signal).then(async (s) => {
      if (signal.aborted) return;
      state.sessions = s?.sessions || [];
      if (state.sessions.length > 0 && !state.activeSessionId) {
        await loadSession(state.sessions[0].session_id);
      }
      if (!signal.aborted && state.view === "intelligence") renderCurrentView();
    }).catch(() => {});
  } else if (view === "secops") {
    apiGet("/api/intelligence/playbooks?q=", signal).then((pb) => {
      if (signal.aborted) return;
      state.playbooks = pb?.playbooks || [];
      if (state.view === "secops") renderCurrentView();
    }).catch(() => {});
  } else if (view === "capabilities" && state.capTab === "hub" && !state.hubCatalog) {
    loadHubCatalog(state.hubQuery, signal);
  } else if ((view === "objectives" || view === "workflows") && state.selectedObjectiveId && !state.objectiveDetail) {
    loadObjectiveDetail(state.selectedObjectiveId).then(() => {
      if (!signal.aborted && (state.view === "objectives" || state.view === "workflows")) renderCurrentView();
    });
  }
}

function renderCurrentView() {
  const stage = $("main-stage");
  switch (state.view) {
    case "overview":       stage.innerHTML = renderOverview(); bindOverviewEvents(); break;
    case "objectives":     stage.innerHTML = renderObjectives(); bindObjectivesEvents(); break;
    case "workflows":      stage.innerHTML = renderWorkflows(); bindWorkflowsEvents(); break;
    case "intelligence":   stage.innerHTML = renderIntelligence(); bindIntelligenceEvents(); break;
    case "secops":         stage.innerHTML = renderSecOps(); bindSecOpsEvents(); break;
    case "infrastructure": stage.innerHTML = renderInfrastructure(); bindInfrastructureEvents(); break;
    case "capabilities":   stage.innerHTML = renderCapabilities(); bindCapabilitiesEvents(); break;
    case "evidence":       stage.innerHTML = renderEvidence(); bindEvidenceEvents(); break;
    case "governance":     stage.innerHTML = renderGovernance(); bindGovernanceEvents(); break;
    case "administration": stage.innerHTML = renderAdministration(); bindAdministrationEvents(); break;
    default:               stage.innerHTML = renderOverview(); bindOverviewEvents(); break;
  }
}

// ---------- Always-Available Context-Aware LLM Popup ----------
function getActiveViewContext() {
  const scope = `${state.auth?.tenant_id || "default"}/${state.auth?.vertical_id || "secops"}`;
  const viewTitle = VIEW_TITLES[state.view] || state.view;
  let detail = `${state.objectives.length} objectives, ${state.approvals.length} pending approvals`;
  let label = viewTitle;
  let chips = [
    "Summarize current operational status",
    "What actions need attention right now?",
  ];

  if (state.view === "objectives" && state.objectiveDetail?.objective) {
    const o = state.objectiveDetail.objective;
    label = `Objective › ${shortHash(o.title || o.objective_id, 24)}`;
    detail = `Objective ${o.objective_id} (${o.status}, plan v${o.active_plan_version || 1}): ${o.goal || o.title}`;
    chips = [
      `Explain status of ${shortHash(o.objective_id, 12)}`,
      "Suggest next remediation step",
    ];
  } else if (state.view === "workflows") {
    label = state.selectedObjectiveId ? `Workflow › ${shortHash(state.selectedObjectiveId, 16)}` : "Workflows";
    detail = `Viewing workflow DAGs (${state.objectives.length} total objectives)`;
    chips = ["Inspect bottlenecks or failed nodes", "Explain DAG execution order"];
  } else if (state.view === "administration") {
    const latest = state.configHistory[0];
    label = `System Config › v${latest?.version || 1}`;
    detail = `Configuration mode · active canonical version v${latest?.version || 1} (${latest?.validation_status || "valid"}), ${state.configHistory.length} versions`;
    chips = [
      "Review security posture of active config",
      "Explain how offline signed config proposals work",
    ];
  } else if (state.view === "governance") {
    label = `Governance › ${state.approvals.length} pending`;
    detail = `Governance mode · ${state.approvals.length} pending HITL approvals, ${state.revocations.length} active revocations`;
    chips = ["Review pending HITL approvals", "Audit active RBAC roles and revocations"];
  } else if (state.view === "capabilities") {
    label = `Capabilities › ${state.skills.length} skills`;
    detail = `Loaded WASM skills: ${state.skills.map((s) => s.name).join(", ") || "none"}`;
    chips = ["Which capabilities are read-only vs mutating?", "Recommend a skill workflow"];
  } else if (state.view === "evidence") {
    const tip = state.auditVerify?.last_seq || 0;
    label = state.evidenceBundle ? `Evidence › ${shortHash(state.evidenceBundle.bundle_id, 14)}` : `Audit Ledger › #${tip}`;
    detail = `Audit chain tip #${tip}, valid=${state.auditVerify?.valid !== false}, dual_sink=${state.auditVerify?.dual_sink_consistent !== false}`;
    chips = ["Explain the latest audit entries", "What does assurance level prove?"];
  } else if (state.view === "infrastructure") {
    label = "Infrastructure › Local Node";
    detail = `Local node airgap=${!!state.health?.airgap_mode}, circuit=${state.health?.cognitive_circuit || "closed"}`;
    chips = ["Assess local node health", "Explain blast radius query results"];
  } else if (state.view === "secops") {
    label = "Security Ops";
    detail = `Vertical ${state.health?.vertical_id || "secops"}, ${state.playbooks.length} offline playbooks`;
    chips = ["Check recent security policy events", "List applicable verified playbooks"];
  }

  const directChips = [
    "/status",
    "/audit",
    "/skills",
    state.view === "administration" ? "/config" : "/approvals",
  ];
  return {
    label,
    scope,
    promptPrefix: `[UI Context: mode=${state.mode}, view=${viewTitle}, scope=${scope} — ${detail}]`,
    chips: state.llmPopupRoute === "direct" ? directChips : chips,
  };
}

function setPopupRoute(route) {
  state.llmPopupRoute = route === "llm" ? "llm" : "direct";
  const isLLM = state.llmPopupRoute === "llm";
  document.querySelectorAll("[data-popup-route]").forEach((b) => b.classList.toggle("active", b.dataset.popupRoute === state.llmPopupRoute));
  $("llm-popup-mode")?.classList.toggle("hidden", !isLLM);
  $("llm-popup-direct-hint")?.classList.toggle("hidden", isLLM);
  const inp = $("llm-popup-input");
  if (inp) {
    inp.placeholder = isLLM
      ? "Ask the Cognitive LLM with current screen context (routed through PlanGate)..."
      : "Run /status, /audit, /skills, /config, /run <skill> {} — Zero LLM...";
  }
  updateLLMPopupContext();
  if (state.llmPopupTurns.length === 0) renderLLMPopupFeed();
}

function updateLLMPopupContext() {
  const ctx = getActiveViewContext();
  const pill = $("llm-context-pill");
  if (pill) pill.textContent = `Context: ${ctx.label}`;
  const chipWrap = $("llm-popup-suggestions");
  if (chipWrap) {
    chipWrap.innerHTML = ctx.chips.map((c) => `<button type="button" class="llm-chip" data-llm-chip="${esc(c)}">${esc(c)}</button>`).join("");
    chipWrap.querySelectorAll("[data-llm-chip]").forEach((b) => {
      b.addEventListener("click", () => {
        if (state.llmPopupRoute === "direct" && b.dataset.llmChip.startsWith("/")) {
          sendLLMPopupPrompt(b.dataset.llmChip);
        } else {
          $("llm-popup-input").value = b.dataset.llmChip;
          $("llm-popup-input").focus();
        }
      });
    });
  }
  if (state.llmPopupOpen && state.llmPopupTurns.length === 0) {
    renderLLMPopupFeed();
  }
}

function renderLLMPopupFeed() {
  const feed = $("llm-popup-feed");
  if (!feed) return;
  const ctx = getActiveViewContext();
  if (state.llmPopupTurns.length === 0) {
    const isDirect = state.llmPopupRoute === "direct";
    feed.innerHTML = `
      <div class="empty-state">
        <strong>${isDirect ? "Direct Deterministic Execution (Zero-LLM)" : "Cognitive Trust Kernel Assistant"}</strong>
        ${isDirect
          ? `Execute Vraxter commands directly via gRPC without invoking any LLM (<code>/status</code>, <code>/audit</code>, <code>/skills</code>, <code>/run &lt;skill&gt; {}</code>).`
          : `Prompts include active context (<code>${esc(ctx.label)}</code>) and always pass through PolicyGate &amp; PlanGate.`}
      </div>
    `;
    return;
  }
  const turnsHTML = state.llmPopupTurns.map((t) => `
    <div class="chat-turn ${t.role === "user" ? "user" : ""}">
      <div class="chat-turn-hdr">
        <span>${t.role === "user" ? "YOU" : "═(●)═ VRAXTER"}</span>
        <span>${esc(t.ctxLabel || "")}</span>
      </div>
      <div class="chat-turn-body">${esc(t.text)}</div>
    </div>
  `).join("");

  const plan = state.llmPopupPendingPlan;
  const planHTML = plan ? `
    <div class="approval-card">
      <span class="eyebrow">PLANGATE PROPOSAL</span>
      <div class="fs-sm my-xs">${esc(plan.summary || shortHash(plan.plan_id, 18))}</div>
      <div class="row-gap mt-sm">
        <button type="button" class="btn btn-sm btn-emerald" id="popup-approve-plan">Approve</button>
        <button type="button" class="btn btn-sm btn-crimson" id="popup-reject-plan">Reject</button>
      </div>
    </div>
  ` : "";

  feed.innerHTML = turnsHTML + planHTML;
  feed.scrollTop = feed.scrollHeight;

  $("popup-approve-plan")?.addEventListener("click", () => resolvePopupPlan(true));
  $("popup-reject-plan")?.addEventListener("click", () => resolvePopupPlan(false));
}

function openLLMPopup() {
  state.llmPopupOpen = true;
  setPopupRoute(state.llmPopupRoute);
  renderLLMPopupFeed();
  $("llm-popup").classList.remove("hidden");
  $("llm-popup-input").focus();
}

function closeLLMPopup() {
  state.llmPopupOpen = false;
  $("llm-popup").classList.add("hidden");
}

async function runDirectDeterministicCommand(raw) {
  const txt = raw.trim();
  const lower = txt.toLowerCase();

  if (lower === "/status" || lower === "status" || lower.includes("system status")) {
    await syncCoreState();
    const h = state.health || {};
    const av = state.auditVerify || {};
    return `Node: ${h.running !== false ? "HEALTHY" : "DEGRADED"} (${h.airgap_mode ? "Offline Airgap" : "Hybrid"})\nScope: ${h.tenant_id || "default"} / ${h.vertical_id || "secops"}\nObjectives: ${state.objectives.length} · Pending HITL: ${state.approvals.length}\nAudit Ledger: #${av.last_seq || 0} (Dual-Sink ${av.dual_sink_consistent !== false ? "OK" : "DRIFT"})`;
  }
  if (lower === "/audit" || lower.includes("verify audit") || lower.includes("ledger")) {
    const v = await apiGet("/api/audit/verify");
    state.auditVerify = v;
    updateChrome();
    return `AuditService.VerifyChain: ${v.valid ? "VALID" : "INVALID"}\nEntries checked: ${v.entries_checked}\nDual-Sink Consistent: ${v.dual_sink_consistent ? "YES" : "NO"}\nHead Hash: ${shortHash(v.last_hash, 32)}`;
  }
  if (lower === "/skills" || lower === "/capabilities" || lower.includes("list skills")) {
    await syncCoreState();
    if (state.skills.length === 0 && state.capabilities.length === 0) {
      return "No signed WASM skills loaded yet. Open Configuration → Capabilities → Vraxter Hub to install verified skills.";
    }
    const items = state.skills.length > 0
      ? state.skills.map((s) => `• ${s.name}@${s.version || "1.0.0"} [${s.trust_tier || "verified"}]`)
      : state.capabilities.map((c) => `• ${c.capability_id} (${c.read_only ? "read-only" : "mutating"})`);
    return `Loaded capabilities (${items.length}):\n${items.join("\n")}`;
  }
  if (lower === "/approvals" || lower.includes("pending approval")) {
    await syncCoreState();
    if (state.approvals.length === 0) return "No pending HITL approval tickets.";
    return state.approvals.map((a) => `• ${a.approval_id} [${a.state || "pending"}] ${a.skill_name || a.capability || ""}`).join("\n");
  }
  if (lower === "/revocations") {
    await syncCoreState();
    if (state.revocations.length === 0) return "No active revocations in SQLite store.";
    return state.revocations.map((r) => `• [${r.kind}] ${r.subject} — ${r.reason || ""}`).join("\n");
  }
  if (lower === "/config" || lower.includes("config history")) {
    await syncCoreState();
    if (state.configHistory.length === 0) return "No canonical config versions found.";
    return state.configHistory.slice(0, 5).map((v) => `• v${v.version} [${v.validation_status}] by ${v.author} (${shortHash(v.config_hash, 12)}) — ${v.reason || ""}`).join("\n");
  }
  if (lower.startsWith("/run ")) {
    const rest = txt.slice(5).trim();
    const sp = rest.search(/\s/);
    const skillName = sp > 0 ? rest.slice(0, sp) : rest;
    const rawPayload = sp > 0 ? rest.slice(sp + 1).trim() : "{}";
    let parsed = {};
    try { parsed = JSON.parse(rawPayload || "{}"); } catch { throw new Error("Invalid JSON payload for /run"); }
    const res = await apiPost("/api/skills/execute", { skill_name: skillName, input: parsed });
    await syncCoreState();
    renderCurrentView();
    return `Direct Wazero execution (${skillName}) · Zero LLM:\n${prettyJSON(res?.objective ? { objective_id: res.objective.objective_id, status: res.objective.status, failure_reason: res.objective.failure_reason, nodes: res.nodes } : res)}`;
  }
  if (lower.startsWith("/objective ")) {
    const body = txt.slice(11).trim();
    const [titlePart, skillPart] = body.split("|").map((s) => s.trim());
    if (!titlePart || !skillPart) throw new Error("Usage: /objective <Title> | <skill-name> [json]");
    const sp = skillPart.search(/\s/);
    const skillName = sp > 0 ? skillPart.slice(0, sp) : skillPart;
    const rawPayload = sp > 0 ? skillPart.slice(sp + 1).trim() : "{}";
    const res = await apiPost("/api/operations/objectives/create", {
      title: titlePart,
      goal: titlePart,
      initial_dag: { nodes: [{ node_id: "step_1", name: skillName, capability: skillName, target: skillName, action_kind: "wasm_skill", static_input: JSON.parse(rawPayload || "{}") }] },
    });
    await syncCoreState();
    renderCurrentView();
    return `Deterministic Objective created (Zero LLM):\nID: ${res?.objective?.objective_id || "created"}\nStatus: ${res?.objective?.status || "submitted"}`;
  }
  return `Deterministic mode (Zero-LLM) supports direct Trust Kernel commands:\n• /status — Live node, objectives & ledger posture\n• /audit — Verify Ed25519 Dual-Sink chain\n• /skills — List verified WASM capabilities\n• /approvals · /revocations · /config\n• /run <skill> [json] — Execute skill directly in Wazero\n• /objective <Title> | <skill> [json] — Run deterministic DAG\n\nSwitch to "Cognitive · LLM" above for natural-language planning.`;
}

async function sendLLMPopupPrompt(userText) {
  if (!userText || state.llmPopupSending) return;
  const ctx = getActiveViewContext();
  state.llmPopupSending = true;
  const isDirect = state.llmPopupRoute === "direct" || userText.trim().startsWith("/");
  state.llmPopupTurns.push({ role: "user", text: userText, ctxLabel: isDirect ? "Zero-LLM" : ctx.label });
  renderLLMPopupFeed();

  try {
    if (isDirect) {
      const reply = await runDirectDeterministicCommand(userText);
      state.llmPopupTurns.push({ role: "assistant", text: reply, ctxLabel: "Kernel · Direct" });
    } else {
      if (!state.activeSessionId) {
        const created = await apiPost("/api/intelligence/sessions/create", { title: `Contextual: ${ctx.label}`.slice(0, 48) });
        if (created?.session?.session_id) {
          state.sessions.unshift(created.session);
          state.activeSessionId = created.session.session_id;
        }
      }
      const resp = await apiPost("/api/intelligence/converse", {
        session_id: state.activeSessionId,
        message: `${ctx.promptPrefix}\n\n${userText}`,
        plan_mode: $("llm-popup-mode").value,
      });
      state.lastConverseResp = resp;
      state.llmPopupPendingPlan = resp?.pending_plan || resp?.plan || null;
      const reply = resp?.assistant_message || (state.llmPopupPendingPlan ? "ExecutionPlan generated — review and authorize below." : "Request processed by Trust Kernel.");
      state.llmPopupTurns.push({ role: "assistant", text: reply, ctxLabel: "Cognitive · LLM" });
      await syncCoreState();
    }
  } catch (err) {
    state.llmPopupTurns.push({ role: "assistant", text: `Trust Kernel response: ${err.message}`, ctxLabel: "Notice" });
  } finally {
    state.llmPopupSending = false;
    renderLLMPopupFeed();
  }
}

async function resolvePopupPlan(approved) {
  const plan = state.llmPopupPendingPlan;
  if (!plan) return;
  try {
    const resp = await apiPost("/api/intelligence/resolve-plan", {
      session_id: state.activeSessionId, plan_id: plan.plan_id, approved,
    });
    state.llmPopupPendingPlan = null;
    state.llmPopupTurns.push({ role: "assistant", text: resp?.assistant_message || (approved ? "Plan approved & executed." : "Plan rejected."), ctxLabel: "PlanGate" });
    await syncCoreState();
    renderLLMPopupFeed();
    renderCurrentView();
  } catch (err) {
    showToast(err.message, "error");
  }
}

// ---------- 1. OVERVIEW (Decluttered, Quiet Executive Posture) ----------
function renderOverview() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  const activeCount = state.objectives.filter((o) => ["running", "planning", "paused_hitl", "reconciliation_required"].includes(String(o.status).toLowerCase())).length;
  const completedCount = state.objectives.filter((o) => String(o.status).toLowerCase() === "completed").length;

  const timeline = [
    ...state.liveEvents.slice(0, 5).map((ev) => ({ seq: "LIVE", kind: ev.kind || "telemetry", summary: ev.event_id || "live event", at: fmtTime(ev.timestamp) })),
    ...state.auditEntries.slice(0, 7).map((e) => ({ seq: `#${e.seq}`, kind: e.kind, summary: e.summary || e.principal_id || "", at: fmtTime(e.timestamp) })),
  ].slice(0, 8);

  return `
    <section class="metric-ribbon">
      <div class="metric-cell">
        <span class="metric-label"><span class="dot ${h.running !== false ? "dot-emerald" : "dot-crimson"}"></span>System Health</span>
        <div class="metric-value">${h.running !== false ? "Healthy" : "Degraded"}</div>
        <span class="metric-sub">${h.airgap_mode ? "Offline Airgap" : "Networked"} · Circuit ${esc(h.cognitive_circuit || "closed")}</span>
      </div>
      <div class="metric-cell">
        <span class="metric-label"><span class="dot dot-sapphire"></span>Objectives</span>
        <div class="metric-value">${state.objectives.length}</div>
        <span class="metric-sub">${activeCount} active · ${completedCount} completed</span>
      </div>
      <div class="metric-cell">
        <span class="metric-label"><span class="dot ${state.approvals.length > 0 ? "dot-amber" : "dot-muted"}"></span>Pending Authority</span>
        <div class="metric-value">${state.approvals.length}</div>
        <span class="metric-sub">${state.approvals.length > 0 ? "Awaiting operator decision" : "No blocked actions"}</span>
      </div>
      <div class="metric-cell">
        <span class="metric-label"><span class="dot ${av.valid !== false ? "dot-emerald" : "dot-crimson"}"></span>Audit Ledger</span>
        <div class="metric-value">#${av.last_seq || h.audit_entries || 0}</div>
        <span class="metric-sub">${av.valid !== false ? "Ed25519 Dual-Sink OK" : "Verification required"}</span>
      </div>
    </section>

    <div class="grid-2">
      <section class="panel">
        <div class="panel-header">
          <h3>Objectives</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-obj">All objectives →</button>
        </div>
        <div class="panel-body-flush table-wrap">
          ${state.objectives.length === 0 ? `
            <div class="empty-state">
              <strong>No objectives recorded</strong>
              Click <b>+ New Objective</b> or open <b>Ask Vraxter</b> to delegate verifiable work.
            </div>
          ` : `
            <table class="data-table">
              <thead><tr><th>Objective</th><th>Status</th><th>Plan</th><th>Updated</th></tr></thead>
              <tbody>
                ${state.objectives.slice(0, 7).map((o) => `
                  <tr class="clickable" data-open-obj="${esc(o.objective_id)}">
                    <td><strong>${esc(o.title || o.objective_id)}</strong><div class="mono muted fs-xs">${esc(shortHash(o.objective_id, 18))}</div></td>
                    <td>${statusPill(o.status)}</td>
                    <td class="mono muted">v${o.active_plan_version || 1}</td>
                    <td class="mono muted fs-xs">${fmtTime(o.updated_at)}</td>
                  </tr>
                `).join("")}
              </tbody>
            </table>
          `}
        </div>
      </section>

      <section class="panel">
        <div class="panel-header">
          <h3>${state.approvals.length > 0 ? "Pending Approvals" : "Recent Activity"}</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-audit">Audit log →</button>
        </div>
        <div class="panel-body">
          ${state.approvals.length > 0 ? state.approvals.slice(0, 3).map((t) => `
            <div class="approval-card">
              <div class="row-between mb-xs">
                <strong class="mono fs-sm">${esc(shortHash(t.approval_id, 18))}</strong>
                ${statusPill(t.state || "pending")}
              </div>
              <div class="secondary fs-sm mb-sm">${esc(t.skill_name || t.capability || "Protected Operation")} — ${esc(t.rationale || t.reason || "Policy escalation")}</div>
              <button class="btn btn-sm btn-copper" data-inspect-approval="${esc(t.approval_id)}">Review</button>
            </div>
          `).join("") : ""}
          ${timeline.length === 0 ? `<div class="empty-state"><strong>No events yet</strong></div>` : `
            <div class="timeline">
              ${timeline.map((ev) => `
                <div class="timeline-item">
                  <span class="timeline-seq">${esc(ev.seq)}</span>
                  <div class="timeline-body">
                    <strong>${esc(ev.kind)}</strong>
                    <span>${esc(ev.summary)}</span>
                  </div>
                  <span class="mono muted fs-2xs">${esc(ev.at)}</span>
                </div>
              `).join("")}
            </div>
          `}
        </div>
      </section>
    </div>
  `;
}

function bindOverviewEvents() {
  $("ov-all-obj")?.addEventListener("click", () => navigate("objectives"));
  $("ov-all-audit")?.addEventListener("click", () => { state.evidenceTab = "ledger"; navigate("evidence"); });
  document.querySelectorAll("[data-open-obj]").forEach((el) => {
    el.addEventListener("click", () => openObjective(el.dataset.openObj));
  });
  document.querySelectorAll("[data-inspect-approval]").forEach((el) => {
    el.addEventListener("click", () => openApprovalDrawer(el.dataset.inspectApproval));
  });
}

// ---------- 2. OBJECTIVES (List + 5-Tab Detail + Interactive DAG + Plan v1/v2) ----------
async function openObjective(id) {
  state.selectedObjectiveId = id;
  state.objectiveTab = "overview";
  state.selectedDagNodeId = null;
  await loadObjectiveDetail(id);
  navigate("objectives");
}

async function loadObjectiveDetail(id) {
  try {
    state.objectiveDetail = await apiGet(`/api/operations/objectives/get?objective_id=${encodeURIComponent(id)}`);
    const plans = state.objectiveDetail?.plans || [];
    state.selectedPlanVersion = plans.length > 0 ? plans[plans.length - 1].plan_version : null;
    updateLLMPopupContext();
  } catch (err) {
    showToast(`Failed to load Objective ${id}: ${err.message}`, "error");
    state.objectiveDetail = null;
  }
}

function renderObjectives() {
  if (state.selectedObjectiveId && state.objectiveDetail) return renderObjectiveDetail();
  const filtered = state.objectives.filter((o) => {
    if (state.objectiveFilter !== "all" && String(o.status).toLowerCase() !== state.objectiveFilter) return false;
    if (state.objectiveSearch) {
      const q = state.objectiveSearch.toLowerCase();
      return String(o.title || "").toLowerCase().includes(q) || String(o.objective_id || "").toLowerCase().includes(q);
    }
    return true;
  });

  const statuses = ["all", "running", "paused_hitl", "completed", "failed", "aborted"];
  return `
    <div class="toolbar">
      <div class="toolbar-group toolbar-wrap">
        ${statuses.map((st) => `
          <button class="btn btn-sm ${state.objectiveFilter === st ? "btn-copper" : "btn-ghost"}" data-obj-filter="${st}">
            ${esc(st.replace(/_/g, " "))}
          </button>
        `).join("")}
      </div>
      <div class="toolbar-group">
        <input id="obj-search" type="text" value="${esc(state.objectiveSearch)}" placeholder="Filter objectives..." class="w-md">
      </div>
    </div>

    <section class="panel">
      <div class="panel-body-flush table-wrap">
        ${filtered.length === 0 ? `
          <div class="empty-state">
            <strong>No matching objectives</strong>
            Use <b>+ New Objective</b> to submit a deterministic DAG or goal-driven workflow.
          </div>
        ` : `
          <table class="data-table">
            <thead><tr><th>Objective</th><th>Status</th><th>Requested By</th><th>Plan</th><th>Updated</th></tr></thead>
            <tbody>
              ${filtered.map((o) => `
                <tr class="clickable" data-open-obj="${esc(o.objective_id)}">
                  <td><strong>${esc(o.title || "(untitled)")}</strong><div class="mono muted fs-xs">${esc(o.objective_id)}</div></td>
                  <td>${statusPill(o.status)}</td>
                  <td class="mono muted">${esc(o.requested_by || "—")}</td>
                  <td class="mono muted">v${o.active_plan_version || 1}</td>
                  <td class="mono muted fs-xs">${fmtTime(o.updated_at)}</td>
                </tr>
              `).join("")}
            </tbody>
          </table>
        `}
      </div>
    </section>
  `;
}

function renderObjectiveDetail() {
  const res = state.objectiveDetail;
  const o = res.objective || {};
  const plans = res.plans || [];
  const nodes = res.nodes || [];
  const criteria = res.criteria_results || [];
  const ev = res.evidence || null;
  const nonTerminal = !["completed", "failed", "aborted"].includes(String(o.status).toLowerCase());

  const tabs = [
    ["overview", "Overview"],
    ["plan", `Execution Plan (${plans.length})`],
    ["activity", "Activity"],
    ["evidence", "Evidence"],
    ["config", "Provenance"],
  ];

  let tabContent = "";
  if (state.objectiveTab === "overview") {
    tabContent = `
      <div class="grid-2">
        <section class="panel">
          <div class="panel-header"><h3>Goal &amp; Status</h3>${statusPill(o.status)}</div>
          <div class="panel-body">
            <p class="mt-0 secondary">${esc(o.goal || "No goal description.")}</p>
            ${o.failure_reason ? `<div class="inline-error mb-sm">${esc(o.failure_reason)}</div>` : ""}
            <div class="kv-grid">
              <span class="kv-key">Objective ID</span><span class="kv-val mono">${esc(o.objective_id)}</span>
              <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(o.requested_by || "—")}</span>
              <span class="kv-key">Policy</span><span class="kv-val mono">${esc(o.termination_policy || "fail_fast")}</span>
              <span class="kv-key">Active Plan</span><span class="kv-val mono">v${o.active_plan_version || 1}</span>
              <span class="kv-key">Updated</span><span class="kv-val mono">${fmtTime(o.updated_at)}</span>
            </div>
          </div>
        </section>
        <section class="panel">
          <div class="panel-header"><h3>Acceptance Criteria</h3></div>
          <div class="panel-body">
            ${criteria.length === 0 ? `<div class="muted fs-sm">Success determined by verified DAG completion.</div>` : criteria.map((c) => `
              <div class="row-start pad-row">
                <div><strong>${esc(c.description || c.id)}</strong>${c.detail ? `<div class="muted fs-xs">${esc(c.detail)}</div>` : ""}</div>
                ${statusPill(c.passed ? "completed" : "failed")}
              </div>
            `).join("")}
          </div>
        </section>
      </div>
    `;
  } else if (state.objectiveTab === "plan") {
    const activePlan = plans.find((p) => p.plan_version === state.selectedPlanVersion) || plans[plans.length - 1];
    const planNodes = activePlan ? nodes.filter((n) => n.plan_version === activePlan.plan_version) : nodes;
    const prevPlan = activePlan && plans.length > 1 ? plans.find((p) => p.plan_version === activePlan.plan_version - 1) : null;
    tabContent = `
      ${plans.length > 1 ? `
        <div class="plan-compare-grid">
          ${plans.map((p) => `
            <div class="plan-ver-card ${p.plan_version === activePlan?.plan_version ? "selected" : ""}" data-select-plan="${p.plan_version}">
              <div class="row-between"><strong class="mono">Plan v${p.plan_version}</strong>${statusPill(p.workflow_status)}</div>
              <div class="metric-value kpi-num-md">${(p.dag?.nodes || []).length} <span class="muted fs-xs fw-norm">nodes</span></div>
              <div class="mono muted fs-2xs">${esc(shortHash(p.plan_hash, 14))}</div>
            </div>
          `).join("")}
        </div>
        ${prevPlan ? renderPlanDiffBanner(prevPlan, activePlan) : ""}
      ` : ""}
      ${renderInteractiveDAGSection(activePlan, planNodes)}
    `;
  } else if (state.objectiveTab === "activity") {
    tabContent = `
      <section class="panel">
        <div class="panel-header"><h3>Execution Timeline</h3></div>
        <div class="panel-body">
          <div class="timeline">
            ${nodes.map((n) => `
              <div class="timeline-item">
                <span class="timeline-seq">NODE</span>
                <div class="timeline-body"><strong>${esc(n.node_id)} — ${esc(n.status)}</strong><span>Attempts: ${n.attempts || 1}${n.error ? ` · ${esc(n.error)}` : ""}</span></div>
                <span class="mono muted fs-2xs">${fmtTime(n.completed_at || n.updated_at)}</span>
              </div>
            `).join("") || `<div class="muted fs-sm">No node transitions recorded.</div>`}
          </div>
        </div>
      </section>
    `;
  } else if (state.objectiveTab === "evidence") {
    tabContent = renderEvidenceCard(ev, o.objective_id);
  } else if (state.objectiveTab === "config") {
    const activePlan = plans[plans.length - 1] || {};
    tabContent = `
      <section class="panel">
        <div class="panel-header"><h3>Cryptographic Provenance</h3></div>
        <div class="panel-body">
          <div class="kv-grid">
            <span class="kv-key">Plan Hash</span><span class="kv-val mono">${esc(activePlan.plan_hash || "—")}</span>
            <span class="kv-key">Policy Hash</span><span class="kv-val mono">${esc(activePlan.policy_hash || ev?.policy_hash || "—")}</span>
            <span class="kv-key">Context Hash</span><span class="kv-val mono">${esc(activePlan.execution_context_hash || ev?.execution_context_hash || "—")}</span>
            <span class="kv-key">Config Hash</span><span class="kv-val mono">${esc(activePlan.config_hash || ev?.config_hash || "—")}</span>
          </div>
        </div>
      </section>
    `;
  }

  return `
    <div class="toolbar">
      <div class="toolbar-group">
        <button id="btn-back-objs" class="btn btn-sm btn-ghost">← Back</button>
        <strong class="fs-lg">${esc(o.title || o.objective_id)}</strong>
        ${statusPill(o.status)}
      </div>
      <div class="toolbar-group">
        ${nonTerminal ? `
          <button id="btn-resume-obj" class="btn btn-sm btn-emerald">Resume</button>
          <button id="btn-abort-obj" class="btn btn-sm btn-crimson">Abort</button>
        ` : ""}
        <button id="btn-verify-obj-ev" class="btn btn-sm btn-copper">Verify Evidence</button>
      </div>
    </div>
    <div class="tabs-bar">
      ${tabs.map(([id, label]) => `<button class="tab-btn ${state.objectiveTab === id ? "active" : ""}" data-obj-tab="${id}">${esc(label)}</button>`).join("")}
    </div>
    ${tabContent}
  `;
}

function renderPlanDiffBanner(prev, curr) {
  const prevIds = new Set((prev.dag?.nodes || []).map((n) => n.node_id || n.id));
  const currIds = new Set((curr.dag?.nodes || []).map((n) => n.node_id || n.id));
  const added = [...currIds].filter((id) => !prevIds.has(id));
  const removed = [...prevIds].filter((id) => !currIds.has(id));
  return `
    <div class="panel mb-md panel-copper-left">
      <div class="panel-body row-gap-lg fs-sm">
        <strong>Plan v${prev.plan_version} → v${curr.plan_version}</strong>
        <span class="text-emerald">+${added.length} added</span>
        <span class="text-crimson">-${removed.length} removed</span>
      </div>
    </div>
  `;
}

function renderInteractiveDAGSection(plan, nodeRecords) {
  const specNodes = (plan?.dag?.nodes || []).map((n) => ({
    ...n,
    _id: n.node_id || n.id || "node",
    _cap: n.capability || n.name || n.skill_name || n.target || "skill",
  }));
  const recMap = Object.fromEntries((nodeRecords || []).map((r) => [r.node_id, r]));
  if (specNodes.length === 0) return `<section class="panel"><div class="empty-state"><strong>No DAG nodes in this plan</strong></div></section>`;

  const levels = {};
  const assignLevel = (id, seen = new Set()) => {
    if (levels[id] != null) return levels[id];
    if (seen.has(id)) return 0;
    seen.add(id);
    const n = specNodes.find((x) => x._id === id);
    const deps = n?.depends_on || [];
    const lvl = deps.length === 0 ? 0 : Math.max(...deps.map((d) => assignLevel(d, seen) + 1));
    levels[id] = lvl;
    return lvl;
  };
  specNodes.forEach((n) => assignLevel(n._id));

  const cols = {};
  specNodes.forEach((n) => { (cols[levels[n._id] || 0] = cols[levels[n._id] || 0] || []).push(n); });

  const nodeW = 186, nodeH = 62, gapX = 64, gapY = 20;
  const pos = {};
  let maxCol = 0, maxRow = 0;
  Object.entries(cols).forEach(([lvlStr, list]) => {
    const lvl = Number(lvlStr);
    maxCol = Math.max(maxCol, lvl);
    maxRow = Math.max(maxRow, list.length);
    list.forEach((n, idx) => { pos[n._id] = { x: 18 + lvl * (nodeW + gapX), y: 18 + idx * (nodeH + gapY) }; });
  });

  const svgW = Math.max(580, (maxCol + 1) * (nodeW + gapX) + 36);
  const svgH = Math.max(180, maxRow * (nodeH + gapY) + 36);

  let edgesSVG = "";
  specNodes.forEach((n) => {
    (n.depends_on || []).forEach((dep) => {
      const a = pos[dep], b = pos[n._id];
      if (!a || !b) return;
      const x1 = a.x + nodeW, y1 = a.y + nodeH / 2, x2 = b.x, y2 = b.y + nodeH / 2, mx = (x1 + x2) / 2;
      edgesSVG += `<path d="M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}" fill="none" stroke="var(--accent-sapphire)" stroke-width="1.4" stroke-opacity="0.65" />`;
    });
  });

  const selectedId = state.selectedDagNodeId || specNodes[0]._id;
  let nodesSVG = "";
  specNodes.forEach((n) => {
    const p = pos[n._id];
    const rec = recMap[n._id] || {};
    const st = String(rec.status || "pending").toLowerCase();
    let stroke = "var(--border-panel)", led = "var(--text-muted)";
    if (st === "succeeded" || st === "completed") { stroke = "var(--led-emerald)"; led = "var(--led-emerald)"; }
    else if (st === "failed" || st === "denied") { stroke = "var(--led-crimson)"; led = "var(--led-crimson)"; }
    else if (st === "paused_hitl" || st === "running") { stroke = "var(--led-amber)"; led = "var(--led-amber)"; }
    if (n._id === selectedId) stroke = "var(--copper-light)";

    nodesSVG += `
      <g class="dag-node" data-dag-node="${esc(n._id)}" transform="translate(${p.x},${p.y})">
        <rect width="${nodeW}" height="${nodeH}" rx="5" fill="var(--bg-panel)" stroke="${stroke}" stroke-width="${n._id === selectedId ? 1.8 : 1.1}" />
        <circle cx="13" cy="17" r="3.5" fill="${led}" />
        <text x="24" y="21" fill="var(--text-primary)" font-family="var(--font-mono)" font-size="11" font-weight="500">${esc(shortHash(n._id, 18))}</text>
        <text x="13" y="38" fill="var(--copper-light)" font-family="var(--font-mono)" font-size="10">${esc(shortHash(n._cap, 22))}</text>
        <text x="13" y="52" fill="var(--text-muted)" font-family="var(--font-mono)" font-size="9">${esc(st.toUpperCase())}</text>
      </g>
    `;
  });

  const selSpec = specNodes.find((x) => x._id === selectedId) || specNodes[0];
  const selRec = recMap[selSpec._id] || {};

  return `
    <div class="grid-2">
      <section class="panel">
        <div class="panel-header"><h3>Workflow DAG (v${plan?.plan_version || 1})</h3><span class="mono muted fs-xs">${specNodes.length} nodes</span></div>
        <div class="panel-body"><div class="dag-canvas"><svg width="${svgW}" height="${svgH}" viewBox="0 0 ${svgW} ${svgH}">${edgesSVG}${nodesSVG}</svg></div></div>
      </section>
      <section class="panel">
        <div class="panel-header"><h3>Node: <span class="mono">${esc(selSpec._id)}</span></h3>${statusPill(selRec.status || "pending")}</div>
        <div class="panel-body">
          <div class="kv-grid mb-sm">
            <span class="kv-key">Capability</span><span class="kv-val mono">${esc(selSpec._cap)}</span>
            <span class="kv-key">Depends On</span><span class="kv-val mono">${(selSpec.depends_on || []).join(", ") || "root"}</span>
            <span class="kv-key">Attempts</span><span class="kv-val mono">${selRec.attempts ?? 0}</span>
          </div>
          ${selRec.error ? `<div class="inline-error mb-sm">${esc(selRec.error)}</div>` : ""}
          <div class="eyebrow mb-xs">Output</div>
          <pre class="code-block code-md">${esc(prettyJSON(selRec.output || {}))}</pre>
        </div>
      </section>
    </div>
  `;
}

function bindObjectivesEvents() {
  document.querySelectorAll("[data-obj-filter]").forEach((b) => {
    b.addEventListener("click", () => { state.objectiveFilter = b.dataset.objFilter; renderCurrentView(); });
  });
  $("obj-search")?.addEventListener("input", (e) => { state.objectiveSearch = e.target.value; renderCurrentView(); });
  document.querySelectorAll("[data-open-obj]").forEach((el) => {
    el.addEventListener("click", () => openObjective(el.dataset.openObj));
  });
  $("btn-back-objs")?.addEventListener("click", () => { state.selectedObjectiveId = null; state.objectiveDetail = null; updateLLMPopupContext(); renderCurrentView(); });
  document.querySelectorAll("[data-obj-tab]").forEach((b) => {
    b.addEventListener("click", () => { state.objectiveTab = b.dataset.objTab; renderCurrentView(); });
  });
  document.querySelectorAll("[data-select-plan]").forEach((el) => {
    el.addEventListener("click", () => { state.selectedPlanVersion = Number(el.dataset.selectPlan); state.selectedDagNodeId = null; renderCurrentView(); });
  });
  document.querySelectorAll("[data-dag-node]").forEach((el) => {
    el.addEventListener("click", () => { state.selectedDagNodeId = el.dataset.dagNode; renderCurrentView(); });
  });
  $("btn-resume-obj")?.addEventListener("click", async () => {
    try { await apiPost("/api/operations/objectives/resume", { objective_id: state.selectedObjectiveId }); showToast("Objective resumed.", "ok"); await syncCoreState(); await loadObjectiveDetail(state.selectedObjectiveId); renderCurrentView(); } catch (e) { showToast(e.message, "error"); }
  });
  $("btn-abort-obj")?.addEventListener("click", async () => {
    try { await apiPost("/api/operations/objectives/abort", { objective_id: state.selectedObjectiveId, reason: "Aborted from console" }); showToast("Objective aborted.", "ok"); await syncCoreState(); await loadObjectiveDetail(state.selectedObjectiveId); renderCurrentView(); } catch (e) { showToast(e.message, "error"); }
  });
  $("btn-verify-obj-ev")?.addEventListener("click", async () => { await verifyEvidenceFor(state.selectedObjectiveId); state.objectiveTab = "evidence"; renderCurrentView(); });
  bindEvidenceCardButtons();
}

// ---------- 3. WORKFLOWS ----------
function renderWorkflows() {
  const detail = state.objectiveDetail;
  const activePlan = detail?.plans?.[detail.plans.length - 1];
  const planNodes = activePlan ? (detail.nodes || []).filter((n) => n.plan_version === activePlan.plan_version) : [];

  return `
    <div class="toolbar">
      <div class="toolbar-group">
        <select id="wf-obj-select" class="w-lg">
          <option value="">Select persisted Objective workflow...</option>
          ${state.objectives.map((o) => `<option value="${esc(o.objective_id)}" ${o.objective_id === state.selectedObjectiveId ? "selected" : ""}>${esc(o.title || o.objective_id)} [${esc(o.status)}]</option>`).join("")}
        </select>
      </div>
    </div>
    ${detail && activePlan ? renderInteractiveDAGSection(activePlan, planNodes) : `
      <section class="panel"><div class="empty-state"><strong>Select an Objective to inspect its DAG</strong>Nodes, dependencies, and outputs appear here once selected.</div></section>
    `}
  `;
}

function bindWorkflowsEvents() {
  $("wf-obj-select")?.addEventListener("change", async (e) => {
    const id = e.target.value;
    if (!id) { state.selectedObjectiveId = null; state.objectiveDetail = null; renderCurrentView(); return; }
    state.selectedObjectiveId = id;
    state.selectedDagNodeId = null;
    await loadObjectiveDetail(id);
    renderCurrentView();
  });
  document.querySelectorAll("[data-dag-node]").forEach((el) => {
    el.addEventListener("click", () => { state.selectedDagNodeId = el.dataset.dagNode; renderCurrentView(); });
  });
}

// ---------- 4. INTELLIGENCE WORKSPACE ----------
async function loadSession(id) {
  state.activeSessionId = id;
  try {
    const resp = await apiGet(`/api/intelligence/sessions/get?session_id=${encodeURIComponent(id)}`);
    state.activeSession = resp?.session || null;
  } catch (e) { showToast(`Session load failed: ${e.message}`, "error"); }
}

function renderIntelligence() {
  const cog = state.config?.cognitive || {};
  const airgap = state.health?.airgap_mode;
  const turns = state.activeSession?.turns || [];
  const plan = state.lastConverseResp?.pending_plan || state.lastConverseResp?.plan || null;
  const showRail = state.showIntelSessions || state.showIntelContext;

  return `
    <div class="intel-shell">
      <div class="toolbar mb-xs">
        <div class="toolbar-group">
          <button type="button" id="btn-toggle-sessions" class="btn btn-sm ${state.showIntelSessions ? "btn-copper" : "btn-ghost"}">
            ${state.showIntelSessions ? "Hide Sessions" : "Show Sessions"}
          </button>
          <button type="button" id="btn-toggle-context" class="btn btn-sm ${state.showIntelContext ? "btn-copper" : "btn-ghost"}">
            ${state.showIntelContext ? "Hide PlanGate & Context" : "Show PlanGate & Context"}
          </button>
        </div>
        <span class="pill ${cog.enabled ? "pill-copper" : "pill-sapphire"}">${cog.enabled ? esc(`${cog.provider || "local"} · ${cog.model || "model"}`) : "Deterministic (Zero-LLM)"}</span>
      </div>

      <div class="intel-stage">
        <!-- Centered 50% Width Conversation Pane -->
        <div class="intel-chat-col">
          <div class="panel-header">
            <h3>${esc(state.activeSession?.title || "Conversation")}</h3>
            <span class="mono muted fs-xs">PlanGate · PolicyGate</span>
          </div>
          <div id="chat-feed" class="chat-feed">
            ${turns.length === 0 ? `
              <div class="empty-state"><strong>Express an operational goal or run a direct command</strong>All proposals pass through PlanGate and PolicyGate before execution.</div>
            ` : turns.map((t) => `
              <div class="chat-turn ${String(t.role).toLowerCase() === "user" ? "user" : ""}">
                <div class="chat-turn-hdr"><span>${String(t.role).toLowerCase() === "user" ? "OPERATOR" : "═(●)═ VRAXTER"}</span><span>${fmtTime(t.timestamp)}</span></div>
                <div class="chat-turn-body">${esc(t.content || "")}</div>
              </div>
            `).join("")}
          </div>
          <form id="intel-form" class="chat-composer">
            <textarea id="intel-input" rows="2" placeholder="Describe an objective, investigation, or operational query..."></textarea>
            <div class="chat-composer-row">
              <select id="intel-plan-mode" class="select-compact">
                <option value="plan_first">PlanGate: Review plan</option>
                <option value="auto">PlanGate: Auto</option>
              </select>
              <div class="flex-1"></div>
              <button type="submit" class="btn btn-sm btn-copper">Send</button>
            </div>
          </form>
        </div>

        <!-- Stacked Collapsible Side Rail: Sessions (Top) + PlanGate & Context (Bottom) -->
        ${showRail ? `
          <div class="intel-rail">
            ${state.showIntelSessions ? `
              <section class="panel intel-rail-sessions">
                <div class="panel-header">
                  <h3>Sessions</h3>
                  <button id="btn-new-session" class="btn btn-sm btn-copper">+ New</button>
                </div>
                <div class="panel-body scroll-y stack-xs">
                  ${state.sessions.length === 0 ? `<div class="muted fs-sm">No sessions yet.</div>` : state.sessions.map((s) => `
                    <button class="nav-item ${s.session_id === state.activeSessionId ? "active" : ""}" data-load-session="${esc(s.session_id)}">
                      <span class="nav-text">${esc(s.title || shortHash(s.session_id, 18))}</span>
                    </button>
                  `).join("")}
                </div>
              </section>
            ` : ""}

            ${state.showIntelContext ? `
              <section class="panel intel-rail-context">
                <div class="panel-header"><h3>PlanGate &amp; Context</h3></div>
                <div class="panel-body scroll-y stack-md">
                  ${plan ? `
                    <div class="approval-card">
                      <span class="eyebrow">PENDING PLAN</span>
                      <p class="secondary fs-sm my-xs">${esc(plan.summary || shortHash(plan.plan_id, 16))}</p>
                      <div class="row-gap mt-sm">
                        <button class="btn btn-sm btn-emerald" id="btn-approve-plan" data-plan-id="${esc(plan.plan_id)}">Approve</button>
                        <button class="btn btn-sm btn-crimson" id="btn-reject-plan" data-plan-id="${esc(plan.plan_id)}">Reject</button>
                      </div>
                    </div>
                  ` : `<div class="muted fs-sm">No pending execution plan.</div>`}
                  <div class="section-sep">
                    <span class="eyebrow mb-sm">CONTEXT</span>
                    <div class="kv-grid">
                      <span class="kv-key">Isolation</span><span class="kv-val mono">${airgap ? "Airgap" : "Hybrid"}</span>
                      <span class="kv-key">Engine</span><span class="kv-val mono">${cog.enabled ? esc(cog.model || "local") : "Zero-LLM"}</span>
                      <span class="kv-key">Skills</span><span class="kv-val mono">${state.skills.length}</span>
                    </div>
                  </div>
                </div>
              </section>
            ` : ""}
          </div>
        ` : ""}
      </div>
    </div>
  `;
}

function bindIntelligenceEvents() {
  $("btn-toggle-sessions")?.addEventListener("click", () => { state.showIntelSessions = !state.showIntelSessions; renderCurrentView(); });
  $("btn-toggle-context")?.addEventListener("click", () => { state.showIntelContext = !state.showIntelContext; renderCurrentView(); });
  $("btn-new-session")?.addEventListener("click", async () => {
    try {
      const resp = await apiPost("/api/intelligence/sessions/create", { title: `Session ${new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}` });
      if (resp?.session?.session_id) { state.sessions.unshift(resp.session); await loadSession(resp.session.session_id); renderCurrentView(); }
    } catch (e) { showToast(e.message, "error"); }
  });
  document.querySelectorAll("[data-load-session]").forEach((b) => {
    b.addEventListener("click", async () => { await loadSession(b.dataset.loadSession); renderCurrentView(); });
  });
  $("intel-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const msg = $("intel-input").value.trim();
    if (!msg) return;
    try {
      if (!state.activeSessionId) {
        const created = await apiPost("/api/intelligence/sessions/create", { title: msg.slice(0, 38) });
        if (created?.session?.session_id) { state.sessions.unshift(created.session); state.activeSessionId = created.session.session_id; }
      }
      state.lastConverseResp = await apiPost("/api/intelligence/converse", {
        session_id: state.activeSessionId, message: msg, plan_mode: $("intel-plan-mode").value,
      });
      $("intel-input").value = "";
      await loadSession(state.activeSessionId);
      await syncCoreState();
      renderCurrentView();
    } catch (err) { showToast(err.message, "error"); }
  });
  $("btn-approve-plan")?.addEventListener("click", (e) => resolveIntelPlan(e.target.dataset.planId, true));
  $("btn-reject-plan")?.addEventListener("click", (e) => resolveIntelPlan(e.target.dataset.planId, false));
}

async function resolveIntelPlan(planId, approved) {
  try {
    state.lastConverseResp = await apiPost("/api/intelligence/resolve-plan", { session_id: state.activeSessionId, plan_id: planId, approved });
    showToast(approved ? "Plan approved." : "Plan rejected.", "ok");
    await loadSession(state.activeSessionId);
    await syncCoreState();
    renderCurrentView();
  } catch (e) { showToast(e.message, "error"); }
}

// ---------- 5. SECURITY OPERATIONS ----------
function renderSecOps() {
  const securityAudit = state.auditEntries.filter((e) => /policy|deny|revoke|approval|break_glass|skill/i.test(e.kind || ""));
  return `
    <div class="grid-even">
      <section class="panel">
        <div class="panel-header">
          <h3>Offline Playbooks</h3>
          <div class="toolbar-group">
            <input id="pb-search" type="text" placeholder="Search..." class="w-xs">
            <button id="btn-pb-search" class="btn btn-sm btn-ghost">Search</button>
          </div>
        </div>
        <div class="panel-body">
          ${state.playbooks.length === 0 ? `<div class="empty-state"><strong>No playbooks indexed</strong>Promote resolved sessions to build verified offline runbooks.</div>` : state.playbooks.map((pb) => `
            <div class="pad-row">
              <div class="row-between"><strong>${esc(pb.title)}</strong><span class="mono muted fs-xs">${esc(shortHash(pb.playbook_id, 10))}</span></div>
              <div class="secondary fs-sm mt-xs">${esc(pb.resolution || "")}</div>
            </div>
          `).join("")}
        </div>
      </section>

      <section class="panel">
        <div class="panel-header"><h3>Security Authority Events</h3></div>
        <div class="panel-body">
          ${securityAudit.length === 0 ? `<div class="empty-state"><strong>No policy escalations recorded</strong>External findings arrive only via verified Operational Skills.</div>` : `
            <div class="timeline">
              ${securityAudit.slice(0, 8).map((e) => `
                <div class="timeline-item">
                  <span class="timeline-seq">#${e.seq}</span>
                  <div class="timeline-body"><strong>${esc(e.kind)}</strong><span>${esc(e.summary)}</span></div>
                  <span class="mono muted fs-2xs">${fmtTime(e.timestamp)}</span>
                </div>
              `).join("")}
            </div>
          `}
        </div>
      </section>
    </div>
  `;
}

function bindSecOpsEvents() {
  $("btn-pb-search")?.addEventListener("click", async () => {
    try {
      const resp = await apiGet(`/api/intelligence/playbooks?q=${encodeURIComponent($("pb-search").value.trim())}`);
      state.playbooks = resp?.playbooks || [];
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
}

// ---------- 6. INFRASTRUCTURE ----------
function renderInfrastructure() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  return `
    <div class="grid-even">
      <section class="panel">
        <div class="panel-header"><h3>Local Node</h3>${statusPill(h.running !== false ? "healthy" : "error")}</div>
        <div class="panel-body">
          <div class="kv-grid">
            <span class="kv-key">Scope</span><span class="kv-val mono">${esc(h.tenant_id || "default")} / ${esc(h.vertical_id || "secops")}</span>
            <span class="kv-key">Isolation</span><span class="kv-val mono">${h.airgap_mode ? "Strict Offline Airgap" : "Hybrid"}</span>
            <span class="kv-key">Audit Chain</span><span class="kv-val mono">#${av.last_seq || h.audit_entries || 0} · ${av.dual_sink_consistent !== false ? "Consistent" : "Drift"}</span>
            <span class="kv-key">Circuit</span><span class="kv-val">${statusPill(h.cognitive_circuit || "closed")}</span>
            <span class="kv-key">Transport</span><span class="kv-val mono">gRPC UDS / mTLS 1.3</span>
          </div>
        </div>
      </section>

      <section class="panel">
        <div class="panel-header">
          <h3>Topology Blast Radius</h3>
          <div class="toolbar-group">
            <input id="topo-root" type="text" value="edge-gw-01" placeholder="Root node" class="w-xs">
            <input id="topo-depth" type="number" value="3" min="1" max="8" class="w-num">
            <button id="btn-topo-query" class="btn btn-sm btn-copper">Query</button>
          </div>
        </div>
        <div class="panel-body">
          ${!state.blastRadius ? `<div class="empty-state"><strong>Query TopologyStore</strong>Inspect BFS reachability and asset drift from any root node.</div>` : renderTopologyGraph(state.blastRadius)}
        </div>
      </section>
    </div>
  `;
}

function renderTopologyGraph(br) {
  const nodes = br.nodes || [], edges = br.edges || [];
  if (nodes.length === 0) return `<div class="muted fs-sm">No nodes found for <code>${esc(br.root_node_id)}</code>.</div>`;
  const r = 78, cx = 230, cy = 110, pos = {};
  nodes.forEach((n, i) => {
    if (i === 0) pos[n.node_id] = { x: cx, y: cy };
    else {
      const ang = ((i - 1) / Math.max(nodes.length - 1, 1)) * Math.PI * 2;
      pos[n.node_id] = { x: cx + Math.cos(ang) * r * 1.4, y: cy + Math.sin(ang) * r };
    }
  });
  const edgesSVG = edges.map((e) => {
    const a = pos[e.src_node_id], b = pos[e.dst_node_id];
    return a && b ? `<line x1="${a.x}" y1="${a.y}" x2="${b.x}" y2="${b.y}" stroke="var(--accent-sapphire)" stroke-width="1.4" stroke-opacity="0.65" />` : "";
  }).join("");
  const nodesSVG = nodes.map((n) => {
    const p = pos[n.node_id], col = n.drifted ? "var(--led-amber)" : "var(--led-emerald)";
    return `<g transform="translate(${p.x},${p.y})"><circle r="13" fill="var(--bg-panel)" stroke="${col}" stroke-width="1.8" /><text y="25" text-anchor="middle" fill="var(--text-primary)" font-family="var(--font-mono)" font-size="10">${esc(n.node_id)}</text></g>`;
  }).join("");
  return `<div class="dag-canvas"><svg width="460" height="220" viewBox="0 0 460 220">${edgesSVG}${nodesSVG}</svg></div>`;
}

function bindInfrastructureEvents() {
  $("btn-topo-query")?.addEventListener("click", async () => {
    const root = $("topo-root").value.trim();
    if (!root) return;
    try {
      state.blastRadius = await apiGet(`/api/topology/blast?root=${encodeURIComponent(root)}&depth=${encodeURIComponent($("topo-depth").value || 3)}`);
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
}

// ---------- 7. EVIDENCE & AUDIT (Clean 2-Tab View) ----------
async function openEvidenceForObjective(id) {
  state.selectedObjectiveId = id;
  state.evidenceTab = "explorer";
  try {
    state.evidenceBundle = await apiGet(`/api/evidence/export?objective_id=${encodeURIComponent(id)}`);
    state.evidenceVerify = null;
  } catch (e) { showToast(e.message, "error"); }
  navigate("evidence");
}

async function verifyEvidenceFor(id) {
  try {
    state.evidenceVerify = await apiPost("/api/evidence/verify", { objective_id: id });
    state.evidenceBundle = await apiGet(`/api/evidence/export?objective_id=${encodeURIComponent(id)}`);
    showToast(state.evidenceVerify.signature_valid ? "Ed25519 signature & ledger verified." : "Verification failed.", state.evidenceVerify.signature_valid ? "ok" : "error");
  } catch (e) { showToast(e.message, "error"); }
}

function renderEvidenceCard(ev, objId) {
  if (!ev) {
    return `<section class="panel"><div class="empty-state"><strong>Select an Objective to inspect its signed EvidenceBundle</strong>${objId ? `<button class="btn btn-sm btn-copper mt-sm" data-export-ev="${esc(objId)}">Load Evidence</button>` : ""}</div></section>`;
  }
  const assurance = String(ev.assurance_level || "local_host_key");
  const ver = state.evidenceVerify && state.evidenceVerify.objective_id === ev.objective_id ? state.evidenceVerify : null;

  return `
    <section class="panel">
      <div class="panel-header">
        <div class="row-gap">
          <h3>Bundle <span class="mono">${esc(shortHash(ev.bundle_id, 18))}</span></h3>
          <span class="pill ${assurance === "externally_anchored" ? "pill-emerald" : "pill-amber"}">${esc(assurance)}</span>
        </div>
        <div class="toolbar-group">
          <button class="btn btn-sm ${state.evidenceViewMode === "executive" ? "btn-copper" : "btn-ghost"}" data-ev-mode="executive">Executive</button>
          <button class="btn btn-sm ${state.evidenceViewMode === "technical" ? "btn-copper" : "btn-ghost"}" data-ev-mode="technical">Technical</button>
          <button class="btn btn-sm btn-emerald" data-verify-ev="${esc(ev.objective_id)}">Verify</button>
        </div>
      </div>
      <div class="panel-body">
        ${ver ? `
          <div class="approval-card mb-md ${ver.signature_valid && ver.chain_valid ? "verdict-ok" : "verdict-err"}">
            <strong>${ver.signature_valid && ver.chain_valid ? "Verified (Ed25519 + Dual-Sink Chain)" : "Verification Failed"}</strong>
            <div class="mono muted fs-xs mt-xs">Audit #${ver.audit_seq_range?.[0]}..#${ver.audit_seq_range?.[1]} · ${esc(ver.assurance_level)}</div>
          </div>
        ` : ""}
        ${state.evidenceViewMode === "executive" ? `
          <div class="kv-grid">
            <span class="kv-key">Objective</span><span class="kv-val"><strong>${esc(ev.title)}</strong> — ${esc(ev.goal)}</span>
            <span class="kv-key">Outcome</span><span class="kv-val">${statusPill(ev.final_status)} ${esc(ev.evaluation_summary || ev.failure_reason || "")}</span>
            <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(ev.requested_by || "—")}</span>
            <span class="kv-key">Generated</span><span class="kv-val mono">${fmtTime(ev.generated_at)}</span>
          </div>
        ` : `
          <div class="kv-grid mb-sm">
            <span class="kv-key">Policy Hash</span><span class="kv-val mono">${esc(ev.policy_hash || "—")}</span>
            <span class="kv-key">Config Hash</span><span class="kv-val mono">${esc(ev.config_hash || "—")}</span>
            <span class="kv-key">Signer PubKey</span><span class="kv-val mono">${esc(shortHash(ev.signer_pub_key, 32))}</span>
            <span class="kv-key">Signature</span><span class="kv-val mono">${esc(shortHash(ev.signature, 32))}</span>
          </div>
          <pre class="code-block">${esc(prettyJSON(ev))}</pre>
        `}
      </div>
    </section>
  `;
}

function renderEvidence() {
  const av = state.auditVerify || {};
  return `
    <div class="tabs-bar">
      <button class="tab-btn ${state.evidenceTab === "explorer" ? "active" : ""}" data-ev-tab="explorer">Evidence Explorer</button>
      <button class="tab-btn ${state.evidenceTab === "ledger" ? "active" : ""}" data-ev-tab="ledger">Audit Ledger (#${av.last_seq || 0})</button>
    </div>

    ${state.evidenceTab === "explorer" ? `
      <div class="toolbar">
        <div class="toolbar-group">
          <select id="ev-obj-select" class="w-lg">
            <option value="">Select Objective...</option>
            ${state.objectives.map((o) => `<option value="${esc(o.objective_id)}" ${o.objective_id === state.evidenceBundle?.objective_id ? "selected" : ""}>${esc(o.title || o.objective_id)} [${esc(o.status)}]</option>`).join("")}
          </select>
          <button id="btn-ev-load" class="btn btn-sm btn-copper">Load</button>
        </div>
      </div>
      ${renderEvidenceCard(state.evidenceBundle, state.selectedObjectiveId)}
    ` : `
      <div class="toolbar">
        <div class="toolbar-group">
          <input id="audit-kind" type="text" value="${esc(state.auditKindFilter)}" placeholder="Filter by event kind..." class="w-md">
          <button id="btn-audit-filter" class="btn btn-sm btn-ghost">Query</button>
        </div>
        <button id="btn-verify-chain" class="btn btn-sm btn-emerald">Verify Chain</button>
      </div>
      <section class="panel">
        <div class="panel-body-flush table-wrap">
          <table class="data-table">
            <thead><tr><th>Seq</th><th>Kind</th><th>Principal</th><th>Summary</th><th>Time</th></tr></thead>
            <tbody>
              ${state.auditEntries.map((e) => `
                <tr>
                  <td class="mono muted">#${e.seq}</td>
                  <td><span class="pill pill-sapphire">${esc(e.kind)}</span></td>
                  <td class="mono muted">${esc(e.principal_id || "kernel")}</td>
                  <td>${esc(e.summary)}</td>
                  <td class="mono muted fs-xs">${fmtTime(e.timestamp)}</td>
                </tr>
              `).join("") || `<tr><td colspan="5" class="empty-state">No entries matched.</td></tr>`}
            </tbody>
          </table>
        </div>
      </section>
    `}
  `;
}

function bindEvidenceCardButtons() {
  document.querySelectorAll("[data-ev-mode]").forEach((b) => { b.addEventListener("click", () => { state.evidenceViewMode = b.dataset.evMode; renderCurrentView(); }); });
  document.querySelectorAll("[data-verify-ev]").forEach((b) => { b.addEventListener("click", async () => { await verifyEvidenceFor(b.dataset.verifyEv); renderCurrentView(); }); });
  document.querySelectorAll("[data-export-ev]").forEach((b) => { b.addEventListener("click", async () => { await verifyEvidenceFor(b.dataset.exportEv); renderCurrentView(); }); });
}

function bindEvidenceEvents() {
  document.querySelectorAll("[data-ev-tab]").forEach((b) => { b.addEventListener("click", () => { state.evidenceTab = b.dataset.evTab; renderCurrentView(); }); });
  bindEvidenceCardButtons();
  $("btn-ev-load")?.addEventListener("click", async () => { const id = $("ev-obj-select").value; if (id) await openEvidenceForObjective(id); });
  $("btn-verify-chain")?.addEventListener("click", async () => {
    try {
      state.auditVerify = await apiGet("/api/audit/verify");
      updateChrome();
      showToast(`Verified ${state.auditVerify.entries_checked} entries (Dual-Sink OK).`, "ok");
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
  $("btn-audit-filter")?.addEventListener("click", async () => {
    state.auditKindFilter = $("audit-kind").value.trim();
    try {
      const r = await apiGet(`/api/audit/query?kind=${encodeURIComponent(state.auditKindFilter)}&limit=60`);
      state.auditEntries = r?.entries || [];
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
}

// ---------- 8. CAPABILITIES & VRAXTER HUB INTEGRATION (Configuration Mode) ----------
async function loadHubCatalog(q = "", signal) {
  state.hubLoading = true;
  if (state.view === "capabilities") renderCurrentView();
  try {
    state.hubCatalog = await apiGet(`/api/hub/skills?q=${encodeURIComponent(q)}`, signal);
  } catch (e) {
    if (e.name !== "AbortError") state.hubCatalog = { available: false, error: e.message, skills: [], hub_web_url: "https://hub.vraxter.io" };
  } finally {
    state.hubLoading = false;
    if (!signal?.aborted && state.view === "capabilities") renderCurrentView();
  }
}

function renderCapabilities() {
  const rows = state.capabilities.length > 0 ? state.capabilities.map((c) => ({
    name: c.provider_name || c.capability_id,
    id: c.capability_id,
    version: c.provider_version || "1.0.0",
    tier: c.trust_tier || "signed",
    mode: c.read_only ? "READ-ONLY" : "MUTATING",
    readOnly: !!c.read_only,
  })) : state.skills.map((s) => ({
    name: s.name, id: s.name, version: s.version || "1.0.0", tier: s.trust_tier || "verified", mode: "VERIFIED", readOnly: true,
  }));
  const installedSet = new Set(state.skills.map((s) => String(s.name).toLowerCase()));
  const hub = state.hubCatalog;

  return `
    <div class="tabs-bar">
      <button class="tab-btn ${state.capTab === "installed" ? "active" : ""}" data-cap-tab="installed">Installed (${rows.length})</button>
      <button class="tab-btn ${state.capTab === "hub" ? "active" : ""}" data-cap-tab="hub">Vraxter Hub Catalog</button>
    </div>

    ${state.capTab === "installed" ? `
      <section class="panel">
        <div class="panel-header"><h3>Registered Capabilities &amp; WASM Skills</h3><span class="mono muted fs-xs">${rows.length} loaded</span></div>
        <div class="panel-body-flush table-wrap">
          ${rows.length === 0 ? `<div class="empty-state"><strong>No signed WASM skills loaded</strong>Switch to <b>Vraxter Hub Catalog</b> to verify and install signed skills directly into this node.</div>` : `
            <table class="data-table">
              <thead><tr><th>Capability</th><th>Version</th><th>Trust Tier</th><th>Mode</th><th>Action</th></tr></thead>
              <tbody>
                ${rows.map((r) => `
                  <tr>
                    <td class="mono"><strong>${esc(r.id)}</strong></td>
                    <td class="mono muted">${esc(r.version)}</td>
                    <td><span class="pill pill-copper">${esc(r.tier)}</span></td>
                    <td><span class="pill ${r.readOnly ? "pill-sapphire" : "pill-amber"}">${esc(r.mode)}</span></td>
                    <td><button class="btn btn-sm btn-ghost" data-exec-skill="${esc(r.name)}">Inspect / Test</button></td>
                  </tr>
                `).join("")}
              </tbody>
            </table>
          `}
        </div>
      </section>
    ` : `
      <div class="toolbar">
        <div class="toolbar-group">
          <input id="hub-search" type="text" value="${esc(state.hubQuery)}" placeholder="Search Vraxter Hub skills..." class="w-md">
          <button id="btn-hub-search" class="btn btn-sm btn-copper">Search Hub</button>
        </div>
        <div class="toolbar-group">
          <span class="mono muted fs-xs">${esc(hub?.registry_url || "hub.vraxter.io/registry")}</span>
          <a class="btn btn-sm btn-ghost" href="${esc(hub?.hub_web_url || "https://hub.vraxter.io")}" target="_blank" rel="noopener noreferrer">Open Hub Web ↗</a>
        </div>
      </div>

      ${state.hubLoading ? `<section class="panel"><div class="empty-state"><strong>Verifying signed Vraxter Hub catalog...</strong>Checking Ed25519 Hub root signature.</div></section>` :
        !hub || !hub.available ? `
          <section class="panel">
            <div class="empty-state">
              <strong>Vraxter Hub registry unavailable (Offline / Airgap)</strong>
              ${esc(hub?.error || "Configure --hub-url with a local file:/// offline mirror or connect to https://hub.vraxter.io/registry.")}
            </div>
          </section>
        ` : (hub.skills || []).length === 0 ? `
          <section class="panel"><div class="empty-state"><strong>No Hub skills matched</strong>Try clearing the search query.</div></section>
        ` : `
          <div class="hub-grid">
            ${hub.skills.map((sk) => {
              const isInst = installedSet.has(String(sk.name).toLowerCase());
              return `
                <article class="hub-card">
                  <div class="row-between">
                    <div>
                      <strong class="mono">${esc(sk.name)}</strong>
                      <span class="mono muted fs-xs"> v${esc(sk.version)}</span>
                    </div>
                    <span class="pill ${isInst ? "pill-emerald" : "pill-copper"}">${isInst ? "INSTALLED" : esc(sk.trust_tier || "signed")}</span>
                  </div>
                  <p class="hub-card-desc">${esc(sk.description || "Cryptographically signed Vraxter WASM skill.")}</p>
                  <div class="row-gap">
                    <span class="pill ${sk.mode === "read-only" ? "pill-sapphire" : "pill-amber"}">${esc(sk.mode || "read-only")}</span>
                    <span class="pill">net:${esc(sk.permissions?.network_mode || "none")}</span>
                    ${sk.category ? `<span class="pill">${esc(sk.category)}</span>` : ""}
                  </div>
                  <div class="hub-card-foot">
                    <span class="mono muted fs-2xs">sha256:${esc(shortHash(sk.bundle_sha256, 12))}</span>
                    <button class="btn btn-sm ${isInst ? "btn-ghost" : "btn-copper"}" data-hub-install="${esc(sk.name)}" data-hub-ver="${esc(sk.version)}">
                      ${isInst ? "Re-verify & Reload" : "Verify & Install"}
                    </button>
                  </div>
                </article>
              `;
            }).join("")}
          </div>
        `}
    `}
  `;
}

function bindCapabilitiesEvents() {
  document.querySelectorAll("[data-cap-tab]").forEach((b) => {
    b.addEventListener("click", () => {
      state.capTab = b.dataset.capTab;
      renderCurrentView();
      if (state.capTab === "hub" && !state.hubCatalog && !state.hubLoading) loadHubCatalog(state.hubQuery);
    });
  });
  document.querySelectorAll("[data-exec-skill]").forEach((b) => { b.addEventListener("click", () => openSkillDrawer(b.dataset.execSkill)); });
  $("btn-hub-search")?.addEventListener("click", () => {
    state.hubQuery = $("hub-search").value.trim();
    loadHubCatalog(state.hubQuery);
  });
  $("hub-search")?.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); state.hubQuery = e.target.value.trim(); loadHubCatalog(state.hubQuery); }
  });
  document.querySelectorAll("[data-hub-install]").forEach((b) => {
    b.addEventListener("click", async () => {
      const name = b.dataset.hubInstall, version = b.dataset.hubVer;
      b.disabled = true;
      b.textContent = "Verifying...";
      try {
        const res = await apiPost("/api/hub/install", { name, version });
        showToast(`Verified & loaded ${res.name}@${res.version} into Trust Kernel (gRPC).`, "ok");
        await syncCoreState();
        renderCurrentView();
      } catch (err) {
        showToast(`Hub install rejected: ${err.message}`, "error");
        b.disabled = false;
        b.textContent = "Verify & Install";
      }
    });
  });
}

async function openSkillDrawer(skillName) {
  let info = null;
  try { const resp = await apiGet(`/api/skills/inspect?name=${encodeURIComponent(skillName)}`); info = resp?.skill || resp; } catch {}
  openDrawer("CAPABILITY", skillName, `
    <div class="kv-grid">
      <span class="kv-key">Skill</span><span class="kv-val mono">${esc(skillName)}</span>
      <span class="kv-key">Version</span><span class="kv-val mono">${esc(info?.version || "—")}</span>
      <span class="kv-key">Trust Tier</span><span class="kv-val">${statusPill(info?.trust_tier || "verified")}</span>
      <span class="kv-key">WASM SHA-256</span><span class="kv-val mono">${esc(shortHash(info?.wasm_sha256, 36))}</span>
    </div>
    <div class="section-sep">
      <span class="eyebrow mb-xs">TEST DIRECT EXECUTION (ZERO LLM)</span>
      <label class="field mb-sm">
        <span>Input JSON</span>
        <textarea id="drawer-skill-input" rows="4" class="mono">{}</textarea>
      </label>
      <button id="drawer-run-skill" class="btn btn-copper btn-block">Execute in Wazero Sandbox</button>
    </div>
    <div id="drawer-skill-out"></div>
  `);
  $("drawer-run-skill").onclick = async () => {
    try {
      const res = await apiPost("/api/skills/execute", { skill_name: skillName, input: JSON.parse($("drawer-skill-input").value || "{}") });
      $("drawer-skill-out").innerHTML = `<pre class="code-block">${esc(prettyJSON(res))}</pre>`;
      showToast(`Executed ${skillName}.`, "ok");
      await syncCoreState();
    } catch (e) { $("drawer-skill-out").innerHTML = `<div class="inline-error">${esc(e.message)}</div>`; }
  };
}

// ---------- 9. GOVERNANCE & RBAC (Clean 3-Tab View in Configuration Mode) ----------
function renderGovernance() {
  const bindings = state.config?.security?.rbac?.bindings || [];
  return `
    <div class="tabs-bar">
      <button class="tab-btn ${state.govTab === "approvals" ? "active" : ""}" data-gov-tab="approvals">Pending Approvals (${state.approvals.length})</button>
      <button class="tab-btn ${state.govTab === "revocations" ? "active" : ""}" data-gov-tab="revocations">Revocations (${state.revocations.length})</button>
      <button class="tab-btn ${state.govTab === "rbac" ? "active" : ""}" data-gov-tab="rbac">RBAC Roles (${bindings.length})</button>
    </div>

    ${state.govTab === "approvals" ? `
      <section class="panel">
        <div class="panel-body">
          ${state.approvals.length === 0 ? `<div class="empty-state"><strong>No pending approvals</strong>Protected operations escalated by PolicyGate appear here.</div>` : state.approvals.map((t) => `
            <div class="approval-card">
              <div class="row-between mb-xs"><strong class="mono">${esc(t.approval_id)}</strong>${statusPill(t.state || "pending")}</div>
              <div class="secondary fs-sm mb-sm">${esc(t.skill_name || t.capability || "—")} · ${esc(t.rationale || t.reason || "—")}</div>
              <button class="btn btn-sm btn-copper" data-inspect-approval="${esc(t.approval_id)}">Inspect &amp; Decide</button>
            </div>
          `).join("")}
        </div>
      </section>
    ` : state.govTab === "revocations" ? `
      <section class="panel">
        <div class="panel-body">
          <form id="revoke-form" class="toolbar mb-md">
            <div class="toolbar-group toolbar-wrap flex-1">
              <select id="rev-kind" class="w-xs">
                <option value="principal">principal</option>
                <option value="cert_serial">cert_serial</option>
                <option value="public_key">public_key</option>
                <option value="session">session</option>
              </select>
              <input id="rev-subject" type="text" placeholder="Subject ID" class="w-md" required>
              <input id="rev-reason" type="text" placeholder="Audit reason" class="rev-input-reason" required>
              <button type="submit" class="btn btn-crimson">Revoke</button>
            </div>
          </form>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>Kind</th><th>Subject</th><th>Revoked By</th><th>Reason</th><th>Time</th></tr></thead>
              <tbody>
                ${state.revocations.map((r) => `
                  <tr>
                    <td><span class="pill pill-crimson">${esc(r.kind)}</span></td>
                    <td class="mono"><strong>${esc(r.subject)}</strong></td>
                    <td class="mono muted">${esc(r.revoked_by || "—")}</td>
                    <td>${esc(r.reason || "—")}</td>
                    <td class="mono muted fs-xs">${fmtTime(r.revoked_at)}</td>
                  </tr>
                `).join("") || `<tr><td colspan="5" class="empty-state">No active revocations.</td></tr>`}
              </tbody>
            </table>
          </div>
        </div>
      </section>
    ` : `
      <section class="panel">
        <div class="panel-body-flush table-wrap">
          ${bindings.length === 0 ? `<div class="empty-state"><strong>UDS PeerCred / mTLS X.509 local mapping active</strong></div>` : `
            <table class="data-table">
              <thead><tr><th>Principal</th><th>Separated Role</th></tr></thead>
              <tbody>${bindings.map((b) => `<tr><td class="mono">${esc(b.principal_id)}</td><td>${rolePill(b.role)}</td></tr>`).join("")}</tbody>
            </table>
          `}
        </div>
      </section>
    `}
  `;
}

function bindGovernanceEvents() {
  document.querySelectorAll("[data-gov-tab]").forEach((b) => { b.addEventListener("click", () => { state.govTab = b.dataset.govTab; renderCurrentView(); }); });
  document.querySelectorAll("[data-inspect-approval]").forEach((b) => { b.addEventListener("click", () => openApprovalDrawer(b.dataset.inspectApproval)); });
  $("revoke-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      await apiPost("/api/admin/revoke", { kind: $("rev-kind").value, subject: $("rev-subject").value.trim(), reason: $("rev-reason").value.trim() });
      showToast("Revocation persisted.", "ok");
      await syncCoreState();
      renderCurrentView();
    } catch (err) { showToast(err.message, "error"); }
  });
}

function openApprovalDrawer(approvalId) {
  const t = state.approvals.find((x) => x.approval_id === approvalId);
  if (!t) return;
  openDrawer("HITL AUTHORIZATION", t.approval_id, `
    <div class="kv-grid">
      <span class="kv-key">Capability</span><span class="kv-val mono">${esc(t.skill_name || t.capability || "—")}</span>
      <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(t.requested_by || "—")}</span>
      <span class="kv-key">Action Hash</span><span class="kv-val mono">${esc(shortHash(t.action_hash, 32))}</span>
      <span class="kv-key">Rationale</span><span class="kv-val">${esc(t.rationale || t.reason || "—")}</span>
    </div>
    <label class="field"><span>Reason</span><input id="apr-reason" type="text" value="Authorized via Operations Console"></label>
    <label class="field"><span>Offline-Signed Approval JSON (Optional)</span><textarea id="apr-signed" rows="3" class="mono" placeholder="Output of vraxter approval sign"></textarea></label>
    <div class="row-gap">
      <button id="apr-btn-approve" class="btn btn-emerald flex-1">Approve</button>
      <button id="apr-btn-reject" class="btn btn-crimson flex-1">Reject</button>
    </div>
  `);
  const resolve = async (decision) => {
    try {
      const body = { approval_id: t.approval_id, nonce: t.nonce || "", decision, reason: $("apr-reason").value.trim() };
      const signedTxt = $("apr-signed").value.trim();
      if (signedTxt) body.signed_approval = JSON.parse(signedTxt);
      await apiPost("/api/operations/approvals/resolve", body);
      closeDrawer();
      showToast(`Approval ${decision}d.`, "ok");
      await syncCoreState();
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  };
  $("apr-btn-approve").onclick = () => resolve("approve");
  $("apr-btn-reject").onclick = () => resolve("reject");
}

// ---------- 10. SYSTEM CONFIG / ADMINISTRATION (Clean 3-Tab Focused View) ----------
function renderAdministration() {
  const vers = state.configHistory;
  return `
    <div class="tabs-bar">
      <button class="tab-btn ${state.adminTab === "versions" ? "active" : ""}" data-adm-tab="versions">Versions &amp; Diff (${vers.length})</button>
      <button class="tab-btn ${state.adminTab === "proposal" ? "active" : ""}" data-adm-tab="proposal">Offline Signed Proposal</button>
      <button class="tab-btn ${state.adminTab === "runtime" ? "active" : ""}" data-adm-tab="runtime">Runtime Snapshot</button>
    </div>

    ${state.adminTab === "versions" ? `
      <section class="panel mb-lg">
        <div class="panel-header">
          <h3>Canonical Config History</h3>
          <div class="toolbar-group">
            <input id="diff-from" type="number" min="1" value="${Math.max((vers[0]?.version || 1) - 1, 1)}" class="w-num">
            <span class="muted">→</span>
            <input id="diff-to" type="number" min="1" value="${vers[0]?.version || 1}" class="w-num">
            <button id="btn-cfg-diff" class="btn btn-sm btn-copper">Diff</button>
          </div>
        </div>
        <div class="panel-body-flush table-wrap">
          <table class="data-table">
            <thead><tr><th>Ver</th><th>Author</th><th>Status</th><th>Hash</th><th>Reason</th><th>Action</th></tr></thead>
            <tbody>
              ${vers.map((v) => `
                <tr>
                  <td class="mono"><strong>v${v.version}</strong></td>
                  <td class="mono muted">${esc(v.author || "—")}</td>
                  <td>${statusPill(v.validation_status || "valid")}</td>
                  <td class="mono muted">${esc(shortHash(v.config_hash, 14))}</td>
                  <td>${esc(v.reason || "—")}</td>
                  <td><button class="btn btn-sm btn-ghost" data-rollback-ver="${v.version}">Rollback</button></td>
                </tr>
              `).join("") || `<tr><td colspan="6" class="empty-state">No config versions recorded.</td></tr>`}
            </tbody>
          </table>
        </div>
      </section>
      ${state.configDiffs ? `
        <section class="panel">
          <div class="panel-header"><h3>Semantic Diff (${state.configDiffs.length} changes)</h3></div>
          <div class="panel-body-flush table-wrap">
            <table class="data-table">
              <thead><tr><th>Change</th><th>Path</th><th>Before</th><th>After</th></tr></thead>
              <tbody>
                ${state.configDiffs.map((d) => `<tr><td><span class="pill pill-copper">${esc(d.change)}</span></td><td class="mono">${esc(d.path)}</td><td class="mono muted">${esc(d.before || "—")}</td><td class="mono">${esc(d.after || "—")}</td></tr>`).join("") || `<tr><td colspan="4" class="empty-state">No differences.</td></tr>`}
              </tbody>
            </table>
          </div>
        </section>
      ` : ""}
    ` : state.adminTab === "proposal" ? `
      <section class="panel">
        <div class="panel-header"><h3>Apply Offline-Signed Config Proposal</h3></div>
        <div class="panel-body">
          <p class="muted mt-0 fs-sm">Sign off-host with <code>config_admin.key</code> (<code>vraxter config prepare &amp;&amp; sign-proposal</code>), then submit the verified JSON below.</p>
          <form id="proposal-form" class="stack-sm">
            <textarea id="proposal-json" rows="8" class="mono" placeholder="Paste signed ConfigProposal JSON..."></textarea>
            <div><button type="submit" class="btn btn-copper">Verify &amp; Apply Proposal</button></div>
          </form>
        </div>
      </section>
    ` : `
      <section class="panel">
        <div class="panel-header"><h3>Active Runtime Configuration (Read-Only Sanitized)</h3></div>
        <div class="panel-body"><pre class="code-block">${esc(prettyJSON(state.config || {}))}</pre></div>
      </section>
    `}
  `;
}

function bindAdministrationEvents() {
  document.querySelectorAll("[data-adm-tab]").forEach((b) => { b.addEventListener("click", () => { state.adminTab = b.dataset.admTab; renderCurrentView(); }); });
  $("btn-cfg-diff")?.addEventListener("click", async () => {
    try {
      state.configDiffs = await apiGet(`/api/admin/config/diff?from=${encodeURIComponent($("diff-from").value)}&to=${encodeURIComponent($("diff-to").value)}`) || [];
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
  document.querySelectorAll("[data-rollback-ver]").forEach((b) => {
    b.addEventListener("click", async () => {
      const ver = Number(b.dataset.rollbackVer);
      try {
        await apiPost("/api/admin/config/rollback", { target_version: ver, reason: `Rollback to v${ver}` });
        showToast(`Rolled back to v${ver}.`, "ok");
        await syncCoreState();
        renderCurrentView();
      } catch (e) { showToast(e.message, "error"); }
    });
  });
  $("proposal-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      await apiPost("/api/admin/config/apply-proposal", { proposal: JSON.parse($("proposal-json").value) });
      $("proposal-json").value = "";
      showToast("Signed proposal applied.", "ok");
      state.adminTab = "versions";
      await syncCoreState();
      renderCurrentView();
    } catch (err) { showToast(err.message, "error"); }
  });
}

// ---------- Drawer & New Objective Modal ----------
function openDrawer(eyebrow, title, bodyHTML) {
  $("drawer-eyebrow").textContent = eyebrow;
  $("drawer-title").textContent = title;
  $("drawer-body").innerHTML = bodyHTML;
  $("detail-drawer").classList.remove("hidden");
}
function closeDrawer() { $("detail-drawer").classList.add("hidden"); }

function openNewObjectiveModal() {
  if (state.mode !== "operations") return;
  const sel = $("obj-skill-select");
  const list = state.skills.length > 0 ? state.skills.map((s) => s.name) : state.capabilities.map((c) => c.provider_name || c.capability_id);
  sel.innerHTML = list.length > 0 ? list.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("") : `<option value="">(no skills loaded)</option>`;
  $("obj-modal-error").classList.add("hidden");
  $("modal-objective").classList.remove("hidden");
}

function updateObjectiveModalFields() {
  const mode = $("obj-mode").value;
  $("obj-skill-wrap").classList.toggle("hidden", mode !== "skill_dag");
  $("obj-input-wrap").classList.toggle("hidden", mode === "planner");
  if (mode === "custom_dag" && $("obj-payload").value.trim() === "{}") {
    const sk = $("obj-skill-select").value || "my-skill";
    $("obj-payload").value = JSON.stringify({
      nodes: [{ node_id: "step_1", name: sk, capability: sk, target: sk, action_kind: "wasm_skill", static_input: {} }],
    }, null, 2);
  }
}

// ---------- Bootstrap ----------
async function enterConsole(authData) {
  state.auth = authData;
  $("auth-gate").classList.add("hidden");
  $("console-shell").classList.remove("hidden");
  $("btn-llm-fab").classList.remove("hidden");
  await syncCoreState();
  connectSSE();
  setMode("operations");
  renderCurrentView();
}

async function init() {
  applyTheme(state.theme);

  $("login-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = $("login-error");
    errEl.classList.add("hidden");
    try {
      const data = await apiPost("/api/auth/login", {
        token: $("login-token").value.trim(),
        operator: $("login-operator").value.trim(),
      });
      $("login-token").value = "";
      await enterConsole(data);
    } catch (err) {
      errEl.textContent = err.message;
      errEl.classList.remove("hidden");
    }
  });

  $("btn-logout").addEventListener("click", async () => {
    try { await apiPost("/api/auth/logout", {}); } catch {}
    handleUnauthorized();
  });

  $("btn-theme").addEventListener("click", () => applyTheme(state.theme === "dark" ? "light" : "dark"));
  $("btn-refresh").addEventListener("click", async () => {
    await syncCoreState();
    if (state.selectedObjectiveId) await loadObjectiveDetail(state.selectedObjectiveId);
    renderCurrentView();
    showToast("Synced with Trust Kernel.", "ok");
  });
  $("btn-new-objective").addEventListener("click", () => openNewObjectiveModal());
  $("btn-close-drawer").addEventListener("click", () => closeDrawer());
  $("detail-drawer").addEventListener("click", (e) => { if (e.target.id === "detail-drawer") closeDrawer(); });
  document.querySelectorAll("[data-close-modal]").forEach((b) => {
    b.addEventListener("click", () => $(b.dataset.closeModal).classList.add("hidden"));
  });

  document.querySelectorAll(".nav-item[data-view]").forEach((b) => {
    b.addEventListener("click", () => navigate(b.dataset.view));
  });
  document.querySelectorAll(".mode-btn").forEach((b) => {
    b.addEventListener("click", () => setMode(b.dataset.mode));
  });

  // Always-available Context-Aware Vraxter Popup wiring (Direct Zero-LLM + Cognitive LLM)
  $("btn-llm-fab").addEventListener("click", () => (state.llmPopupOpen ? closeLLMPopup() : openLLMPopup()));
  $("btn-llm-close").addEventListener("click", () => closeLLMPopup());
  document.querySelectorAll("[data-popup-route]").forEach((b) => {
    b.addEventListener("click", () => setPopupRoute(b.dataset.popupRoute));
  });
  $("btn-llm-expand").addEventListener("click", () => {
    closeLLMPopup();
    if (state.mode === "operations") navigate("intelligence");
  });
  $("llm-popup-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const inp = $("llm-popup-input");
    const txt = inp.value.trim();
    if (!txt) return;
    inp.value = "";
    await sendLLMPopupPrompt(txt);
  });
  document.addEventListener("keydown", (e) => {
    if (!state.auth) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      state.llmPopupOpen ? closeLLMPopup() : openLLMPopup();
    } else if (e.key === "Escape" && state.llmPopupOpen) {
      closeLLMPopup();
    }
  });

  $("obj-mode").addEventListener("change", updateObjectiveModalFields);
  $("new-objective-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = $("obj-modal-error");
    errEl.classList.add("hidden");
    try {
      const mode = $("obj-mode").value;
      const spec = { title: $("obj-title").value.trim(), goal: $("obj-goal").value.trim(), termination_policy: $("obj-termination").value };
      const crit = $("obj-criterion").value.trim();
      if (crit) spec.acceptance_criteria = [{ id: "crit-1", description: crit }];
      if (mode === "skill_dag") {
        const skill = $("obj-skill-select").value;
        if (!skill) throw new Error("Select a loaded skill or switch to Custom DAG / Planner.");
        spec.initial_dag = { nodes: [{ node_id: "step_1", name: skill, capability: skill, target: skill, action_kind: "wasm_skill", static_input: JSON.parse($("obj-payload").value || "{}") }] };
      } else if (mode === "custom_dag") {
        spec.initial_dag = JSON.parse($("obj-payload").value);
      }
      const res = await apiPost("/api/operations/objectives/create", spec);
      $("modal-objective").classList.add("hidden");
      showToast(`Objective submitted (${res?.objective?.status || "ok"}).`, "ok");
      await syncCoreState();
      if (res?.objective?.objective_id) await openObjective(res.objective.objective_id);
      else navigate("objectives");
    } catch (err) {
      errEl.textContent = err.message;
      errEl.classList.remove("hidden");
    }
  });

  try {
    const me = await apiGet("/api/auth/me");
    if (me?.operator) await enterConsole(me);
  } catch {}
}

init();
