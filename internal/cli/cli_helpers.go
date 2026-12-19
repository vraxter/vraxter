package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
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
