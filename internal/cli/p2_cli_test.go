package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	"go.yaml.in/yaml/v3"
)

func TestP2CLI_AdminConfigProposal_VerticalMirrorLicense_DoctorDiagWeb(t *testing.T) {
	// Use short temp dir on Windows to avoid 108-byte UDS sun_path limit.
	home, err := os.MkdirTemp("", "vxp2")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })

	info := BuildInfo{Version: "1.5.0-test", Commit: "test", Date: "2026-12-05"}
	run := func(args ...string) (string, error) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--home", home}, args...)
		err := Execute(context.Background(), info, full, strings.NewReader(""), &out, &errBuf)
		return out.String(), err
	}

	// 1. Bootstrap node via `vraxter init --yes`
	if out, err := run("init", "--yes", "--vertical", "secops"); err != nil {
		t.Fatalf("init failed: %v\n%s", err, out)
	}
	paths, _ := ResolveNodePaths(home)

	// 2. Doctor & Sanitized Diag Bundle (strictly zero secrets/keys!)
	docOut, err := run("doctor")
	if err != nil || !strings.Contains(docOut, `"healthy": true`) {
		t.Fatalf("doctor failed: %v\n%s", err, docOut)
	}
	diagPath := filepath.Join(home, "diag.tar.gz")
	if out, err := run("diag", "bundle", "--out", diagPath); err != nil {
		t.Fatalf("diag bundle failed: %v\n%s", err, out)
	}
	// Inspect diag.tar.gz contents: zero private keys or master_key allowed!
	f, err := os.Open(diagPath)
	if err != nil {
		t.Fatalf("open diag bundle: %v", err)
	}
	gz, _ := gzip.NewReader(f)
	tr := tar.NewReader(gz)
	seenFiles := map[string]string{}
	for {
		hdr, rErr := tr.Next()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			t.Fatalf("read tar: %v", rErr)
		}
		b, _ := io.ReadAll(tr)
		seenFiles[hdr.Name] = string(b)
		if strings.HasSuffix(hdr.Name, ".key") || strings.HasSuffix(hdr.Name, ".db") {
			t.Fatalf("SECURITY VIOLATION: diagnostic bundle leaked %s", hdr.Name)
		}
	}
	_ = gz.Close()
	_ = f.Close()
	if _, ok := seenFiles["doctor.json"]; !ok {
		t.Fatalf("diag bundle missing doctor.json: %v", seenFiles)
	}

	// 3. Move config_admin.key OFF-HOST to simulate production custody!
	offHostDir := t.TempDir()
	offHostCfgKey := filepath.Join(offHostDir, "config_admin.key")
	keyBytes, err := os.ReadFile(paths.ConfigKeyPath)
	if err != nil {
		t.Fatalf("read config_admin.key: %v", err)
	}
	_ = os.WriteFile(offHostCfgKey, keyBytes, 0o600)
	_ = os.Remove(paths.ConfigKeyPath)

	// Prepare proposed next config (adds an allow rule)
	curRaw, _ := os.ReadFile(paths.ConfigPath)
	cfg, err := config.DecodeYAMLStrict(curRaw)
	if err != nil {
		t.Fatalf("decode config: %v", err)
	}
	cfg.Security.Policy.Rules = append(cfg.Security.Policy.Rules, config.PolicyRuleConfig{
		ID: "p2-rule", Effect: kernel.EffectAllow,
		AllowedRoles: []kernel.Role{kernel.RoleOperator, kernel.RoleSecurityAdmin},
		ActionKinds:  []kernel.ActionKind{kernel.ActionKindWASMSkill},
		Targets:      []string{"ping"},
	})
	nextYAML, _ := yaml.Marshal(&cfg)
	nextPath := filepath.Join(offHostDir, "next-config.yaml")
	_ = os.WriteFile(nextPath, nextYAML, 0o600)

	propPath := filepath.Join(offHostDir, "proposal.json")
	signedPropPath := filepath.Join(offHostDir, "proposal-signed.json")
	if out, err := run("config", "prepare", "--next", nextPath, "--out", propPath, "--reason", "add p2 rule"); err != nil {
		t.Fatalf("config prepare failed: %v\n%s", err, out)
	}
	if out, err := run("config", "sign-proposal", "--in", propPath, "--key", offHostCfgKey, "--out", signedPropPath); err != nil {
		t.Fatalf("config sign-proposal failed: %v\n%s", err, out)
	}

	// 4. Start daemon with --obs-listen on ephemeral port
	obsLn, _ := net.Listen("tcp", "127.0.0.1:0")
	obsAddr := obsLn.Addr().String()
	_ = obsLn.Close()

	dCtx, dCancel := context.WithCancel(context.Background())
	defer dCancel()
	daemonDone := make(chan error, 1)
	go func() {
		var dOut, dErr bytes.Buffer
		daemonDone <- Execute(dCtx, info, []string{"--home", home, "up", "--obs-listen", obsAddr}, strings.NewReader(""), &dOut, &dErr)
	}()
	// Wait for UDS socket readiness
	deadline := time.Now().Add(5 * time.Second)
	for !isSocketAlive(paths.SocketPath) && time.Now().Before(deadline) {
		time.Sleep(40 * time.Millisecond)
	}
	if !isSocketAlive(paths.SocketPath) {
		t.Fatal("daemon UDS did not become ready")
	}

	// Verify /healthz, /readyz, /metrics minimal zero-leak observability!
	resp, err := http.Get("http://" + obsAddr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz failed: err=%v resp=%v", err, resp)
	}
	bodyH, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.TrimSpace(string(bodyH)) != `{"status":"ok"}` {
		t.Fatalf("/healthz leaked details: %s", string(bodyH))
	}
	respR, err := http.Get("http://" + obsAddr + "/readyz")
	if err != nil || respR.StatusCode != http.StatusOK {
		t.Fatalf("/readyz failed: err=%v", err)
	}
	_ = respR.Body.Close()
	respM, err := http.Get("http://" + obsAddr + "/metrics")
	if err != nil || respM.StatusCode != http.StatusOK {
		t.Fatalf("/metrics failed: err=%v", err)
	}
	_ = respM.Body.Close()

	// Apply offline-signed proposal -> check config history, diff, rollback!
	if out, err := run("--vertical", "secops", "config", "apply-proposal", "--file", signedPropPath); err != nil {
		t.Fatalf("config apply-proposal failed: %v\n%s", err, out)
	}
	if out, err := run("--vertical", "secops", "config", "history"); err != nil || !strings.Contains(out, "valid_offline_signed") {
		t.Fatalf("config history failed: %v\n%s", err, out)
	}
	if out, err := run("--vertical", "secops", "config", "diff", "--from", "1", "--to", "2"); err != nil || !strings.Contains(out, "p2-rule") {
		t.Fatalf("config diff failed: %v\n%s", err, out)
	}
	if out, err := run("--vertical", "secops", "config", "rollback", "--version", "1", "--reason", "rollback test"); err != nil || !strings.Contains(out, `"version": 3`) {
		t.Fatalf("config rollback failed: %v\n%s", err, out)
	}

	// Admin revoke & list revocations over gRPC
	if out, err := run("--vertical", "secops", "admin", "revoke", "--kind", "principal", "--subject", "former-op", "--reason", "offboarded"); err != nil || !strings.Contains(out, "former-op") {
		t.Fatalf("admin revoke failed: %v\n%s", err, out)
	}
	if out, err := run("--vertical", "secops", "admin", "revocations"); err != nil || !strings.Contains(out, "former-op") {
		t.Fatalf("admin revocations failed: %v\n%s", err, out)
	}

	// Start & stop Admin Web BFF via `vraxter web`
	webLn, _ := net.Listen("tcp", "127.0.0.1:0")
	webAddr := webLn.Addr().String()
	_ = webLn.Close()
	wCtx, wCancel := context.WithCancel(context.Background())
	var webOut, webErr bytes.Buffer
	webDone := make(chan error, 1)
	go func() {
		webDone <- Execute(wCtx, info, []string{"--home", home, "--vertical", "secops", "web", "--listen", webAddr, "--token", "cli-web-tok"}, strings.NewReader(""), &webOut, &webErr)
	}()
	time.Sleep(150 * time.Millisecond)
	wResp, err := http.Get("http://" + webAddr + "/")
	if err != nil || wResp.StatusCode != http.StatusOK {
		t.Fatalf("vraxter web GET / failed: err=%v resp=%v", err, wResp)
	}
	_ = wResp.Body.Close()
	wCancel()
	<-webDone

	dCancel()
	<-daemonDone

	// 5. Personal Ed25519 approval sign CLI
	apPub, apPriv, _ := ed25519.GenerateKey(rand.Reader)
	apKeyPath := filepath.Join(offHostDir, "approver.key")
	_ = os.WriteFile(apKeyPath, []byte(hex.EncodeToString(apPriv)), 0o600)
	signedAppPath := filepath.Join(offHostDir, "signed-approval.json")
	if out, err := run("approval", "sign",
		"--approval-id", "app-1", "--decision-id", "dec-1", "--vertical", "secops", "--approver", "bob", "--requested-by", "alice",
		"--nonce", "nonce-1", "--policy-hash", "ph", "--exec-hash", "eh", "--action-hash", "ah", "--plan-hash", "plh",
		"--expires-at", time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano),
		"--key", apKeyPath, "--out", signedAppPath,
	); err != nil || !strings.Contains(out, hex.EncodeToString(apPub)) || !strings.Contains(out, `"decision_id": "dec-1"`) || !strings.Contains(out, `"plan_hash": "plh"`) {
		t.Fatalf("approval sign failed: %v\n%s", err, out)
	}

	// 6. Vertical pack/verify/install + Mirror sync/verify + License sign/inspect/verify
	vPub, vPriv, _ := ed25519.GenerateKey(rand.Reader)
	vKeyPath := filepath.Join(offHostDir, "vert.key")
	vPubPath := filepath.Join(offHostDir, "vert.pub")
	_ = os.WriteFile(vKeyPath, []byte(hex.EncodeToString(vPriv)), 0o600)
	_ = os.WriteFile(vPubPath, []byte(hex.EncodeToString(vPub)), 0o644)

	srcMirror := filepath.Join(offHostDir, "src-artifacts")
	dstMirror := filepath.Join(offHostDir, "airgap-mirror")
	_ = os.MkdirAll(srcMirror, 0o755)
	manifestRaw, _ := json.Marshal(kernel.VerticalPackageManifest{
		FormatVersion: 1, Name: "secops-kit", Version: "1.0.0", ABIVersion: "v1", MinCoreVersion: "1.0.0",
	})
	manifestFile := filepath.Join(offHostDir, "manifest.json")
	_ = os.WriteFile(manifestFile, manifestRaw, 0o644)
	vxvertPath := filepath.Join(srcMirror, "secops-kit.vxvert")
	if out, err := run("vertical", "pack", "--manifest", manifestFile, "--key", vKeyPath, "--out", vxvertPath); err != nil {
		t.Fatalf("vertical pack failed: %v\n%s", err, out)
	}
	if out, err := run("mirror", "sync", "--from", srcMirror, "--to", dstMirror); err != nil {
		t.Fatalf("mirror sync failed: %v\n%s", err, out)
	}
	if out, err := run("mirror", "verify", "--dir", dstMirror); err != nil || !strings.Contains(out, `"verified": true`) {
		t.Fatalf("mirror verify failed: %v\n%s", err, out)
	}
	mirroredVert := filepath.Join(dstMirror, "secops-kit.vxvert")
	if out, err := run("vertical", "verify", "--file", mirroredVert, "--pubkey", vPubPath); err != nil || !strings.Contains(out, `"verified": true`) {
		t.Fatalf("vertical verify failed: %v\n%s", err, out)
	}
	if out, err := run("vertical", "install", "--file", mirroredVert, "--pubkey", vPubPath); err != nil || !strings.Contains(out, `"status": "installed"`) {
		t.Fatalf("vertical install failed: %v\n%s", err, out)
	}

	// License sign, inspect, verify (valid + expired non-destructive)
	licPath := filepath.Join(offHostDir, "enterprise.lic.json")
	if out, err := run("license", "sign", "--licensee", "Acme Corp", "--edition", "enterprise", "--days", "30", "--key", vKeyPath, "--out", licPath); err != nil {
		t.Fatalf("license sign failed: %v\n%s", err, out)
	}
	if out, err := run("license", "inspect", "--file", licPath); err != nil || !strings.Contains(out, "Acme Corp") {
		t.Fatalf("license inspect failed: %v\n%s", err, out)
	}
	if out, err := run("license", "verify", "--file", licPath, "--pubkey", vPubPath); err != nil || !strings.Contains(out, `"valid": true`) {
		t.Fatalf("license verify failed: %v\n%s", err, out)
	}
	futureTS := time.Now().UTC().Add(90 * 24 * time.Hour).Format(time.RFC3339)
	if out, err := run("license", "verify", "--file", licPath, "--pubkey", vPubPath, "--now", futureTS); err != nil || !strings.Contains(out, `"expired": true`) {
		t.Fatalf("license verify expired failed: %v\n%s", err, out)
	}

	// 7. Error & guardrail paths for mirror tamper, usage checks, and config redaction.
	_ = os.WriteFile(mirroredVert, []byte("tampered"), 0o644)
	if _, err := run("mirror", "verify", "--dir", dstMirror); err == nil {
		t.Fatal("expected mirror verify to fail on tampered artifact")
	}
	redacted := string(sanitizeConfigLines([]byte("api_key: super-secret-123\ntenant_id: default\n")))
	if strings.Contains(redacted, "super-secret-123") || !strings.Contains(redacted, "<REDACTED>") {
		t.Fatalf("sanitizeConfigLines failed to redact secret: %s", redacted)
	}
	for _, bad := range [][]string{
		{"admin"},
		{"admin", "unknown"},
		{"admin", "revoke"},
		{"config", "prepare"},
		{"config", "sign-proposal"},
		{"config", "rollback"},
		{"config", "apply-proposal"},
		{"approval", "sign"},
		{"vertical"},
		{"vertical", "pack"},
		{"vertical", "verify"},
		{"vertical", "unknown"},
		{"mirror"},
		{"mirror", "sync"},
		{"mirror", "verify"},
		{"mirror", "unknown"},
		{"license"},
		{"license", "sign"},
		{"license", "inspect"},
		{"license", "verify"},
		{"license", "unknown"},
		{"diag"},
		{"diag", "bundle"},
	} {
		if _, err := run(bad...); err == nil {
			t.Fatalf("expected error for invalid invocation %v", bad)
		}
	}
}
