package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

type stringListFlag []string

func (f *stringListFlag) String() string { return strings.Join(*f, ",") }
func (f *stringListFlag) Set(v string) error {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return fmt.Errorf("empty flag value is not allowed")
	}
	*f = append(*f, trimmed)
	return nil
}

type daemonConfig struct {
	configPath        string
	storageDir        string
	masterKeyFile     string
	auditKeyFile      string
	configPubKey      string
	skillsDir         string
	aotCacheDir       string
	profileFloor      string
	kernelVersion     string
	quickCheck        bool
	seedSecrets       stringListFlag
	udsPrincipal      string
	udsRole           string
	udsAllowedTenants string
	obsListen         string
}

type runningNode struct {
	kernel   *runtime.Kernel
	grpcSrv  *runtime.GRPCServer
	obsSrv   *http.Server
	cfg      config.VerticalConfig
	skills   int
	udsPath  string
	mtlsAddr string
	obsAddr  string
}

func (n *runningNode) Stop() error {
	if n.obsSrv != nil {
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = n.obsSrv.Shutdown(shCtx)
		cancel()
	}
	if n.grpcSrv != nil {
		n.grpcSrv.Stop()
	}
	if n.kernel != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return n.kernel.Stop(stopCtx)
	}
	return nil
}

func runDaemon(ctx context.Context, info BuildInfo, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter up", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var d daemonConfig
	fs.StringVar(&d.configPath, "config", "", "vertical config path (defaults to <home>/config.yaml)")
	fs.StringVar(&d.storageDir, "storage-dir", "", "optional storage directory override")
	fs.StringVar(&d.masterKeyFile, "master-key-file", "", "32-byte master key file (defaults to <home>/master.key)")
	fs.StringVar(&d.auditKeyFile, "audit-key-file", "", "Ed25519 audit signing key (defaults to <home>/audit.key if present)")
	fs.StringVar(&d.configPubKey, "config-pubkey", "", "Ed25519 config public key (defaults to <home>/config_admin.pub if present)")
	fs.StringVar(&d.skillsDir, "skills-dir", "", "signed WASM skills directory (defaults to <home>/skills)")
	fs.StringVar(&d.aotCacheDir, "aot-cache-dir", "", "authenticated Wazero AOT cache dir (defaults to <home>/aot-cache; 'none' disables)")
	fs.StringVar(&d.profileFloor, "profile", strings.TrimSpace(os.Getenv("VRAXTER_PROFILE")), "minimum operational governance profile floor (dev|single_operator|production)")
	fs.BoolVar(&d.quickCheck, "quick-check", true, "run SQLite PRAGMA quick_check on startup")
	fs.Var(&d.seedSecrets, "seed-secret", "repeatable tenant/vertical/key=value secret seeded into encrypted SecretStore")
	fs.StringVar(&d.udsPrincipal, "uds-principal", "local-admin", "RBAC principal ID mapped to local UDS owner")
	fs.StringVar(&d.udsRole, "uds-role", string(kernel.RoleSecurityAdmin), "RBAC role mapped to local UDS owner (viewer|operator|identity_admin|policy_admin|crypto_admin|security_admin)")
	fs.StringVar(&d.udsAllowedTenants, "uds-allowed-tenants", "", "optional comma-separated tenant allowlist for UDS peer")
	fs.StringVar(&d.obsListen, "obs-listen", "", "optional HTTP address exposing minimal /healthz, /readyz, and low-cardinality /metrics (e.g. 127.0.0.1:9090)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(info.Version) != "" {
		d.kernelVersion = "vraxter/" + info.Version
	}
	applyDaemonPathDefaults(&d, paths)

	node, err := startNodeDaemon(ctx, d)
	if err != nil {
		return err
	}
	ready := map[string]any{
		"status":               "ready",
		"home":                 paths.HomeDir,
		"tenant_id":            node.cfg.TenantID,
		"vertical_id":          node.cfg.VerticalID,
		"operational_profile":  node.cfg.Governance.Profile.Effective(),
		"airgap_mode":          node.cfg.Security.AirgapMode,
		"max_parallel_actions": node.cfg.OODA.MaxParallelActions,
		"skills_loaded":        node.skills,
		"aot_cache_dir":        d.aotCacheDir,
		"uds_path":             node.udsPath,
		"mtls_addr":            node.mtlsAddr,
		"obs_addr":             node.obsAddr,
	}
	_ = printAnyJSON(stdout, ready)

	<-ctx.Done()
	return node.Stop()
}

