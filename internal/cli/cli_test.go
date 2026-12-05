package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vraxter/core/pkg/config"
)

func TestVersionAndHelp(t *testing.T) {
	info := BuildInfo{Version: "v1.2.0", Commit: "abc1234", Date: "2026-12-03"}

	var out, errBuf bytes.Buffer
	if err := Execute(context.Background(), info, []string{"version"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("version failed: %v", err)
	}
	if !strings.Contains(out.String(), "vraxter v1.2.0") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	out.Reset()
	if err := Execute(context.Background(), info, []string{"help"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("help failed: %v", err)
	}
	for _, want := range []string{"init", "up, daemon", "tui", "skill", "audit", "topo", "playbook"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help missing %q:\n%s", want, out.String())
		}
	}
}

func TestEndToEndInitDaemonAndOpsCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Use a short temp dir so Unix domain socket paths stay well under OS 108-byte limit.
	tmpRoot, err := os.MkdirTemp("", "vx-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpRoot)

	homeDir := filepath.Join(tmpRoot, "n")
	info := BuildInfo{Version: "v1.2.0-test"}

	// 1. Run `vraxter --home <dir> init --yes --no-detect-ollama --profile deterministic`.
	var out, errBuf bytes.Buffer
	if err := Execute(ctx, info, []string{
		"--home", homeDir, "init", "--yes", "--no-detect-ollama", "--profile", "deterministic",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("vraxter init failed: %v (stderr=%s)", err, errBuf.String())
	}

	paths, err := ResolveNodePaths(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	if !paths.Initialized() {
		t.Fatalf("expected node initialized at %s", homeDir)
	}

	// Verify signed config.yaml includes official author key & production sandbox limits.
	pub, err := loadEd25519PublicKey(paths.ConfigPubPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadAndVerifyYAML(paths.ConfigPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("signed config verification failed: %v", err)
	}
	if cfg.DefaultSandboxLimits.MaxFuel < 50_000_000 {
		t.Fatalf("expected >= 50M max_fuel, got %d", cfg.DefaultSandboxLimits.MaxFuel)
	}

	// 2. Re-init without --force MUST fail closed to protect existing keys.
	out.Reset()
	errBuf.Reset()
	if err := Execute(ctx, info, []string{"--home", homeDir, "init", "--yes", "--no-detect-ollama"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatalf("expected second init without --force to fail")
	}

	// 3. Boot embedded daemon using auto-discovered node paths.
	var d daemonConfig
	applyDaemonPathDefaults(&d, paths)
	node, err := startNodeDaemon(ctx, d)
	if err != nil {
		t.Fatalf("startNodeDaemon failed: %v", err)
	}
	defer func() { _ = node.Stop() }()

	if !isSocketAlive(node.udsPath) {
		t.Fatalf("expected live UDS socket at %s", node.udsPath)
	}

	runCLI := func(args ...string) string {
		t.Helper()
		var so, se bytes.Buffer
		full := append([]string{"--home", homeDir}, args...)
		if err := Execute(ctx, info, full, strings.NewReader(""), &so, &se); err != nil {
			t.Fatalf("vraxter %v failed: %v (stderr=%s)", args, err, se.String())
		}
		return so.String()
	}

	// 4. Exercise every ops command over UDS against the live Trust Kernel!
	healthOut := runCLI("health")
	var healthParsed struct {
		Status struct {
			Running    bool `json:"running"`
			AuditValid bool `json:"audit_valid"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(healthOut), &healthParsed); err != nil || !healthParsed.Status.Running || !healthParsed.Status.AuditValid {
		t.Fatalf("unexpected health output:\n%s", healthOut)
	}

	auditOut := runCLI("audit", "verify")
	var auditParsed struct {
		Valid              bool `json:"valid"`
		DualSinkConsistent bool `json:"dual_sink_consistent"`
	}
	if err := json.Unmarshal([]byte(auditOut), &auditParsed); err != nil || !auditParsed.Valid || !auditParsed.DualSinkConsistent {
		t.Fatalf("unexpected audit verify output:\n%s", auditOut)
	}

	cfgOut := runCLI("config", "get")
	if !strings.Contains(cfgOut, "config_json") {
		t.Fatalf("unexpected config get output:\n%s", cfgOut)
	}

	// Topology upsert + blast radius
	topoJSON := `{"nodes":[{"node_id":"gw-1","kind":"gateway","exposed_public":true},{"node_id":"db-1","kind":"postgres"}],"edges":[{"src_node_id":"gw-1","relation":"routes_to","dst_node_id":"db-1"}]}`
	_ = runCLI("topo", "upsert", "--json", topoJSON)
	blastOut := runCLI("topo", "blast", "--depth", "3", "gw-1")
	if !strings.Contains(blastOut, "db-1") {
		t.Fatalf("expected blast radius to reach db-1, got:\n%s", blastOut)
	}

	// Playbook save + FTS5 search
	_ = runCLI("playbook", "save", "--title", "TLS Emergency Rotation", "--tags", "tls,cert", "--resolution", "Rotate leaf cert and reload")
	pbOut := runCLI("playbook", "search", "TLS")
	if !strings.Contains(pbOut, "TLS Emergency Rotation") {
		t.Fatalf("expected playbook search match, got:\n%s", pbOut)
	}

	// Session create + list
	sessOut := runCLI("session", "create", "Unified CLI Test")
	var sessParsed struct {
		Session struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
	}
	if err := json.Unmarshal([]byte(sessOut), &sessParsed); err != nil || sessParsed.Session.SessionID == "" {
		t.Fatalf("unexpected session create output:\n%s", sessOut)
	}
	listOut := runCLI("session", "list")
	if !strings.Contains(listOut, sessParsed.Session.SessionID) {
		t.Fatalf("session list missing created session:\n%s", listOut)
	}

	// Skill list (live gRPC) + Approval list
	_ = runCLI("skill", "list")
	_ = runCLI("approval", "list")
}

func TestSkillInstallAuthorizationPolicySignRoundTrip(t *testing.T) {
	ctx := context.Background()
	tmpRoot, err := os.MkdirTemp("", "vx-pol-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpRoot)

	var out, errBuf bytes.Buffer
	if err := Execute(ctx, BuildInfo{Version: "test"}, []string{
		"--home", tmpRoot, "init", "--yes", "--no-detect-ollama", "--profile", "deterministic",
	}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	paths, _ := ResolveNodePaths(tmpRoot)
	if err := authorizeSkillInSignedConfig(paths, "tls-cert-audit", OfficialAuthorPubKeyHex, "allow"); err != nil {
		t.Fatalf("authorizeSkillInSignedConfig failed: %v", err)
	}

	pub, err := loadEd25519PublicKey(paths.ConfigPubPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadAndVerifyYAML(paths.ConfigPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("re-signed config verification failed: %v", err)
	}
	found := false
	for _, r := range cfg.Security.Policy.Rules {
		if r.ID == "pol-skill-tls-cert-audit" && len(r.Targets) == 1 && r.Targets[0] == "tls-cert-audit" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected authorized policy rule for tls-cert-audit, got rules: %+v", cfg.Security.Policy.Rules)
	}
}
