package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vraxter/ui/web"
)

func TestPhase5_SQLiteOIDCStateStore_PersistenceAndWebConfig(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bff_state.db")

	st1, err := openSQLiteOIDCStateStore(dbPath)
	if err != nil {
		t.Fatalf("openSQLiteOIDCStateStore: %v", err)
	}
	now := time.Now().UTC()
	if err := st1.SaveAuthState(ctx, web.OIDCAuthState{
		State: "st-1", Nonce: "n-1", CodeVerifier: "v-1",
		RedirectURI: "http://127.0.0.1/cb", ExpiresAt: now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("SaveAuthState: %v", err)
	}
	used, err := st1.MarkTokenUsedOnce(ctx, "sha256:abc", now.Add(5*time.Minute), now)
	if err != nil || used {
		t.Fatalf("first MarkTokenUsedOnce: used=%v err=%v", used, err)
	}
	_ = st1.Close()

	// Re-open store (simulating BFF restart): state & anti-replay hash MUST survive!
	st2, err := openSQLiteOIDCStateStore(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()

	usedAgain, err := st2.MarkTokenUsedOnce(ctx, "sha256:abc", now.Add(5*time.Minute), now.Add(time.Second))
	if err != nil || !usedAgain {
		t.Fatalf("replayed token hash MUST be detected across BFF restart: used=%v err=%v", usedAgain, err)
	}
	gotSt, ok, err := st2.ConsumeAuthStateOnce(ctx, "st-1", now.Add(time.Second))
	if err != nil || !ok || gotSt.Nonce != "n-1" || gotSt.CodeVerifier != "v-1" {
		t.Fatalf("ConsumeAuthStateOnce after restart failed: st=%+v ok=%v err=%v", gotSt, ok, err)
	}
	// Second consume MUST return ok=false (single-use).
	if _, ok2, err2 := st2.ConsumeAuthStateOnce(ctx, "st-1", now.Add(2*time.Second)); err2 != nil || ok2 {
		t.Fatalf("state must be single-use: ok=%v err=%v", ok2, err2)
	}

	// Web config YAML loading + mandatory issuer/client_id validation.
	cfgPath := filepath.Join(dir, "bff.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen: 127.0.0.1:9099\nsession_ttl: 10m\nsecure_cookies: true\noidc:\n  issuer: https://idp.example\n  client_id: vx-web\n  jwks_url: https://idp.example/jwks\n  disable_bootstrap_login: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadWebBFFConfigFile(cfgPath)
	if err != nil || loaded.Listen != "127.0.0.1:9099" || !loaded.OIDC.DisableBootstrapLogin {
		t.Fatalf("loadWebBFFConfigFile mismatch: %+v err=%v", loaded, err)
	}
	if _, err := buildWebOIDCConfig("", "vx-web", "email", "", "https://idp/jwks", false); err == nil {
		t.Fatal("buildWebOIDCConfig MUST fail closed when --oidc-issuer is empty")
	}
	if _, err := buildWebOIDCConfig("https://idp", "", "email", "", "https://idp/jwks", false); err == nil {
		t.Fatal("buildWebOIDCConfig MUST fail closed when --oidc-client-id is empty")
	}
}

func TestPhase5_DelegateVerify_OfflineWarningAndLocalRevocationsHome(t *testing.T) {
	dir := t.TempDir()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keyPath := filepath.Join(dir, "nodeA.key")
	_ = os.WriteFile(keyPath, []byte(hex.EncodeToString(priv)), 0o600)
	tokPath := filepath.Join(dir, "deleg.json")

	var out, errBuf bytes.Buffer
	if err := runDelegateCommand([]string{
		"issue", "--from", "nodeA", "--to", "nodeB", "--principal", "alice",
		"--tenant", "default", "--vertical", "secops", "--key", keyPath, "--out", tokPath,
	}, &out, &errBuf); err != nil {
		t.Fatalf("delegate issue: %v", err)
	}

	// 1. Without --revocations-home -> verified=true with explicit offline_stateless warning!
	out.Reset()
	if err := runDelegateCommand([]string{
		"verify", "--chain", tokPath, "--pubkeys", "nodeA=" + hex.EncodeToString(pub), "--recipient", "nodeB",
	}, &out, &errBuf); err != nil {
		t.Fatalf("delegate verify offline: %v", err)
	}
	var res map[string]any
	_ = json.Unmarshal(out.Bytes(), &res)
	if res["revocation_check"] != "offline_stateless" || res["warning"] == nil {
		t.Fatalf("expected offline_stateless warning, got %+v", res)
	}

	// 2. With --revocations-home containing a SQLite revocation for alice -> MUST fail closed!
	homeDir := filepath.Join(dir, "home")
	_ = os.MkdirAll(filepath.Join(homeDir, "data"), 0o700)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(homeDir, "data", "vraxter.db")))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE revocations (revocation_id TEXT PRIMARY KEY, tenant_id TEXT, vertical_id TEXT, kind TEXT, subject TEXT, revoked_by TEXT, reason TEXT, revoked_at TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO revocations VALUES ('r1','default','secops','principal','alice','admin','test','2026-12-06T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	out.Reset()
	err = runDelegateCommand([]string{
		"verify", "--chain", tokPath, "--pubkeys", "nodeA=" + hex.EncodeToString(pub),
		"--recipient", "nodeB", "--revocations-home", homeDir,
	}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("delegate verify with revoked principal in --revocations-home MUST fail closed, got %v", err)
	}

	// 3. Clean revocations home (no matching revocation) -> local_sqlite_verified!
	db2, _ := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(homeDir, "data", "vraxter.db")))
	_, _ = db2.Exec(`DELETE FROM revocations`)
	_ = db2.Close()
	out.Reset()
	if err := runDelegateCommand([]string{
		"verify", "--chain", tokPath, "--pubkeys", "nodeA=" + hex.EncodeToString(pub),
		"--recipient", "nodeB", "--revocations-home", homeDir,
	}, &out, &errBuf); err != nil {
		t.Fatalf("delegate verify clean revocations-home failed: %v", err)
	}
	var cleanRes map[string]any
	_ = json.Unmarshal(out.Bytes(), &cleanRes)
	if cleanRes["revocation_check"] != "local_sqlite_verified" {
		t.Fatalf("expected local_sqlite_verified, got %+v", cleanRes)
	}
}

func TestP5_WebConfig(t *testing.T) {
	dir := t.TempDir()
	// 1. Missing --web-config fails cleanly.
	var out, errBuf bytes.Buffer
	if err := runWebCommand(context.Background(), GlobalOptions{}, NodePaths{HomeDir: dir}, []string{"--web-config", filepath.Join(dir, "missing.yaml")}, &out, &errBuf); err == nil {
		t.Fatal("expected error for missing --web-config")
	}
	// 2. Invalid YAML fails cleanly.
	badYAML := filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(badYAML, []byte(":::bad:::"), 0o600)
	if err := runWebCommand(context.Background(), GlobalOptions{}, NodePaths{HomeDir: dir}, []string{"--web-config", badYAML}, &out, &errBuf); err == nil {
		t.Fatal("expected error for invalid YAML --web-config")
	}
	// 3. Valid --web-config with OIDC + disable_bootstrap_login against live node omits bootstrap_token!
	homeDir := filepath.Join(dir, "node")
	paths, err := ResolveNodePaths(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := runInit(context.Background(), paths, []string{"--yes", "--no-detect-ollama", "--profile", "deterministic", "--dir", homeDir}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	var dcfg daemonConfig
	applyDaemonPathDefaults(&dcfg, paths)
	node, err := startNodeDaemon(context.Background(), dcfg)
	if err != nil {
		t.Fatalf("startNodeDaemon: %v", err)
	}
	defer func() { _ = node.Stop() }()

	jwksPath := filepath.Join(dir, "jwks.json")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	_ = os.WriteFile(jwksPath, []byte(`{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"k1","use":"sig","alg":"EdDSA","x":"`+hex.EncodeToString(pub)+`"}]}`), 0o600)
	cfgPath := filepath.Join(dir, "bff.yaml")
	_ = os.WriteFile(cfgPath, []byte(
		"listen: 127.0.0.1:0\n"+
			"session_ttl: 5m\n"+
			"secure_cookies: false\n"+
			"oidc:\n"+
			"  issuer: https://idp.test\n"+
			"  client_id: vx-console\n"+
			"  redirect_uri: http://127.0.0.1/api/auth/oidc/callback\n"+
			"  claim: email\n"+
			"  require_email_verified: true\n"+
			"  jwks_file: "+filepath.ToSlash(jwksPath)+"\n"+
			"  disable_bootstrap_login: true\n",
	), 0o600)

	runCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	out.Reset()
	errBuf.Reset()
	g := GlobalOptions{UDS: node.udsPath, Tenant: node.cfg.TenantID, Vertical: node.cfg.VerticalID, Timeout: 5 * time.Second}
	_ = runWebCommand(runCtx, g, paths, []string{"--web-config", cfgPath}, &out, &errBuf)
	var listenOut map[string]any
	if err := json.Unmarshal(out.Bytes(), &listenOut); err != nil {
		t.Fatalf("parse web listen stdout %q: %v", out.String(), err)
	}
	if _, leaked := listenOut["bootstrap_token"]; leaked {
		t.Fatalf("bootstrap_token MUST be omitted when disable_bootstrap_login=true, got %+v", listenOut)
	}
	if listenOut["oidc_enabled"] != true || listenOut["bootstrap_enabled"] != false {
		t.Fatalf("unexpected web listen output: %+v", listenOut)
	}
}
