package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"flag"
	"testing"

	"github.com/vraxter/core/pkg/config"
)

func TestP1_ParseFlagsInterleaved(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	var reg, inFile string
	var allow bool
	fs.StringVar(&reg, "registry", "", "")
	fs.StringVar(&inFile, "input-file", "", "")
	fs.BoolVar(&allow, "allow", false, "")

	pos, err := parseFlagsInterleaved(fs, []string{"http-security-audit", "--registry", "file:///hub", "--allow", "--input-file", "in.json"})
	if err != nil {
		t.Fatalf("parseFlagsInterleaved: %v", err)
	}
	if len(pos) != 1 || pos[0] != "http-security-audit" {
		t.Fatalf("unexpected positionals: %v", pos)
	}
	if reg != "file:///hub" || inFile != "in.json" || !allow {
		t.Fatalf("flags not parsed after positional: reg=%q inFile=%q allow=%v", reg, inFile, allow)
	}
}

func TestP1_InitEnablesScopedUDSImpersonationAnd1BFuel(t *testing.T) {
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{"--home", home, "init", "--yes", "--profile", "deterministic", "--no-detect-ollama"}, bytes.NewReader(nil), &stdout, &stderr)
	if err != nil {
		t.Fatalf("vraxter init failed: %v (stderr=%s)", err, stderr.String())
	}
	paths, err := ResolveNodePaths(home)
	if err != nil {
		t.Fatalf("ResolveNodePaths: %v", err)
	}
	pub, err := loadEd25519PublicKey(paths.ConfigPubPath)
	if err != nil {
		t.Fatalf("load config pub: %v", err)
	}
	cfg, err := config.LoadAndVerifyYAML(paths.ConfigPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("LoadAndVerifyYAML: %v", err)
	}
	if !cfg.Security.Impersonation.Enabled {
		t.Fatalf("expected UDS local-admin impersonation enabled out-of-the-box for vraxter web")
	}
	if cfg.DefaultSandboxLimits.MaxFuel < 1_000_000_000 {
		t.Fatalf("expected MaxFuel >= 1B, got %d", cfg.DefaultSandboxLimits.MaxFuel)
	}
	if cfg.DefaultSandboxLimits.MaxStdoutBytes < 1<<20 {
		t.Fatalf("expected MaxStdoutBytes >= 1MB, got %d", cfg.DefaultSandboxLimits.MaxStdoutBytes)
	}
}