func applyDaemonPathDefaults(d *daemonConfig, paths NodePaths) {
	if strings.TrimSpace(d.configPath) == "" {
		d.configPath = paths.ConfigPath
	}
	if strings.TrimSpace(d.masterKeyFile) == "" {
		d.masterKeyFile = paths.MasterKeyPath
	}
	if strings.TrimSpace(d.auditKeyFile) == "" {
		if _, err := os.Stat(paths.AuditKeyPath); err == nil {
			d.auditKeyFile = paths.AuditKeyPath
		}
	}
	if strings.TrimSpace(d.configPubKey) == "" {
		if _, err := os.Stat(paths.ConfigPubPath); err == nil {
			d.configPubKey = paths.ConfigPubPath
		}
	}
	if strings.TrimSpace(d.skillsDir) == "" {
		d.skillsDir = paths.SkillsDir
	}
	if strings.TrimSpace(d.aotCacheDir) == "" {
		d.aotCacheDir = paths.AOTCacheDir
	} else if strings.EqualFold(strings.TrimSpace(d.aotCacheDir), "none") {
		d.aotCacheDir = ""
	}
	if strings.TrimSpace(d.udsPrincipal) == "" {
		d.udsPrincipal = "local-admin"
	}
	if strings.TrimSpace(d.udsRole) == "" {
		d.udsRole = string(kernel.RoleSecurityAdmin)
	}
}

func startNodeDaemon(ctx context.Context, d daemonConfig) (*runningNode, error) {
	if _, err := os.Stat(d.configPath); err != nil {
		return nil, fmt.Errorf("config not found at %s (run 'vraxter init --yes' first): %w", d.configPath, err)
	}
	masterKey, err := loadMasterKey(d.masterKeyFile)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(masterKey)

	opts := []runtime.Option{
		runtime.WithConfigFile(d.configPath),
		runtime.WithMasterKey(masterKey),
		runtime.WithSQLiteQuickCheck(d.quickCheck),
	}
	if strings.TrimSpace(d.storageDir) != "" {
		opts = append(opts, runtime.WithStorageDir(d.storageDir))
	}
	if strings.TrimSpace(d.aotCacheDir) != "" {
		opts = append(opts, runtime.WithAOTCacheDir(d.aotCacheDir))
	}
	if strings.TrimSpace(d.profileFloor) != "" {
		opts = append(opts, runtime.WithServiceProfileFloor(config.OperationalProfile(strings.TrimSpace(d.profileFloor))))
	}
	if strings.TrimSpace(d.kernelVersion) != "" {
		opts = append(opts, runtime.WithKernelVersion(strings.TrimSpace(d.kernelVersion)))
	}

	var auditKey []byte
	if loaded, err := loadEd25519PrivateKey(d.auditKeyFile); err != nil {
		return nil, err
	} else if len(loaded) > 0 {
		auditKey = loaded
		defer zeroBytes(auditKey)
		opts = append(opts, runtime.WithAuditSigningKey(auditKey))
	}

	if cfgPub, err := loadEd25519PublicKey(d.configPubKey); err != nil {
		return nil, err
	} else if len(cfgPub) > 0 {
		opts = append(opts, runtime.WithRequireSignedConfig(cfgPub))
	}

	bundles, err := loadSignedSkillsDir(d.skillsDir)
	if err != nil {
		return nil, err
	}
	for _, b := range bundles {
		opts = append(opts, runtime.WithSkillBundle(b))
	}

	var seededVals [][]byte
	for _, rawSeed := range d.seedSecrets {
		tenant, vertical, key, val, parseErr := parseSeedSecret(rawSeed)
		if parseErr != nil {
			for _, s := range seededVals {
				zeroBytes(s)
			}
			return nil, parseErr
		}
		opts = append(opts, runtime.WithScopedInitialSecret(tenant, vertical, key, val))
		seededVals = append(seededVals, val)
	}

	k, err := runtime.NewBuilder(opts...).Build(ctx)
	zeroBytes(masterKey)
	zeroBytes(auditKey)
	for _, s := range seededVals {
		zeroBytes(s)
	}
	if err != nil {
		return nil, fmt.Errorf("build trust kernel: %w", err)
	}
	if err := k.Start(ctx); err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = k.Stop(stopCtx)
		cancel()
		return nil, fmt.Errorf("start trust kernel: %w", err)
	}

	cfg := k.Config()
	node := &runningNode{kernel: k, cfg: cfg, skills: len(bundles)}
	if cfg.Transport.UDS.Enabled || cfg.Transport.MTLS.Enabled {
		if cfg.Transport.UDS.Enabled && cfg.Transport.UDS.SocketPath != "" && !isSocketAlive(cfg.Transport.UDS.SocketPath) {
			_ = os.Remove(cfg.Transport.UDS.SocketPath)
		}
		mappings, mapErr := buildPeerMappings(cfg, d)
		if mapErr != nil {
			_ = node.Stop()
			return nil, mapErr
		}
		if cfg.Transport.MaxRecvMsgBytes < 32<<20 {
			cfg.Transport.MaxRecvMsgBytes = 32 << 20
		}
		if cfg.Transport.MaxSendMsgBytes < 32<<20 {
			cfg.Transport.MaxSendMsgBytes = 32 << 20
		}
		srv, srvErr := k.NewGRPCServer(cfg.Transport, mappings)
		if srvErr != nil {
			_ = node.Stop()
			return nil, fmt.Errorf("create gRPC server: %w", srvErr)
		}
		if err := srv.Start(); err != nil {
			_ = node.Stop()
			return nil, fmt.Errorf("start gRPC server: %w", err)
		}
		node.grpcSrv = srv
		node.udsPath = srv.UDSPath()
		node.mtlsAddr = srv.MTLSAddr()
	}
	if strings.TrimSpace(d.obsListen) != "" {
		baseObs := k.NewObservabilityHandler()
		obsMux := http.NewServeMux()
		obsMux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			_, _ = w.Write([]byte(k.RenderPrometheusMetrics(r.Context())))
		})
		obsMux.Handle("/", baseObs)
		obsSrv := &http.Server{
			Addr:              strings.TrimSpace(d.obsListen),
			Handler:           obsMux,
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() { _ = obsSrv.ListenAndServe() }()
		node.obsSrv = obsSrv
		node.obsAddr = obsSrv.Addr
	}
	return node, nil
}

