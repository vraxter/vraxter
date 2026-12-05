package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vraxter/core/pkg/kernel"
)

func TestP4CLI_DelegateChainAndIAMBreakGlass(t *testing.T) {
	dir := t.TempDir()
	pubA, privA, _ := ed25519.GenerateKey(rand.Reader)
	pubB, privB, _ := ed25519.GenerateKey(rand.Reader)
	keyA := filepath.Join(dir, "a.key")
	keyB := filepath.Join(dir, "b.key")
	_ = os.WriteFile(keyA, []byte(hex.EncodeToString(privA)), 0o600)
	_ = os.WriteFile(keyB, []byte(hex.EncodeToString(privB)), 0o600)

	info := BuildInfo{Version: "1.7.0-test", Commit: "test", Date: "2026-12-05"}
	run := func(args ...string) (string, error) {
		var out, errBuf bytes.Buffer
		err := Execute(context.Background(), info, append([]string{"--home", dir}, args...), strings.NewReader(""), &out, &errBuf)
		return out.String(), err
	}

	hop1Path := filepath.Join(dir, "hop1.json")
	hop2Path := filepath.Join(dir, "hop2.json")
	if out, err := run("delegate", "issue", "--from", "node-a", "--to", "node-b", "--principal", "alice", "--targets", "scan,write", "--max-depth", "1", "--key", keyA, "--out", hop1Path); err != nil || !strings.Contains(out, `"status": "issued"`) {
		t.Fatalf("delegate issue hop1 failed: %v\n%s", err, out)
	}
	if out, err := run("delegate", "issue", "--from", "node-b", "--to", "node-c", "--principal", "alice", "--targets", "scan", "--read-only", "--max-depth", "1", "--ttl", "10m", "--parent", hop1Path, "--key", keyB, "--out", hop2Path); err != nil || !strings.Contains(out, `"depth": 1`) {
		t.Fatalf("delegate issue hop2 failed: %v\n%s", err, out)
	}
	// Escalation attempt MUST fail closed!
	if _, err := run("delegate", "issue", "--from", "node-b", "--to", "node-c", "--principal", "alice", "--targets", "scan,evil", "--max-depth", "1", "--ttl", "10m", "--parent", hop1Path, "--key", keyB, "--out", filepath.Join(dir, "bad.json")); err == nil {
		t.Fatal("expected delegation escalation error")
	}

	// Build 2-hop chain file and verify offline!
	var t1, t2 kernel.DelegationToken
	b1, _ := os.ReadFile(hop1Path)
	b2, _ := os.ReadFile(hop2Path)
	_ = json.Unmarshal(b1, &t1)
	_ = json.Unmarshal(b2, &t2)
	chainRaw, _ := json.Marshal([]kernel.DelegationToken{t1, t2})
	chainPath := filepath.Join(dir, "chain.json")
	_ = os.WriteFile(chainPath, chainRaw, 0o600)

	pubSpec := "node-a=" + hex.EncodeToString(pubA) + ",node-b=" + hex.EncodeToString(pubB)
	if out, err := run("delegate", "verify", "--chain", chainPath, "--pubkeys", pubSpec, "--recipient", "node-c"); err != nil || !strings.Contains(out, `"verified": true`) {
		t.Fatalf("delegate verify failed: %v\n%s", err, out)
	}

	// Break-glass emergency challenge signing
	bgOut := filepath.Join(dir, "bg.json")
	if out, err := run("iam", "break-glass", "--principal", "emerg-1", "--reason", "INC-404 IdP down", "--key", keyA, "--out", bgOut); err != nil || !strings.Contains(out, `"status": "signed_break_glass"`) {
		t.Fatalf("iam break-glass failed: %v\n%s", err, out)
	}

	// Error usage paths
	for _, bad := range [][]string{
		{"delegate"}, {"delegate", "unknown"}, {"delegate", "issue"}, {"delegate", "verify"},
		{"iam"}, {"iam", "break-glass"},
	} {
		if _, err := run(bad...); err == nil {
			t.Fatalf("expected error for invalid invocation %v", bad)
		}
	}
}
