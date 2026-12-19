package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	hubclient "github.com/vraxter/hub/client"
)

func runSkill(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter skill <search | install | list | inspect | load | run>")
	}
	switch args[0] {
	case "search":
		return runSkillSearch(ctx, args[1:], stdout, stderr)
	case "install":
		return runSkillInstall(ctx, g, paths, args[1:], stdout, stderr)
	case "list":
		return runSkillList(ctx, g, paths, stdout)
	case "inspect":
		return runSkillInspect(ctx, g, paths, args[1:], stdout)
	case "load":
		return runSkillLoad(ctx, g, paths, args[1:], stdout, stderr)
	case "run":
		return runSkillRun(ctx, g, paths, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown skill subcommand %q (expected: search, install, list, inspect, load, run)", args[0])
	}
}

func buildHubClient(registryURL, hubPubSpec, authorPubSpec string, lastSeenSeq uint64) (*hubclient.Client, error) {
	if strings.TrimSpace(registryURL) == "" {
		if env := strings.TrimSpace(os.Getenv("VRAXTER_HUB_URL")); env != "" {
			registryURL = env
		} else {
			registryURL = DefaultHubRegistryURL
		}
	}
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
	return hubclient.New(hubclient.Config{
		RegistryURL:      registryURL,
		PinnedHubKeys:    []ed25519.PublicKey{hubKey},
		PinnedAuthorKeys: authorKeys,
		LastSeenSequence: lastSeenSeq,
	})
}

func runSkillSearch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter skill search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var registry, hubPub, authorPub, query, category, tier, tag string
	fs.StringVar(&registry, "registry", "", "Hub registry URL (https://... or file:///...)")
	fs.StringVar(&hubPub, "hub-pubkey", OfficialHubRootPubKeyHex, "pinned Hub Ed25519 public key (hex or file)")
	fs.StringVar(&authorPub, "author-pubkey", OfficialAuthorPubKeyHex, "pinned Author Ed25519 public key (hex, file, or 'any')")
	fs.StringVar(&query, "query", "", "search query string")
	fs.StringVar(&category, "category", "", "filter by category")
	fs.StringVar(&tier, "trust-tier", "", "filter by trust tier (corporate|ephemeral)")
	fs.StringVar(&tag, "tag", "", "filter by tag")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if query == "" && fs.NArg() > 0 {
		query = strings.Join(fs.Args(), " ")
	}
	cli, err := buildHubClient(registry, hubPub, authorPub, 0)
	if err != nil {
		return err
	}
	entries, err := cli.Search(ctx, hubclient.SearchFilter{
		Query: query, Category: category, TrustTier: tier, Tag: tag,
	})
	if err != nil {
		return err
	}
	return printAnyJSON(stdout, map[string]any{
		"count":  len(entries),
		"skills": entries,
	})
}

func runSkillInstall(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter skill install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		registry        string
		hubPub          string
		authorPub       string
		skillsDir       string
		allowPolicy     bool
		requireApproval bool
		hotLoad         bool
	)
	fs.StringVar(&registry, "registry", "", "Hub registry URL (https://... or file:///...)")
	fs.StringVar(&hubPub, "hub-pubkey", OfficialHubRootPubKeyHex, "pinned Hub Ed25519 public key (hex or file)")
	fs.StringVar(&authorPub, "author-pubkey", OfficialAuthorPubKeyHex, "pinned Author Ed25519 public key (hex, file, or 'any')")
	fs.StringVar(&skillsDir, "skills-dir", paths.SkillsDir, "target skills directory")
	fs.BoolVar(&allowPolicy, "allow", false, "add explicit allow PolicyRule for this skill and re-sign config.yaml")
	fs.BoolVar(&requireApproval, "require-approval", false, "add explicit require_approval HITL PolicyRule and re-sign config.yaml")
	fs.BoolVar(&hotLoad, "hot-load", true, "hot-load the verified skill into a running local daemon if reachable")
	pos, err := parseFlagsInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New("usage: vraxter skill install [flags] <name>[@version]")
	}
	name, version := parseSkillSpec(pos[0])

	lastSeq := loadHubLastSeenSequence(paths.HubStatePath)
	cli, err := buildHubClient(registry, hubPub, authorPub, lastSeq)
	if err != nil {
		return err
	}
	installedVer := readInstalledSkillVersion(skillsDir, name)
	res, err := cli.InstallFromHub(ctx, name, version, installedVer, skillsDir)
	if err != nil {
		return err
	}
	if newSeq := cli.LastSeenSequence(); newSeq > lastSeq {
		_ = saveHubLastSeenSequence(paths.HubStatePath, newSeq)
	}

	policyUpdated := false
	if (allowPolicy || requireApproval) && paths.Initialized() {
		effect := kernel.EffectAllow
		if requireApproval {
			effect = kernel.EffectRequireApproval
		}
		if err := authorizeSkillInSignedConfig(paths, res.Name, res.AuthorPubKey, effect); err != nil {
			return fmt.Errorf("skill installed at %s, but policy update failed: %w", res.ManifestPath, err)
		}
		policyUpdated = true
	}

	hotLoaded := false
	if hotLoad {
		uds, addr := g.resolveDialTarget(paths)
		if (uds != "" && isSocketAlive(uds)) || addr != "" {
			if _, loadErr := loadBundleRPC(ctx, g, paths, res.ManifestPath, res.WasmPath); loadErr == nil {
				hotLoaded = true
			} else {
				fmt.Fprintf(stderr, "note: skill installed on disk; live hot-load skipped (%v)\n", loadErr)
			}
		}
	}

	return printAnyJSON(stdout, map[string]any{
		"status":         "installed",
		"name":           res.Name,
		"version":        res.Version,
		"manifest_path":  res.ManifestPath,
		"wasm_path":      res.WasmPath,
		"wasm_sha256":    res.WasmSHA256,
		"bundle_sha256":  res.BundleSHA256,
		"author_pubkey":  res.AuthorPubKey,
		"policy_updated": policyUpdated,
		"hot_loaded":     hotLoaded,
	})
}