func buildPeerMappings(cfg config.VerticalConfig, d daemonConfig) ([]runtime.PeerMapping, error) {
	if !cfg.Transport.UDS.Enabled {
		return nil, nil
	}
	role := kernel.Role(strings.TrimSpace(d.udsRole))
	if !role.Valid() {
		return nil, fmt.Errorf("invalid --uds-role %q", d.udsRole)
	}
	allowed := []string{cfg.TenantID}
	if strings.TrimSpace(d.udsAllowedTenants) != "" {
		allowed = nil
		for _, t := range strings.Split(d.udsAllowedTenants, ",") {
			if tr := strings.TrimSpace(t); tr != "" {
				allowed = append(allowed, kernel.NormalizeTenantID(tr))
			}
		}
	}
	m, err := runtime.CurrentLocalPeerMapping(strings.TrimSpace(d.udsPrincipal), cfg.TenantID, cfg.VerticalID, role, allowed)
	if err != nil {
		return nil, err
	}
	return []runtime.PeerMapping{m}, nil
}

func parseSeedSecret(spec string) (tenant, vertical, key string, val []byte, err error) {
	lhs, rawVal, ok := strings.Cut(spec, "=")
	if !ok || strings.TrimSpace(lhs) == "" || rawVal == "" {
		return "", "", "", nil, fmt.Errorf("invalid --seed-secret %q: expected tenant/vertical/key=<redacted>", strings.TrimSpace(lhs))
	}
	parts := strings.Split(lhs, "/")
	if len(parts) != 3 {
		return "", "", "", nil, fmt.Errorf("invalid --seed-secret %q: expected tenant/vertical/key=<redacted>", strings.TrimSpace(lhs))
	}
	tenant = kernel.NormalizeTenantID(parts[0])
	vertical = strings.TrimSpace(parts[1])
	key = strings.TrimSpace(parts[2])
	if err := kernel.ValidateTenantID(tenant); err != nil {
		return "", "", "", nil, err
	}
	if err := kernel.ValidateVerticalID(vertical); err != nil {
		return "", "", "", nil, err
	}
	if key == "" {
		return "", "", "", nil, fmt.Errorf("empty secret key in --seed-secret")
	}
	return tenant, vertical, key, []byte(rawVal), nil
}
