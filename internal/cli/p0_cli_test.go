package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	hubclient "github.com/vraxter/hub/client"
)

func initTestNode(t *testing.T, extraArgs ...string) (string, NodePaths) {
	t.Helper()
	tmpRoot, err := os.MkdirTemp("", "vx-p0-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpRoot) })
	homeDir := filepath.Join(tmpRoot, "n")
	args := append([]string{"--home", homeDir, "init", "--yes", "--no-detect-ollama", "--profile", "deterministic"}, extraArgs...)
	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), BuildInfo{Version: "v1.3.0"}, args, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("init failed: %v (stderr=%s)", err, errBuf.String())
	}
	paths, err := ResolveNodePaths(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	return homeDir, paths
}

func TestConfigValidateSignAndProfileFloor(t *testing.T) {
	homeDir, paths := initTestNode(t)
	info := BuildInfo{Version: "v1.3.0"}

	// 1. Validate freshly signed config.
	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "config", "validate"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("config validate failed: %v (stderr=%s)", err, errBuf.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if parsed["valid"] != true || parsed["signature_verified"] != true {
		t.Fatalf("expected valid signed config, got %+v", parsed)
	}
	for _, k := range []string{"config_hash", "policy_hash", "execution_context_hash"} {
		if s, _ := parsed[k].(string); len(s) != 64 {
			t.Fatalf("expected 64-char hex %s, got %q", k, s)
		}
	}

	// 2. --profile production floor MUST reject default single_operator config!
	out.Reset()
	errBuf.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "config", "validate", "--profile", "production"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatalf("expected --profile production floor to reject non-production config")
	}

	// 3. Tamper config.yaml -> validate fails closed -> config sign restores validity.
	rawCfg, err := os.ReadFile(paths.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ConfigPath, append(rawCfg, []byte("\n# edited\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "config", "validate"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatalf("expected tampered config to fail signature verification")
	}

	out.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "config", "sign"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("config sign failed: %v", err)
	}
	if !strings.Contains(out.String(), `"signed": true`) {
		t.Fatalf("unexpected config sign output: %s", out.String())
	}

	out.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "config", "validate"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("re-signed config validate failed: %v", err)
	}

	// Unknown config subcommand error path
	if err := runConfigLocal(paths, nil, &out, &errBuf); err == nil {
		t.Fatal("expected usage error")
	}
	if err := runConfigLocal(paths, []string{"bogus"}, &out, &errBuf); err == nil {
		t.Fatal("expected unknown subcommand error")
	}
}

