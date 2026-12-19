package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	hubclient "github.com/vraxter/hub/client"
)

// decodeTopologySnapshot parses a topology snapshot JSON payload into an
// UpsertSnapshotRequest, accepting both canonical proto field names
// (exposed_public, attributes_json) and ergonomic aliases (public_exposed,
// attributes).
func decodeTopologySnapshot(tenant, vertical string, data []byte) (*vraxterv1.UpsertSnapshotRequest, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("topology snapshot JSON is empty (pass --file FILE or --json JSON)")
	}
	var snap struct {
		Nodes []struct {
			NodeID         string          `json:"node_id"`
			Kind           string          `json:"kind"`
			ConfigHash     string          `json:"config_hash"`
			Attributes     json.RawMessage `json:"attributes"`
			AttributesJSON json.RawMessage `json:"attributes_json"`
			ExposedPublic  bool            `json:"exposed_public"`
			PublicExposed  bool            `json:"public_exposed"`
		} `json:"nodes"`
		Edges []struct {
			SrcNodeID string `json:"src_node_id"`
			Relation  string `json:"relation"`
			DstNodeID string `json:"dst_node_id"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("parse topology JSON: %w", err)
	}
	req := &vraxterv1.UpsertSnapshotRequest{TenantId: tenant, VerticalId: vertical}
	for _, n := range snap.Nodes {
		attrs := resolveNodeAttributesJSON(n.Attributes, n.AttributesJSON)
		req.Nodes = append(req.Nodes, &vraxterv1.AssetNode{
			NodeId:         n.NodeID,
			Kind:           n.Kind,
			ConfigHash:     n.ConfigHash,
			AttributesJson: attrs,
			ExposedPublic:  n.ExposedPublic || n.PublicExposed,
		})
	}
	for _, e := range snap.Edges {
		req.Edges = append(req.Edges, &vraxterv1.AssetEdge{
			SrcNodeId: e.SrcNodeID,
			Relation:  e.Relation,
			DstNodeId: e.DstNodeID,
		})
	}
	return req, nil
}

func resolveNodeAttributesJSON(primary, fallback json.RawMessage) []byte {
	raw := bytes.TrimSpace(primary)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = bytes.TrimSpace(fallback)
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			trimmed := strings.TrimSpace(s)
			if json.Valid([]byte(trimmed)) {
				return []byte(trimmed)
			}
			if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && json.Valid(decoded) {
				return decoded
			}
		}
	}
	return raw
}

// resolveHubRegistryURL determines the effective Hub registry URL and reports
// whether it fell back to the built-in default (DefaultHubRegistryURL).
func resolveHubRegistryURL(explicit string) (string, bool) {
	if u := strings.TrimSpace(explicit); u != "" {
		return u, false
	}
	if env := strings.TrimSpace(os.Getenv("VRAXTER_HUB_URL")); env != "" {
		return env, false
	}
	return DefaultHubRegistryURL, true
}

// wrapHubRegistryError enriches network/DNS failures against the default public
// Hub URL with an actionable hint for air-gapped or local-mirror users while
// preserving the underlying error chain via %w.
func wrapHubRegistryError(explicitRegistry string, err error) error {
	if err == nil {
		return nil
	}
	effectiveURL, isDefault := resolveHubRegistryURL(explicitRegistry)
	if !isDefault {
		return err
	}
	if !isHubTransportError(err) {
		return err
	}
	return fmt.Errorf("%w\n(hint: default Hub %s is unreachable; for local or air-gapped mirrors pass --registry file:///path/to/hub/registry or set VRAXTER_HUB_URL)", err, effectiveURL)
}

func isHubTransportError(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"no such host",
		"lookup ",
		"connection refused",
		"dial tcp",
		"i/o timeout",
		"tls handshake",
		"network is unreachable",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// maxSafeUDSSocketBytes stays safely under the Unix sockaddr_un.sun_path ceiling
// across macOS (104 bytes), Linux (108 bytes), and Windows AF_UNIX (108 bytes).
const maxSafeUDSSocketBytes = 96

// defaultSafeSocketPath returns <absHome>/vraxterd.sock when it fits safely
// inside sockaddr_un.sun_path, or a deterministic short path in os.TempDir()
// keyed by SHA-256(absHome) when absHome is deeply nested.
func defaultSafeSocketPath(absHome string) string {
	candidate := filepath.Join(absHome, "vraxterd.sock")
	if len(candidate) <= maxSafeUDSSocketBytes {
		return candidate
	}
	sum := sha256.Sum256([]byte(filepath.Clean(absHome)))
	return filepath.Join(os.TempDir(), fmt.Sprintf("vraxter-%x.sock", sum[:6]))
}

// configuredUDSSocketPath extracts transport.uds.socket_path from config.yaml
// if present so CLI clients, TUI, Web BFF, and doctor automatically dial the
// configured UDS path without requiring an explicit --uds flag.
func configuredUDSSocketPath(configPath string) string {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	var partial struct {
		Transport struct {
			UDS struct {
				Enabled    *bool  `yaml:"enabled"`
				SocketPath string `yaml:"socket_path"`
			} `yaml:"uds"`
		} `yaml:"transport"`
	}
	if yaml.Unmarshal(raw, &partial) != nil {
		return ""
	}
	if partial.Transport.UDS.Enabled != nil && !*partial.Transport.UDS.Enabled {
		return ""
	}
	return strings.TrimSpace(partial.Transport.UDS.SocketPath)
}

// resolveDefaultUDSPrincipal selects the RBAC principal bound to the local UDS
// peer when --uds-principal is not explicitly provided: explicit override >
// impersonation.allowed_delegators[0] > first security_admin RBAC binding >
// "local-admin".
func resolveDefaultUDSPrincipal(cfg config.VerticalConfig, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if cfg.Security.Impersonation.Enabled {
		for _, d := range cfg.Security.Impersonation.AllowedDelegators {
			if tr := strings.TrimSpace(d); tr != "" {
				return tr
			}
		}
	}
	for _, b := range cfg.Security.RBAC.Bindings {
		if b.Role == kernel.RoleSecurityAdmin && strings.TrimSpace(b.PrincipalID) != "" {
			return strings.TrimSpace(b.PrincipalID)
		}
	}
	return "local-admin"
}

// lookupCloudAPIKeyFromEnv resolves a cloud LLM API key for non-interactive
// `vraxter init --yes --profile cloud` from standard provider environment variables.
func lookupCloudAPIKeyFromEnv(provider string) string {
	order := []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "VRAXTER_API_KEY"}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic":
		order = []string{"ANTHROPIC_API_KEY", "VRAXTER_API_KEY"}
	case "gemini":
		order = []string{"GEMINI_API_KEY", "VRAXTER_API_KEY"}
	case "openai":
		order = []string{"OPENAI_API_KEY", "VRAXTER_API_KEY"}
	}
	for _, k := range order {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// configuredScope extracts tenant_id and vertical_id from config.yaml when present
// so CLI subcommands targeting a custom-tenant --home work without repeating
// --tenant and --vertical on every command.
func configuredScope(configPath string) (tenantID, verticalID string) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return "", ""
	}
	var partial struct {
		TenantID   string `yaml:"tenant_id"`
		VerticalID string `yaml:"vertical_id"`
	}
	if yaml.Unmarshal(raw, &partial) != nil {
		return "", ""
	}
	return strings.TrimSpace(partial.TenantID), strings.TrimSpace(partial.VerticalID)
}

// resolveDefaultScope determines the effective tenant and vertical IDs:
// explicit flag override > <home>/config.yaml > ("default", "").
func resolveDefaultScope(paths NodePaths, explicitTenant, explicitVertical string) (string, string) {
	cfgTenant, cfgVertical := configuredScope(paths.ConfigPath)
	tenant := strings.TrimSpace(explicitTenant)
	if tenant == "" {
		if cfgTenant != "" {
			tenant = cfgTenant
		} else {
			tenant = "default"
		}
	}
	vertical := strings.TrimSpace(explicitVertical)
	if vertical == "" {
		vertical = cfgVertical
	}
	return tenant, vertical
}

// loadHubCAPEM resolves an optional corporate/air-gap Hub CA PEM bundle from
// explicit --hub-ca or $VRAXTER_HUB_CA. Returns (nil, nil) when unconfigured.
func loadHubCAPEM(explicitCA string) ([]byte, error) {
	path := strings.TrimSpace(explicitCA)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("VRAXTER_HUB_CA"))
	}
	if path == "" {
		return nil, nil
	}
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read hub CA %q: %w", path, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("hub CA %q contains no valid PEM certificates", path)
	}
	return pemBytes, nil
}

func buildHubTLSConfigFromCA(explicitCA string) (*tls.Config, error) {
	pemBytes, err := loadHubCAPEM(explicitCA)
	if err != nil || len(pemBytes) == 0 {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pemBytes)
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}, nil
}

func buildHubClientWithCA(registryURL, hubPubSpec, authorPubSpec, hubCA string, lastSeenSeq uint64) (*hubclient.Client, error) {
	registryURL, _ = resolveHubRegistryURL(registryURL)
	if strings.TrimSpace(hubPubSpec) == "" {
		hubPubSpec = OfficialHubRootPubKeyHex
	}
	hubKey, err := loadEd25519PublicKey(hubPubSpec)
	if err != nil {
		return nil, fmt.Errorf("load hub pubkey: %w", err)
	}
	var authorKeys []ed25519.PublicKey
	if strings.TrimSpace(authorPubSpec) == "" {
		authorPubSpec = OfficialAuthorPubKeyHex
	}
	if authorPubSpec != "any" {
		ak, err := loadEd25519PublicKey(authorPubSpec)
		if err != nil {
			return nil, fmt.Errorf("load author pubkey: %w", err)
		}
		authorKeys = append(authorKeys, ak)
	}
	tlsCfg, err := buildHubTLSConfigFromCA(hubCA)
	if err != nil {
		return nil, err
	}
	return hubclient.New(hubclient.Config{
		RegistryURL:      registryURL,
		PinnedHubKeys:    []ed25519.PublicKey{hubKey},
		PinnedAuthorKeys: authorKeys,
		LastSeenSequence: lastSeenSeq,
		TLSConfig:        tlsCfg,
	})
}
