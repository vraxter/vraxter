// Package web implements the P2.3 Secure Admin Web Console BFF.
//
// Security invariant: this package communicates with Vraxter exclusively over
// gRPC (UDS / mTLS 1.3). It NEVER accesses SQLite, config.yaml, or key files
// directly on disk.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
)

const (
	sessionCookieName = "vx_session"
	csrfHeaderName    = "X-CSRF-Token"
	defaultSessionTTL = 15 * time.Minute
	maxBodyBytes      = 1 << 20
)

// Config configures the hardened gRPC-only Admin Web BFF.
type Config struct {
	TenantID       string
	VerticalID     string
	BootstrapToken string
	SessionTTL     time.Duration
	SecureCookies  bool
	RPCTimeout     time.Duration
	Now            func() time.Time
}

type webSession struct {
	ID        string
	Operator  string
	CSRFToken string
	ExpiresAt time.Time
	Revoked   bool
}

// BFF serves the 3 operational areas (Operations, Administration,
// Observability & Audit) exclusively over gRPC with CSRF + HttpOnly/SameSite
// cookie + TTL + active session revocation enforcement.
type BFF struct {
	cfg        Config
	token      string
	now        func() time.Time
	rpcTimeout time.Duration

	configCli vraxterv1.ConfigServiceClient
	auditCli  vraxterv1.AuditServiceClient
	approvCli vraxterv1.ApprovalServiceClient
	objCli    vraxterv1.ObjectiveServiceClient
	adminCli  vraxterv1.AdminServiceClient

	mu       sync.RWMutex
	sessions map[string]*webSession
	revoked  map[string]bool
	mux      *http.ServeMux
}

// NewBFF constructs a strictly gRPC-only Admin Web BFF bound to conn.
func NewBFF(conn *grpc.ClientConn, cfg Config) (*BFF, error) {
	if conn == nil {
		return nil, errors.New("gRPC client connection is required")
	}
	tok := strings.TrimSpace(cfg.BootstrapToken)
	if tok == "" {
		tok = randomHex(32)
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = defaultSessionTTL
	}
	if cfg.RPCTimeout <= 0 {
		cfg.RPCTimeout = 15 * time.Second
	}
	if strings.TrimSpace(cfg.TenantID) == "" {
		cfg.TenantID = "default"
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	b := &BFF{
		cfg:        cfg,
		token:      tok,
		now:        nowFn,
		rpcTimeout: cfg.RPCTimeout,
		configCli:  vraxterv1.NewConfigServiceClient(conn),
		auditCli:   vraxterv1.NewAuditServiceClient(conn),
		approvCli:  vraxterv1.NewApprovalServiceClient(conn),
		objCli:     vraxterv1.NewObjectiveServiceClient(conn),
		adminCli:   vraxterv1.NewAdminServiceClient(conn),
		sessions:   make(map[string]*webSession),
		revoked:    make(map[string]bool),
		mux:        http.NewServeMux(),
	}
	b.registerRoutes()
	return b, nil
}

// BootstrapToken returns the session login token for operator handoff.
func (b *BFF) BootstrapToken() string { return b.token }

// ServeHTTP enforces strict security headers on every HTTP response.
func (b *BFF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	b.mux.ServeHTTP(w, r)
}

// RevokeSession immediately revokes an active BFF session ID.
func (b *BFF) RevokeSession(sessionID string) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return
	}
	b.mu.Lock()
	b.revoked[id] = true
	if s, ok := b.sessions[id]; ok {
		s.Revoked = true
		delete(b.sessions, id)
	}
	b.mu.Unlock()
}