func TestBackupCreateRestoreAndOrphansCLI(t *testing.T) {
	homeDir, _ := initTestNode(t)
	info := BuildInfo{Version: "v1.3.0"}
	backupDir := filepath.Join(filepath.Dir(homeDir), "backup-snap")

	// Missing flags error paths
	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected usage error")
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup", "unknown"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected unknown backup subcommand error")
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup", "create"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected missing --out error")
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup", "restore"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected missing --from error")
	}

	// Create consistent signed backup
	out.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup", "create", "--out", backupDir}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("backup create failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"sqlite_sha256"`) || !strings.Contains(out.String(), `"signature"`) {
		t.Fatalf("unexpected backup manifest output:\n%s", out.String())
	}

	// Restore consistent backup -> generation advances monotonically
	out.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "backup", "restore", "--from", backupDir}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("backup restore failed: %v (stderr=%s)", err, errBuf.String())
	}
	var rep map[string]any
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid restore report json: %v", err)
	}
	if rep["new_generation"].(float64) <= rep["previous_generation"].(float64) {
		t.Fatalf("expected generation to advance, got %+v", rep)
	}

	// Audit orphans (clean node => count 0) + reconcile error paths
	out.Reset()
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "audit", "orphans"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("audit orphans failed: %v", err)
	}
	if !strings.Contains(out.String(), `"count": 0`) {
		t.Fatalf("expected 0 orphans, got:\n%s", out.String())
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "audit", "reconcile"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected usage error for missing --id/--action")
	}
	if err := Execute(context.Background(), info, []string{"--home", homeDir, "audit", "reconcile", "--id", "nonexistent", "--action", "abort", "--note", "test"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected not-found error for nonexistent operation")
	}
}

func TestVerifyReleaseOffline(t *testing.T) {
	tmp := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(tmp, "vraxter_v1.3.0_linux_amd64.tar.gz")
	payload := []byte("reproducible-static-binary-archive")
	if err := os.WriteFile(artifact, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	sumsContent := fmt.Sprintf("%x  %s\n", sum, filepath.Base(artifact))
	sumsPath := filepath.Join(tmp, "SHA256SUMS.txt")
	sigPath := sumsPath + ".sig"
	if err := os.WriteFile(sumsPath, []byte(sumsContent), 0o644); err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, []byte(sumsContent))
	if err := os.WriteFile(sigPath, []byte(hex.EncodeToString(sig)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	info := BuildInfo{Version: "v1.3.0"}
	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), info, []string{
		"verify-release", "--sums", sumsPath, "--pub", hex.EncodeToString(pub),
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("verify-release failed: %v", err)
	}
	if !strings.Contains(out.String(), `"valid": true`) || !strings.Contains(out.String(), `"verified_count": 1`) {
		t.Fatalf("unexpected verify-release output:\n%s", out.String())
	}

	// Raw 64-byte signature works too
	rawSigPath := filepath.Join(tmp, "raw.sig")
	_ = os.WriteFile(rawSigPath, sig, 0o644)
	out.Reset()
	if err := Execute(context.Background(), info, []string{
		"verify-release", "--sums", sumsPath, "--sig", rawSigPath, "--pub", hex.EncodeToString(pub),
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("verify-release raw sig failed: %v", err)
	}

	// Wrong public key fails closed
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := Execute(context.Background(), info, []string{
		"verify-release", "--sums", sumsPath, "--pub", hex.EncodeToString(otherPub),
	}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected wrong pubkey to fail closed")
	}

	// Tampered artifact fails closed
	_ = os.WriteFile(artifact, []byte("tampered-binary"), 0o644)
	if err := Execute(context.Background(), info, []string{
		"verify-release", "--sums", sumsPath, "--pub", hex.EncodeToString(pub),
	}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected tampered artifact to fail closed")
	}

	// Allow-partial skips missing file when signature is valid
	_ = os.Remove(artifact)
	out.Reset()
	if err := Execute(context.Background(), info, []string{
		"verify-release", "--sums", sumsPath, "--pub", hex.EncodeToString(pub), "--allow-partial",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("expected --allow-partial to succeed on missing file: %v", err)
	}

	// Unsafe path traversal in SHA256SUMS fails closed
	badSums := fmt.Sprintf("%x  ../escape.tar.gz\n", sum)
	if _, err := verifyChecksumManifest([]byte(badSums), tmp, false); err == nil {
		t.Fatal("expected path traversal entry to fail")
	}
	if _, err := verifyChecksumManifest([]byte("malformed\n"), tmp, false); err == nil {
		t.Fatal("expected malformed line to fail")
	}
	if _, err := decodeEd25519Signature([]byte("not-hex")); err == nil {
		t.Fatal("expected invalid signature decode error")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestRunDaemonCommandAndSeedSecrets(t *testing.T) {
	homeDir, _ := initTestNode(t)
	ctx, cancel := context.WithCancel(context.Background())

	var out, errBuf syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, BuildInfo{Version: "v1.3.0"}, []string{
			"--home", homeDir, "up",
			"--profile", "dev",
			"--seed-secret", "default/vraxter-sentinel/demo_token=secret123",
			"--uds-allowed-tenants", "default,staging",
		}, strings.NewReader(""), &out, &errBuf)
	}()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), `"status": "ready"`) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("vraxter up exited with error: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"operational_profile"`) || !strings.Contains(out.String(), `"aot_cache_dir"`) {
		t.Fatalf("unexpected daemon ready JSON:\n%s", out.String())
	}

	// stringListFlag + parseSeedSecret + buildPeerMappings edge cases
	var sl stringListFlag
	if err := sl.Set(""); err == nil {
		t.Fatal("expected empty stringListFlag error")
	}
	if err := sl.Set("a=b"); err != nil || sl.String() != "a=b" {
		t.Fatalf("unexpected stringListFlag: %v %q", err, sl.String())
	}
	if _, _, _, _, err := parseSeedSecret("invalid"); err == nil {
		t.Fatal("expected invalid seed-secret error")
	}
	if _, _, _, _, err := parseSeedSecret("only/two=val"); err == nil {
		t.Fatal("expected 2-part seed-secret error")
	}
	if _, _, _, _, err := parseSeedSecret("default/vraxter-sentinel/=val"); err == nil {
		t.Fatal("expected empty key error")
	}
	cfg := config.VerticalConfig{TenantID: "default", VerticalID: "v1"}
	cfg.Transport.UDS.Enabled = true
	if _, err := buildPeerMappings(cfg, daemonConfig{udsRole: "invalid_role"}); err == nil {
		t.Fatal("expected invalid udsRole error")
	}
}