func runSkillList(ctx context.Context, g GlobalOptions, paths NodePaths, stdout io.Writer) error {
	uds, addr := g.resolveDialTarget(paths)
	if (uds != "" && isSocketAlive(uds)) || addr != "" {
		conn, err := dialDaemon(g, paths)
		if err == nil {
			defer conn.Close()
			rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
			defer cancel()
			resp, rpcErr := vraxterv1.NewSkillServiceClient(conn).ListSkills(rCtx, &vraxterv1.ListSkillsRequest{
				TenantId: g.Tenant, VerticalId: g.Vertical,
			})
			if rpcErr == nil {
				return printProtoJSON(stdout, resp, nil)
			}
		}
	}
	// Offline fallback: enumerate local signed manifests in <home>/skills.
	bundles, err := loadSignedSkillsDir(paths.SkillsDir)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(bundles))
	for _, b := range bundles {
		items = append(items, map[string]any{
			"name":        b.Manifest.Name,
			"version":     b.Manifest.Version,
			"trust_tier":  b.Manifest.TrustTier,
			"wasm_sha256": b.Manifest.WasmSHA256,
			"description": b.Manifest.Description,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["name"].(string) < items[j]["name"].(string) })
	return printAnyJSON(stdout, map[string]any{"source": "local_disk", "skills_dir": paths.SkillsDir, "skills": items})
}

func runSkillInspect(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout io.Writer) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New("usage: vraxter skill inspect <name>")
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	resp, err := vraxterv1.NewSkillServiceClient(conn).InspectSkill(rCtx, &vraxterv1.InspectSkillRequest{
		TenantId: g.Tenant, VerticalId: g.Vertical, Name: args[0],
	})
	return printProtoJSON(stdout, resp, err)
}

func runSkillLoad(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter skill load", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var manifestPath, wasmPath string
	fs.StringVar(&manifestPath, "manifest", "", "path to signed manifest JSON")
	fs.StringVar(&wasmPath, "wasm", "", "path to compiled .wasm binary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if manifestPath == "" || wasmPath == "" {
		return errors.New("usage: vraxter skill load --manifest FILE --wasm FILE")
	}
	resp, err := loadBundleRPC(ctx, g, paths, manifestPath, wasmPath)
	return printProtoJSON(stdout, resp, err)
}

func loadBundleRPC(ctx context.Context, g GlobalOptions, paths NodePaths, manifestPath, wasmPath string) (*vraxterv1.LoadBundleResponse, error) {
	mBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	wBytes, err := os.ReadFile(wasmPath)
	if err != nil {
		return nil, err
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	return vraxterv1.NewSkillServiceClient(conn).LoadBundle(rCtx, &vraxterv1.LoadBundleRequest{
		TenantId: g.Tenant, VerticalId: g.Vertical, ManifestJson: mBytes, WasmBytes: wBytes,
	})
}

func parseSkillSpec(spec string) (name, version string) {
	if n, v, ok := strings.Cut(strings.TrimSpace(spec), "@"); ok {
		return strings.TrimSpace(n), strings.TrimSpace(v)
	}
	return strings.TrimSpace(spec), "latest"
}

func readInstalledSkillVersion(skillsDir, name string) string {
	raw, err := os.ReadFile(filepath.Join(skillsDir, name+".manifest.json"))
	if err != nil {
		return ""
	}
	var mf struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &mf) != nil {
		return ""
	}
	return strings.TrimSpace(mf.Version)
}

func authorizeSkillInSignedConfig(paths NodePaths, skillName, authorPubHex string, effect kernel.PolicyEffect) error {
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
	if authorPubHex != "" && !slices.Contains(cfg.Security.TrustedSkillPubKeys, authorPubHex) {
		cfg.Security.TrustedSkillPubKeys = append(cfg.Security.TrustedSkillPubKeys, authorPubHex)
	}
	ruleID := "pol-skill-" + skillName
	rule := config.PolicyRuleConfig{
		ID:           ruleID,
		Description:  fmt.Sprintf("Authorized via vraxter skill install (%s)", effect),
		Effect:       effect,
		AllowedRoles: []kernel.Role{kernel.RoleOperator, kernel.RoleSecurityAdmin},
		ActionKinds:  []kernel.ActionKind{kernel.ActionKindWASMSkill},
		Targets:      []string{skillName},
	}
	if effect == kernel.EffectRequireApproval {
		rule.RequireApprovalTTL = 15 * time.Minute
	}
	replaced := false
	for i := range cfg.Security.Policy.Rules {
		if cfg.Security.Policy.Rules[i].ID == ruleID {
			cfg.Security.Policy.Rules[i] = rule
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.Security.Policy.Rules = append(cfg.Security.Policy.Rules, rule)
	}

	priv, err := loadEd25519PrivateKey(paths.ConfigKeyPath)
	if err != nil {
		return err
	}
	defer zeroBytes(priv)
	return signAndVerifyConfigYAML(paths.ConfigPath, paths.ConfigSigPath, cfg, priv)
}
