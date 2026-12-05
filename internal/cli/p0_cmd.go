package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type hubStateFile struct {
	LastSeenSequence uint64 `json:"last_seen_sequence"`
}

func loadHubLastSeenSequence(path string) uint64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var st hubStateFile
	if json.Unmarshal(raw, &st) != nil {
		return 0
	}
	return st.LastSeenSequence
}

func saveHubLastSeenSequence(path string, seq uint64) error {
	raw, err := json.MarshalIndent(hubStateFile{LastSeenSequence: seq}, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(path, append(raw, '\n'), 0o600)
}

func runConfigLocal(paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter config <get | validate | sign>")
	}
	switch args[0] {
	case "validate":
		return runConfigValidate(paths, args[1:], stdout, stderr)
	case "sign":
		return runConfigSign(paths, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown config subcommand %q (expected: get, validate, sign)", args[0])
	}
}

func runConfigValidate(paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter config validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, pubSpec, profileFloor string
	fs.StringVar(&cfgPath, "config", paths.ConfigPath, "config.yaml path to validate")
	fs.StringVar(&pubSpec, "pubkey", "", "Ed25519 config public key (defaults to <home>/config_admin.pub if present)")
	fs.StringVar(&profileFloor, "profile", strings.TrimSpace(os.Getenv("VRAXTER_PROFILE")), "optional minimum operational profile floor (dev|single_operator|production)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(pubSpec) == "" {
		if _, err := os.Stat(paths.ConfigPubPath); err == nil {
			pubSpec = paths.ConfigPubPath
		}
	}
	loadOpts := config.LoadOptions{}
	if strings.TrimSpace(pubSpec) != "" {
		pub, err := loadEd25519PublicKey(pubSpec)
		if err != nil {
			return err
		}
		if _, sigErr := os.Stat(cfgPath + ".sig"); sigErr == nil {
			loadOpts.RequireSignedConfig = true
			loadOpts.TrustedConfigPubKeys = []ed25519.PublicKey{pub}
		}
	}
	cfg, err := config.LoadAndVerifyYAML(cfgPath, loadOpts)
	if err != nil {
		return err
	}
	if strings.TrimSpace(profileFloor) != "" {
		if err := config.ValidateProfileFloor(config.OperationalProfile(strings.TrimSpace(profileFloor)), cfg); err != nil {
			return err
		}
	}
	cfgHash, err := config.ComputeConfigHash(cfg)
	if err != nil {
		return err
	}
	polHash, err := config.ComputePolicyHash(cfg)
	if err != nil {
		return err
	}
	execHash, err := config.ComputeExecutionContextHash(cfg, nil)
	if err != nil {
		return err
	}
	return printAnyJSON(stdout, map[string]any{
		"valid":                  true,
		"config_path":            cfgPath,
		"signature_verified":     loadOpts.RequireSignedConfig,
		"operational_profile":    cfg.Governance.Profile.Effective(),
		"four_eyes_effective":    cfg.Governance.EffectiveFourEyes(nil),
		"config_hash":            cfgHash,
		"policy_hash":            polHash,
		"execution_context_hash": execHash,
	})
}

func runConfigSign(paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter config sign", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, keyPath, sigPath string
	fs.StringVar(&cfgPath, "config", paths.ConfigPath, "config.yaml path to sign")
	fs.StringVar(&keyPath, "key", paths.ConfigKeyPath, "Ed25519 config_admin.key private key path")
	fs.StringVar(&sigPath, "sig", "", "output signature path (defaults to <config>.sig)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(sigPath) == "" {
		sigPath = cfgPath + ".sig"
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	cfg, err := config.DecodeYAMLStrict(raw)
	if err != nil {
		return err
	}
	cfg.Normalize()
	if err := config.Validate(cfg); err != nil {
		return err
	}
	priv, err := loadEd25519PrivateKey(keyPath)
	if err != nil {
		return err
	}
	if len(priv) == 0 {
		return errors.New("config signing private key is required")
	}
	defer zeroBytes(priv)
	pub := priv.Public().(ed25519.PublicKey)

	sigHex := hex.EncodeToString(ed25519.Sign(priv, raw))
	if err := atomicWriteFile(sigPath, []byte(sigHex+"\n"), 0o600); err != nil {
		return fmt.Errorf("write signature: %w", err)
	}
	if sigPath == cfgPath+".sig" {
		if _, err := config.LoadAndVerifyYAML(cfgPath, config.LoadOptions{
			RequireSignedConfig:  true,
			TrustedConfigPubKeys: []ed25519.PublicKey{pub},
		}); err != nil {
			return fmt.Errorf("post-sign verification failed: %w", err)
		}
	}
	cfgHash, _ := config.ComputeConfigHash(cfg)
	return printAnyJSON(stdout, map[string]any{
		"signed":      true,
		"config_path": cfgPath,
		"sig_path":    sigPath,
		"signer_pub":  hex.EncodeToString(pub),
		"config_hash": cfgHash,
	})
}

func runBackupCommand(ctx context.Context, info BuildInfo, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter backup <create | restore>")
	}
	switch args[0] {
	case "create":
		return runBackupCreate(ctx, info, paths, args[1:], stdout, stderr)
	case "restore":
		return runBackupRestore(ctx, paths, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown backup subcommand %q (expected: create, restore)", args[0])
	}
}

func runBackupCreate(ctx context.Context, info BuildInfo, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter backup create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var outDir, cfgPath, masterKeyPath, auditKeyPath, configPubPath, signKeyPath, storageDir string
	fs.StringVar(&outDir, "out", "", "destination backup snapshot directory (required)")
	fs.StringVar(&cfgPath, "config", paths.ConfigPath, "config.yaml path")
	fs.StringVar(&storageDir, "storage-dir", "", "optional storage directory override")
	fs.StringVar(&masterKeyPath, "master-key-file", paths.MasterKeyPath, "32-byte master key file")
	fs.StringVar(&auditKeyPath, "audit-key-file", paths.AuditKeyPath, "Ed25519 audit signing key file")
	fs.StringVar(&configPubPath, "config-pubkey", paths.ConfigPubPath, "Ed25519 config public key file")
	fs.StringVar(&signKeyPath, "signing-key", "", "Ed25519 key to sign backup_manifest.json (defaults to audit.key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(outDir) == "" {
		return errors.New("usage: vraxter backup create --out DIR")
	}
	if strings.TrimSpace(signKeyPath) == "" {
		signKeyPath = auditKeyPath
	}
	signKey, err := loadEd25519PrivateKey(signKeyPath)
	if err != nil {
		return err
	}
	if len(signKey) == 0 {
		return errors.New("Ed25519 signing key is required for signed backup manifest")
	}
	defer zeroBytes(signKey)

	k, err := buildLocalKernel(ctx, info, paths, cfgPath, storageDir, masterKeyPath, auditKeyPath, configPubPath)
	if err != nil {
		return err
	}
	defer func() { _ = k.Stop(context.Background()) }()

	cfg := k.Config()
	principal := kernel.Principal{
		ID:         "local-admin",
		TenantID:   cfg.TenantID,
		VerticalID: cfg.VerticalID,
		Role:       kernel.RoleSecurityAdmin,
	}
	man, err := k.CreateConsistentBackup(ctx, principal, outDir, signKey)
	if err != nil {
		return err
	}
	return printAnyJSON(stdout, man)
}

func runBackupRestore(ctx context.Context, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter backup restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var fromDir, targetDir, masterKeyPath, auditKeyPath, manifestPubSpec string
	fs.StringVar(&fromDir, "from", "", "source backup snapshot directory (required)")
	fs.StringVar(&targetDir, "target-dir", "", "target storage directory (defaults to <home>/data)")
	fs.StringVar(&masterKeyPath, "master-key-file", paths.MasterKeyPath, "32-byte master key file")
	fs.StringVar(&auditKeyPath, "audit-key-file", paths.AuditKeyPath, "Ed25519 audit signing key file")
	fs.StringVar(&manifestPubSpec, "manifest-pubkey", "", "Ed25519 public key for backup_manifest.json (defaults to audit.key public key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(fromDir) == "" {
		return errors.New("usage: vraxter backup restore --from DIR")
	}
	if strings.TrimSpace(targetDir) == "" {
		targetDir = filepath.Join(paths.HomeDir, "data")
		if raw, err := os.ReadFile(paths.ConfigPath); err == nil {
			if cfg, cfgErr := config.DecodeYAMLStrict(raw); cfgErr == nil {
				cfg.Normalize()
				if cfg.Security.Crypto.SQLitePath != "" {
					targetDir = filepath.Dir(cfg.Security.Crypto.SQLitePath)
				}
			}
		}
	}
	masterKey, err := loadMasterKey(masterKeyPath)
	if err != nil {
		return err
	}
	defer zeroBytes(masterKey)
	auditKey, err := loadEd25519PrivateKey(auditKeyPath)
	if err != nil {
		return err
	}
	if len(auditKey) == 0 {
		return errors.New("Ed25519 audit signing key is required for restore")
	}
	defer zeroBytes(auditKey)

	var manifestPub ed25519.PublicKey
	if strings.TrimSpace(manifestPubSpec) != "" {
		manifestPub, err = loadEd25519PublicKey(manifestPubSpec)
		if err != nil {
			return err
		}
	} else {
		manifestPub = auditKey.Public().(ed25519.PublicKey)
	}
	rep, err := runtime.RestoreConsistentBackup(ctx, fromDir, targetDir, masterKey, auditKey, manifestPub)
	if err != nil {
		return err
	}
	return printAnyJSON(stdout, rep)
}

func runAuditLocalOrphans(ctx context.Context, info BuildInfo, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter audit <orphans | reconcile>")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("vraxter audit "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, storageDir, masterKeyPath, auditKeyPath, configPubPath, opID, action, note, operator string
	fs.StringVar(&cfgPath, "config", paths.ConfigPath, "config.yaml path")
	fs.StringVar(&storageDir, "storage-dir", "", "optional storage directory override")
	fs.StringVar(&masterKeyPath, "master-key-file", paths.MasterKeyPath, "32-byte master key file")
	fs.StringVar(&auditKeyPath, "audit-key-file", paths.AuditKeyPath, "Ed25519 audit key file")
	fs.StringVar(&configPubPath, "config-pubkey", paths.ConfigPubPath, "Ed25519 config public key file")
	if sub == "reconcile" {
		fs.StringVar(&opID, "id", "", "orphan operation ID to reconcile")
		fs.StringVar(&action, "action", "", "reconciliation action (mark_reconciled|abort|retry_explicit)")
		fs.StringVar(&note, "note", "", "mandatory operator audit note")
		fs.StringVar(&operator, "operator", "local-admin", "reconciling operator principal ID")
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	k, err := buildLocalKernel(ctx, info, paths, cfgPath, storageDir, masterKeyPath, auditKeyPath, configPubPath)
	if err != nil {
		return err
	}
	defer func() { _ = k.Stop(context.Background()) }()

	cfg := k.Config()
	tenantID := g.Tenant
	if strings.TrimSpace(tenantID) == "" {
		tenantID = cfg.TenantID
	}
	verticalID := g.Vertical
	if strings.TrimSpace(verticalID) == "" {
		verticalID = cfg.VerticalID
	}
	if strings.TrimSpace(operator) == "" {
		operator = "local-admin"
	}
	principal := kernel.Principal{
		ID:         operator,
		TenantID:   tenantID,
		VerticalID: verticalID,
		Role:       kernel.RoleSecurityAdmin,
	}

	switch sub {
	case "orphans":
		ops, err := k.ListOrphanOperations(ctx, principal)
		if err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{"count": len(ops), "orphans": ops})
	case "reconcile":
		if strings.TrimSpace(opID) == "" && fs.NArg() > 0 {
			opID = fs.Arg(0)
		}
		if strings.TrimSpace(opID) == "" || strings.TrimSpace(action) == "" {
			return errors.New("usage: vraxter audit reconcile --id OP_ID --action mark_reconciled|abort|retry_explicit [--note TEXT]")
		}
		rec, err := k.ReconcileOperation(ctx, principal, strings.TrimSpace(opID), kernel.ReconciliationAction(strings.TrimSpace(action)), note)
		if err != nil {
			return err
		}
		return printAnyJSON(stdout, rec)
	default:
		return fmt.Errorf("unknown audit subcommand %q", sub)
	}
}

func buildLocalKernel(ctx context.Context, info BuildInfo, paths NodePaths, cfgPath, storageDir, masterKeyPath, auditKeyPath, configPubPath string) (*runtime.Kernel, error) {
	masterKey, err := loadMasterKey(masterKeyPath)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(masterKey)
	opts := []runtime.Option{
		runtime.WithConfigFile(cfgPath),
		runtime.WithMasterKey(masterKey),
		runtime.WithSQLiteQuickCheck(true),
	}
	if strings.TrimSpace(storageDir) != "" {
		opts = append(opts, runtime.WithStorageDir(storageDir))
	}
	if strings.TrimSpace(info.Version) != "" {
		opts = append(opts, runtime.WithKernelVersion("vraxter/"+info.Version))
	}
	if _, err := os.Stat(auditKeyPath); err == nil {
		if ak, err := loadEd25519PrivateKey(auditKeyPath); err == nil && len(ak) > 0 {
			defer zeroBytes(ak)
			opts = append(opts, runtime.WithAuditSigningKey(ak))
		}
	}
	if _, err := os.Stat(configPubPath); err == nil {
		if pub, err := loadEd25519PublicKey(configPubPath); err == nil && len(pub) > 0 {
			opts = append(opts, runtime.WithRequireSignedConfig(pub))
		}
	}
	k, err := runtime.NewBuilder(opts...).Build(ctx)
	if err != nil {
		return nil, err
	}
	if err := k.Start(ctx); err != nil {
		_ = k.Stop(context.Background())
		return nil, err
	}
	return k, nil
}
