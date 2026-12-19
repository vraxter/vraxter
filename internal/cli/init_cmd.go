package cli

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/vraxter/core/pkg/bootstrap"
	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
)

func runInit(ctx context.Context, paths NodePaths, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		outDir         string
		yes            bool
		force          bool
		profile        string
		tenantID       string
		verticalID     string
		provider       string
		model          string
		baseURL        string
		adminPrincipal string
		transportMode  string
		noDetectOllama bool
	)
	fs.StringVar(&outDir, "dir", paths.HomeDir, "target directory for node keys, SQLite vault, and signed config.yaml")
	fs.BoolVar(&yes, "yes", false, "non-interactive bootstrap using safe defaults (and detected local Ollama if running)")
	fs.BoolVar(&force, "force", false, "overwrite an existing initialized node directory")
	fs.StringVar(&profile, "profile", "", "security profile override (airgap|cloud|deterministic)")
	fs.StringVar(&tenantID, "tenant", "", "tenant ID override (default: default)")
	fs.StringVar(&verticalID, "vertical", "", "vertical ID override (default: vraxter-sentinel)")
	fs.StringVar(&provider, "provider", "", "LLM provider override (ollama|vllm|openai|anthropic|gemini)")
	fs.StringVar(&model, "model", "", "LLM model override (e.g. qwen2.5:3b)")
	fs.StringVar(&baseURL, "base-url", "", "LLM base URL override (e.g. http://127.0.0.1:11434)")
	fs.StringVar(&adminPrincipal, "admin", "", "local admin RBAC principal ID (default: local-admin)")
	fs.StringVar(&transportMode, "transport", "", "gRPC transport mode (uds|mtls)")
	fs.BoolVar(&noDetectOllama, "no-detect-ollama", false, "skip probing 127.0.0.1:11434 for local Ollama models")

	if err := fs.Parse(args); err != nil {
		return err
	}

	targetPaths, err := ResolveNodePaths(outDir)
	if err != nil {
		return err
	}
	if targetPaths.Initialized() && !force {
		return fmt.Errorf("node already initialized at %s (pass --force to re-initialize)", targetPaths.HomeDir)
	}

	// Build smart override map; probe local Ollama unless disabled or explicit provider is set.
	overrides := map[string]string{}
	detectedModel := ""
	if !noDetectOllama && provider == "" && profile != string(bootstrap.ProfileDeterministic) && profile != string(bootstrap.ProfileCloud) {
		if m, _, ok := detectLocalOllama(ctx, DefaultLocalOllamaURL); ok {
			detectedModel = m
			overrides[bootstrap.StepIDProfile] = string(bootstrap.ProfileAirgap)
			overrides[bootstrap.StepIDProvider] = string(config.LLMProviderOllama)
			overrides[bootstrap.StepIDModel] = m
			overrides[bootstrap.StepIDBaseURL] = DefaultLocalOllamaURL
			fmt.Fprintf(stderr, "Detected local Ollama at %s (model: %s)\n", DefaultLocalOllamaURL, m)
		}
	}
	setIfNonEmpty(overrides, bootstrap.StepIDProfile, profile)
	setIfNonEmpty(overrides, bootstrap.StepIDTenantID, tenantID)
	setIfNonEmpty(overrides, bootstrap.StepIDVerticalID, verticalID)
	setIfNonEmpty(overrides, bootstrap.StepIDProvider, provider)
	setIfNonEmpty(overrides, bootstrap.StepIDModel, model)
	setIfNonEmpty(overrides, bootstrap.StepIDBaseURL, baseURL)
	setIfNonEmpty(overrides, bootstrap.StepIDAdminPrincipal, adminPrincipal)
	setIfNonEmpty(overrides, bootstrap.StepIDTransport, transportMode)

	sess := bootstrap.NewSession()
	scanner := bufio.NewScanner(stdin)

	for {
		step, ok := sess.CurrentStep()
		if !ok {
			break
		}
		if val, has := overrides[step.ID]; has && yes {
			if err := sess.Submit(val); err != nil {
				return fmt.Errorf("bootstrap step %s: %w", step.ID, err)
			}
			continue
		}
		if yes {
			val := step.Default
			if step.ID == bootstrap.StepIDAPIKey && strings.TrimSpace(val) == "" {
				val = lookupCloudAPIKeyFromEnv(provider)
			}
			if err := sess.Submit(val); err != nil {
				if step.ID == bootstrap.StepIDAPIKey {
					return fmt.Errorf("non-interactive step %s: %w (hint: set OPENAI_API_KEY / ANTHROPIC_API_KEY / GEMINI_API_KEY or pass --profile deterministic)", step.ID, err)
				}
				return fmt.Errorf("non-interactive step %s: %w", step.ID, err)
			}
			continue
		}
		suggested := step.Default
		if ov, has := overrides[step.ID]; has {
			suggested = ov
		}
		if err := promptInitStep(sess, step, suggested, stdin, scanner, stderr); err != nil {
			return err
		}
	}

	res, err := sess.Commit(targetPaths.HomeDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(targetPaths.SkillsDir, 0o755); err != nil {
		return fmt.Errorf("create skills dir: %w", err)
	}
	if err := applyProductionNodeDefaults(targetPaths); err != nil {
		return err
	}

	effectiveSocket := res.SocketPath
	if cfgSock := configuredUDSSocketPath(targetPaths.ConfigPath); cfgSock != "" {
		effectiveSocket = cfgSock
	}
	out := map[string]any{
		"status":              "initialized",
		"home":                res.OutDir,
		"config_path":         res.ConfigPath,
		"config_sig_path":     res.ConfigSigPath,
		"skills_dir":          targetPaths.SkillsDir,
		"socket_path":         effectiveSocket,
		"mtls_addr":           res.MTLSAddr,
		"config_admin_pubkey": res.ConfigAdminPubHex,
		"audit_pubkey":        res.AuditPubHex,
		"detected_ollama":     detectedModel,
		"next_steps": []string{
			"vraxter          # start embedded kernel & open TUI workstation",
			"vraxter up       # run headless Trust Kernel daemon",
			"vraxter skill search --registry file:///path/to/hub/registry",
		},
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// applyProductionNodeDefaults upgrades freshly bootstrapped config.yaml with:
//   - pinned official Vraxter Hub author Ed25519 pubkey for verified skills
//   - production Wazero sandbox limits (50M fuel, 256 memory pages, 15s timeout)
//   - 60s request timeout for local Ollama/vLLM cold model loads
//
// and re-signs config.yaml with config_admin.key, verifying round-trip integrity.
func applyProductionNodeDefaults(paths NodePaths) error {
	pub, err := loadEd25519PublicKey(paths.ConfigPubPath)
	if err != nil {
		return err
	}
	cfg, err := config.LoadAndVerifyYAML(paths.ConfigPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		return err
	}
	if !slices.Contains(cfg.Security.TrustedSkillPubKeys, OfficialAuthorPubKeyHex) {
		cfg.Security.TrustedSkillPubKeys = append(cfg.Security.TrustedSkillPubKeys, OfficialAuthorPubKeyHex)
	}
	if cfg.Transport.UDS.Enabled && len(cfg.Transport.UDS.SocketPath) > maxSafeUDSSocketBytes {
		cfg.Transport.UDS.SocketPath = defaultSafeSocketPath(paths.HomeDir)
	}
	if cfg.Transport.UDS.Enabled && !cfg.Security.Impersonation.Enabled && len(cfg.Security.RBAC.Bindings) > 0 {
		allowMut := true
		cfg.Security.Impersonation = config.ImpersonationConfig{
			Enabled:           true,
			AllowedDelegators: []string{cfg.Security.RBAC.Bindings[0].PrincipalID},
			AllowedTenants:    []string{cfg.TenantID},
			AllowedVerticals:  []string{cfg.VerticalID},
			MaxRole:           kernel.RoleSecurityAdmin,
			AllowMutations:    &allowMut,
			MaxTTL:            2 * time.Hour,
		}
	}
	if cfg.DefaultSandboxLimits.MaxFuel < 1_000_000_000 {
		cfg.DefaultSandboxLimits.MaxFuel = 1_000_000_000
	}
	if cfg.DefaultSandboxLimits.MaxMemoryPages < 256 {
		cfg.DefaultSandboxLimits.MaxMemoryPages = 256
	}
	if cfg.DefaultSandboxLimits.Timeout < 15*time.Second {
		cfg.DefaultSandboxLimits.Timeout = 15 * time.Second
	}
	if cfg.DefaultSandboxLimits.MaxDiskBytes < 4<<20 {
		cfg.DefaultSandboxLimits.MaxDiskBytes = 4 << 20
	}
	if cfg.DefaultSandboxLimits.MaxFileBytes < 1<<20 {
		cfg.DefaultSandboxLimits.MaxFileBytes = 1 << 20
	}
	if cfg.DefaultSandboxLimits.MaxStdoutBytes < 1<<20 {
		cfg.DefaultSandboxLimits.MaxStdoutBytes = 1 << 20
	}
	if cfg.Cognitive.Enabled && cfg.Cognitive.Provider.IsLocalCapable() && cfg.Cognitive.RequestTimeout < 60*time.Second {
		cfg.Cognitive.RequestTimeout = 60 * time.Second
	}

	priv, err := loadEd25519PrivateKey(paths.ConfigKeyPath)
	if err != nil {
		return err
	}
	defer zeroBytes(priv)
	return signAndVerifyConfigYAML(paths.ConfigPath, paths.ConfigSigPath, cfg, priv)
}

func setIfNonEmpty(dst map[string]string, k, v string) {
	if trimmed := strings.TrimSpace(v); trimmed != "" {
		dst[k] = trimmed
	}
}

func promptInitStep(sess *bootstrap.Session, step *bootstrap.Step, suggested string, stdin io.Reader, scanner *bufio.Scanner, stderr io.Writer) error {
	for {
		fmt.Fprint(stderr, formatInitPrompt(step, suggested))
		ans, err := readInitAnswer(step.Kind, stdin, scanner, stderr)
		if err != nil {
			return err
		}
		if strings.TrimSpace(ans) == "" && suggested != "" {
			ans = suggested
		}
		if err := sess.Submit(ans); err != nil {
			fmt.Fprintf(stderr, "invalid input (%s): %v\n", step.ID, err)
			continue
		}
		return nil
	}
}

func readInitAnswer(kind bootstrap.StepKind, stdin io.Reader, scanner *bufio.Scanner, stderr io.Writer) (string, error) {
	if kind == bootstrap.StepSecret {
		if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			raw, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(stderr)
			if err != nil {
				return "", err
			}
			ans := string(raw)
			zeroBytes(raw)
			return ans, nil
		}
	}
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	return scanner.Text(), nil
}

func formatInitPrompt(step *bootstrap.Step, suggested string) string {
	var b strings.Builder
	b.WriteString(step.PromptKey)
	if len(step.Options) > 0 {
		vals := make([]string, 0, len(step.Options))
		for _, opt := range step.Options {
			vals = append(vals, opt.Value)
		}
		b.WriteString(" (")
		b.WriteString(strings.Join(vals, "/"))
		b.WriteString(")")
	}
	if suggested != "" {
		b.WriteString(" [")
		b.WriteString(suggested)
		b.WriteString("]")
	}
	b.WriteString(": ")
	return b.String()
}
