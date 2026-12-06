package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

// TestBFF_StaticGuardrail_ZeroDirectDiskAccess guarantees every non-test Go file
// in internal/web strictly talks over gRPC and NEVER imports os, database/sql, or pkg/config.
func TestBFF_StaticGuardrail_ZeroDirectDiskAccess(t *testing.T) {
	fset := token.NewFileSet()
	forbidden := []string{`"os"`, `"database/sql"`, `"github.com/vraxter/core/pkg/config"`, `"io/ioutil"`}
	for _, file := range []string{"bff.go", "handlers_ops.go", "handlers_sse.go", "handlers_hub.go"} {
		f, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, imp := range f.Imports {
			for _, bad := range forbidden {
				if imp.Path.Value == bad {
					t.Fatalf("SECURITY VIOLATION in %s: Web BFF must be strictly gRPC-only; forbidden import %s found", file, bad)
				}
			}
		}
	}
}

func startTestKernelAndBFF(t *testing.T, nowFn func() time.Time) (*BFF, *runtime.Kernel, func()) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	skillPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, auditPriv, _ := ed25519.GenerateKey(rand.Reader)
	masterKey := make([]byte, 32)
	_, _ = rand.Read(masterKey)

	cfg := config.VerticalConfig{
		TenantID:   "default",
		VerticalID: "secops",
		Governance: config.GovernanceConfig{Profile: config.ProfileSingleOperator},
		OODA:       config.OODAConfig{MaxParallelActions: 2},
		StateLimits: config.StateLimitsConfig{
			MaxEntities: 64, MaxEntityBytes: 4096, MaxRecentEvents: 64,
		},
		DefaultSandboxLimits: kernel.ResourceLimits{
			MaxFuel: 5_000_000, MaxMemoryPages: 16, Timeout: 5 * time.Second,
			MaxDiskBytes: 65536, MaxFiles: 4, MaxFileBytes: 16384, MaxStdoutBytes: 8192, MaxStderrBytes: 4096,
		},
		Security: config.SecurityConfig{
			AirgapMode:          true,
			Network:             config.NetworkAllowlistConfig{DefaultMode: kernel.NetworkModeNone},
			Crypto:              config.CryptoConfig{AuditMaxFileBytes: 1 << 20, AuditMaxBackups: 2},
			TrustedSkillPubKeys: []string{hex.EncodeToString(skillPub)},
			Policy:              config.PolicyConfig{DefaultEffect: kernel.EffectDeny},
		},
	}
	k, err := runtime.NewBuilder(
		runtime.WithVerticalConfig(cfg),
		runtime.WithStorageDir(dir),
		runtime.WithMasterKey(masterKey),
		runtime.WithAuditSigningKey(auditPriv),
	).Build(ctx)
	if err != nil {
		t.Fatalf("Build kernel: %v", err)
	}
	if err := k.Start(ctx); err != nil {
		t.Fatalf("Start kernel: %v", err)
	}

	sockDir, err := os.MkdirTemp("", "vxw")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	sockPath := filepath.Join(sockDir, "w.sock")
	pm, err := runtime.CurrentLocalPeerMapping("bff-admin", "default", "secops", kernel.RoleSecurityAdmin, []string{"default"})
	if err != nil {
		t.Fatalf("CurrentLocalPeerMapping: %v", err)
	}
	srv, err := k.NewGRPCServer(config.TransportConfig{
		UDS: config.UDSConfig{Enabled: true, SocketPath: sockPath},
	}, []runtime.PeerMapping{pm})
	if err != nil {
		t.Fatalf("NewGRPCServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	conn, err := grpc.NewClient("passthrough:///uds",
		grpc.WithContextDialer(func(dCtx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "unix", sockPath)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	bff, err := NewBFF(conn, Config{
		TenantID:       "default",
		VerticalID:     "secops",
		BootstrapToken: "test-bootstrap-secret-token",
		SessionTTL:     5 * time.Minute,
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewBFF: %v", err)
	}
	cleanup := func() {
		_ = conn.Close()
		srv.Stop()
		_ = k.Stop(ctx)
		_ = os.RemoveAll(sockDir)
	}
	return bff, k, cleanup
}

func TestBFF_SecurityControls_Auth_CSRF_TTL_Revocation_AndAllThreeAreas(t *testing.T) {
	curTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	bff, _, cleanup := startTestKernelAndBFF(t, func() time.Time { return curTime })
	defer cleanup()

	// 0. Dashboard HTML returns 200 with strict security headers.
	rec := httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected dashboard response/headers: code=%d hdr=%v", rec.Code, rec.Header())
	}

	// 1. Unauthenticated request MUST be rejected with 401.
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d", rec.Code)
	}

	// 2. Bad login token MUST be rejected with 401.
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"wrong"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong login token, got %d", rec.Code)
	}

	// 3. Valid login issues HttpOnly + SameSite=Strict cookie + CSRF token.
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"test-bootstrap-secret-token","operator":"alice"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly+SameSiteStrict cookie, got %+v", cookies)
	}
	sessCookie := cookies[0]
	var loginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginResp)
	if loginResp.CSRFToken == "" {
		t.Fatal("expected non-empty CSRF token")
	}

	// 4. All 3 Areas over gRPC (Operations, Administration, Observability & Audit) return 200.
	for _, ep := range []string{
		"/api/operations/objectives",
		"/api/operations/approvals",
		"/api/admin/revocations",
		"/api/admin/config/history",
		"/api/audit/verify",
		"/api/audit/query",
		"/api/health",
	} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(sessCookie)
		r := httptest.NewRecorder()
		bff.ServeHTTP(r, req)
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d %s", ep, r.Code, r.Body.String())
		}
	}

	// 5. CSRF Enforcement: POST without X-CSRF-Token or with wrong token MUST return 403!
	postNoCSRF := httptest.NewRequest(http.MethodPost, "/api/admin/revoke", bytes.NewBufferString(`{"kind":"principal","subject":"mallory","reason":"test"}`))
	postNoCSRF.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, postNoCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden without CSRF header, got %d", rec.Code)
	}

	postBadCSRF := httptest.NewRequest(http.MethodPost, "/api/admin/revoke", bytes.NewBufferString(`{"kind":"principal","subject":"mallory","reason":"test"}`))
	postBadCSRF.AddCookie(sessCookie)
	postBadCSRF.Header.Set(csrfHeaderName, "wrong-csrf-token")
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, postBadCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden with wrong CSRF header, got %d", rec.Code)
	}

	// 6. POST WITH valid X-CSRF-Token succeeds over gRPC AdminService.Revoke!
	postValid := httptest.NewRequest(http.MethodPost, "/api/admin/revoke", bytes.NewBufferString(`{"kind":"principal","subject":"mallory","reason":"compromised"}`))
	postValid.AddCookie(sessCookie)
	postValid.Header.Set(csrfHeaderName, loginResp.CSRFToken)
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, postValid)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mallory") {
		t.Fatalf("expected 200 on valid CSRF revoke, got %d %s", rec.Code, rec.Body.String())
	}

	// 7. Session TTL expiry: advancing clock past 5m MUST invalidate session with 401!
	curTime = curTime.Add(6 * time.Minute)
	reqExpired := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqExpired.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, reqExpired)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired session, got %d", rec.Code)
	}

	// 8. Real session revocation: login fresh session, revoke principal -> MUST fail with 401!
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"test-bootstrap-secret-token","operator":"charlie"}`)))
	charlieCookie := rec.Result().Cookies()[0]
	if n := bff.RevokePrincipal("charlie"); n != 1 {
		t.Fatalf("expected 1 revoked session for charlie, got %d", n)
	}
	reqRev := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqRev.AddCookie(charlieCookie)
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, reqRev)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after principal session revocation, got %d", rec.Code)
	}

	// 9. Exercise remaining handlers (logout, config diff/rollback, approval resolve, evidence export, 405, 404).
	rec = httptest.NewRecorder()
	bff.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"token":"test-bootstrap-secret-token","operator":"dana"}`)))
	danaCookie := rec.Result().Cookies()[0]
	var danaLogin struct{ CSRFToken string `json:"csrf_token"` }
	_ = json.Unmarshal(rec.Body.Bytes(), &danaLogin)

	// 404 on unknown root path, 405 on wrong HTTP methods.
	r404 := httptest.NewRecorder()
	bff.ServeHTTP(r404, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if r404.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", r404.Code)
	}
	r405 := httptest.NewRecorder()
	bff.ServeHTTP(r405, httptest.NewRequest(http.MethodGet, "/api/auth/login", nil))
	if r405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", r405.Code)
	}
	r405b := httptest.NewRecorder()
	reqPostOnGet := httptest.NewRequest(http.MethodPost, "/api/health", nil)
	reqPostOnGet.AddCookie(danaCookie)
	bff.ServeHTTP(r405b, reqPostOnGet)
	if r405b.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", r405b.Code)
	}

	// Config diff & rollback (hits gRPC cleanly).
	reqDiff := httptest.NewRequest(http.MethodGet, "/api/admin/config/diff?from=1&to=1", nil)
	reqDiff.AddCookie(danaCookie)
	rDiff := httptest.NewRecorder()
	bff.ServeHTTP(rDiff, reqDiff)
	if rDiff.Code != http.StatusOK {
		t.Fatalf("config diff failed: %d %s", rDiff.Code, rDiff.Body.String())
	}

	reqRB := httptest.NewRequest(http.MethodPost, "/api/admin/config/rollback", strings.NewReader(`{"target_version":1,"reason":"test rollback"}`))
	reqRB.AddCookie(danaCookie)
	reqRB.Header.Set(csrfHeaderName, danaLogin.CSRFToken)
	rRB := httptest.NewRecorder()
	bff.ServeHTTP(rRB, reqRB)
	if rRB.Code != http.StatusOK {
		t.Fatalf("config rollback failed: %d %s", rRB.Code, rRB.Body.String())
	}

	// Evidence export missing param -> 400; with missing obj -> 502; approval resolve -> 502.
	reqEvBad := httptest.NewRequest(http.MethodGet, "/api/evidence/export", nil)
	reqEvBad.AddCookie(danaCookie)
	rEvBad := httptest.NewRecorder()
	bff.ServeHTTP(rEvBad, reqEvBad)
	if rEvBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing objective_id, got %d", rEvBad.Code)
	}
	reqEvMissing := httptest.NewRequest(http.MethodGet, "/api/evidence/export?objective_id=no-such-id", nil)
	reqEvMissing.AddCookie(danaCookie)
	rEvMissing := httptest.NewRecorder()
	bff.ServeHTTP(rEvMissing, reqEvMissing)
	if rEvMissing.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on missing objective, got %d", rEvMissing.Code)
	}
	reqAppRes := httptest.NewRequest(http.MethodPost, "/api/operations/approvals/resolve", strings.NewReader(`{"approval_id":"a1","nonce":"n1","decision":"approve","reason":"ok"}`))
	reqAppRes.AddCookie(danaCookie)
	reqAppRes.Header.Set(csrfHeaderName, danaLogin.CSRFToken)
	rAppRes := httptest.NewRecorder()
	bff.ServeHTTP(rAppRes, reqAppRes)
	if rAppRes.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on nonexistent approval, got %d", rAppRes.Code)
	}

	// Logout with CSRF revokes session immediately.
	reqOut := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	reqOut.AddCookie(danaCookie)
	reqOut.Header.Set(csrfHeaderName, danaLogin.CSRFToken)
	rOut := httptest.NewRecorder()
	bff.ServeHTTP(rOut, reqOut)
	if rOut.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", rOut.Code)
	}
	reqAfterOut := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqAfterOut.AddCookie(danaCookie)
	rAfterOut := httptest.NewRecorder()
	bff.ServeHTTP(rAfterOut, reqAfterOut)
	if rAfterOut.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rAfterOut.Code)
	}
}
