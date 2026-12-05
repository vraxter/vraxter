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
	"time"

	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func minimalP1CLISkillWASM(jsonBody string) []byte {
	body := []byte(jsonBody)
	data := make([]byte, 16+len(body))
	data[0] = 16
	ln := uint32(len(body))
	data[4], data[5], data[6], data[7] = byte(ln), byte(ln>>8), byte(ln>>16), byte(ln>>24)
	copy(data[16:], body)

	uleb := func(v uint32) []byte {
		var out []byte
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if v != 0 {
				b |= 0x80
			}
			out = append(out, b)
			if v == 0 {
				break
			}
		}
		return out
	}
	sec := func(id byte, payload []byte) []byte {
		out := []byte{id}
		out = append(out, uleb(uint32(len(payload)))...)
		return append(out, payload...)
	}
	str := func(s string) []byte { return append(uleb(uint32(len(s))), []byte(s)...) }

	typeSec := []byte{2, 0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f, 0x60, 0, 0}
	impSec := append([]byte{1}, str("wasi_snapshot_preview1")...)
	impSec = append(impSec, str("fd_write")...)
	impSec = append(impSec, 0x00, 0x00)
	funcSec := []byte{1, 1}
	memSec := []byte{1, 0x00, 1}
	expSec := append([]byte{2}, str("memory")...)
	expSec = append(expSec, 0x02, 0x00)
	expSec = append(expSec, str("_start")...)
	expSec = append(expSec, 0x00, 0x01)
	bodyOps := []byte{0, 0x41, 1, 0x41, 0, 0x41, 1, 0x41, 8, 0x10, 0, 0x1a, 0x0b}
	codeSec := append([]byte{1}, uleb(uint32(len(bodyOps)))...)
	codeSec = append(codeSec, bodyOps...)
	dataSec := append([]byte{1, 0x00, 0x41, 0, 0x0b}, uleb(uint32(len(data)))...)
	dataSec = append(dataSec, data...)

	mod := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	mod = append(mod, sec(1, typeSec)...)
	mod = append(mod, sec(2, impSec)...)
	mod = append(mod, sec(3, funcSec)...)
	mod = append(mod, sec(5, memSec)...)
	mod = append(mod, sec(7, expSec)...)
	mod = append(mod, sec(10, codeSec)...)
	mod = append(mod, sec(11, dataSec)...)
	return mod
}