func TestInteractiveInitAndOllamaProbe(t *testing.T) {
	// 1. Mock Ollama server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"llama2:7b"},{"name":"qwen2.5:3b"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	model, all, ok := detectLocalOllama(context.Background(), srv.URL)
	if !ok || model != "qwen2.5:3b" || len(all) != 2 {
		t.Fatalf("unexpected detectLocalOllama result: ok=%v model=%q all=%v", ok, model, all)
	}
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()
	if _, _, ok := detectLocalOllama(context.Background(), badSrv.URL); ok {
		t.Fatal("expected 500 server to report ok=false")
	}

	// 2. Interactive `vraxter init` with scripted stdin (including 1 invalid retry)
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "interactive")
	// deterministic profile -> tenant -> vertical -> admin -> transport (uds)
	stdinData := "invalid-profile\ndeterministic\n\n\n\nuds\n"
	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), BuildInfo{Version: "v1.3.0"}, []string{
		"--home", homeDir, "init", "--no-detect-ollama",
	}, strings.NewReader(stdinData), &out, &errBuf); err != nil {
		t.Fatalf("interactive init failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"status": "initialized"`) {
		t.Fatalf("unexpected interactive init output:\n%s", out.String())
	}
	if !strings.Contains(errBuf.String(), "invalid input") {
		t.Fatalf("expected invalid input retry prompt in stderr:\n%s", errBuf.String())
	}
}

