package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestDecodeTopologySnapshotAliases(t *testing.T) {
	b64Attrs := base64.StdEncoding.EncodeToString([]byte(`{"plc":"s7-1500"}`))
	payload := `{
		"nodes": [
			{
				"node_id": "gw-1",
				"kind": "gateway",
				"config_hash": "h1",
				"exposed_public": true,
				"attributes": {"env": "prod"}
			},
			{
				"node_id": "hmi-1",
				"kind": "hmi",
				"config_hash": "h2",
				"public_exposed": true,
				"attributes_json": {"zone": "scada"}
			},
			{
				"node_id": "plc-1",
				"kind": "plc",
				"attributes_json": "{\"firmware\":\"2.1\"}"
			},
			{
				"node_id": "plc-2",
				"kind": "plc",
				"attributes_json": "` + b64Attrs + `"
			}
		],
		"edges": [
			{"src_node_id": "gw-1", "relation": "routes_to", "dst_node_id": "hmi-1"}
		]
	}`

	req, err := decodeTopologySnapshot("t1", "v1", []byte(payload))
	if err != nil {
		t.Fatalf("decodeTopologySnapshot failed: %v", err)
	}
	if len(req.Nodes) != 4 || len(req.Edges) != 1 {
		t.Fatalf("unexpected counts: nodes=%d edges=%d", len(req.Nodes), len(req.Edges))
	}
	if !req.Nodes[0].ExposedPublic || string(req.Nodes[0].AttributesJson) != `{"env": "prod"}` {
		t.Fatalf("canonical node mismatch: %+v", req.Nodes[0])
	}
	if !req.Nodes[1].ExposedPublic || string(req.Nodes[1].AttributesJson) != `{"zone": "scada"}` {
		t.Fatalf("alias node mismatch: exposed=%v attrs=%q", req.Nodes[1].ExposedPublic, string(req.Nodes[1].AttributesJson))
	}
	if !json.Valid(req.Nodes[2].AttributesJson) || !strings.Contains(string(req.Nodes[2].AttributesJson), `"firmware":"2.1"`) {
		t.Fatalf("stringified attributes_json mismatch: %q", string(req.Nodes[2].AttributesJson))
	}
	if string(req.Nodes[3].AttributesJson) != `{"plc":"s7-1500"}` {
		t.Fatalf("base64 attributes_json mismatch: %q", string(req.Nodes[3].AttributesJson))
	}

	if _, err := decodeTopologySnapshot("t1", "v1", nil); err == nil {
		t.Fatal("expected error for empty topology JSON")
	}
}

func TestWrapHubRegistryErrorHint(t *testing.T) {
	t.Setenv("VRAXTER_HUB_URL", "")
	sentinel := errors.New(`lookup hub.vraxter.io: no such host`)

	wrapped := wrapHubRegistryError("", sentinel)
	if !errors.Is(wrapped, sentinel) {
		t.Fatalf("expected wrapped error to preserve errors.Is chain, got: %v", wrapped)
	}
	if !strings.Contains(wrapped.Error(), "--registry file:///") || !strings.Contains(wrapped.Error(), "VRAXTER_HUB_URL") {
		t.Fatalf("expected actionable Hub hint, got: %v", wrapped)
	}

	// Explicit --registry should NOT attach default-Hub hint.
	explicit := wrapHubRegistryError("https://mirror.internal/registry", sentinel)
	if strings.Contains(explicit.Error(), "default Hub") {
		t.Fatalf("unexpected default-Hub hint when --registry is explicit: %v", explicit)
	}

	// Non-network error (e.g. bad signature) should NOT attach network hint.
	sigErr := errors.New("ed25519 signature verification failed")
	if got := wrapHubRegistryError("", sigErr); got != sigErr {
		t.Fatalf("expected non-network error unchanged, got: %v", got)
	}

	// VRAXTER_HUB_URL set should NOT attach default-Hub hint.
	t.Setenv("VRAXTER_HUB_URL", "file:///srv/hub/registry")
	if got := wrapHubRegistryError("", sentinel); got != sentinel {
		t.Fatalf("expected env-configured Hub error unchanged, got: %v", got)
	}
}

func TestInterleavedFlagsForSearchAndPlaybook(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	var reg string
	var limit int
	fs.StringVar(&reg, "registry", "", "")
	fs.IntVar(&limit, "limit", 10, "")

	pos, err := parseFlagsInterleaved(fs, []string{"tls", "cert", "--registry", "file:///tmp/reg", "--limit", "5"})
	if err != nil {
		t.Fatalf("parseFlagsInterleaved failed: %v", err)
	}
	if strings.Join(pos, " ") != "tls cert" || reg != "file:///tmp/reg" || limit != 5 {
		t.Fatalf("unexpected parsed result: pos=%v reg=%q limit=%d", pos, reg, limit)
	}
}
