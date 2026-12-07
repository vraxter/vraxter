package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestAuditVerifyOffline_ValidAndTampered(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	info := BuildInfo{Version: "v1.14.4", Commit: "test", Date: "2026-12-07"}

	var out, errBuf bytes.Buffer
	if err := Execute(ctx, info, []string{"init", "--yes", "--no-detect-ollama", "--profile", "airgap", "--dir", home}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("init: %v (%s)", err, errBuf.String())
	}

	// Create a backup (which boots embedded kernel cleanly & writes initial audit entry) so state.db + audit.jsonl exist without needing a daemon!
	out.Reset()
	errBuf.Reset()
	if err := Execute(ctx, info, []string{"--home", home, "backup", "create", "--out", filepath.Join(t.TempDir(), "bkp")}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("backup create: %v (%s)", err, errBuf.String())
	}

	// 1. Offline audit verify with auto-derived pubkey from <home>/audit.key MUST pass with daemon stopped!
	out.Reset()
	errBuf.Reset()
	if err := Execute(ctx, info, []string{"--home", home, "audit", "verify", "--offline"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("audit verify --offline failed: %v\nout=%s\nerr=%s", err, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), `"valid": true`) || !strings.Contains(out.String(), `"offline_streaming_readonly"`) {
		t.Fatalf("unexpected offline verify output:\n%s", out.String())
	}

	// 2. Offline audit verify with explicit 64-char hex --pubkey MUST also pass!
	paths, _ := ResolveNodePaths(home)
	priv, err := loadEd25519PrivateKey(paths.AuditKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	out.Reset()
	if err := Execute(ctx, info, []string{"--home", home, "audit", "verify", "--offline", "--pubkey", pubHex}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("audit verify --offline --pubkey failed: %v\n%s", err, out.String())
	}

	// 3. Tamper entry seq=1 in SQLite -> offline verify MUST fail closed with non-nil error and broken_at_seq=1!
	db, err := sql.Open("sqlite", filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE audit_entries SET summary = 'TAMPERED' WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	out.Reset()
	errBuf.Reset()
	if err := Execute(ctx, info, []string{"--home", home, "audit", "verify", "--offline"}, strings.NewReader(""), &out, &errBuf); err == nil {
		t.Fatalf("expected error on tampered ledger, got nil\nout=%s", out.String())
	}
	if !strings.Contains(out.String(), `"valid": false`) || !strings.Contains(out.String(), `"broken_at_seq": 1`) {
		t.Fatalf("expected valid=false & broken_at_seq=1, got:\n%s", out.String())
	}
}