func TestHelpersKeysDialEndpointsAndHubState(t *testing.T) {
	tmp := t.TempDir()

	// Master key formats: raw 32B, hex 64ch, invalid, empty path
	raw32 := make([]byte, 32)
	_, _ = rand.Read(raw32)
	pRaw := filepath.Join(tmp, "m.raw")
	pHex := filepath.Join(tmp, "m.hex")
	pBad := filepath.Join(tmp, "m.bad")
	_ = os.WriteFile(pRaw, raw32, 0o600)
	_ = os.WriteFile(pHex, []byte(hex.EncodeToString(raw32)+"\n"), 0o600)
	_ = os.WriteFile(pBad, []byte("short"), 0o600)

	if k, err := loadMasterKey(pRaw); err != nil || len(k) != 32 {
		t.Fatalf("raw master key failed: %v", err)
	}
	if k, err := loadMasterKey(pHex); err != nil || len(k) != 32 {
		t.Fatalf("hex master key failed: %v", err)
	}
	if _, err := loadMasterKey(pBad); err == nil {
		t.Fatal("expected invalid master key error")
	}
	if _, err := loadMasterKey(""); err == nil {
		t.Fatal("expected empty master key path error")
	}

	// Ed25519 private & public key formats
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	pPriv64 := filepath.Join(tmp, "k64.key")
	pPrivSeed := filepath.Join(tmp, "k32.key")
	pPrivBad := filepath.Join(tmp, "kbad.key")
	pPubRaw := filepath.Join(tmp, "k.pub.raw")
	pPubHex := filepath.Join(tmp, "k.pub.hex")
	_ = os.WriteFile(pPriv64, []byte(hex.EncodeToString(priv)), 0o600)
	_ = os.WriteFile(pPrivSeed, priv.Seed(), 0o600)
	bad64 := append([]byte(nil), priv...)
	bad64[63] ^= 0xff
	_ = os.WriteFile(pPrivBad, bad64, 0o600)
	_ = os.WriteFile(pPubRaw, pub, 0o644)
	_ = os.WriteFile(pPubHex, []byte(hex.EncodeToString(pub)+"\n"), 0o644)

	if k, err := loadEd25519PrivateKey(pPriv64); err != nil || len(k) != ed25519.PrivateKeySize {
		t.Fatalf("64B hex private key failed: %v", err)
	}
	if k, err := loadEd25519PrivateKey(pPrivSeed); err != nil || len(k) != ed25519.PrivateKeySize {
		t.Fatalf("32B raw seed failed: %v", err)
	}
	if _, err := loadEd25519PrivateKey(pPrivBad); err == nil {
		t.Fatal("expected inconsistent 64B private key error")
	}
	if k, err := loadEd25519PublicKey(pPubRaw); err != nil || !bytes.Equal(k, pub) {
		t.Fatalf("raw pubkey failed: %v", err)
	}
	if k, err := loadEd25519PublicKey(pPubHex); err != nil || !bytes.Equal(k, pub) {
		t.Fatalf("hex pubkey file failed: %v", err)
	}
	if _, err := loadEd25519PublicKey(pBad); err == nil {
		t.Fatal("expected invalid pubkey file error")
	}

	// Hub state persistence
	hs := filepath.Join(tmp, "hub_state.json")
	if loadHubLastSeenSequence(hs) != 0 {
		t.Fatal("expected 0 when absent")
	}
	if err := saveHubLastSeenSequence(hs, 42); err != nil {
		t.Fatal(err)
	}
	if got := loadHubLastSeenSequence(hs); got != 42 {
		t.Fatalf("expected 42, got %d", got)
	}

	// loadSignedSkillsDir + readInstalledSkillVersion + parseSkillSpec
	skillsDir := filepath.Join(tmp, "skills")
	_ = os.MkdirAll(skillsDir, 0o755)
	_ = os.WriteFile(filepath.Join(skillsDir, "demo.manifest.json"), []byte(`{"name":"demo","version":"1.2.0","trust_tier":"corporate"}`), 0o644)
	_ = os.WriteFile(filepath.Join(skillsDir, "demo.wasm"), []byte{0x00, 0x61, 0x73, 0x6d}, 0o644)
	bundles, err := loadSignedSkillsDir(skillsDir)
	if err != nil || len(bundles) != 1 {
		t.Fatalf("loadSignedSkillsDir failed: %v (len=%d)", err, len(bundles))
	}
	if v := readInstalledSkillVersion(skillsDir, "demo"); v != "1.2.0" {
		t.Fatalf("expected 1.2.0, got %q", v)
	}
	if n, v := parseSkillSpec("tls-cert-audit@1.0.0"); n != "tls-cert-audit" || v != "1.0.0" {
		t.Fatalf("unexpected parseSkillSpec: %q %q", n, v)
	}
	if n, v := parseSkillSpec("tls-cert-audit"); n != "tls-cert-audit" || v != "latest" {
		t.Fatalf("unexpected default parseSkillSpec: %q %q", n, v)
	}

	// Dial targets & normalizeUIEndpoint & mTLS dialer
	paths, _ := ResolveNodePaths(tmp)
	if u, a := (GlobalOptions{Addr: "127.0.0.1:9443"}).resolveDialTarget(paths); u != "" || a != "127.0.0.1:9443" {
		t.Fatalf("unexpected addr dial target: %q %q", u, a)
	}
	t.Setenv("VRAXTER_ADDR", "unix:///tmp/v.sock")
	if u, _ := (GlobalOptions{}).resolveDialTarget(paths); u != "/tmp/v.sock" {
		t.Fatalf("expected unix env override, got %q", u)
	}
	t.Setenv("VRAXTER_ADDR", "mtls://host:9443")
	if _, a := (GlobalOptions{}).resolveDialTarget(paths); a != "host:9443" {
		t.Fatalf("expected mtls env override, got %q", a)
	}
	t.Setenv("VRAXTER_ADDR", "")

	if got := normalizeUIEndpoint("/tmp/a.sock", false); got != "unix:///tmp/a.sock" {
		t.Fatalf("unexpected unix endpoint: %q", got)
	}
	if got := normalizeUIEndpoint("127.0.0.1:9443", true); got != "mtls://127.0.0.1:9443" {
		t.Fatalf("unexpected mtls endpoint: %q", got)
	}
	if got := normalizeUIEndpoint("bufconn", false); got != "bufconn" {
		t.Fatalf("unexpected bufconn endpoint: %q", got)
	}

	// Self-signed cert PEM to exercise mTLS branch of dialDaemon
	certFile, keyFile := writeSelfSignedTestCert(t, tmp)
	conn, err := dialDaemon(GlobalOptions{Addr: "127.0.0.1:19443", CA: certFile, Cert: certFile, Key: keyFile}, paths)
	if err != nil {
		t.Fatalf("mTLS dialDaemon client creation failed: %v", err)
	}
	_ = conn.Close()
}

