package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildWebOIDCConfig(t *testing.T) {
	cfg, err := buildWebOIDCConfig("", "", "email", "", "", false)
	if err != nil || cfg.Enabled {
		t.Fatalf("expected disabled OIDC config, got %+v err=%v", cfg, err)
	}
	if _, err := buildWebOIDCConfig("https://idp.corp", "vx", "email", "", "", false); err == nil {
		t.Fatalf("expected error when neither jwks file nor url is set")
	}
	if _, err := buildWebOIDCConfig("https://idp.corp", "vx", "email", filepath.Join(t.TempDir(), "missing.json"), "", false); err == nil {
		t.Fatalf("expected error on missing jwks file")
	}
	jwksPath := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(jwksPath, []byte(`{"keys":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = buildWebOIDCConfig("https://idp.corp", "vx-ui", "email", jwksPath, "", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Enabled || !cfg.DisableBootstrap || len(cfg.PinnedJWKSJSON) == 0 || cfg.Issuer != "https://idp.corp" {
		t.Fatalf("unexpected OIDC config: %+v", cfg)
	}
	cfgURL, err := buildWebOIDCConfig("https://idp.corp", "vx-ui", "sub", "", "https://idp.corp/.well-known/jwks.json", false)
	if err != nil || !cfgURL.Enabled || cfgURL.JWKSURL == "" {
		t.Fatalf("unexpected URL OIDC config: %+v err=%v", cfgURL, err)
	}
}
