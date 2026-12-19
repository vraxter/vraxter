package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
)

func TestResolveDefaultUDSPrincipal(t *testing.T) {
	cfg := config.VerticalConfig{
		Security: config.SecurityConfig{
			Impersonation: config.ImpersonationConfig{
				Enabled:           true,
				AllowedDelegators: []string{"sec-lead"},
			},
			RBAC: config.RBACConfig{
				Bindings: []config.RoleBinding{
					{PrincipalID: "viewer-1", Role: kernel.RoleViewer},
					{PrincipalID: "ciso-admin", Role: kernel.RoleSecurityAdmin},
				},
			},
		},
	}

	if got := resolveDefaultUDSPrincipal(cfg, "explicit-op"); got != "explicit-op" {
		t.Fatalf("explicit override failed: got %q", got)
	}
	if got := resolveDefaultUDSPrincipal(cfg, ""); got != "sec-lead" {
		t.Fatalf("expected impersonation delegator sec-lead, got %q", got)
	}

	cfg.Security.Impersonation.Enabled = false
	if got := resolveDefaultUDSPrincipal(cfg, ""); got != "ciso-admin" {
		t.Fatalf("expected security_admin binding ciso-admin, got %q", got)
	}

	cfg.Security.RBAC.Bindings = nil
	if got := resolveDefaultUDSPrincipal(cfg, ""); got != "local-admin" {
		t.Fatalf("expected fallback local-admin, got %q", got)
	}
}

func TestDefaultSafeSocketPathAndDialTargetFromConfig(t *testing.T) {
	shortHome := filepath.Join(os.TempDir(), "vx-short")
	if got := defaultSafeSocketPath(shortHome); len(shortHome)+len("/vraxterd.sock") <= maxSafeUDSSocketBytes && got != filepath.Join(shortHome, "vraxterd.sock") {
		t.Fatalf("expected direct home socket for short path, got %q", got)
	}

	deepHome := filepath.Join(t.TempDir(), strings.Repeat("nested-enterprise-workspace-", 4), "node-home")
	safe1 := defaultSafeSocketPath(deepHome)
	safe2 := defaultSafeSocketPath(deepHome)
	if safe1 != safe2 {
		t.Fatalf("expected deterministic short socket path, got %q vs %q", safe1, safe2)
	}
	if len(safe1) > maxSafeUDSSocketBytes {
		t.Fatalf("safe socket path exceeds %d bytes (%d): %q", maxSafeUDSSocketBytes, len(safe1), safe1)
	}

	// Verify resolveDialTarget reads transport.uds.socket_path from config.yaml when --uds is omitted.
	home := t.TempDir()
	customSock := filepath.Join(os.TempDir(), "vx-custom-cfg.sock")
	cfgYAML := "transport:\n  uds:\n    enabled: true\n    socket_path: " + customSock + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	paths, err := ResolveNodePaths(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRAXTER_UDS", "")
	t.Setenv("VRAXTER_ADDR", "")
	uds, addr := (GlobalOptions{}).resolveDialTarget(paths)
	if uds != customSock || addr != "" {
		t.Fatalf("expected configured socket %q, got uds=%q addr=%q", customSock, uds, addr)
	}
	// Explicit --uds must still take precedence over config.yaml.
	override := filepath.Join(os.TempDir(), "vx-override.sock")
	uds2, _ := (GlobalOptions{UDS: override}).resolveDialTarget(paths)
	if uds2 != override {
		t.Fatalf("expected explicit --uds %q, got %q", override, uds2)
	}
}

func TestInitDeepDirectoryAndCustomAdmin(t *testing.T) {
	deepDir := filepath.Join(t.TempDir(), strings.Repeat("very-deep-enterprise-dir-", 4), "node1")
	var out, errBuf bytes.Buffer
	err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{
		"init", "--yes", "--no-detect-ollama",
		"--dir", deepDir,
		"--profile", "deterministic",
		"--admin", "hospital-ciso",
	}, strings.NewReader(""), &out, &errBuf)
	if err != nil {
		t.Fatalf("init failed: %v\nstderr=%s", err, errBuf.String())
	}
	var res map[string]any
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode init JSON: %v\n%s", err, out.String())
	}
	sock, _ := res["socket_path"].(string)
	if sock == "" || len(sock) > maxSafeUDSSocketBytes {
		t.Fatalf("expected init socket_path <= %d bytes, got len=%d (%q)", maxSafeUDSSocketBytes, len(sock), sock)
	}
	rawCfg, err := os.ReadFile(filepath.Join(deepDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.DecodeYAMLStrict(rawCfg)
	if err != nil {
		t.Fatalf("DecodeYAMLStrict failed: %v", err)
	}
	if len(cfg.Transport.UDS.SocketPath) > maxSafeUDSSocketBytes {
		t.Fatalf("config.yaml socket_path exceeds %d bytes: %q", maxSafeUDSSocketBytes, cfg.Transport.UDS.SocketPath)
	}
	if got := resolveDefaultUDSPrincipal(cfg, ""); got != "hospital-ciso" {
		t.Fatalf("expected default UDS principal hospital-ciso, got %q", got)
	}
}
