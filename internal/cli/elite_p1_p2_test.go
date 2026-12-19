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

	"github.com/vraxter/core/pkg/config"
)

func TestInitCloudProfileEnvKeyAndHint(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("VRAXTER_API_KEY", "")

	// Without API key env var, should fail with actionable hint.
	var out1, err1 bytes.Buffer
	err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{
		"init", "--yes", "--no-detect-ollama",
		"--dir", filepath.Join(t.TempDir(), "cloud-nokey"),
		"--profile", "cloud",
	}, strings.NewReader(""), &out1, &err1)
	if err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") || !strings.Contains(err.Error(), "--profile deterministic") {
		t.Fatalf("expected actionable API key hint error, got: %v", err)
	}

	// With OPENAI_API_KEY set, non-interactive cloud init should succeed cleanly.
	t.Setenv("OPENAI_API_KEY", "sk-test-synthetic-key-1234567890")
	var out2, err2 bytes.Buffer
	dir := filepath.Join(t.TempDir(), "cloud-withkey")
	if err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{
		"init", "--yes", "--no-detect-ollama",
		"--dir", dir,
		"--profile", "cloud",
	}, strings.NewReader(""), &out2, &err2); err != nil {
		t.Fatalf("init --yes --profile cloud with OPENAI_API_KEY failed: %v\nstderr=%s", err, err2.String())
	}
}

func TestConfigSignReSignsEditedYAML(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sign-node")
	var initOut, initErr bytes.Buffer
	if err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{
		"init", "--yes", "--no-detect-ollama",
		"--dir", dir,
		"--profile", "deterministic",
	}, strings.NewReader(""), &initOut, &initErr); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	// Modify display_name in config.yaml (breaks existing signature).
	cfgPath := filepath.Join(dir, "config.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), "display_name:", "# edited\ndisplay_name:", 1)
	if err := os.WriteFile(cfgPath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify old signature fails before re-signing.
	pub, err := loadEd25519PublicKey(filepath.Join(dir, "config_admin.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadAndVerifyYAML(cfgPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	}); err == nil {
		t.Fatal("expected modified config.yaml to fail verification before config sign")
	}

	// Run `vraxter config sign` offline (no daemon needed).
	var signOut, signErr bytes.Buffer
	if err := Execute(context.Background(), BuildInfo{Version: "test"}, []string{
		"--home", dir, "config", "sign",
	}, strings.NewReader(""), &signOut, &signErr); err != nil {
		t.Fatalf("vraxter config sign failed: %v\nstderr=%s", err, signErr.String())
	}
	var res map[string]any
	if err := json.Unmarshal(signOut.Bytes(), &res); err != nil || res["signed"] != true {
		t.Fatalf("unexpected config sign output: %s", signOut.String())
	}

	// Round-trip verify with LoadAndVerifyYAML MUST now pass.
	if _, err := config.LoadAndVerifyYAML(cfgPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	}); err != nil {
		t.Fatalf("LoadAndVerifyYAML failed after config sign: %v", err)
	}
}
