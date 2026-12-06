// Package web implements the Vraxter Operations Console BFF.
//
// Security invariant: this package communicates with Vraxter exclusively over
// gRPC (UDS / mTLS 1.3). It NEVER accesses SQLite, config.yaml, or key files
// directly on disk.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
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
	"github.com/vraxter/ui/theme"
)

//go:embed assets/index.html assets/app.css assets/app.js
var consoleAssets embed.FS

const (
	sessionCookieName = "vx_session"
	csrfHeaderName    = "X-CSRF-Token"
	defaultSessionTTL = 15 * time.Minute
	maxBodyBytes      = 1 << 20
)

// Config configures the hardened gRPC-only Vraxter Operations Console BFF.
type Config struct {
	TenantID           string
	VerticalID         string
	BootstrapToken     string
	SessionTTL         time.Duration
	SecureCookies      bool
	RPCTimeout         time.Duration
	Now                func() time.Time
	HubRegistryURL     string
	HubRootPubKeyHex   string
	HubAuthorPubKeyHex string
}

type webSession struct {
	ID        string
	Operator  string
	CSRFToken string
	ExpiresAt time.Time
	Revoked   bool
}

// BFF serves the Vraxter Operations Console (Operations, Intelligence,
// Governance, Infrastructure, Evidence & Audit, and Administration) exclusively
// over gRPC with CSRF + HttpOnly/SameSite cookie + TTL + active session
// revocation enforcement and Server-Sent Events live telemetry streaming.
type BFF struct {
	cfg        Config
	token      string
	now        func() time.Time
	rpcTimeout time.Duration
	tokensCSS  []byte

	configCli   vraxterv1.ConfigServiceClient
	auditCli    vraxterv1.AuditServiceClient
	approvCli   vraxterv1.ApprovalServiceClient
	objCli      vraxterv1.ObjectiveServiceClient
	adminCli    vraxterv1.AdminServiceClient
	skillCli    vraxterv1.SkillServiceClient
	sessionCli  vraxterv1.SessionServiceClient
	topoCli     vraxterv1.TopologyServiceClient
	playbookCli vraxterv1.PlaybookServiceClient
	eventCli    vraxterv1.EventServiceClient

	mu       sync.RWMutex
	sessions map[string]*webSession
	revoked  map[string]bool
	mux      *http.ServeMux
}