// RevokePrincipal immediately revokes all active BFF sessions belonging to op.
func (b *BFF) RevokePrincipal(operator string) int {
	target := strings.TrimSpace(operator)
	if target == "" {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for id, s := range b.sessions {
		if s.Operator == target {
			s.Revoked = true
			b.revoked[id] = true
			delete(b.sessions, id)
			n++
		}
	}
	return n
}

func (b *BFF) registerRoutes() {
	b.mux.HandleFunc("/", b.handleDashboard)
	b.mux.HandleFunc("/api/auth/login", b.handleLogin)
	b.mux.HandleFunc("/api/auth/logout", b.requireAuth(true, b.handleLogout))

	// Area 1: Operations
	b.mux.HandleFunc("/api/operations/objectives", b.requireAuth(false, b.handleListObjectives))
	b.mux.HandleFunc("/api/operations/approvals", b.requireAuth(false, b.handleListApprovals))
	b.mux.HandleFunc("/api/operations/approvals/resolve", b.requireAuth(true, b.handleResolveApproval))

	// Area 2: Administration
	b.mux.HandleFunc("/api/admin/revocations", b.requireAuth(false, b.handleListRevocations))
	b.mux.HandleFunc("/api/admin/revoke", b.requireAuth(true, b.handleRevoke))
	b.mux.HandleFunc("/api/admin/config/history", b.requireAuth(false, b.handleConfigHistory))
	b.mux.HandleFunc("/api/admin/config/diff", b.requireAuth(false, b.handleConfigDiff))
	b.mux.HandleFunc("/api/admin/config/rollback", b.requireAuth(true, b.handleConfigRollback))

	// Area 3: Observability & Audit
	b.mux.HandleFunc("/api/audit/verify", b.requireAuth(false, b.handleAuditVerify))
	b.mux.HandleFunc("/api/audit/query", b.requireAuth(false, b.handleAuditQuery))
	b.mux.HandleFunc("/api/health", b.requireAuth(false, b.handleHealth))
	b.mux.HandleFunc("/api/evidence/export", b.requireAuth(false, b.handleExportEvidence))
}

func (b *BFF) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Token    string `json:"token"`
		Operator string `json:"operator"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid login JSON")
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.Token)), []byte(b.token)) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "invalid bootstrap token")
		return
	}
	op := strings.TrimSpace(req.Operator)
	if op == "" {
		op = "web-operator"
	}
	now := b.now().UTC()
	sess := &webSession{
		ID:        randomHex(32),
		Operator:  op,
		CSRFToken: randomHex(32),
		ExpiresAt: now.Add(b.cfg.SessionTTL),
	}
	b.mu.Lock()
	b.sessions[sess.ID] = sess
	b.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.ID,
		Path:     "/",
		HttpOnly: true,
		Secure:   b.cfg.SecureCookies,
		SameSite: http.SameSiteStrictMode,
		Expires:  sess.ExpiresAt,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"operator":   sess.Operator,
		"csrf_token": sess.CSRFToken,
		"expires_at": sess.ExpiresAt.Format(time.RFC3339),
	})
}

func (b *BFF) handleLogout(w http.ResponseWriter, r *http.Request, sess *webSession) {
	b.RevokeSession(sess.ID)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   b.cfg.SecureCookies,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

func (b *BFF) requireAuth(mutating bool, next func(http.ResponseWriter, *http.Request, *webSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if mutating && r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		if !mutating && r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		c, err := r.Cookie(sessionCookieName)
		if err != nil || strings.TrimSpace(c.Value) == "" {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		b.mu.RLock()
		isRev := b.revoked[c.Value]
		sess, ok := b.sessions[c.Value]
		b.mu.RUnlock()
		if isRev || !ok || sess.Revoked {
			writeJSONError(w, http.StatusUnauthorized, "session invalid or revoked")
			return
		}
		if b.now().UTC().After(sess.ExpiresAt) {
			b.RevokeSession(sess.ID)
			writeJSONError(w, http.StatusUnauthorized, "session expired")
			return
		}
		if mutating {
			gotCSRF := strings.TrimSpace(r.Header.Get(csrfHeaderName))
			if gotCSRF == "" || subtle.ConstantTimeCompare([]byte(gotCSRF), []byte(sess.CSRFToken)) != 1 {
				writeJSONError(w, http.StatusForbidden, "invalid or missing CSRF token")
				return
			}
		}
		next(w, r, sess)
	}
}

func (b *BFF) rpcCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), b.rpcTimeout)
}

func (b *BFF) handleListObjectives(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ListObjectives(ctx, &vraxterv1.ListObjectivesRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Limit: 50,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleListApprovals(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.approvCli.ListPending(ctx, &vraxterv1.ListPendingRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleResolveApproval(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		ApprovalID         string          `json:"approval_id"`
		Nonce              string          `json:"nonce"`
		Decision           string          `json:"decision"`
		Reason             string          `json:"reason"`
		SignedApprovalJSON json.RawMessage `json:"signed_approval,omitempty"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.approvCli.ResolveApproval(ctx, &vraxterv1.ResolveApprovalRequest{
		TenantId:           b.cfg.TenantID,
		VerticalId:         b.cfg.VerticalID,
		ApprovalId:         req.ApprovalID,
		Nonce:              req.Nonce,
		Decision:           req.Decision,
		Reason:             req.Reason,
		SignedApprovalJson: req.SignedApprovalJSON,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleListRevocations(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.ListRevocations(ctx, &vraxterv1.ListRevocationsRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Kind: r.URL.Query().Get("kind"),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetRevocationsJson())
}

func (b *BFF) handleRevoke(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		Kind    string `json:"kind"`
		Subject string `json:"subject"`
		Reason  string `json:"reason"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.Revoke(ctx, &vraxterv1.RevokeRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
		Kind: req.Kind, Subject: req.Subject, Reason: req.Reason,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	switch req.Kind {
	case "principal":
		b.RevokePrincipal(req.Subject)
	case "session":
		b.RevokeSession(req.Subject)
	}
	writeRawJSON(w, http.StatusOK, resp.GetRevocationJson())
}

func (b *BFF) handleConfigHistory(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.ConfigHistory(ctx, &vraxterv1.ConfigHistoryRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Limit: 25,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetVersionsJson())
}

func (b *BFF) handleConfigDiff(w http.ResponseWriter, r *http.Request, _ *webSession) {
	fromV, _ := strconv.Atoi(r.URL.Query().Get("from"))
	toV, _ := strconv.Atoi(r.URL.Query().Get("to"))
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.ConfigDiff(ctx, &vraxterv1.ConfigDiffRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
		FromVersion: int32(fromV), ToVersion: int32(toV),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetDiffsJson())
}

func (b *BFF) handleConfigRollback(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		TargetVersion int    `json:"target_version"`
		Reason        string `json:"reason"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.ConfigRollback(ctx, &vraxterv1.ConfigRollbackRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
		TargetVersion: int32(req.TargetVersion), Reason: req.Reason,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetVersionJson())
}

func (b *BFF) handleAuditVerify(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.auditCli.VerifyChain(ctx, &vraxterv1.VerifyChainRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleAuditQuery(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.auditCli.QueryAudit(ctx, &vraxterv1.QueryAuditRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
		Kind: r.URL.Query().Get("kind"), Limit: 50,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleHealth(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.configCli.GetHealth(ctx, &vraxterv1.GetHealthRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleExportEvidence(w http.ResponseWriter, r *http.Request, _ *webSession) {
	objID := strings.TrimSpace(r.URL.Query().Get("objective_id"))
	if objID == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id query param is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ExportEvidence(ctx, &vraxterv1.ExportEvidenceRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ObjectiveId: objID,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetBundleJson())
}

func (b *BFF) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(dashboardHTML))
}

func decodeLimitedJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	return dec.Decode(dst)
}

func writeProtoOrErr(w http.ResponseWriter, msg proto.Message, err error) {
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	raw, mErr := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(msg)
	if mErr != nil {
		writeJSONError(w, http.StatusInternalServerError, "marshal error")
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func writeRawJSON(w http.ResponseWriter, code int, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if len(raw) == 0 {
		raw = []byte("null")
	}
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	raw, _ := json.Marshal(v)
	writeRawJSON(w, code, raw)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

const dashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Vraxter Admin Console (gRPC-Only BFF)</title>
<style>
  body { background:#0b0f17; color:#e6edf3; font-family:ui-monospace,SFMono-Regular,Menlo,monospace; margin:0; padding:24px; }
  h1 { color:#58a6ff; margin-top:0; }
  .grid { display:grid; grid-template-columns:repeat(3,1fr); gap:16px; }
  .card { background:#161b22; border:1px solid #30363d; border-radius:8px; padding:16px; }
  input,button { background:#0d1117; color:#e6edf3; border:1px solid #30363d; padding:6px 10px; border-radius:4px; }
  button { background:#238636; border-color:#2ea043; cursor:pointer; }
  pre { background:#0d1117; padding:10px; border-radius:6px; overflow:auto; max-height:260px; font-size:12px; }
</style>
</head>
<body>
<h1>Vraxter Sovereign Trust Kernel — Admin Console</h1>
<p>Strictly gRPC-only BFF (zero direct SQLite, config.yaml, or key file access). Areas: <b>Operations</b>, <b>Administration</b>, <b>Observability &amp; Audit</b>.</p>
<div class="card" style="margin-bottom:16px">
  <input id="tok" type="password" placeholder="Bootstrap session token" size="42">
  <input id="op" type="text" placeholder="Operator ID" value="local-admin">
  <button onclick="login()">Sign In</button>
  <button onclick="refreshAll()">Refresh</button>
  <span id="status"></span>
</div>
<div class="grid">
  <div class="card"><h3>1. Operations</h3><pre id="ops">Sign in to inspect objectives &amp; pending HITL approvals.</pre></div>
  <div class="card"><h3>2. Administration</h3><pre id="adm">Sign in to inspect config versions &amp; revocations.</pre></div>
  <div class="card"><h3>3. Observability &amp; Audit</h3><pre id="aud">Sign in to inspect AuditLedger chain &amp; health.</pre></div>
</div>
<script>
let csrf = "";
async function login() {
  const r = await fetch("/api/auth/login", {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({token:document.getElementById("tok").value, operator:document.getElementById("op").value})});
  const j = await r.json();
  if (!r.ok) { document.getElementById("status").textContent = "ERR: " + j.error; return; }
  csrf = j.csrf_token;
  document.getElementById("status").textContent = "Authenticated as " + j.operator;
  refreshAll();
}
async function refreshAll() {
  const [obj, app, hist, rev, ver, hlth] = await Promise.all([
    fetch("/api/operations/objectives").then(r=>r.json()),
    fetch("/api/operations/approvals").then(r=>r.json()),
    fetch("/api/admin/config/history").then(r=>r.json()),
    fetch("/api/admin/revocations").then(r=>r.json()),
    fetch("/api/audit/verify").then(r=>r.json()),
    fetch("/api/health").then(r=>r.json()),
  ]);
  document.getElementById("ops").textContent = JSON.stringify({objectives:obj, approvals:app}, null, 2);
  document.getElementById("adm").textContent = JSON.stringify({config_history:hist, revocations:rev}, null, 2);
  document.getElementById("aud").textContent = JSON.stringify({health:hlth, audit_verify:ver}, null, 2);
}
</script>
</body>
</html>`
