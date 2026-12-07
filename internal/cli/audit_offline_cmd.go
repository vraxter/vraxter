package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	vruntime "github.com/vraxter/core/pkg/runtime"
)

func isAuditVerifyOffline(args []string) bool {
	if len(args) == 0 || args[0] != "verify" {
		return false
	}
	for _, a := range args[1:] {
		if a == "--offline" || a == "-offline" || a == "--offline=true" || a == "-offline=true" {
			return true
		}
	}
	return false
}

func runAuditVerifyOffline(ctx context.Context, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter audit verify --offline", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var offline bool
	var sqlitePath, jsonlPath, pubSpec string
	var maxBackups int
	fs.BoolVar(&offline, "offline", false, "verify dual-sink SQLite + JSONL audit chain offline in strict read-only mode")
	fs.StringVar(&sqlitePath, "sqlite", "", "path to SQLite state.db (defaults to <home>/state.db)")
	fs.StringVar(&jsonlPath, "jsonl", "", "path to active audit.jsonl (defaults to <home>/audit.jsonl)")
	fs.StringVar(&pubSpec, "pubkey", "", "trusted Ed25519 audit public key (64-char hex or file; defaults to deriving from <home>/audit.key)")
	fs.IntVar(&maxBackups, "max-backups", 5, "number of rotated audit.jsonl.<N> backup files to scan")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(sqlitePath) == "" {
		sqlitePath = filepath.Join(paths.HomeDir, "state.db")
	}
	if strings.TrimSpace(jsonlPath) == "" {
		jsonlPath = filepath.Join(paths.HomeDir, "audit.jsonl")
	}
	var pub ed25519.PublicKey
	if strings.TrimSpace(pubSpec) != "" {
		var err error
		pub, err = resolveEd25519PubKeySpec(pubSpec)
		if err != nil {
			return fmt.Errorf("load audit public key: %w", err)
		}
	} else {
		priv, err := loadEd25519PrivateKey(paths.AuditKeyPath)
		if err != nil || len(priv) != ed25519.PrivateKeySize {
			return fmt.Errorf("derive audit public key from %s (or pass --pubkey): %w", paths.AuditKeyPath, err)
		}
		pub = priv.Public().(ed25519.PublicKey)
		zeroBytes(priv)
	}
	rep, err := vruntime.VerifyAuditOffline(ctx, sqlitePath, jsonlPath, maxBackups, pub)
	if err != nil {
		return err
	}
	_ = printAnyJSON(stdout, map[string]any{
		"mode":                 "offline_streaming_readonly",
		"valid":                rep.Valid,
		"dual_sink_consistent": rep.DualSinkConsistent,
		"entries_checked":      rep.EntriesChecked,
		"first_seq":            rep.FirstSeq,
		"last_seq":             rep.LastSeq,
		"last_hash":            rep.LastHash,
		"broken_at_seq":        rep.BrokenAtSeq,
		"failure_reason":       rep.FailureReason,
		"audit_pubkey_hex":     hex.EncodeToString(pub),
	})
	if !rep.Valid || !rep.DualSinkConsistent {
		return fmt.Errorf("offline audit verification failed at seq %d: %s", rep.BrokenAtSeq, rep.FailureReason)
	}
	return nil
}

func resolveEd25519PubKeySpec(spec string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(spec)
	if len(trimmed) == ed25519.PublicKeySize*2 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	pub, err := loadEd25519PublicKey(trimmed)
	if err != nil {
		return nil, err
	}
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key length")
	}
	return pub, nil
}