// NewBFF constructs a strictly gRPC-only Operations Console BFF bound to conn.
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
		cfg:         cfg,
		token:       tok,
		now:         nowFn,
		rpcTimeout:  cfg.RPCTimeout,
		tokensCSS:   []byte(theme.ExportCSSVars()),
		configCli:   vraxterv1.NewConfigServiceClient(conn),
		auditCli:    vraxterv1.NewAuditServiceClient(conn),
		approvCli:   vraxterv1.NewApprovalServiceClient(conn),
		objCli:      vraxterv1.NewObjectiveServiceClient(conn),
		adminCli:    vraxterv1.NewAdminServiceClient(conn),
		skillCli:    vraxterv1.NewSkillServiceClient(conn),
		sessionCli:  vraxterv1.NewSessionServiceClient(conn),
		topoCli:     vraxterv1.NewTopologyServiceClient(conn),
		playbookCli: vraxterv1.NewPlaybookServiceClient(conn),
		eventCli:    vraxterv1.NewEventServiceClient(conn),
		sessions:    make(map[string]*webSession),
		revoked:     make(map[string]bool),
		mux:         http.NewServeMux(),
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
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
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
	// Embedded Offline SPA & Canonical TUI Theme Tokens
	b.mux.HandleFunc("/", b.handleDashboard)
	b.mux.HandleFunc("/assets/tokens.css", b.handleTokensCSS)
	b.mux.HandleFunc("/assets/app.css", b.handleEmbeddedAsset("assets/app.css", "text/css; charset=utf-8"))
	b.mux.HandleFunc("/assets/app.js", b.handleEmbeddedAsset("assets/app.js", "application/javascript; charset=utf-8"))

	// Session Authentication
	b.mux.HandleFunc("/api/auth/login", b.handleLogin)
	b.mux.HandleFunc("/api/auth/me", b.requireAuth(false, b.handleMe))
	b.mux.HandleFunc("/api/auth/logout", b.requireAuth(true, b.handleLogout))

	// Real-Time Server-Sent Events (bridging gRPC EventService.SubscribeTelemetry)
	b.mux.HandleFunc("/api/events/stream", b.requireAuth(false, b.handleTelemetrySSE))

	// Operations, Objectives & Workflows
	b.mux.HandleFunc("/api/operations/objectives", b.requireAuth(false, b.handleListObjectives))
	b.mux.HandleFunc("/api/operations/objectives/get", b.requireAuth(false, b.handleGetObjective))
	b.mux.HandleFunc("/api/operations/objectives/create", b.requireAuth(true, b.handleCreateObjective))
	b.mux.HandleFunc("/api/operations/objectives/resume", b.requireAuth(true, b.handleResumeObjective))
	b.mux.HandleFunc("/api/operations/objectives/abort", b.requireAuth(true, b.handleAbortObjective))
	b.mux.HandleFunc("/api/operations/approvals", b.requireAuth(false, b.handleListApprovals))
	b.mux.HandleFunc("/api/operations/approvals/resolve", b.requireAuth(true, b.handleResolveApproval))

	// Intelligence Workspace (SessionService + PlanGate + Playbooks)
	b.mux.HandleFunc("/api/intelligence/sessions", b.requireAuth(false, b.handleListSessions))
	b.mux.HandleFunc("/api/intelligence/sessions/get", b.requireAuth(false, b.handleGetSession))
	b.mux.HandleFunc("/api/intelligence/sessions/create", b.requireAuth(true, b.handleCreateSession))
	b.mux.HandleFunc("/api/intelligence/converse", b.requireAuth(true, b.handleConverse))
	b.mux.HandleFunc("/api/intelligence/resolve-plan", b.requireAuth(true, b.handleResolvePlan))
	b.mux.HandleFunc("/api/intelligence/playbooks", b.requireAuth(false, b.handleSearchPlaybooks))

	// Capabilities, Skills & Vraxter Hub Integration
	b.mux.HandleFunc("/api/capabilities", b.requireAuth(false, b.handleListCapabilities))
	b.mux.HandleFunc("/api/skills", b.requireAuth(false, b.handleListSkills))
	b.mux.HandleFunc("/api/skills/inspect", b.requireAuth(false, b.handleInspectSkill))
	b.mux.HandleFunc("/api/skills/execute", b.requireAuth(true, b.handleExecuteSkill))
	b.mux.HandleFunc("/api/hub/skills", b.requireAuth(false, b.handleHubSearch))
	b.mux.HandleFunc("/api/hub/install", b.requireAuth(true, b.handleHubInstall))

	// Infrastructure & Topology
	b.mux.HandleFunc("/api/health", b.requireAuth(false, b.handleHealth))
	b.mux.HandleFunc("/api/config", b.requireAuth(false, b.handleGetConfig))
	b.mux.HandleFunc("/api/topology/blast", b.requireAuth(false, b.handleBlastRadius))

	// Evidence & Audit
	b.mux.HandleFunc("/api/audit/verify", b.requireAuth(false, b.handleAuditVerify))
	b.mux.HandleFunc("/api/audit/query", b.requireAuth(false, b.handleAuditQuery))
	b.mux.HandleFunc("/api/evidence/export", b.requireAuth(false, b.handleExportEvidence))
	b.mux.HandleFunc("/api/evidence/verify", b.requireAuth(true, b.handleVerifyEvidence))

	// Administration & Governance
	b.mux.HandleFunc("/api/admin/revocations", b.requireAuth(false, b.handleListRevocations))
	b.mux.HandleFunc("/api/admin/revoke", b.requireAuth(true, b.handleRevoke))
	b.mux.HandleFunc("/api/admin/config/history", b.requireAuth(false, b.handleConfigHistory))
	b.mux.HandleFunc("/api/admin/config/diff", b.requireAuth(false, b.handleConfigDiff))
	b.mux.HandleFunc("/api/admin/config/rollback", b.requireAuth(true, b.handleConfigRollback))
	b.mux.HandleFunc("/api/admin/config/apply-proposal", b.requireAuth(true, b.handleApplySignedProposal))
}

func (b *BFF) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	raw, err := consoleAssets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "console UI unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(raw)
}

func (b *BFF) handleTokensCSS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write(b.tokensCSS)
}

func (b *BFF) handleEmbeddedAsset(path, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		raw, err := consoleAssets.ReadFile(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(raw)
	}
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
		"operator":    sess.Operator,
		"csrf_token":  sess.CSRFToken,
		"expires_at":  sess.ExpiresAt.Format(time.RFC3339),
		"tenant_id":   b.cfg.TenantID,
		"vertical_id": b.cfg.VerticalID,
	})
}

func (b *BFF) handleMe(w http.ResponseWriter, _ *http.Request, sess *webSession) {
	writeJSON(w, http.StatusOK, map[string]any{
		"operator":    sess.Operator,
		"csrf_token":  sess.CSRFToken,
		"expires_at":  sess.ExpiresAt.Format(time.RFC3339),
		"tenant_id":   b.cfg.TenantID,
		"vertical_id": b.cfg.VerticalID,
	})
}

func (b *BFF) handleLogout(w http.ResponseWriter, _ *http.Request, sess *webSession) {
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

func (b *BFF) handleApplySignedProposal(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		Proposal json.RawMessage `json:"proposal"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || len(req.Proposal) == 0 {
		writeJSONError(w, http.StatusBadRequest, "proposal JSON is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.adminCli.ApplySignedProposal(ctx, &vraxterv1.ApplySignedProposalRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ProposalJson: req.Proposal,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetVersionJson())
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
	raw, mErr := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}).Marshal(msg)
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
