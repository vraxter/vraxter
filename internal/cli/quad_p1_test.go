package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveDefaultScopeFromConfigYAML(t *testing.T) {
	home := t.TempDir()
	paths, err := ResolveNodePaths(home)
	if err != nil {
		t.Fatal(err)
	}

	// Without config.yaml, falls back cleanly to ("default", "").
	if ten, vert := resolveDefaultScope(paths, "", ""); ten != "default" || vert != "" {
		t.Fatalf("missing config expected (default, ''), got (%q, %q)", ten, vert)
	}

	// With custom-tenant config.yaml, auto-resolves both tenant_id and vertical_id.
	cfgYAML := "tenant_id: latamstream\nvertical_id: media-edge\n"
	if err := os.WriteFile(paths.ConfigPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if ten, vert := resolveDefaultScope(paths, "", ""); ten != "latamstream" || vert != "media-edge" {
		t.Fatalf("expected (latamstream, media-edge), got (%q, %q)", ten, vert)
	}

	// Explicit CLI overrides always win over config.yaml.
	if ten, vert := resolveDefaultScope(paths, "override-tenant", "override-vert"); ten != "override-tenant" || vert != "override-vert" {
		t.Fatalf("explicit override failed: got (%q, %q)", ten, vert)
	}
}

func TestLoadHubCAPEMAndTLSConfig(t *testing.T) {
	t.Setenv("VRAXTER_HUB_CA", "")
	if pemBytes, err := loadHubCAPEM(""); err != nil || len(pemBytes) != 0 {
		t.Fatalf("empty hub-ca expected (nil, nil), got (%d bytes, %v)", len(pemBytes), err)
	}
	if _, err := loadHubCAPEM(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("expected error on missing --hub-ca file")
	}

	badPath := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badPath, []byte("not-pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHubCAPEM(badPath); err == nil {
		t.Fatal("expected error on invalid PEM in --hub-ca")
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               pkix.Name{CommonName: "vraxter-corp-hub-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "corp-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("VRAXTER_HUB_CA", caPath)
	tlsCfg, err := buildHubTLSConfigFromCA("")
	if err != nil || tlsCfg == nil || tlsCfg.RootCAs == nil || tlsCfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected valid TLS 1.2 config from VRAXTER_HUB_CA, got (%+v, %v)", tlsCfg, err)
	}
}
