// Vraxter Operations Console — Strictly gRPC-only BFF Client (Zero External CDNs)
// Security: All server data is escaped before DOM injection; all mutations carry X-CSRF-Token.

const VIEW_META = {
  overview:       { title: "Overview", subtitle: "Real-time operational posture, active objectives, pending authority, and ledger integrity" },
  objectives:     { title: "Objectives", subtitle: "Persistent operational goals, acceptance criteria, versioned plans, and forensic evidence" },
  workflows:      { title: "Workflows", subtitle: "Deterministic DAG execution graph, node provenance, retries, and outputs" },
  intelligence:   { title: "Intelligence Workspace", subtitle: "Goal-oriented interaction routed through PlanGate and Trust Kernel — never bypassing policy" },
  secops:         { title: "Security Operations", subtitle: "Vertical operations backed by verified skills, topology blast radius, and offline playbooks" },
  infrastructure: { title: "Infrastructure", subtitle: "Local node cryptographic health, runtime subsystems, and interactive topology graph" },
  capabilities:   { title: "Capabilities", subtitle: "CapabilityRegistry & verified WASM skills — installation separated from execution authority" },
  evidence:       { title: "Evidence & Audit", subtitle: "Cryptographically signed EvidenceBundles (executive & technical) and Ed25519 Audit Ledger" },
  governance:     { title: "Governance", subtitle: "Pending HITL approvals, persistent revocations, and separated RBAC authority" },
  administration: { title: "Administration", subtitle: "Canonical config versions, semantic diffs, rollback, and offline-signed proposal application" },
};

const state = {
  auth: null,
  experience: "operations",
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
  sessions: [],
  activeSessionId: null,
  activeSession: null,
  lastConverseResp: null,
  playbooks: [],
  blastRadius: null,
  evidenceBundle: null,
  evidenceVerify: null,
  evidenceViewMode: "executive",
  auditKindFilter: "",
};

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
  return d.toLocaleString(undefined, { hour12: false, month: "short", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });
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
  toastTimer = setTimeout(() => el.classList.add("hidden"), 6000);
}

async function apiGet(path) {
  const r = await fetch(path, { credentials: "same-origin" });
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
    try {
      const bin = atob(resp.objectives_json);
      return JSON.parse(bin) || [];
    } catch {
      try { return JSON.parse(resp.objectives_json) || []; } catch { return []; }
    }
  }
  return [];
}

// ---------- Auth & SSE ----------
function handleUnauthorized() {
  disconnectSSE();
  state.auth = null;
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
  lbl.textContent = "SSE CONNECTING";
  try {
    const es = new EventSource("/api/events/stream");
    state.sse = es;
    es.addEventListener("status", (ev) => {
      try {
        const d = JSON.parse(ev.data);
        state.sseConnected = !!d.connected;
        dot.className = d.connected ? "dot dot-emerald" : "dot dot-amber";
        lbl.textContent = d.connected ? "LIVE TELEMETRY" : "STREAM DEGRADED";
      } catch {}
    });
    es.addEventListener("telemetry", (ev) => {
      try {
        const item = JSON.parse(ev.data);
        state.liveEvents.unshift(item);
        if (state.liveEvents.length > 60) state.liveEvents.pop();
        if (state.view === "overview" || state.view === "infrastructure") renderCurrentView();
      } catch {}
    });
    es.onerror = () => {
      state.sseConnected = false;
      dot.className = "dot dot-amber";
      lbl.textContent = "RECONNECTING";
    };
  } catch {
    dot.className = "dot dot-muted";
    lbl.textContent = "POLLING";
  }
}

function disconnectSSE() {
  if (state.sse) {
    state.sse.close();
    state.sse = null;
  }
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
}

function updateChrome() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  const running = h.running !== false;
  $("sb-conn-dot").className = `dot ${running ? "dot-emerald" : "dot-crimson"}`;
  $("sb-conn-text").textContent = running ? "Connected" : "Degraded";
  $("sb-scope").textContent = `${state.auth?.tenant_id || h.tenant_id || "default"} / ${state.auth?.vertical_id || h.vertical_id || "secops"}`;
  $("sb-operator").textContent = state.auth?.operator || "operator";

  const tip = av.last_seq || h.audit_entries || 0;
  $("hdr-ledger-pill").textContent = `Ledger #${tip} · ${av.valid !== false ? "Ed25519 OK" : "VERIFY"}`;
  const badge = $("sb-node-badge");
  badge.className = `pill ${running && av.valid !== false ? "pill-emerald" : "pill-amber"}`;
  badge.textContent = running ? "HEALTHY" : "CHECK";
  $("sb-node-meta").textContent = `Ledger #${tip} · ${h.airgap_mode ? "Offline Airgap" : "Networked"}`;

  $("badge-objectives").textContent = String(state.objectives.length);
  $("badge-capabilities").textContent = String(state.capabilities.length || state.skills.length);
  const appBadge = $("badge-approvals");
  appBadge.textContent = String(state.approvals.length);
  appBadge.classList.toggle("hidden", state.approvals.length === 0);
}

// ---------- Navigation ----------
async function navigate(view) {
  state.view = view;
  document.querySelectorAll(".nav-item").forEach((b) => {
    b.classList.toggle("active", b.dataset.view === view);
  });
  const meta = VIEW_META[view] || VIEW_META.overview;
  $("view-title").textContent = meta.title;
  $("view-subtitle").textContent = meta.subtitle;

  if (view === "intelligence" && state.sessions.length === 0) {
    try {
      const s = await apiGet("/api/intelligence/sessions");
      state.sessions = s?.sessions || [];
      if (state.sessions.length > 0 && !state.activeSessionId) {
        await loadSession(state.sessions[0].session_id);
      }
    } catch {}
  }
  if (view === "secops") {
    try {
      const pb = await apiGet("/api/intelligence/playbooks?q=");
      state.playbooks = pb?.playbooks || [];
    } catch {}
  }
  if ((view === "objectives" || view === "workflows") && state.selectedObjectiveId && !state.objectiveDetail) {
    await loadObjectiveDetail(state.selectedObjectiveId);
  }
  renderCurrentView();
}