func TestP1SkillRunWorkflowObjectiveAndOfflineEvidenceVerifyCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	homeDir, paths := initTestNode(t)
	info := BuildInfo{Version: "v1.4.0"}

	// Install two real signed WASM skills (stage-a -> stage-b) into node skills dir.
	authPub, authPriv, _ := ed25519.GenerateKey(rand.Reader)
	authPubHex := hex.EncodeToString(authPub)
	writeSigned := func(name, outJSON, inSchema string, effect kernel.PolicyEffect) {
		wasm := minimalP1CLISkillWASM(outJSON)
		m := kernel.SkillManifest{
			Name: name, Version: "1.0.0", Description: "CLI P1 " + name,
			TenantID: "default", VerticalID: "vraxter-sentinel", TrustTier: kernel.TrustTierCorporate,
			InputSchema: json.RawMessage(inSchema), OutputSchema: json.RawMessage(`{"type":"object"}`),
			Limits: kernel.ResourceLimits{
				MaxFuel: 10_000_000, MaxMemoryPages: 32, Timeout: 5 * time.Second,
				MaxDiskBytes: 65536, MaxFiles: 4, MaxFileBytes: 16384, MaxStdoutBytes: 8192, MaxStderrBytes: 4096,
			},
			Network: kernel.NetworkPolicy{Mode: kernel.NetworkModeNone},
		}
		if err := runtime.SignSkillManifest(authPriv, &m, wasm); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(m)
		_ = os.WriteFile(filepath.Join(paths.SkillsDir, name+".manifest.json"), raw, 0o644)
		_ = os.WriteFile(filepath.Join(paths.SkillsDir, name+".wasm"), wasm, 0o644)
		if err := authorizeSkillInSignedConfig(paths, name, authPubHex, effect); err != nil {
			t.Fatal(err)
		}
	}
	writeSigned("stage-a", `{"asset":"web-01","score":98}`, `{"type":"object"}`, kernel.EffectAllow)
	writeSigned("stage-b", `{"verified":true}`, `{"type":"object","required":["asset_name"],"properties":{"asset_name":{"type":"string"}}}`, kernel.EffectAllow)
	writeSigned("stage-hitl", `{"applied":true}`, `{"type":"object"}`, kernel.EffectRequireApproval)

	var d daemonConfig
	applyDaemonPathDefaults(&d, paths)
	node, err := startNodeDaemon(ctx, d)
	if err != nil {
		t.Fatalf("startNodeDaemon: %v", err)
	}
	defer func() { _ = node.Stop() }()

	runCLI := func(args ...string) (string, error) {
		var so, se bytes.Buffer
		err := Execute(ctx, info, append([]string{"--home", homeDir}, args...), strings.NewReader(""), &so, &se)
		return so.String(), err
	}

	// 1. `vraxter objective capabilities`
	capsOut, err := runCLI("objective", "capabilities")
	if err != nil || !strings.Contains(capsOut, "stage-a") || !strings.Contains(capsOut, "stage-b") {
		t.Fatalf("objective capabilities failed: %v\n%s", err, capsOut)
	}

	// 2. `vraxter skill run` (unified direct execution without LLM + evidence export)
	ev1Path := filepath.Join(filepath.Dir(homeDir), "ev1.json")
	runOut, err := runCLI("skill", "run", "--input", `{"probe":true}`, "--evidence-out", ev1Path, "stage-a")
	if err != nil || !strings.Contains(runOut, `"status": "completed"`) {
		t.Fatalf("skill run failed: %v\n%s", err, runOut)
	}
	verOut, err := runCLI("evidence", "verify", "--file", ev1Path)
	if err != nil || !strings.Contains(verOut, `"valid": true`) || !strings.Contains(verOut, `"local_host_key"`) {
		t.Fatalf("offline evidence verify failed: %v\n%s", err, verOut)
	}

	// Tampered evidence file MUST fail offline verification
	tamperedRaw, _ := os.ReadFile(ev1Path)
	tamperedPath := filepath.Join(filepath.Dir(homeDir), "ev1_tampered.json")
	_ = os.WriteFile(tamperedPath, bytes.Replace(tamperedRaw, []byte("stage-a"), []byte("stage-X"), 1), 0o600)
	if _, err := runCLI("evidence", "verify", "--file", tamperedPath); err == nil {
		t.Fatal("expected tampered evidence bundle to fail offline verification")
	}

	// 3. `vraxter workflow run --file` (2-stage deterministic DAG with typed FieldMapping + AcceptanceCriteria)
	wfFile := filepath.Join(filepath.Dir(homeDir), "wf.json")
	wfSpec := `{
		"title": "CLI 2-Stage Audit",
		"goal": "Run stage-a then stage-b with typed mapping",
		"acceptance_criteria": [{"id":"c1","node_id":"b","expression":"output.verified == true","required":true}],
		"initial_dag": {
			"nodes": [
				{"node_id":"a","target":"stage-a"},
				{"node_id":"b","target":"stage-b","depends_on":["a"],"mappings":[{"source_node":"a","source_path":"asset","target_field":"asset_name","required":true}]}
			]
		}
	}`
	_ = os.WriteFile(wfFile, []byte(wfSpec), 0o600)
	ev2Path := filepath.Join(filepath.Dir(homeDir), "ev2.json")
	wfOut, err := runCLI("workflow", "run", "--file", wfFile, "--evidence-out", ev2Path)
	if err != nil || !strings.Contains(wfOut, `"status": "completed"`) {
		t.Fatalf("workflow run failed: %v\n%s", err, wfOut)
	}
	var wfRes kernel.ObjectiveRunResult
	_ = json.Unmarshal([]byte(wfOut), &wfRes)

	// 4. `vraxter objective list`, `get`, `evidence export`, and `abort` on paused HITL workflow
	if listOut, err := runCLI("objective", "list"); err != nil || !strings.Contains(listOut, wfRes.Objective.ObjectiveID) {
		t.Fatalf("objective list failed: %v\n%s", err, listOut)
	}
	if getOut, err := runCLI("objective", "get", wfRes.Objective.ObjectiveID); err != nil || !strings.Contains(getOut, "CLI 2-Stage Audit") {
		t.Fatalf("objective get failed: %v\n%s", err, getOut)
	}
	expPath := filepath.Join(filepath.Dir(homeDir), "exported.json")
	if _, err := runCLI("evidence", "export", "--out", expPath, wfRes.Objective.ObjectiveID); err != nil {
		t.Fatalf("evidence export failed: %v", err)
	}
	if _, err := runCLI("evidence", "verify", "--file", expPath); err != nil {
		t.Fatalf("verify exported evidence failed: %v", err)
	}

	// HITL workflow -> paused_hitl -> objective abort -> forensic evidence bundle on abort!
	hitlOut, err := runCLI("skill", "run", "stage-hitl")
	if err != nil || !strings.Contains(hitlOut, `"status": "paused_hitl"`) {
		t.Fatalf("expected paused_hitl on HITL skill, got err=%v\n%s", err, hitlOut)
	}
	var hitlRes kernel.ObjectiveRunResult
	_ = json.Unmarshal([]byte(hitlOut), &hitlRes)
	// Resume while still pending keeps paused_hitl
	if resOut, err := runCLI("objective", "resume", hitlRes.Objective.ObjectiveID); err != nil || !strings.Contains(resOut, `"status": "paused_hitl"`) {
		t.Fatalf("resume before approval failed: %v\n%s", err, resOut)
	}
	evAbortPath := filepath.Join(filepath.Dir(homeDir), "ev_abort.json")
	if abOut, err := runCLI("objective", "abort", "--reason", "operator cancelled", "--evidence-out", evAbortPath, hitlRes.Objective.ObjectiveID); err != nil || !strings.Contains(abOut, `"status": "aborted"`) {
		t.Fatalf("objective abort failed: %v\n%s", err, abOut)
	}
	if _, err := runCLI("evidence", "verify", "--file", evAbortPath); err != nil {
		t.Fatalf("aborted objective evidence must verify offline: %v", err)
	}

	// Usage error paths
	for _, bad := range [][]string{{"skill", "run"}, {"workflow"}, {"workflow", "run"}, {"objective"}, {"objective", "get"}, {"objective", "resume"}, {"objective", "abort"}, {"objective", "bogus"}, {"evidence"}, {"evidence", "export"}, {"evidence", "verify"}, {"evidence", "bogus"}} {
		if _, err := runCLI(bad...); err == nil {
			t.Fatalf("expected usage error for %v", bad)
		}
	}
}
