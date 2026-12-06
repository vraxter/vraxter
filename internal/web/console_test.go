package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vraxter/core/pkg/kernel"
)

func TestOperationsConsole_Assets_Tokens_SSE_AndAllNewEndpoints(t *testing.T) {
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	bff, k, cleanup := startTestKernelAndBFF(t, func() time.Time { return now })
	defer cleanup()

	// Seed a real topology snapshot in the kernel so Blast Radius returns real nodes & edges.
	if _, err := k.UpsertTopologySnapshot(context.Background(), kernel.TopologySnapshot{
		TenantID:   "default",
		VerticalID: "secops",
		Nodes: []kernel.AssetNode{
			{NodeID: "edge-gw-01", Kind: "gateway", ExposedPublic: true},
			{NodeID: "ledger-db", Kind: "postgres", Drifted: true},
		},
		Edges: []kernel.AssetEdge{
			{SrcNodeID: "edge-gw-01", Relation: "routes_to", DstNodeID: "ledger-db"},
		},
	}); err != nil {
		t.Fatalf("seed topology: %v", err)
	}

	// 1. Static embedded console assets + TUI theme CSS variables + strict CSP (zero unsafe-inline)
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/", "Sovereign Operations Console"},
		{"/", "Ask Vraxter"},
		{"/", "CONFIGURATION MODE"},
		{"/assets/tokens.css", "--vx-copper: #C87D4B"},
		{"/assets/tokens.css", "--vx-obsidian: #0B0D10"},
		{"/assets/tokens.css", "--vx-sapphire-bright: #5B8FD9"},
		{"/assets/app.css", "[data-theme=\"light\"]"},
		{"/assets/app.js", "Vraxter Operations Console"},
	} {
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("GET %s: code=%d missing %q", tc.path, rec.Code, tc.want)
		}
		if strings.Contains(rec.Header().Get("Content-Security-Policy"), "unsafe-inline") {
			t.Fatalf("expected strict CSP without unsafe-inline on %s, got %q", tc.path, rec.Header().Get("Content-Security-Policy"))
		}
	}
	// Method guard on static assets
	r405Asset := httptest.NewRecorder()
	bff.ServeHTTP(r405Asset, httptest.NewRequest(http.MethodPost, "/assets/tokens.css", nil))
	if r405Asset.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /assets/tokens.css, got %d", r405Asset.Code)
	}
	r405App := httptest.NewRecorder()
	bff.ServeHTTP(r405App, httptest.NewRequest(http.MethodPost, "/assets/app.js", nil))
	if r405App.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /assets/app.js, got %d", r405App.Code)
	}

	// Authenticate session
	loginRec := httptest.NewRecorder()
	bff.ServeHTTP(loginRec, httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"token":"test-bootstrap-secret-token","operator":"ops-lead"}`)))
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookie := loginRec.Result().Cookies()[0]
	var auth struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &auth)

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		r := httptest.NewRecorder()
		bff.ServeHTTP(r, req)
		return r
	}
	doPost := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set(csrfHeaderName, auth.CSRFToken)
		r := httptest.NewRecorder()
		bff.ServeHTTP(r, req)
		return r
	}

	// 2. /api/auth/me restores active session
	if r := doGet("/api/auth/me"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "ops-lead") {
		t.Fatalf("/api/auth/me failed: %d %s", r.Code, r.Body.String())
	}

	// 3. Read endpoints over live gRPC kernel
	for _, ep := range []string{
		"/api/config",
		"/api/capabilities",
		"/api/skills",
		"/api/intelligence/sessions",
		"/api/intelligence/playbooks?q=tls",
		"/api/topology/blast?root=edge-gw-01&depth=2",
		"/api/operations/objectives?limit=25",
		"/api/audit/query?limit=25",
	} {
		if r := doGet(ep); r.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d %s", ep, r.Code, r.Body.String())
		}
	}

	// 4. ExecuteSkill & CreateObjective persist real Objectives + signed Ed25519 EvidenceBundles!
	execRec := doPost("/api/skills/execute", `{"skill_name":"missing-skill","input":{}}`)
	if execRec.Code != http.StatusOK {
		t.Fatalf("execute skill expected 200 persisted result, got %d %s", execRec.Code, execRec.Body.String())
	}
	var execRes struct {
		Objective struct {
			ObjectiveID string `json:"objective_id"`
		} `json:"objective"`
	}
	_ = json.Unmarshal(execRec.Body.Bytes(), &execRes)
	if execRes.Objective.ObjectiveID == "" {
		t.Fatalf("expected objective_id from /api/skills/execute, got %s", execRec.Body.String())
	}
	// Now test GetObjective, ExportEvidence, and cryptographic VerifyEvidence end-to-end!
	if r := doGet("/api/operations/objectives/get?objective_id=" + execRes.Objective.ObjectiveID); r.Code != http.StatusOK {
		t.Fatalf("get objective failed: %d %s", r.Code, r.Body.String())
	}
	if r := doGet("/api/evidence/export?objective_id=" + execRes.Objective.ObjectiveID); r.Code != http.StatusOK {
		t.Fatalf("export evidence failed: %d %s", r.Code, r.Body.String())
	}
	rVer := doPost("/api/evidence/verify", `{"objective_id":"`+execRes.Objective.ObjectiveID+`"}`)
	if rVer.Code != http.StatusOK || !strings.Contains(rVer.Body.String(), `"signature_valid":true`) || !strings.Contains(rVer.Body.String(), `"chain_valid":true`) {
		t.Fatalf("verify evidence failed: %d %s", rVer.Code, rVer.Body.String())
	}
	// Verify with an invalid hex pubkey still returns 200 with signature_valid:false cleanly.
	rVerBadKey := doPost("/api/evidence/verify", `{"objective_id":"`+execRes.Objective.ObjectiveID+`","trusted_pub_key":"not-hex"}`)
	if rVerBadKey.Code != http.StatusOK || !strings.Contains(rVerBadKey.Body.String(), `"signature_valid":false`) {
		t.Fatalf("verify evidence with bad key unexpected: %d %s", rVerBadKey.Code, rVerBadKey.Body.String())
	}

	// CreateObjective with real WorkflowNodeSpec fields
	createRec := doPost("/api/operations/objectives/create", `{"title":"Audit Edge","goal":"Check TLS","initial_dag":{"nodes":[{"node_id":"step_1","name":"s","capability":"missing","target":"missing","action_kind":"wasm_skill"}]}}`)
	if createRec.Code != http.StatusOK && createRec.Code != http.StatusBadGateway {
		t.Fatalf("unexpected create objective status: %d %s", createRec.Code, createRec.Body.String())
	}

	// 5. Intelligence Session Create -> Get -> Converse
	rSess := doPost("/api/intelligence/sessions/create", `{"title":"SecOps Triage"}`)
	if rSess.Code != http.StatusOK {
		t.Fatalf("create session failed: %d %s", rSess.Code, rSess.Body.String())
	}
	var sessResp struct {
		Session struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(rSess.Body.Bytes(), &sessResp)
	if sessResp.Session.SessionID == "" {
		t.Fatalf("missing session_id in %s", rSess.Body.String())
	}
	if r := doGet("/api/intelligence/sessions/get?session_id=" + sessResp.Session.SessionID); r.Code != http.StatusOK {
		t.Fatalf("get session failed: %d %s", r.Code, r.Body.String())
	}
	rConv := doPost("/api/intelligence/converse", `{"session_id":"`+sessResp.Session.SessionID+`","message":"status check","plan_mode":"plan_first"}`)
	if rConv.Code != http.StatusOK && rConv.Code != http.StatusBadGateway {
		t.Fatalf("unexpected converse status: %d %s", rConv.Code, rConv.Body.String())
	}

	// 6. Validation guards (400 Bad Request) & gRPC propagation (502 Bad Gateway)
	for _, badGet := range []string{
		"/api/operations/objectives/get",
		"/api/skills/inspect",
		"/api/intelligence/sessions/get",
		"/api/topology/blast",
	} {
		if r := doGet(badGet); r.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", badGet, r.Code)
		}
	}
	if r := doGet("/api/skills/inspect?name=nonexistent-skill"); r.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for missing skill inspect, got %d", r.Code)
	}
	if r := doGet("/api/operations/objectives/get?objective_id=nonexistent-obj"); r.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for missing objective get, got %d", r.Code)
	}
	for _, badPost := range []struct{ p, b string }{
		{"/api/operations/objectives/create", ``},
		{"/api/operations/objectives/resume", `{}`},
		{"/api/operations/objectives/abort", `{}`},
		{"/api/skills/execute", `{}`},
		{"/api/intelligence/converse", `{}`},
		{"/api/intelligence/resolve-plan", `{}`},
		{"/api/evidence/verify", `{}`},
		{"/api/admin/config/apply-proposal", `{}`},
	} {
		if r := doPost(badPost.p, badPost.b); r.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for POST %s, got %d", badPost.p, r.Code)
		}
	}
	for _, tc := range []struct{ p, b string }{
		{"/api/operations/objectives/resume", `{"objective_id":"missing-obj"}`},
		{"/api/operations/objectives/abort", `{"objective_id":"missing-obj","reason":"stop"}`},
		{"/api/evidence/verify", `{"objective_id":"missing-obj"}`},
		{"/api/admin/config/apply-proposal", `{"proposal":{"proposal_id":"bad"}}`},
		{"/api/intelligence/resolve-plan", `{"session_id":"` + sessResp.Session.SessionID + `","plan_id":"missing","approved":false}`},
	} {
		if r := doPost(tc.p, tc.b); r.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 from gRPC for POST %s, got %d %s", tc.p, r.Code, r.Body.String())
		}
	}

	// 7. Vraxter Hub integration endpoints (graceful offline/unconfigured handling + CSRF + bad-request guards)
	if r := doGet("/api/hub/skills?q=tls"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"hub_web_url":"https://hub.vraxter.io"`) {
		t.Fatalf("GET /api/hub/skills failed: %d %s", r.Code, r.Body.String())
	}
	if r := doPost("/api/hub/install", `{}`); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty hub install, got %d", r.Code)
	}
	if r := doPost("/api/hub/install", `{"name":"tls-cert-audit"}`); r.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on unconfigured hub install, got %d %s", r.Code, r.Body.String())
	}
	// Configure an invalid hub pubkey to verify graceful error handling
	bff.cfg.HubRegistryURL = "https://hub.vraxter.io/registry"
	bff.cfg.HubRootPubKeyHex = "bad-hex"
	if r := doGet("/api/hub/skills"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"available":false`) {
		t.Fatalf("expected graceful unavailable response on bad hub key, got %d %s", r.Code, r.Body.String())
	}
	bff.cfg.HubRootPubKeyHex = "4468ee791ec402d63c4b60fc81d1bb2683657c4c400004033cb08194617cf3cc"
	bff.cfg.HubAuthorPubKeyHex = "bad-author"
	if r := doGet("/api/hub/skills"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"available":false`) {
		t.Fatalf("expected graceful unavailable response on bad author key, got %d %s", r.Code, r.Body.String())
	}
	bff.cfg.HubRegistryURL = ""

	// 8. Server-Sent Events (/api/events/stream) emits live connected status header & event
	sseCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	sseReq := httptest.NewRequest(http.MethodGet, "/api/events/stream", nil).WithContext(sseCtx)
	sseReq.AddCookie(cookie)
	sseRec := httptest.NewRecorder()
	bff.ServeHTTP(sseRec, sseReq)
	if sseRec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected text/event-stream, got %q", sseRec.Header().Get("Content-Type"))
	}
	if !strings.Contains(sseRec.Body.String(), "event: status") {
		t.Fatalf("expected SSE status event, got %q", sseRec.Body.String())
	}
}