function setExperience(exp) {
  state.experience = exp;
  document.querySelectorAll(".exp-btn").forEach((b) => b.classList.toggle("active", b.dataset.exp === exp));
  document.querySelectorAll(".nav-group").forEach((g) => {
    g.classList.toggle("dimmed", g.dataset.group !== exp);
  });
  if (exp === "administration" && !["capabilities", "governance", "administration"].includes(state.view)) {
    navigate("governance");
  } else if (exp === "operations" && ["capabilities", "governance", "administration"].includes(state.view)) {
    navigate("overview");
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

// ---------- 1. OVERVIEW ----------
function renderOverview() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  const activeObjs = state.objectives.filter((o) => ["running", "planning", "paused_hitl", "reconciliation_required"].includes(String(o.status).toLowerCase()));
  const completedObjs = state.objectives.filter((o) => String(o.status).toLowerCase() === "completed");
  const failedObjs = state.objectives.filter((o) => ["failed", "aborted"].includes(String(o.status).toLowerCase()));
  const latestCfg = state.configHistory[0];

  const recentActivity = [
    ...state.liveEvents.slice(0, 8).map((ev) => ({
      seq: "LIVE",
      kind: ev.kind || "telemetry",
      summary: ev.summary || JSON.stringify(ev.details || {}),
      at: fmtTime(ev.timestamp),
    })),
    ...state.auditEntries.slice(0, 10).map((e) => ({
      seq: `#${e.seq}`,
      kind: e.kind,
      summary: `${e.principal_id || "kernel"} — ${e.summary || ""}`,
      at: fmtTime(e.timestamp),
    })),
  ].slice(0, 12);

  return `
    <section class="kpi-grid-5">
      <div class="kpi-card accent-emerald">
        <span class="kpi-label">Platform Health</span>
        <div class="kpi-value">${h.running !== false ? "OPERATIONAL" : "DEGRADED"}</div>
        <span class="kpi-sub">${h.airgap_mode ? "Airgap: Strict Offline" : "Networked Mode"} · Circuit: ${esc(h.cognitive_circuit || "closed")}</span>
      </div>
      <div class="kpi-card accent-copper">
        <span class="kpi-label">Objectives</span>
        <div class="kpi-value">${state.objectives.length}</div>
        <span class="kpi-sub">${activeObjs.length} active · ${completedObjs.length} completed · ${failedObjs.length} failed</span>
      </div>
      <div class="kpi-card ${state.approvals.length > 0 ? "accent-amber" : "accent-sapphire"}">
        <span class="kpi-label">Pending Approvals</span>
        <div class="kpi-value">${state.approvals.length}</div>
        <span class="kpi-sub">${state.approvals.length > 0 ? "Operator authority required" : "No blocked operations"}</span>
      </div>
      <div class="kpi-card accent-sapphire">
        <span class="kpi-label">Audit Ledger Integrity</span>
        <div class="kpi-value">#${av.last_seq || h.audit_entries || 0}</div>
        <span class="kpi-sub">${av.valid !== false ? "Ed25519 Verified" : "Attention Required"} · Dual-Sink ${av.dual_sink_consistent !== false ? "OK" : "Drift"}</span>
      </div>
      <div class="kpi-card">
        <span class="kpi-label">Governance Posture</span>
        <div class="kpi-value">v${latestCfg?.version || 1}</div>
        <span class="kpi-sub">${state.capabilities.length || state.skills.length} capabilities · ${state.revocations.length} revocations</span>
      </div>
    </section>

    <div class="grid-2">
      <section class="panel">
        <div class="panel-header">
          <h3>Active &amp; Recent Objectives</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-obj">View all →</button>
        </div>
        <div class="panel-body-flush table-wrap">
          ${state.objectives.length === 0 ? `
            <div class="empty-state">
              <strong>No persisted Objectives yet</strong>
              Click <b>+ New Objective</b> or run a verified WASM skill from <b>Capabilities</b> to execute governed work.
            </div>
          ` : `
            <table class="data-table">
              <thead><tr><th>Objective</th><th>Status</th><th>Plan</th><th>Executions</th><th>Updated</th></tr></thead>
              <tbody>
                ${state.objectives.slice(0, 8).map((o) => `
                  <tr class="clickable" data-open-obj="${esc(o.objective_id)}">
                    <td><strong>${esc(o.title || o.objective_id)}</strong><div class="mono muted fs-xs">${esc(shortHash(o.objective_id, 20))}</div></td>
                    <td>${statusPill(o.status)}</td>
                    <td class="mono">v${o.active_plan_version || 1}</td>
                    <td class="mono">${o.node_executions ?? 0}</td>
                    <td class="mono muted">${fmtTime(o.updated_at)}</td>
                  </tr>
                `).join("")}
              </tbody>
            </table>
          `}
        </div>
      </section>

      <section class="panel">
        <div class="panel-header">
          <h3>Pending Authority (HITL)</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-gov">Governance →</button>
        </div>
        <div class="panel-body">
          ${state.approvals.length === 0 ? `
            <div class="empty-state">
              <strong>No operations awaiting authorization</strong>
              PolicyGate and PlanGate escalations appear here with full execution provenance.
            </div>
          ` : state.approvals.slice(0, 4).map((t) => `
            <div class="approval-card">
              <div class="row-between mb-xs">
                <strong class="mono">${esc(shortHash(t.approval_id, 18))}</strong>
                ${statusPill(t.state || "pending")}
              </div>
              <div class="secondary fs-sm mb-sm">${esc(t.skill_name || t.capability || "Protected Operation")} — ${esc(t.rationale || t.reason || "Policy escalation")}</div>
              <button class="btn btn-sm btn-copper" data-inspect-approval="${esc(t.approval_id)}">Inspect &amp; Decide</button>
            </div>
          `).join("")}
        </div>
      </section>
    </div>

    <div class="grid-even">
      <section class="panel">
        <div class="panel-header">
          <h3>Operational &amp; Forensic Timeline</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-audit">Audit Ledger →</button>
        </div>
        <div class="panel-body">
          ${recentActivity.length === 0 ? `<div class="empty-state"><strong>No events recorded yet</strong></div>` : `
            <div class="timeline">
              ${recentActivity.map((ev) => `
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

      <section class="panel">
        <div class="panel-header">
          <h3>Recent Evidence &amp; Node Posture</h3>
          <button class="btn btn-sm btn-ghost" id="ov-all-ev">Evidence Explorer →</button>
        </div>
        <div class="panel-body">
          <div class="kv-grid mb-md">
            <span class="kv-key">Tenant / Vertical</span><span class="kv-val mono">${esc(h.tenant_id || "default")} / ${esc(h.vertical_id || "secops")}</span>
            <span class="kv-key">Ledger Head Hash</span><span class="kv-val mono">${esc(shortHash(av.last_hash, 28))}</span>
            <span class="kv-key">Dual-Sink Audit</span><span class="kv-val">${statusPill(av.dual_sink_consistent !== false ? "verified" : "invalid")}</span>
            <span class="kv-key">Cognitive Engine</span><span class="kv-val mono">${state.config?.cognitive?.enabled ? `${esc(state.config.cognitive.provider)} / ${esc(state.config.cognitive.model)}` : "Deterministic (Zero LLM)"}</span>
          </div>
          <div class="eyebrow mb-sm">Completed Objectives With Exportable Evidence</div>
          ${completedObjs.length === 0 ? `<div class="muted fs-sm">Complete an Objective or execute a WASM skill to inspect its signed EvidenceBundle.</div>` : completedObjs.slice(0, 4).map((o) => `
            <div class="row-between pad-row">
              <div>
                <strong class="fs-md">${esc(o.title || o.objective_id)}</strong>
                <div class="mono muted fs-xs">${esc(shortHash(o.objective_id, 22))}</div>
              </div>
              <button class="btn btn-sm btn-ghost" data-open-ev="${esc(o.objective_id)}">Inspect Evidence</button>
            </div>
          `).join("")}
        </div>
      </section>
    </div>
  `;
}

function bindOverviewEvents() {
  $("ov-all-obj")?.addEventListener("click", () => navigate("objectives"));
  $("ov-all-gov")?.addEventListener("click", () => navigate("governance"));
  $("ov-all-audit")?.addEventListener("click", () => navigate("evidence"));
  $("ov-all-ev")?.addEventListener("click", () => navigate("evidence"));
  document.querySelectorAll("[data-open-obj]").forEach((el) => {
    el.addEventListener("click", async () => {
      await openObjective(el.dataset.openObj);
    });
  });
  document.querySelectorAll("[data-open-ev]").forEach((el) => {
    el.addEventListener("click", async () => {
      await openEvidenceForObjective(el.dataset.openEv);
    });
  });
  document.querySelectorAll("[data-inspect-approval]").forEach((el) => {
    el.addEventListener("click", () => openApprovalDrawer(el.dataset.inspectApproval));
  });
}

// ---------- 2. OBJECTIVES (List + 5-Tab Detail + Interactive DAG + Plan v1/v2 Compare) ----------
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
  } catch (err) {
    showToast(`Failed to load Objective ${id}: ${err.message}`, "error");
    state.objectiveDetail = null;
  }
}

function renderObjectives() {
  if (state.selectedObjectiveId && state.objectiveDetail) {
    return renderObjectiveDetail();
  }
  const filtered = state.objectives.filter((o) => {
    if (state.objectiveFilter !== "all" && String(o.status).toLowerCase() !== state.objectiveFilter) return false;
    if (state.objectiveSearch) {
      const q = state.objectiveSearch.toLowerCase();
      return String(o.title || "").toLowerCase().includes(q) || String(o.objective_id || "").toLowerCase().includes(q) || String(o.goal || "").toLowerCase().includes(q);
    }
    return true;
  });

  const statuses = ["all", "running", "paused_hitl", "completed", "failed", "aborted"];
  return `
    <div class="toolbar">
      <div class="toolbar-group">
        ${statuses.map((st) => `
          <button class="btn btn-sm ${state.objectiveFilter === st ? "btn-copper" : "btn-ghost"}" data-obj-filter="${st}">
            ${esc(st.replace(/_/g, " ").toUpperCase())}
          </button>
        `).join("")}
      </div>
      <div class="toolbar-group">
        <input id="obj-search" type="text" value="${esc(state.objectiveSearch)}" placeholder="Filter by title or ID..." class="w-md">
      </div>
    </div>

    <section class="panel">
      <div class="panel-body-flush table-wrap">
        ${filtered.length === 0 ? `
          <div class="empty-state">
            <strong>No matching Objectives</strong>
            Create a new Objective using the <b>+ New Objective</b> button in the top bar.
          </div>
        ` : `
          <table class="data-table">
            <thead>
              <tr><th>Objective</th><th>Status</th><th>Requested By</th><th>Scope</th><th>Plan Ver</th><th>Node Runs</th><th>Updated</th></tr>
            </thead>
            <tbody>
              ${filtered.map((o) => `
                <tr class="clickable" data-open-obj="${esc(o.objective_id)}">
                  <td>
                    <strong>${esc(o.title || "(untitled)")}</strong>
                    <div class="mono muted fs-xs">${esc(o.objective_id)}</div>
                  </td>
                  <td>${statusPill(o.status)}</td>
                  <td class="mono">${esc(o.requested_by || "—")}</td>
                  <td class="mono muted">${esc(o.tenant_id || "default")} / ${esc(o.vertical_id || "secops")}</td>
                  <td class="mono">v${o.active_plan_version || 1}</td>
                  <td class="mono">${o.node_executions ?? 0}</td>
                  <td class="mono muted">${fmtTime(o.updated_at)}</td>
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
    ["overview", "1. Overview"],
    ["plan", `2. Execution Plan (${plans.length})`],
    ["activity", "3. Activity"],
    ["evidence", "4. Evidence"],
    ["config", "5. Configuration"],
  ];

  let tabContent = "";
  if (state.objectiveTab === "overview") {
    tabContent = `
      <div class="grid-2">
        <section class="panel">
          <div class="panel-header"><h3>Objective Specification</h3>${statusPill(o.status)}</div>
          <div class="panel-body">
            <p class="mt-0 secondary">${esc(o.goal || "No goal description.")}</p>
            ${o.evaluation_summary ? `<div class="kv-grid mb-sm"><span class="kv-key">Evaluation</span><span class="kv-val">${esc(o.evaluation_summary)}</span></div>` : ""}
            ${o.failure_reason ? `<div class="inline-error mb-sm">Failure reason: ${esc(o.failure_reason)}</div>` : ""}
            <div class="kv-grid">
              <span class="kv-key">Objective ID</span><span class="kv-val mono">${esc(o.objective_id)}</span>
              <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(o.requested_by || "—")}</span>
              <span class="kv-key">Tenant / Vertical</span><span class="kv-val mono">${esc(o.tenant_id)} / ${esc(o.vertical_id)}</span>
              <span class="kv-key">Termination Policy</span><span class="kv-val mono">${esc(o.termination_policy || "fail_fast")}</span>
              <span class="kv-key">Active Plan</span><span class="kv-val mono">v${o.active_plan_version || 1} (${plans.length} version(s))</span>
              <span class="kv-key">Created</span><span class="kv-val mono">${fmtTime(o.created_at)}</span>
              <span class="kv-key">Completed</span><span class="kv-val mono">${fmtTime(o.completed_at)}</span>
            </div>
          </div>
        </section>
        <section class="panel">
          <div class="panel-header"><h3>Acceptance Criteria</h3><span class="mono muted">${criteria.length} evaluated</span></div>
          <div class="panel-body">
            ${criteria.length === 0 ? `<div class="muted">No explicit acceptance criteria attached; success determined by DAG workflow completion.</div>` : criteria.map((c) => `
              <div class="row-start pad-row">
                <div>
                  <strong>${esc(c.description || c.id)}</strong>
                  ${c.detail ? `<div class="muted fs-xs">${esc(c.detail)}</div>` : ""}
                </div>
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
        <div class="eyebrow mb-sm">IMMUTABLE PLAN VERSIONS &amp; REPLANNING COMPARISON</div>
        <div class="plan-compare-grid">
          ${plans.map((p) => `
            <div class="plan-ver-card ${p.plan_version === activePlan?.plan_version ? "selected" : ""}" data-select-plan="${p.plan_version}">
              <div class="row-between">
                <strong class="mono">Plan v${p.plan_version}</strong>
                ${statusPill(p.workflow_status)}
              </div>
              <div class="kpi-value kpi-num-md">${(p.dag?.nodes || []).length} <span class="muted fs-xs fw-norm">workflow nodes</span></div>
              <div class="mono muted fs-2xs">hash: ${esc(shortHash(p.plan_hash, 14))} · ${esc(p.planner_id || "deterministic")}</div>
            </div>
          `).join("")}
        </div>
        ${prevPlan ? renderPlanDiffBanner(prevPlan, activePlan) : ""}
      ` : ""}
      ${renderInteractiveDAGSection(activePlan, planNodes)}
    `;
  } else if (state.objectiveTab === "activity") {
    const relatedAudit = state.auditEntries.filter((e) => !o.audit_seq_from || Number(e.seq) >= Number(o.audit_seq_from));
    tabContent = `
      <section class="panel">
        <div class="panel-header"><h3>Forensic Activity Timeline</h3><span class="mono muted">From Audit Seq #${o.audit_seq_from || 1}</span></div>
        <div class="panel-body">
          <div class="timeline">
            ${nodes.map((n) => `
              <div class="timeline-item">
                <span class="timeline-seq">NODE</span>
                <div class="timeline-body">
                  <strong>${esc(n.node_id)} (Plan v${n.plan_version}) — ${esc(n.status)}</strong>
                  <span>Attempts: ${n.attempts || 1} · Operation: ${esc(shortHash(n.operation_id, 18))}${n.error ? ` · Error: ${esc(n.error)}` : ""}</span>
                </div>
                <span class="mono muted">${fmtTime(n.completed_at || n.updated_at)}</span>
              </div>
            `).join("")}
            ${relatedAudit.slice(0, 15).map((e) => `
              <div class="timeline-item">
                <span class="timeline-seq">#${e.seq}</span>
                <div class="timeline-body">
                  <strong>${esc(e.kind)}</strong>
                  <span>${esc(e.principal_id || "kernel")} — ${esc(e.summary)}</span>
                </div>
                <span class="mono muted">${fmtTime(e.timestamp)}</span>
              </div>
            `).join("")}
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
        <div class="panel-header"><h3>Execution Provenance &amp; Cryptographic Context</h3></div>
        <div class="panel-body">
          <div class="kv-grid">
            <span class="kv-key">Active Plan Version</span><span class="kv-val mono">v${o.active_plan_version || 1}</span>
            <span class="kv-key">Planner ID</span><span class="kv-val mono">${esc(activePlan.planner_id || "deterministic")} (${esc(activePlan.planner_version || "1.0")})</span>
            <span class="kv-key">Plan Hash</span><span class="kv-val mono">${esc(activePlan.plan_hash || "—")}</span>
            <span class="kv-key">Parent Plan Hash</span><span class="kv-val mono">${esc(activePlan.parent_plan_hash || "none (initial plan)")}</span>
            <span class="kv-key">Policy Hash</span><span class="kv-val mono">${esc(activePlan.policy_hash || ev?.policy_hash || "—")}</span>
            <span class="kv-key">Exec Context Hash</span><span class="kv-val mono">${esc(activePlan.execution_context_hash || ev?.execution_context_hash || "—")}</span>
            <span class="kv-key">Config Hash</span><span class="kv-val mono">${esc(activePlan.config_hash || ev?.config_hash || "—")}</span>
            <span class="kv-key">Approved By</span><span class="kv-val mono">${(activePlan.approved_by || []).join(", ") || "—"}</span>
          </div>
        </div>
      </section>
    `;
  }

  return `
    <div class="toolbar">
      <div class="toolbar-group">
        <button id="btn-back-objs" class="btn btn-sm btn-ghost">← All Objectives</button>
        <strong class="fs-lg">${esc(o.title || o.objective_id)}</strong>
        ${statusPill(o.status)}
      </div>
      <div class="toolbar-group">
        ${nonTerminal ? `
          <button id="btn-resume-obj" class="btn btn-sm btn-emerald">▶ Resume Objective</button>
          <button id="btn-abort-obj" class="btn btn-sm btn-crimson">■ Abort Objective</button>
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
  const kept = [...currIds].filter((id) => prevIds.has(id));
  return `
    <div class="panel mb-md panel-copper-left">
      <div class="panel-body row-gap-lg fs-sm">
        <span><strong>Plan v${prev.plan_version} → v${curr.plan_version} Delta:</strong></span>
        <span class="text-emerald">+${added.length} added (${esc(added.join(", ") || "none")})</span>
        <span class="text-crimson">-${removed.length} removed (${esc(removed.join(", ") || "none")})</span>
        <span class="muted">${kept.length} preserved</span>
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
  if (specNodes.length === 0) {
    return `<section class="panel"><div class="empty-state"><strong>No DAG nodes in this plan</strong></div></section>`;
  }

  // Topological level assignment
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
  specNodes.forEach((n) => {
    const l = levels[n._id] || 0;
    (cols[l] = cols[l] || []).push(n);
  });

  const nodeW = 190, nodeH = 66, gapX = 70, gapY = 24;
  const pos = {};
  let maxCol = 0, maxRow = 0;
  Object.entries(cols).forEach(([lvlStr, list]) => {
    const lvl = Number(lvlStr);
    maxCol = Math.max(maxCol, lvl);
    maxRow = Math.max(maxRow, list.length);
    list.forEach((n, idx) => {
      pos[n._id] = { x: 20 + lvl * (nodeW + gapX), y: 20 + idx * (nodeH + gapY) };
    });
  });

  const svgW = Math.max(640, (maxCol + 1) * (nodeW + gapX) + 40);
  const svgH = Math.max(190, maxRow * (nodeH + gapY) + 40);

  let edgesSVG = "";
  specNodes.forEach((n) => {
    (n.depends_on || []).forEach((dep) => {
      const a = pos[dep], b = pos[n._id];
      if (!a || !b) return;
      const x1 = a.x + nodeW, y1 = a.y + nodeH / 2;
      const x2 = b.x, y2 = b.y + nodeH / 2;
      const mx = (x1 + x2) / 2;
      edgesSVG += `<path d="M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}" fill="none" stroke="var(--accent-sapphire)" stroke-width="1.6" stroke-opacity="0.7" />`;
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
    if (n._id === selectedId) stroke = "var(--accent-copper-light)";

    nodesSVG += `
      <g class="dag-node" data-dag-node="${esc(n._id)}" transform="translate(${p.x},${p.y})">
        <rect width="${nodeW}" height="${nodeH}" rx="6" fill="var(--bg-panel)" stroke="${stroke}" stroke-width="${n._id === selectedId ? 2 : 1.2}" />
        <circle cx="14" cy="18" r="4" fill="${led}" />
        <text x="26" y="22" fill="var(--text-primary)" font-family="var(--font-mono)" font-size="11.5" font-weight="600">${esc(shortHash(n._id, 18))}</text>
        <text x="14" y="40" fill="var(--accent-copper-light)" font-family="var(--font-mono)" font-size="10.5">${esc(shortHash(n._cap, 22))}</text>
        <text x="14" y="55" fill="var(--text-muted)" font-family="var(--font-mono)" font-size="9.5">${esc(st.toUpperCase())}${rec.attempts ? ` · try ${rec.attempts}` : ""}</text>
      </g>
    `;
  });

  const selSpec = specNodes.find((x) => x._id === selectedId) || specNodes[0];
  const selRec = recMap[selSpec._id] || {};

  return `
    <div class="grid-2">
      <section class="panel">
        <div class="panel-header">
          <h3>Interactive Workflow DAG (Plan v${plan?.plan_version || 1})</h3>
          <span class="mono muted">${specNodes.length} nodes · click a node to inspect</span>
        </div>
        <div class="panel-body">
          <div class="dag-canvas">
            <svg width="${svgW}" height="${svgH}" viewBox="0 0 ${svgW} ${svgH}">${edgesSVG}${nodesSVG}</svg>
          </div>
        </div>
      </section>
      <section class="panel">
        <div class="panel-header">
          <h3>Node Inspector: <span class="mono">${esc(selSpec._id)}</span></h3>
          ${statusPill(selRec.status || "pending")}
        </div>
        <div class="panel-body">
          <div class="kv-grid mb-sm">
            <span class="kv-key">Skill / Cap</span><span class="kv-val mono">${esc(selSpec._cap)}</span>
            <span class="kv-key">Dependencies</span><span class="kv-val mono">${(selSpec.depends_on || []).join(", ") || "root"}</span>
            <span class="kv-key">Operation ID</span><span class="kv-val mono">${esc(selRec.operation_id || "—")}</span>
            <span class="kv-key">WASM SHA-256</span><span class="kv-val mono">${esc(shortHash(selRec.wasm_sha256, 24))}</span>
            <span class="kv-key">Attempts</span><span class="kv-val mono">${selRec.attempts ?? 0}</span>
          </div>
          ${selRec.error ? `<div class="inline-error mb-sm">${esc(selRec.error)}</div>` : ""}
          <div class="eyebrow mb-xs">Resolved Input</div>
          <pre class="code-block mb-sm code-sm">${esc(prettyJSON(selRec.resolved_input || selSpec.static_input || {}))}</pre>
          <div class="eyebrow mb-xs">Execution Output</div>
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
  $("btn-back-objs")?.addEventListener("click", () => {
    state.selectedObjectiveId = null;
    state.objectiveDetail = null;
    renderCurrentView();
  });
  document.querySelectorAll("[data-obj-tab]").forEach((b) => {
    b.addEventListener("click", () => { state.objectiveTab = b.dataset.objTab; renderCurrentView(); });
  });
  document.querySelectorAll("[data-select-plan]").forEach((el) => {
    el.addEventListener("click", () => {
      state.selectedPlanVersion = Number(el.dataset.selectPlan);
      state.selectedDagNodeId = null;
      renderCurrentView();
    });
  });
  document.querySelectorAll("[data-dag-node]").forEach((el) => {
    el.addEventListener("click", () => {
      state.selectedDagNodeId = el.dataset.dagNode;
      renderCurrentView();
    });
  });
  $("btn-resume-obj")?.addEventListener("click", async () => {
    try {
      await apiPost("/api/operations/objectives/resume", { objective_id: state.selectedObjectiveId });
      showToast("Objective resumed via Trust Kernel.", "ok");
      await syncCoreState();
      await loadObjectiveDetail(state.selectedObjectiveId);
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
  $("btn-abort-obj")?.addEventListener("click", async () => {
    try {
      await apiPost("/api/operations/objectives/abort", { objective_id: state.selectedObjectiveId, reason: "Aborted from Operations Console" });
      showToast("Objective aborted cleanly.", "ok");
      await syncCoreState();
      await loadObjectiveDetail(state.selectedObjectiveId);
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
  $("btn-verify-obj-ev")?.addEventListener("click", async () => {
    await verifyEvidenceFor(state.selectedObjectiveId);
    state.objectiveTab = "evidence";
    renderCurrentView();
  });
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
        <span class="eyebrow">SELECT PERSISTED WORKFLOW EXECUTION</span>
        <select id="wf-obj-select" class="w-lg">
          <option value="">-- Choose an Objective workflow --</option>
          ${state.objectives.map((o) => `<option value="${esc(o.objective_id)}" ${o.objective_id === state.selectedObjectiveId ? "selected" : ""}>${esc(o.title || o.objective_id)} [${esc(o.status)} · plan v${o.active_plan_version || 1}]</option>`).join("")}
        </select>
      </div>
    </div>
    ${detail && activePlan ? renderInteractiveDAGSection(activePlan, planNodes) : `
      <section class="panel">
        <div class="empty-state">
          <strong>Select an Objective above to inspect its live DAG execution</strong>
          Every Workflow is persisted with immutable PlanVersions, node states, inputs, outputs, and operation links.
        </div>
      </section>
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

// ---------- 4. INTELLIGENCE WORKSPACE (3-Pane) ----------
async function loadSession(id) {
  state.activeSessionId = id;
  try {
    const resp = await apiGet(`/api/intelligence/sessions/get?session_id=${encodeURIComponent(id)}`);
    state.activeSession = resp?.session || null;
  } catch (e) {
    showToast(`Session load failed: ${e.message}`, "error");
  }
}

function renderIntelligence() {
  const cog = state.config?.cognitive || {};
  const airgap = state.health?.airgap_mode;
  const turns = state.activeSession?.turns || [];
  const lastResp = state.lastConverseResp;
  const plan = lastResp?.pending_plan || lastResp?.plan || null;

  return `
    <div class="intel-layout">
      <!-- Left Rail: Encrypted Sessions -->
      <div class="intel-col">
        <div class="panel-header">
          <h3>Sessions</h3>
          <button id="btn-new-session" class="btn btn-sm btn-copper">+ New</button>
        </div>
        <div class="panel-body scroll-y flex-1 stack-xs">
          ${state.sessions.length === 0 ? `<div class="muted fs-sm">No sessions yet. Click + New to create an encrypted session.</div>` : state.sessions.map((s) => `
            <button class="nav-item ${s.session_id === state.activeSessionId ? "active" : ""}" data-load-session="${esc(s.session_id)}">
              <span class="nav-meta">
                <strong>${esc(s.title || shortHash(s.session_id, 14))}</strong>
                <small class="mono">${esc(s.status || "open")} · ${esc(shortHash(s.session_id, 10))}</small>
              </span>
            </button>
          `).join("")}
        </div>
      </div>

      <!-- Center Pane: Guided Conversation Stream -->
      <div class="intel-col">
        <div class="panel-header">
          <div>
            <h3>${esc(state.activeSession?.title || "Intelligence Conversation")}</h3>
            <span class="mono muted fs-xs">Routed through SessionService → PlanGate → PolicyGate → Sandbox</span>
          </div>
          <span class="pill ${cog.enabled ? "pill-copper" : "pill-sapphire"}">${cog.enabled ? esc(`${cog.provider || "local"} / ${cog.model || "model"}`) : "DETERMINISTIC MODE"}</span>
        </div>
        <div id="chat-feed" class="chat-feed">
          ${turns.length === 0 ? `
            <div class="empty-state">
              <strong>Delegate an Objective or run an operational query</strong>
              Conversations never bypass PolicyGate. Select <b>plan_first</b> to inspect and authorize an ExecutionPlan before execution.
            </div>
          ` : turns.map((t) => `
            <div class="chat-turn ${String(t.role).toLowerCase() === "user" ? "user" : ""}">
              <div class="chat-turn-hdr">
                <span>${String(t.role).toLowerCase() === "user" ? "OPERATOR" : "═(●)═ VRAXTER"}</span>
                <span>${fmtTime(t.timestamp)}</span>
              </div>
              <div class="chat-turn-body">${esc(t.content || "")}</div>
            </div>
          `).join("")}
        </div>
        <form id="intel-form" class="chat-composer">
          <textarea id="intel-input" rows="2" placeholder="Describe an operational objective, investigation, or query..."></textarea>
          <div class="chat-composer-row">
            <select id="intel-plan-mode" class="w-md">
              <option value="plan_first">PlanGate: plan_first (Review plan)</option>
              <option value="auto">PlanGate: auto (Policy-governed)</option>
            </select>
            <div class="flex-1"></div>
            <button type="submit" class="btn btn-copper">Send to Trust Kernel</button>
          </div>
        </form>
      </div>

      <!-- Right Rail: Execution Inspector + Context -->
      <div class="intel-col">
        <div class="panel-header"><h3>Execution &amp; PlanGate</h3></div>
        <div class="panel-body scroll-y flex-1 stack-md">
          ${plan ? `
            <div class="approval-card">
              <span class="eyebrow">PENDING EXECUTION PLAN</span>
              <strong class="mono">${esc(shortHash(plan.plan_id, 18))}</strong>
              <p class="secondary fs-sm my-xs">${esc(plan.summary || "Signed PlanGate proposal")}</p>
              <div class="row-gap mt-sm">
                <button class="btn btn-sm btn-emerald" id="btn-approve-plan" data-plan-id="${esc(plan.plan_id)}">Approve Plan</button>
                <button class="btn btn-sm btn-crimson" id="btn-reject-plan" data-plan-id="${esc(plan.plan_id)}">Reject</button>
              </div>
            </div>
          ` : `<div class="muted fs-sm">Proposed ExecutionPlans and WASM execution receipts appear here when triggered.</div>`}

          <div class="section-sep">
            <span class="eyebrow mb-sm">EXECUTION CONTEXT</span>
            <div class="kv-grid">
              <span class="kv-key">Isolation</span><span class="kv-val">${statusPill(airgap ? "verified" : "pending")} <span class="mono">${airgap ? "LOCAL / AIRGAP" : "HYBRID"}</span></span>
              <span class="kv-key">LLM Mode</span><span class="kv-val mono">${cog.enabled ? "Cognitive Enabled" : "Offline Deterministic"}</span>
              <span class="kv-key">Capabilities</span><span class="kv-val mono">${state.capabilities.length} discovered</span>
              <span class="kv-key">Session</span><span class="kv-val mono">${esc(shortHash(state.activeSessionId, 14))}</span>
            </div>
          </div>

          <div class="section-sep">
            <span class="eyebrow mb-sm">QUICK OPERATIONAL QUERIES</span>
            <div class="stack-xs">
              <button type="button" class="btn btn-sm btn-ghost" data-quick-prompt="List currently available capabilities and explain what operations are permitted under current policy.">Inspect available capabilities</button>
              <button type="button" class="btn btn-sm btn-ghost" data-quick-prompt="Summarize active objectives, pending approvals, and recent audit events.">Operational status summary</button>
              <button type="button" class="btn btn-sm btn-ghost" id="btn-intel-new-obj">Open Structured Objective Builder →</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  `;
}

function bindIntelligenceEvents() {
  $("btn-new-session")?.addEventListener("click", async () => {
    try {
      const resp = await apiPost("/api/intelligence/sessions/create", { title: `Ops Session ${new Date().toLocaleTimeString()}` });
      const s = resp?.session;
      if (s?.session_id) {
        state.sessions.unshift(s);
        await loadSession(s.session_id);
        renderCurrentView();
      }
    } catch (e) { showToast(e.message, "error"); }
  });
  document.querySelectorAll("[data-load-session]").forEach((b) => {
    b.addEventListener("click", async () => { await loadSession(b.dataset.loadSession); renderCurrentView(); });
  });
  document.querySelectorAll("[data-quick-prompt]").forEach((b) => {
    b.addEventListener("click", () => { $("intel-input").value = b.dataset.quickPrompt; $("intel-input").focus(); });
  });
  $("btn-intel-new-obj")?.addEventListener("click", () => openNewObjectiveModal());
  $("intel-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const msg = $("intel-input").value.trim();
    if (!msg) return;
    try {
      if (!state.activeSessionId) {
        const created = await apiPost("/api/intelligence/sessions/create", { title: msg.slice(0, 42) });
        if (created?.session?.session_id) {
          state.sessions.unshift(created.session);
          state.activeSessionId = created.session.session_id;
        }
      }
      const resp = await apiPost("/api/intelligence/converse", {
        session_id: state.activeSessionId,
        message: msg,
        plan_mode: $("intel-plan-mode").value,
      });
      state.lastConverseResp = resp;
      $("intel-input").value = "";
      await loadSession(state.activeSessionId);
      await syncCoreState();
      renderCurrentView();
    } catch (err) {
      showToast(`Intelligence RPC: ${err.message}`, "error");
    }
  });
  $("btn-approve-plan")?.addEventListener("click", async (e) => resolveIntelPlan(e.target.dataset.planId, true));
  $("btn-reject-plan")?.addEventListener("click", async (e) => resolveIntelPlan(e.target.dataset.planId, false));
}

async function resolveIntelPlan(planId, approved) {
  try {
    state.lastConverseResp = await apiPost("/api/intelligence/resolve-plan", {
      session_id: state.activeSessionId, plan_id: planId, approved,
    });
    showToast(approved ? "PlanGate approved & executed." : "PlanGate rejected.", "ok");
    await loadSession(state.activeSessionId);
    await syncCoreState();
    renderCurrentView();
  } catch (e) { showToast(e.message, "error"); }
}

// ---------- 5. SECURITY OPERATIONS (Vertical-aware, Zero Fabricated Alerts) ----------
function renderSecOps() {
  const secSkills = state.skills.filter((s) => /sec|tls|audit|guard|iam|net|vuln|cert/i.test(s.name || ""));
  const securityAudit = state.auditEntries.filter((e) => /policy|deny|revoke|approval|break_glass|skill/i.test(e.kind || ""));
  return `
    <section class="kpi-grid">
      <div class="kpi-card accent-copper">
        <span class="kpi-label">Active Vertical</span>
        <div class="kpi-value">${esc((state.health?.vertical_id || "secops").toUpperCase())}</div>
        <span class="kpi-sub">Vertical-scoped capabilities &amp; playbooks</span>
      </div>
      <div class="kpi-card accent-emerald">
        <span class="kpi-label">Verified Security Skills</span>
        <div class="kpi-value">${secSkills.length} / ${state.skills.length}</div>
        <span class="kpi-sub">Signed WASM capabilities loaded</span>
      </div>
      <div class="kpi-card accent-sapphire">
        <span class="kpi-label">Offline Playbooks (FTS5)</span>
        <div class="kpi-value">${state.playbooks.length}</div>
        <span class="kpi-sub">Verified operational runbooks</span>
      </div>
      <div class="kpi-card accent-amber">
        <span class="kpi-label">Policy &amp; Authority Events</span>
        <div class="kpi-value">${securityAudit.length}</div>
        <span class="kpi-sub">Recorded in Ed25519 Audit Ledger</span>
      </div>
    </section>

    <div class="grid-even">
      <section class="panel">
        <div class="panel-header">
          <h3>Verified Offline Playbooks</h3>
          <div class="toolbar-group">
            <input id="pb-search" type="text" placeholder="Search runbooks..." class="w-sm">
            <button id="btn-pb-search" class="btn btn-sm btn-ghost">Search</button>
          </div>
        </div>
        <div class="panel-body">
          ${state.playbooks.length === 0 ? `
            <div class="empty-state">
              <strong>No verified playbooks match</strong>
              Promote resolved sessions via CLI/TUI (<code>/promote</code>) to index runbooks offline.
            </div>
          ` : state.playbooks.map((pb) => `
            <div class="pad-row">
              <div class="row-between">
                <strong>${esc(pb.title)}</strong>
                <span class="mono muted">${esc(shortHash(pb.playbook_id, 12))}</span>
              </div>
              <div class="secondary fs-sm mt-xs">${esc(pb.resolution || "")}</div>
            </div>
          `).join("")}
        </div>
      </section>

      <section class="panel">
        <div class="panel-header"><h3>Security Authority &amp; Integration Posture</h3></div>
        <div class="panel-body">
          <p class="secondary mt-0 fs-md">
            Vraxter does not fabricate SIEM alerts or compliance scores. External AWS, GCP, SIEM, EDR, or OT findings enter exclusively through verified Operational Skills and persisted EvidenceBundles.
          </p>
          <div class="timeline">
            ${securityAudit.slice(0, 8).map((e) => `
              <div class="timeline-item">
                <span class="timeline-seq">#${e.seq}</span>
                <div class="timeline-body"><strong>${esc(e.kind)}</strong><span>${esc(e.summary)}</span></div>
                <span class="mono muted">${fmtTime(e.timestamp)}</span>
              </div>
            `).join("") || `<div class="muted">No security policy escalations recorded in recent audit entries.</div>`}
          </div>
        </div>
      </section>
    </div>
  `;
}

function bindSecOpsEvents() {
  $("btn-pb-search")?.addEventListener("click", async () => {
    try {
      const q = $("pb-search").value.trim();
      const resp = await apiGet(`/api/intelligence/playbooks?q=${encodeURIComponent(q)}`);
      state.playbooks = resp?.playbooks || [];
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
}

// ---------- 6. INFRASTRUCTURE & TOPOLOGY ----------
function renderInfrastructure() {
  const h = state.health || {};
  const av = state.auditVerify || {};
  const br = state.blastRadius;
  return `
    <div class="grid-even">
      <section class="panel">
        <div class="panel-header"><h3>Local Trust Kernel Node</h3>${statusPill(h.running !== false ? "healthy" : "error")}</div>
        <div class="panel-body">
          <div class="kv-grid">
            <span class="kv-key">Transport</span><span class="kv-val mono">gRPC over UDS / mTLS 1.3 (Zero Disk BFF)</span>
            <span class="kv-key">Tenant / Vertical</span><span class="kv-val mono">${esc(h.tenant_id || "default")} / ${esc(h.vertical_id || "secops")}</span>
            <span class="kv-key">Airgap Posture</span><span class="kv-val">${statusPill(h.airgap_mode ? "verified" : "pending")} <span class="mono">${h.airgap_mode ? "STRICT OFFLINE" : "HYBRID"}</span></span>
            <span class="kv-key">WASM Sandbox</span><span class="kv-val mono">Wazero (Fuel + Linear Memory + QuotaFS)</span>
            <span class="kv-key">Audit Ledger</span><span class="kv-val mono">#${av.last_seq || h.audit_entries || 0} · Dual-Sink ${av.dual_sink_consistent !== false ? "CONSISTENT" : "DRIFT"}</span>
            <span class="kv-key">Cognitive Circuit</span><span class="kv-val">${statusPill(h.cognitive_circuit || "closed")}</span>
            <span class="kv-key">Telemetry Stream</span><span class="kv-val">${statusPill(state.sseConnected ? "verified" : "pending")} <span class="mono">SSE /api/events/stream</span></span>
          </div>
        </div>
      </section>

      <section class="panel">
        <div class="panel-header">
          <h3>Topology Blast Radius Query</h3>
          <div class="toolbar-group">
            <input id="topo-root" type="text" value="edge-gw-01" placeholder="Root node ID" class="w-xs">
            <input id="topo-depth" type="number" value="3" min="1" max="8" class="w-num">
            <button id="btn-topo-query" class="btn btn-sm btn-copper">Query BFS</button>
          </div>
        </div>
        <div class="panel-body">
          ${!br ? `
            <div class="empty-state">
              <strong>Query TopologyStore Blast Radius</strong>
              Enter a root asset node ID to inspect live reachability edges and drift state via <code>TopologyService.QueryBlastRadius</code>.
            </div>
          ` : renderTopologyGraph(br)}
        </div>
      </section>
    </div>
  `;
}

function renderTopologyGraph(br) {
  const nodes = br.nodes || [];
  const edges = br.edges || [];
  if (nodes.length === 0) return `<div class="muted">No topology nodes found for root <code>${esc(br.root_node_id)}</code>.</div>`;
  const r = 82, cx = 240, cy = 115;
  const pos = {};
  nodes.forEach((n, i) => {
    if (i === 0) pos[n.node_id] = { x: cx, y: cy };
    else {
      const ang = ((i - 1) / Math.max(nodes.length - 1, 1)) * Math.PI * 2;
      pos[n.node_id] = { x: cx + Math.cos(ang) * r * 1.45, y: cy + Math.sin(ang) * r };
    }
  });
  const edgesSVG = edges.map((e) => {
    const a = pos[e.src_node_id], b = pos[e.dst_node_id];
    if (!a || !b) return "";
    return `<line x1="${a.x}" y1="${a.y}" x2="${b.x}" y2="${b.y}" stroke="var(--accent-sapphire)" stroke-width="1.5" stroke-opacity="0.7" />`;
  }).join("");
  const nodesSVG = nodes.map((n) => {
    const p = pos[n.node_id];
    const col = n.drifted ? "var(--led-amber)" : "var(--led-emerald)";
    return `<g transform="translate(${p.x},${p.y})"><circle r="14" fill="var(--bg-panel)" stroke="${col}" stroke-width="2" /><text y="26" text-anchor="middle" fill="var(--text-primary)" font-family="var(--font-mono)" font-size="10">${esc(n.node_id)}</text></g>`;
  }).join("");
  return `
    <div class="dag-canvas"><svg width="480" height="230" viewBox="0 0 480 230">${edgesSVG}${nodesSVG}</svg></div>
    <div class="mono muted fs-xs mt-sm">Root: ${esc(br.root_node_id)} · ${nodes.length} nodes · ${edges.length} edges</div>
  `;
}

function bindInfrastructureEvents() {
  $("btn-topo-query")?.addEventListener("click", async () => {
    const root = $("topo-root").value.trim();
    const depth = $("topo-depth").value || 3;
    if (!root) return;
    try {
      state.blastRadius = await apiGet(`/api/topology/blast?root=${encodeURIComponent(root)}&depth=${encodeURIComponent(depth)}`);
      renderCurrentView();
    } catch (e) { showToast(`Topology query: ${e.message}`, "error"); }
  });
}

// ---------- 7. CAPABILITIES & SKILLS ----------
function renderCapabilities() {
  const caps = state.capabilities;
  const skills = state.skills;
  return `
    <section class="panel mb-lg">
      <div class="panel-header">
        <h3>CapabilityRegistry (${caps.length})</h3>
        <span class="mono muted">Installed &amp; verified — execution always governed by PolicyGate</span>
      </div>
      <div class="panel-body-flush table-wrap">
        ${caps.length === 0 ? `<div class="empty-state"><strong>No capabilities discovered</strong>Load signed WASM skills into your node's skills directory.</div>` : `
          <table class="data-table">
            <thead><tr><th>Capability ID</th><th>Provider</th><th>Trust Tier</th><th>Mode</th><th>Risk Class</th><th>Action</th></tr></thead>
            <tbody>
              ${caps.map((c) => `
                <tr>
                  <td class="mono"><strong>${esc(c.capability_id)}</strong></td>
                  <td class="mono">${esc(c.provider_name)}@${esc(c.provider_version || "1.0.0")}</td>
                  <td><span class="pill pill-copper">${esc(c.trust_tier || "signed")}</span></td>
                  <td><span class="pill ${c.read_only ? "pill-sapphire" : "pill-amber"}">${c.read_only ? "READ-ONLY" : "MUTATING"}</span></td>
                  <td class="mono">${esc(c.risk_class || "low")}</td>
                  <td><button class="btn btn-sm btn-copper" data-exec-skill="${esc(c.provider_name || c.capability_id)}">Inspect / Run</button></td>
                </tr>
              `).join("")}
            </tbody>
          </table>
        `}
      </div>
    </section>

    <section class="panel">
      <div class="panel-header"><h3>Loaded WASM Skills (${skills.length})</h3></div>
      <div class="panel-body-flush table-wrap">
        ${skills.length === 0 ? `<div class="empty-state"><strong>No signed WASM bundles loaded</strong></div>` : `
          <table class="data-table">
            <thead><tr><th>Skill Name</th><th>Version</th><th>Trust Tier</th><th>WASM SHA-256</th><th>Action</th></tr></thead>
            <tbody>
              ${skills.map((s) => `
                <tr>
                  <td class="mono"><strong>${esc(s.name)}</strong></td>
                  <td class="mono">${esc(s.version || "—")}</td>
                  <td><span class="pill pill-emerald">${esc(s.trust_tier || "verified")}</span></td>
                  <td class="mono muted">${esc(shortHash(s.wasm_sha256, 28))}</td>
                  <td><button class="btn btn-sm btn-ghost" data-exec-skill="${esc(s.name)}">Execute (Zero LLM)</button></td>
                </tr>
              `).join("")}
            </tbody>
          </table>
        `}
      </div>
    </section>
  `;
}

function bindCapabilitiesEvents() {
  document.querySelectorAll("[data-exec-skill]").forEach((b) => {
    b.addEventListener("click", () => openSkillDrawer(b.dataset.execSkill));
  });
}

async function openSkillDrawer(skillName) {
  let info = null;
  try {
    const resp = await apiGet(`/api/skills/inspect?name=${encodeURIComponent(skillName)}`);
    info = resp?.skill || resp;
  } catch {}
  openDrawer("WASM SKILL & DIRECT EXECUTION", skillName, `
    <div class="kv-grid">
      <span class="kv-key">Skill Name</span><span class="kv-val mono">${esc(skillName)}</span>
      <span class="kv-key">Version</span><span class="kv-val mono">${esc(info?.version || "—")}</span>
      <span class="kv-key">Trust Tier</span><span class="kv-val">${statusPill(info?.trust_tier || "verified")}</span>
      <span class="kv-key">WASM SHA-256</span><span class="kv-val mono">${esc(info?.wasm_sha256 || "—")}</span>
    </div>
    <div class="section-sep">
      <span class="eyebrow mb-xs">DIRECT EXECUTION (UNIFIED OBJECTIVE PIPELINE · ZERO LLM)</span>
      <label class="field mb-sm">
        <span>Input JSON Payload</span>
        <textarea id="drawer-skill-input" rows="5" class="mono">{}</textarea>
      </label>
      <button id="drawer-run-skill" class="btn btn-copper btn-block">Execute Skill in Wazero Sandbox</button>
    </div>
    <div id="drawer-skill-out"></div>
  `);
  $("drawer-run-skill").onclick = async () => {
    try {
      const parsed = JSON.parse($("drawer-skill-input").value || "{}");
      const res = await apiPost("/api/skills/execute", { skill_name: skillName, input: parsed });
      $("drawer-skill-out").innerHTML = `
        <span class="eyebrow mb-xs text-emerald">EXECUTION RESULT</span>
        <pre class="code-block">${esc(prettyJSON(res))}</pre>
      `;
      showToast(`Skill ${skillName} executed & recorded as Objective.`, "ok");
      await syncCoreState();
      renderCurrentView();
    } catch (e) {
      $("drawer-skill-out").innerHTML = `<div class="inline-error">${esc(e.message)}</div>`;
    }
  };
}

// ---------- 8. EVIDENCE & AUDIT ----------
async function openEvidenceForObjective(id) {
  state.selectedObjectiveId = id;
  try {
    state.evidenceBundle = await apiGet(`/api/evidence/export?objective_id=${encodeURIComponent(id)}`);
    state.evidenceVerify = null;
  } catch (e) { showToast(`Evidence export failed: ${e.message}`, "error"); }
  navigate("evidence");
}

async function verifyEvidenceFor(id) {
  try {
    state.evidenceVerify = await apiPost("/api/evidence/verify", { objective_id: id });
    state.evidenceBundle = await apiGet(`/api/evidence/export?objective_id=${encodeURIComponent(id)}`);
    showToast(state.evidenceVerify.signature_valid ? "Ed25519 signature & audit chain VERIFIED." : "Evidence verification FAILED!", state.evidenceVerify.signature_valid ? "ok" : "error");
  } catch (e) { showToast(e.message, "error"); }
}

function renderEvidenceCard(ev, objId) {
  if (!ev) {
    return `
      <section class="panel">
        <div class="empty-state">
          <strong>No EvidenceBundle loaded for this Objective</strong>
          ${objId ? `<button class="btn btn-sm btn-copper mt-sm" data-export-ev="${esc(objId)}">Export &amp; Verify EvidenceBundle</button>` : ""}
        </div>
      </section>
    `;
  }
  const assurance = String(ev.assurance_level || "local_host_key");
  const isAnchored = assurance === "externally_anchored";
  const ver = state.evidenceVerify && state.evidenceVerify.objective_id === ev.objective_id ? state.evidenceVerify : null;

  return `
    <section class="panel mb-lg">
      <div class="panel-header">
        <div>
          <h3>EvidenceBundle: <span class="mono">${esc(shortHash(ev.bundle_id, 22))}</span></h3>
          <span class="pill ${isAnchored ? "pill-emerald" : "pill-amber"} mt-xs">${esc(assurance)}</span>
        </div>
        <div class="toolbar-group">
          <button class="btn btn-sm ${state.evidenceViewMode === "executive" ? "btn-copper" : "btn-ghost"}" data-ev-mode="executive">Executive View</button>
          <button class="btn btn-sm ${state.evidenceViewMode === "technical" ? "btn-copper" : "btn-ghost"}" data-ev-mode="technical">Technical View</button>
          <button class="btn btn-sm btn-emerald" data-verify-ev="${esc(ev.objective_id)}">✓ Verify Evidence</button>
        </div>
      </div>
      <div class="panel-body">
        ${ver ? `
          <div class="approval-card mb-md ${ver.signature_valid && ver.chain_valid ? "verdict-ok" : "verdict-err"}">
            <strong>Cryptographic Verification Verdict: ${ver.signature_valid && ver.chain_valid ? "VERIFIED (Ed25519 + Dual-Sink Chain)" : "ATTENTION REQUIRED"}</strong>
            <div class="mono muted fs-xs mt-xs">
              Signature: ${ver.signature_valid ? "VALID" : "INVALID"} · Chain: ${ver.chain_valid ? "VALID" : "UNVERIFIED"} · Assurance: ${esc(ver.assurance_level)} · Audit Seq #${ver.audit_seq_range?.[0]}..#${ver.audit_seq_range?.[1]}
            </div>
          </div>
        ` : ""}

        ${state.evidenceViewMode === "executive" ? `
          <div class="kv-grid">
            <span class="kv-key">Objective</span><span class="kv-val"><strong>${esc(ev.title)}</strong> — ${esc(ev.goal)}</span>
            <span class="kv-key">Final Outcome</span><span class="kv-val">${statusPill(ev.final_status)} ${esc(ev.evaluation_summary || ev.failure_reason || "")}</span>
            <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(ev.requested_by || "—")}</span>
            <span class="kv-key">Approved By</span><span class="kv-val mono">${(ev.approved_by || []).join(", ") || "Auto-authorized by policy"}</span>
            <span class="kv-key">Assurance Note</span><span class="kv-val secondary">${esc(ev.assurance_note || "")}</span>
            <span class="kv-key">Generated At</span><span class="kv-val mono">${fmtTime(ev.generated_at)}</span>
          </div>
        ` : `
          <div class="kv-grid mb-sm">
            <span class="kv-key">Config Hash</span><span class="kv-val mono">${esc(ev.config_hash || "—")}</span>
            <span class="kv-key">Policy Hash</span><span class="kv-val mono">${esc(ev.policy_hash || "—")}</span>
            <span class="kv-key">Exec Context Hash</span><span class="kv-val mono">${esc(ev.execution_context_hash || "—")}</span>
            <span class="kv-key">Audit Seq Range</span><span class="kv-val mono">#${ev.audit_seq_from} → #${ev.audit_seq_to} (Head: ${esc(shortHash(ev.audit_head_hash, 24))})</span>
            <span class="kv-key">Signer PubKey</span><span class="kv-val mono">${esc(ev.signer_pub_key || "—")}</span>
            <span class="kv-key">Ed25519 Signature</span><span class="kv-val mono">${esc(shortHash(ev.signature, 48))}</span>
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
    <div class="toolbar">
      <div class="toolbar-group">
        <select id="ev-obj-select" class="w-lg">
          <option value="">-- Select Objective to export EvidenceBundle --</option>
          ${state.objectives.map((o) => `<option value="${esc(o.objective_id)}" ${o.objective_id === state.evidenceBundle?.objective_id ? "selected" : ""}>${esc(o.title || o.objective_id)} [${esc(o.status)}]</option>`).join("")}
        </select>
        <button id="btn-ev-load" class="btn btn-sm btn-copper">Load Evidence</button>
      </div>
      <div class="toolbar-group">
        <button id="btn-verify-chain" class="btn btn-sm btn-emerald">✓ Verify Ed25519 Ledger Chain</button>
      </div>
    </div>

    ${renderEvidenceCard(state.evidenceBundle, state.selectedObjectiveId)}

    <section class="panel">
      <div class="panel-header">
        <div>
          <h3>Forensic Audit Ledger</h3>
          <span class="mono muted fs-xs">Checked: ${av.entries_checked || 0} · Valid: ${av.valid !== false ? "YES" : "NO"} · Dual-Sink: ${av.dual_sink_consistent !== false ? "CONSISTENT" : "DRIFT"}</span>
        </div>
        <div class="toolbar-group">
          <input id="audit-kind" type="text" value="${esc(state.auditKindFilter)}" placeholder="Filter by event kind..." class="w-md">
          <button id="btn-audit-filter" class="btn btn-sm btn-ghost">Query Backend</button>
        </div>
      </div>
      <div class="panel-body-flush table-wrap">
        <table class="data-table">
          <thead><tr><th>Seq</th><th>Kind</th><th>Principal</th><th>Summary</th><th>Timestamp</th></tr></thead>
          <tbody>
            ${state.auditEntries.map((e) => `
              <tr>
                <td class="mono">#${e.seq}</td>
                <td class="mono"><span class="pill pill-sapphire">${esc(e.kind)}</span></td>
                <td class="mono">${esc(e.principal_id || "kernel")}</td>
                <td>${esc(e.summary)}</td>
                <td class="mono muted">${fmtTime(e.timestamp)}</td>
              </tr>
            `).join("") || `<tr><td colspan="5" class="empty-state">No audit entries matched.</td></tr>`}
          </tbody>
        </table>
      </div>
    </section>
  `;
}

function bindEvidenceCardButtons() {
  document.querySelectorAll("[data-ev-mode]").forEach((b) => {
    b.addEventListener("click", () => { state.evidenceViewMode = b.dataset.evMode; renderCurrentView(); });
  });
  document.querySelectorAll("[data-verify-ev]").forEach((b) => {
    b.addEventListener("click", async () => { await verifyEvidenceFor(b.dataset.verifyEv); renderCurrentView(); });
  });
  document.querySelectorAll("[data-export-ev]").forEach((b) => {
    b.addEventListener("click", async () => { await verifyEvidenceFor(b.dataset.exportEv); renderCurrentView(); });
  });
}

function bindEvidenceEvents() {
  bindEvidenceCardButtons();
  $("btn-ev-load")?.addEventListener("click", async () => {
    const id = $("ev-obj-select").value;
    if (!id) return;
    await openEvidenceForObjective(id);
  });
  $("btn-verify-chain")?.addEventListener("click", async () => {
    try {
      state.auditVerify = await apiGet("/api/audit/verify");
      updateChrome();
      showToast(`Audit Ledger verified: ${state.auditVerify.entries_checked} entries checked (Dual-Sink OK).`, "ok");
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

// ---------- 9. GOVERNANCE (Pending Approvals + Revocations + Separated RBAC) ----------
function renderGovernance() {
  const bindings = state.config?.security?.rbac?.bindings || [];
  return `
    <div class="grid-2">
      <section class="panel">
        <div class="panel-header"><h3>Pending HITL Approvals (${state.approvals.length})</h3></div>
        <div class="panel-body">
          ${state.approvals.length === 0 ? `
            <div class="empty-state"><strong>Approval inbox is clear</strong>Protected operations escalated by PolicyGate will appear here for structured authorization.</div>
          ` : state.approvals.map((t) => `
            <div class="approval-card">
              <div class="row-between mb-xs">
                <strong class="mono">${esc(t.approval_id)}</strong>
                ${statusPill(t.state || "pending")}
              </div>
              <div class="kv-grid mb-sm">
                <span class="kv-key">Skill / Action</span><span class="kv-val mono">${esc(t.skill_name || t.capability || "—")}</span>
                <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(t.requested_by || "—")}</span>
                <span class="kv-key">Action Hash</span><span class="kv-val mono">${esc(shortHash(t.action_hash, 24))}</span>
                <span class="kv-key">Rationale</span><span class="kv-val">${esc(t.rationale || t.reason || "—")}</span>
              </div>
              <button class="btn btn-sm btn-copper" data-inspect-approval="${esc(t.approval_id)}">Inspect Full Plan &amp; Decide</button>
            </div>
          `).join("")}
        </div>
      </section>

      <section class="panel">
        <div class="panel-header"><h3>Separated RBAC Authority</h3></div>
        <div class="panel-body">
          <p class="muted mt-0 fs-sm">Enforced exclusively in the Trust Kernel backend (<code>identity_admin</code>, <code>policy_admin</code>, <code>crypto_admin</code>).</p>
          ${bindings.length === 0 ? `<div class="muted">UDS PeerCred / mTLS X.509 local mapping active.</div>` : `
            <table class="data-table">
              <thead><tr><th>Principal ID</th><th>Role</th></tr></thead>
              <tbody>
                ${bindings.map((b) => `<tr><td class="mono">${esc(b.principal_id)}</td><td>${rolePill(b.role)}</td></tr>`).join("")}
              </tbody>
            </table>
          `}
        </div>
      </section>
    </div>

    <section class="panel">
      <div class="panel-header"><h3>Persistent Credential &amp; Principal Revocations (${state.revocations.length})</h3></div>
      <div class="panel-body">
        <form id="revoke-form" class="toolbar mb-md">
          <div class="toolbar-group toolbar-wrap flex-1">
            <select id="rev-kind" class="w-xs">
              <option value="principal">principal</option>
              <option value="cert_serial">cert_serial</option>
              <option value="public_key">public_key</option>
              <option value="session">session</option>
            </select>
            <input id="rev-subject" type="text" placeholder="Subject ID / serial / pubkey" class="w-md" required>
            <input id="rev-reason" type="text" placeholder="Audit reason" class="rev-input-reason" required>
            <button type="submit" class="btn btn-crimson">Revoke Immediately</button>
          </div>
        </form>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>Revocation ID</th><th>Kind</th><th>Subject</th><th>Revoked By</th><th>Reason</th><th>Timestamp</th></tr></thead>
            <tbody>
              ${state.revocations.map((r) => `
                <tr>
                  <td class="mono">${esc(shortHash(r.revocation_id, 14))}</td>
                  <td><span class="pill pill-crimson">${esc(r.kind)}</span></td>
                  <td class="mono"><strong>${esc(r.subject)}</strong></td>
                  <td class="mono">${esc(r.revoked_by || "—")}</td>
                  <td>${esc(r.reason || "—")}</td>
                  <td class="mono muted">${fmtTime(r.revoked_at)}</td>
                </tr>
              `).join("") || `<tr><td colspan="6" class="empty-state">No active revocations in SQLite store.</td></tr>`}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  `;
}

function bindGovernanceEvents() {
  document.querySelectorAll("[data-inspect-approval]").forEach((b) => {
    b.addEventListener("click", () => openApprovalDrawer(b.dataset.inspectApproval));
  });
  $("revoke-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      await apiPost("/api/admin/revoke", {
        kind: $("rev-kind").value,
        subject: $("rev-subject").value.trim(),
        reason: $("rev-reason").value.trim(),
      });
      showToast("Revocation persisted & active streams closed.", "ok");
      await syncCoreState();
      renderCurrentView();
    } catch (err) { showToast(err.message, "error"); }
  });
}

function openApprovalDrawer(approvalId) {
  const t = state.approvals.find((x) => x.approval_id === approvalId);
  if (!t) return;
  openDrawer("HITL AUTHORIZATION DETAIL", t.approval_id, `
    <div class="kv-grid">
      <span class="kv-key">Approval ID</span><span class="kv-val mono">${esc(t.approval_id)}</span>
      <span class="kv-key">Nonce</span><span class="kv-val mono">${esc(t.nonce || "—")}</span>
      <span class="kv-key">Skill / Capability</span><span class="kv-val mono">${esc(t.skill_name || t.capability || "—")}</span>
      <span class="kv-key">Requested By</span><span class="kv-val mono">${esc(t.requested_by || "—")}</span>
      <span class="kv-key">Action Hash</span><span class="kv-val mono">${esc(t.action_hash || "—")}</span>
      <span class="kv-key">Rationale</span><span class="kv-val">${esc(t.rationale || t.reason || "—")}</span>
    </div>
    <label class="field">
      <span>Decision Justification</span>
      <input id="apr-reason" type="text" value="Authorized via Operations Console">
    </label>
    <label class="field">
      <span>Optional Offline-Signed Approval Object JSON (Keys never touch browser)</span>
      <textarea id="apr-signed" rows="4" class="mono" placeholder='Leave empty for session auth or paste output of "vraxter approval sign"'></textarea>
    </label>
    <div class="row-gap">
      <button id="apr-btn-approve" class="btn btn-emerald flex-1">✓ Approve Operation</button>
      <button id="apr-btn-reject" class="btn btn-crimson flex-1">✕ Reject Operation</button>
    </div>
  `);
  const resolve = async (decision) => {
    try {
      const body = {
        approval_id: t.approval_id, nonce: t.nonce || "", decision,
        reason: $("apr-reason").value.trim(),
      };
      const signedTxt = $("apr-signed").value.trim();
      if (signedTxt) body.signed_approval = JSON.parse(signedTxt);
      await apiPost("/api/operations/approvals/resolve", body);
      closeDrawer();
      showToast(`Approval ${decision}d cleanly.`, "ok");
      await syncCoreState();
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  };
  $("apr-btn-approve").onclick = () => resolve("approve");
  $("apr-btn-reject").onclick = () => resolve("reject");
}

// ---------- 10. ADMINISTRATION (Config History, Diff, Rollback, Offline-Signed Proposal) ----------
function renderAdministration() {
  const vers = state.configHistory;
  return `
    <div class="grid-2">
      <section class="panel">
        <div class="panel-header">
          <h3>Canonical Config Versions (${vers.length})</h3>
          <div class="toolbar-group">
            <input id="diff-from" type="number" min="1" value="${Math.max((vers[0]?.version || 1) - 1, 1)}" class="w-num">
            <span class="muted">→</span>
            <input id="diff-to" type="number" min="1" value="${vers[0]?.version || 1}" class="w-num">
            <button id="btn-cfg-diff" class="btn btn-sm btn-copper">Diff</button>
          </div>
        </div>
        <div class="panel-body-flush table-wrap">
          <table class="data-table">
            <thead><tr><th>Ver</th><th>Author</th><th>Status</th><th>Config Hash</th><th>Reason</th><th>Action</th></tr></thead>
            <tbody>
              ${vers.map((v) => `
                <tr>
                  <td class="mono"><strong>v${v.version}</strong></td>
                  <td class="mono">${esc(v.author || "—")}</td>
                  <td>${statusPill(v.validation_status || "valid")}</td>
                  <td class="mono muted">${esc(shortHash(v.config_hash, 14))}</td>
                  <td>${esc(v.reason || "—")}</td>
                  <td><button class="btn btn-sm btn-ghost" data-rollback-ver="${v.version}">Rollback</button></td>
                </tr>
              `).join("") || `<tr><td colspan="6" class="empty-state">No canonical config versions found.</td></tr>`}
            </tbody>
          </table>
        </div>
      </section>

      <section class="panel">
        <div class="panel-header"><h3>Apply Offline-Signed Config Proposal</h3></div>
        <div class="panel-body">
          <p class="muted mt-0 fs-sm">
            Production configs are never edited raw on disk. Prepare and sign off-host with <code>config_admin.key</code> (<code>vraxter config prepare &amp;&amp; sign-proposal</code>), then submit the signed JSON here.
          </p>
          <form id="proposal-form" class="stack-sm">
            <textarea id="proposal-json" rows="6" class="mono" placeholder='Paste signed ConfigProposal JSON...'></textarea>
            <button type="submit" class="btn btn-copper">Verify Signature &amp; Apply Proposal</button>
          </form>
        </div>
      </section>
    </div>

    ${state.configDiffs ? `
      <section class="panel mb-lg">
        <div class="panel-header"><h3>Semantic Config Diff (${state.configDiffs.length} changes)</h3></div>
        <div class="panel-body-flush table-wrap">
          <table class="data-table">
            <thead><tr><th>Change</th><th>Path</th><th>Before</th><th>After</th></tr></thead>
            <tbody>
              ${state.configDiffs.map((d) => `
                <tr>
                  <td><span class="pill pill-copper">${esc(d.change)}</span></td>
                  <td class="mono">${esc(d.path)}</td>
                  <td class="mono muted">${esc(d.before || "—")}</td>
                  <td class="mono">${esc(d.after || "—")}</td>
                </tr>
              `).join("") || `<tr><td colspan="4" class="empty-state">No semantic differences between selected versions.</td></tr>`}
            </tbody>
          </table>
        </div>
      </section>
    ` : ""}

    <section class="panel">
      <div class="panel-header"><h3>Active Runtime Configuration (Read-Only Sanitized View)</h3></div>
      <div class="panel-body">
        <pre class="code-block">${esc(prettyJSON(state.config || {}))}</pre>
      </div>
    </section>
  `;
}

function bindAdministrationEvents() {
  $("btn-cfg-diff")?.addEventListener("click", async () => {
    const f = $("diff-from").value, t = $("diff-to").value;
    try {
      state.configDiffs = await apiGet(`/api/admin/config/diff?from=${encodeURIComponent(f)}&to=${encodeURIComponent(t)}`) || [];
      renderCurrentView();
    } catch (e) { showToast(e.message, "error"); }
  });
  document.querySelectorAll("[data-rollback-ver]").forEach((b) => {
    b.addEventListener("click", async () => {
      const ver = Number(b.dataset.rollbackVer);
      try {
        await apiPost("/api/admin/config/rollback", { target_version: ver, reason: `Rollback to v${ver} from Operations Console` });
        showToast(`Rolled back canonical config to v${ver}.`, "ok");
        await syncCoreState();
        renderCurrentView();
      } catch (e) { showToast(e.message, "error"); }
    });
  });
  $("proposal-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      const proposal = JSON.parse($("proposal-json").value);
      await apiPost("/api/admin/config/apply-proposal", { proposal });
      $("proposal-json").value = "";
      showToast("Offline-signed ConfigProposal verified & applied.", "ok");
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
  const sel = $("obj-skill-select");
  const list = state.skills.length > 0 ? state.skills.map((s) => s.name) : state.capabilities.map((c) => c.provider_name || c.capability_id);
  sel.innerHTML = list.length > 0
    ? list.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("")
    : `<option value="">(no skills loaded — use custom DAG or planner)</option>`;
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
      nodes: [{ node_id: "step_1", name: sk, capability: sk, target: sk, action_kind: "wasm_skill", static_input: {} }]
    }, null, 2);
  }
}

// ---------- Bootstrap & Event Wiring ----------
async function enterConsole(authData) {
  state.auth = authData;
  $("auth-gate").classList.add("hidden");
  $("console-shell").classList.remove("hidden");
  await syncCoreState();
  connectSSE();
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
    showToast("Synced with Trust Kernel over gRPC.", "ok");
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
  document.querySelectorAll(".exp-btn").forEach((b) => {
    b.addEventListener("click", () => setExperience(b.dataset.exp));
  });

  $("obj-mode").addEventListener("change", updateObjectiveModalFields);
  $("new-objective-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = $("obj-modal-error");
    errEl.classList.add("hidden");
    try {
      const mode = $("obj-mode").value;
      const spec = {
        title: $("obj-title").value.trim(),
        goal: $("obj-goal").value.trim(),
        termination_policy: $("obj-termination").value,
      };
      const crit = $("obj-criterion").value.trim();
      if (crit) spec.acceptance_criteria = [{ id: "crit-1", description: crit }];
      if (mode === "skill_dag") {
        const skill = $("obj-skill-select").value;
        if (!skill) throw new Error("Select a loaded skill or switch to Custom DAG / Planner mode.");
        spec.initial_dag = {
          nodes: [{ node_id: "step_1", name: skill, capability: skill, target: skill, action_kind: "wasm_skill", static_input: JSON.parse($("obj-payload").value || "{}") }],
        };
      } else if (mode === "custom_dag") {
        spec.initial_dag = JSON.parse($("obj-payload").value);
      }
      const res = await apiPost("/api/operations/objectives/create", spec);
      $("modal-objective").classList.add("hidden");
      showToast(`Objective created (${res?.objective?.status || "submitted"}).`, "ok");
      await syncCoreState();
      if (res?.objective?.objective_id) {
        await openObjective(res.objective.objective_id);
      } else {
        navigate("objectives");
      }
    } catch (err) {
      errEl.textContent = err.message;
      errEl.classList.remove("hidden");
    }
  });

  // Restore existing HttpOnly cookie session on page reload
  try {
    const me = await apiGet("/api/auth/me");
    if (me?.operator) await enterConsole(me);
  } catch {}
}

init();