func TestExtendedOpsSkillAndTUIErrorPaths(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	homeDir, paths := initTestNode(t)
	info := BuildInfo{Version: "v1.3.0"}

	// Offline skill list from disk (daemon not running)
	_ = os.WriteFile(filepath.Join(paths.SkillsDir, "local-demo.manifest.json"), []byte(`{"name":"local-demo","version":"1.0.0","trust_tier":"corporate"}`), 0o644)
	_ = os.WriteFile(filepath.Join(paths.SkillsDir, "local-demo.wasm"), []byte{0x00, 0x61, 0x73, 0x6d}, 0o644)
	var out, errBuf bytes.Buffer
	if err := Execute(ctx, info, []string{"--home", homeDir, "skill", "list"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("offline skill list failed: %v", err)
	}
	if !strings.Contains(out.String(), `"source": "local_disk"`) || !strings.Contains(out.String(), "local-demo") {
		t.Fatalf("unexpected offline skill list:\n%s", out.String())
	}
	// Clean dummy skill before booting real kernel
	_ = os.Remove(filepath.Join(paths.SkillsDir, "local-demo.manifest.json"))
	_ = os.Remove(filepath.Join(paths.SkillsDir, "local-demo.wasm"))

	// TUI --no-embed when no daemon is running MUST fail cleanly with guidance
	if err := Execute(ctx, info, []string{"--home", homeDir, "tui", "--no-embed"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected tui --no-embed to fail when daemon is not running")
	}

	// Unknown command error
	if err := Execute(ctx, info, []string{"--home", homeDir, "does-not-exist"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected unknown command error")
	}

	// Boot live daemon and exercise remaining ops subcommands
	var d daemonConfig
	applyDaemonPathDefaults(&d, paths)
	node, err := startNodeDaemon(ctx, d)
	if err != nil {
		t.Fatalf("startNodeDaemon: %v", err)
	}
	defer func() { _ = node.Stop() }()

	runCLI := func(args ...string) (string, error) {
		var so, se bytes.Buffer
		err := Execute(ctx, info, append([]string{"--home", homeDir}, args...), strings.NewReader(""), &so, &se)
		return so.String(), err
	}

	if got, err := runCLI("audit", "query", "--limit", "5"); err != nil || !strings.Contains(got, "daemon_started") {
		t.Fatalf("audit query failed: %v\n%s", err, got)
	}
	// Topo upsert from file + topo get
	topoFile := filepath.Join(filepath.Dir(homeDir), "topo.json")
	_ = os.WriteFile(topoFile, []byte(`{"nodes":[{"node_id":"api-1","kind":"service","exposed_public":true}]}`), 0o644)
	if _, err := runCLI("topo", "upsert", "--file", topoFile); err != nil {
		t.Fatalf("topo upsert --file failed: %v", err)
	}
	if got, err := runCLI("topo", "get", "api-1"); err != nil || !strings.Contains(got, "api-1") {
		t.Fatalf("topo get failed: %v\n%s", err, got)
	}

	// Session create + get + promote + ask
	sessOut, err := runCLI("session", "create", "Ops Coverage Session")
	if err != nil {
		t.Fatalf("session create: %v", err)
	}
	var sp struct {
		Session struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
	}
	_ = json.Unmarshal([]byte(sessOut), &sp)
	if got, err := runCLI("session", "get", sp.Session.SessionID); err != nil || !strings.Contains(got, sp.Session.SessionID) {
		t.Fatalf("session get failed: %v\n%s", err, got)
	}
	// Promoting an open session exercises the full CLI -> gRPC -> Kernel path (rejects open session).
	if _, err := runCLI("playbook", "promote", "--title", "Promoted Runbook", "--tags", "ops,p0", "--resolution", "Verified", sp.Session.SessionID); err == nil {
		t.Fatalf("expected open session promote to be rejected by kernel")
	}
	// Session ask (deterministic profile executes cleanly or returns deterministic response)
	_, _ = runCLI("session", "ask", "--session", sp.Session.SessionID, "check status")

	// Approval + skill error paths
	if _, err := runCLI("approval", "approve"); err == nil {
		t.Fatal("expected approval approve usage error")
	}
	if _, err := runCLI("approval", "approve", "--nonce", "deadbeef", "missing-id"); err == nil {
		t.Fatal("expected missing approval error")
	}
	if _, err := runCLI("skill"); err == nil {
		t.Fatal("expected skill usage error")
	}
	if _, err := runCLI("skill", "inspect"); err == nil {
		t.Fatal("expected skill inspect usage error")
	}
	if _, err := runCLI("skill", "inspect", "missing"); err == nil {
		t.Fatal("expected missing skill error")
	}
	if _, err := runCLI("skill", "load"); err == nil {
		t.Fatal("expected skill load usage error")
	}
	if _, err := runCLI("skill", "install"); err == nil {
		t.Fatal("expected skill install usage error")
	}
	if _, err := runCLI("skill", "bogus"); err == nil {
		t.Fatal("expected unknown skill subcommand error")
	}
	if _, err := runCLI("topo"); err == nil {
		t.Fatal("expected topo usage error")
	}
	if _, err := runCLI("playbook"); err == nil {
		t.Fatal("expected playbook usage error")
	}
	if _, err := runCLI("session"); err == nil {
		t.Fatal("expected session usage error")
	}
	if _, err := runCLI("audit", "bogus"); err == nil {
		t.Fatal("expected audit usage error")
	}

	// buildHubClient valid & invalid
	if _, err := buildHubClient(dirToFileURL(filepath.Dir(homeDir)), OfficialHubRootPubKeyHex, "any", 5); err != nil {
		t.Fatalf("buildHubClient file:// failed: %v", err)
	}
	if _, err := buildHubClient("http://insecure.invalid", OfficialHubRootPubKeyHex, "any", 0); err == nil {
		t.Fatal("expected insecure http:// Hub URL to be rejected")
	}
	_ = kernel.RoleOperator
}

func dirToFileURL(dir string) string {
	slashed := filepath.ToSlash(dir)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file://" + slashed
}

func TestSkillHubSearchInstallLoadInspectAndAntiRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	homeDir, paths := initTestNode(t)
	info := BuildInfo{Version: "v1.3.0"}

	// Create self-contained signed file:/// Hub registry with a valid minimal WASM skill
	hubRoot := filepath.Join(filepath.Dir(homeDir), "hub-reg")
	hubPub, hubPriv, _ := ed25519.GenerateKey(rand.Reader)
	authPub, authPriv, _ := ed25519.GenerateKey(rand.Reader)
	hubPubHex := hex.EncodeToString(hubPub)
	authPubHex := hex.EncodeToString(authPub)

	// Valid minimal WASM module exporting _start () -> ()
	wasmBytes := []byte{
		0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00,
		0x01, 0x04, 0x01, 0x60, 0x00, 0x00,
		0x03, 0x02, 0x01, 0x00,
		0x07, 0x0a, 0x01, 0x06, 0x5f, 0x73, 0x74, 0x61, 0x72, 0x74, 0x00, 0x00,
		0x0a, 0x04, 0x01, 0x02, 0x00, 0x0b,
	}
	wasmSum := sha256.Sum256(wasmBytes)
	wasmHex := hex.EncodeToString(wasmSum[:])

	// Sign manifest using hubclient's exact canonical signing bytes
	mf := hubclient.SkillManifest{
		Name:         "demo-echo",
		Version:      "1.0.0",
		Description:  "Minimal echo test skill",
		TenantID:     "default",
		VerticalID:   "vraxter-sentinel",
		TrustTier:    "corporate",
		WasmSHA256:   wasmHex,
		InputSchema:  json.RawMessage(`{"type":"object"}`),
		OutputSchema: json.RawMessage(`{"type":"object"}`),
		Limits: hubclient.ResourceLimits{
			MaxFuel:        10_000_000,
			MaxMemoryPages: 64,
			Timeout:        int64(5 * time.Second),
			MaxDiskBytes:   1048576,
			MaxFiles:       4,
			MaxFileBytes:   65536,
			MaxStdoutBytes: 4096,
			MaxStderrBytes: 4096,
		},
		Network: hubclient.NetworkPolicy{Mode: "none"},
	}
	signingBytes, err := hubclient.CanonicalManifestSigningBytes(mf)
	if err != nil {
		t.Fatal(err)
	}
	mf.Signature = hex.EncodeToString(ed25519.Sign(authPriv, signingBytes))
	manifestBytes, _ := json.Marshal(mf)

	// Package into .vxpkg tar.gz archive
	pkgRel := "packages/demo-echo/1.0.0/demo-echo-1.0.0.vxpkg"
	pkgAbs := filepath.Join(hubRoot, filepath.FromSlash(pkgRel))
	if err := os.MkdirAll(filepath.Dir(pkgAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	var pkgBuf bytes.Buffer
	gw := gzip.NewWriter(&pkgBuf)
	tw := tar.NewWriter(gw)
	writeTarEntry := func(name string, content []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))})
		_, _ = tw.Write(content)
	}
	writeTarEntry("manifest.json", manifestBytes)
	writeTarEntry("skill.wasm", wasmBytes)
	_ = tw.Close()
	_ = gw.Close()
	if err := os.WriteFile(pkgAbs, pkgBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	bundleSum := sha256.Sum256(pkgBuf.Bytes())

	writeIndex := func(seq uint64) {
		idx := map[string]any{
			"generated_at":   "2026-12-05T00:00:00Z",
			"schema_version": 1,
			"sequence":       seq,
			"skills": []map[string]any{{
				"author_pubkey":     authPubHex,
				"bundle_sha256":     hex.EncodeToString(bundleSum[:]),
				"bundle_size_bytes": len(pkgBuf.Bytes()),
				"category":          "testing",
				"description":       "Minimal echo test skill",
				"mode":              "read-only",
				"name":              "demo-echo",
				"tags":              []string{"demo"},
				"trust_tier":        "corporate",
				"uri":               pkgRel,
				"version":           "1.0.0",
			}},
		}
		raw, _ := json.Marshal(idx)
		_ = os.WriteFile(filepath.Join(hubRoot, "index.json"), raw, 0o644)
		sig := ed25519.Sign(hubPriv, raw)
		_ = os.WriteFile(filepath.Join(hubRoot, "index.json.sig"), []byte(hex.EncodeToString(sig)+"\n"), 0o644)
	}
	writeIndex(7)

	regURL := dirToFileURL(hubRoot)

	// 1. skill search
	var out, errBuf bytes.Buffer
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "skill", "search",
		"--registry", regURL, "--hub-pubkey", hubPubHex, "--author-pubkey", authPubHex, "demo",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("skill search failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "demo-echo") {
		t.Fatalf("unexpected skill search output:\n%s", out.String())
	}

	// 2. Trust author key in config & start daemon so install exercises hot-load too!
	if err := authorizeSkillInSignedConfig(paths, "demo-echo", authPubHex, kernel.EffectAllow); err != nil {
		t.Fatalf("authorize author failed: %v", err)
	}
	var d daemonConfig
	applyDaemonPathDefaults(&d, paths)
	node, err := startNodeDaemon(ctx, d)
	if err != nil {
		t.Fatalf("startNodeDaemon: %v", err)
	}
	defer func() { _ = node.Stop() }()

	// 3. skill install (verifies Hub sig + vxpkg + hot-loads + persists sequence=7)
	out.Reset()
	errBuf.Reset()
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "skill", "install",
		"--registry", regURL, "--hub-pubkey", hubPubHex, "--author-pubkey", authPubHex,
		"--allow", "demo-echo@1.0.0",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("skill install failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"status": "installed"`) {
		t.Fatalf("unexpected skill install output:\n%s", out.String())
	}
	if got := loadHubLastSeenSequence(paths.HubStatePath); got != 7 {
		t.Fatalf("expected persisted Hub sequence=7, got %d", got)
	}

	// 4. skill load + skill inspect over UDS
	mfPath := filepath.Join(paths.SkillsDir, "demo-echo.manifest.json")
	wmPath := filepath.Join(paths.SkillsDir, "demo-echo.wasm")
	out.Reset()
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "skill", "load", "--manifest", mfPath, "--wasm", wmPath,
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("skill load failed: %v", err)
	}
	out.Reset()
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "skill", "inspect", "demo-echo",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("skill inspect failed: %v", err)
	}
	if !strings.Contains(out.String(), "demo-echo") {
		t.Fatalf("unexpected skill inspect output:\n%s", out.String())
	}

	// 5. Rollback index sequence from 7 -> 5 MUST fail closed on next install!
	writeIndex(5)
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "skill", "install",
		"--registry", regURL, "--hub-pubkey", hubPubHex, "--author-pubkey", authPubHex,
		"demo-echo@1.0.0",
	}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatal("expected Hub anti-rollback to reject sequence 5 < persisted 7")
	}
}

func writeSelfSignedTestCert(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		IsCA:         true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certPath = filepath.Join(dir, "test.crt")
	keyPath = filepath.Join(dir, "test.key")
	_ = os.WriteFile(certPath, certPEM, 0o600)
	_ = os.WriteFile(keyPath, keyPEM, 0o600)
	return certPath, keyPath
}
