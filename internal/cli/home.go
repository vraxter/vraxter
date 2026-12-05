package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
)

const (
	// OfficialHubRootPubKeyHex is the pinned Ed25519 public key for Vraxter Hub catalog signatures.
	OfficialHubRootPubKeyHex = "4468ee791ec402d63c4b60fc81d1bb2683657c4c400004033cb08194617cf3cc"
	// OfficialAuthorPubKeyHex is the pinned Ed25519 public key for official Vraxter-signed WASM skills.
	OfficialAuthorPubKeyHex = "1cc37b18621f556761209a7ff7ba1f122774b15bffa1df7afbca7f285ab1186a"
	// OfficialReleasePubKeyHex is the pinned Ed25519 public key for offline Vraxter release verification.
	OfficialReleasePubKeyHex = "12d2347d6d87fd249395d99b9a099367330bcd57b1d0fa58ae2651dc2570e294"
	// DefaultHubRegistryURL is the default HTTPS registry endpoint for Vraxter Hub.
	DefaultHubRegistryURL = "https://hub.vraxter.io/registry"
	// DefaultLocalOllamaURL is the default loopback Ollama endpoint.
	DefaultLocalOllamaURL = "http://127.0.0.1:11434"
)

// NodePaths resolves canonical file locations inside a Vraxter node home (~/.vraxter).
type NodePaths struct {
	HomeDir       string
	ConfigPath    string
	ConfigSigPath string
	MasterKeyPath string
	AuditKeyPath  string
	ConfigKeyPath string
	ConfigPubPath string
	SocketPath    string
	SkillsDir     string
	AOTCacheDir   string
	HubStatePath  string
}

// ResolveNodePaths builds canonical paths under homeDir (defaulting to $VRAXTER_HOME or ~/.vraxter).
func ResolveNodePaths(homeOverride string) (NodePaths, error) {
	home := strings.TrimSpace(homeOverride)
	if home == "" {
		home = strings.TrimSpace(os.Getenv("VRAXTER_HOME"))
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return NodePaths{}, fmt.Errorf("resolve user home directory: %w", err)
		}
		home = filepath.Join(userHome, ".vraxter")
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return NodePaths{}, fmt.Errorf("resolve node home %q: %w", home, err)
	}
	return NodePaths{
		HomeDir:       absHome,
		ConfigPath:    filepath.Join(absHome, "config.yaml"),
		ConfigSigPath: filepath.Join(absHome, "config.yaml.sig"),
		MasterKeyPath: filepath.Join(absHome, "master.key"),
		AuditKeyPath:  filepath.Join(absHome, "audit.key"),
		ConfigKeyPath: filepath.Join(absHome, "config_admin.key"),
		ConfigPubPath: filepath.Join(absHome, "config_admin.pub"),
		SocketPath:    filepath.Join(absHome, "vraxterd.sock"),
		SkillsDir:     filepath.Join(absHome, "skills"),
		AOTCacheDir:   filepath.Join(absHome, "aot-cache"),
		HubStatePath:  filepath.Join(absHome, "hub_state.json"),
	}, nil
}

// Initialized reports whether config.yaml and master.key exist in this node home.
func (p NodePaths) Initialized() bool {
	if _, err := os.Stat(p.ConfigPath); err != nil {
		return false
	}
	if _, err := os.Stat(p.MasterKeyPath); err != nil {
		return false
	}
	return true
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func loadMasterKey(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("--master-key-file is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read master key file: %w", err)
	}
	defer zeroBytes(raw)

	if len(raw) == 32 {
		return bytes.Clone(raw), nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 64 {
		if decoded, decErr := hex.DecodeString(trimmed); decErr == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("master key file must contain 32 raw bytes or 64 hex chars (got %d bytes)", len(raw))
}

func loadEd25519PrivateKey(path string) (ed25519.PrivateKey, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read Ed25519 key file %q: %w", path, err)
	}
	defer zeroBytes(raw)

	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == ed25519.SeedSize*2 || len(trimmed) == ed25519.PrivateKeySize*2 {
		if decoded, hexErr := hex.DecodeString(trimmed); hexErr == nil {
			defer zeroBytes(decoded)
			return validateOrDeriveEd25519Key(decoded)
		}
	}
	return validateOrDeriveEd25519Key(raw)
}

func validateOrDeriveEd25519Key(raw []byte) (ed25519.PrivateKey, error) {
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(derived[ed25519.SeedSize:], raw[ed25519.SeedSize:]) {
			zeroBytes(derived)
			return nil, fmt.Errorf("64-byte Ed25519 private key failed public-key consistency check")
		}
		return derived, nil
	default:
		return nil, fmt.Errorf("Ed25519 key must be 32B seed or 64B private key (got %d bytes)", len(raw))
	}
}

func loadEd25519PublicKey(spec string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) == ed25519.PublicKeySize*2 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), nil
		}
	}
	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, fmt.Errorf("Ed25519 public key must be 64-char hex or a readable file path: %w", err)
	}
	if len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(bytes.Clone(raw)), nil
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("Ed25519 public key file must contain 32 raw bytes or 64 hex chars")
	}
	return ed25519.PublicKey(decoded), nil
}

// signAndVerifyConfigYAML validates cfg, writes config.yaml + Ed25519 config.yaml.sig,
// and round-trip verifies the signed configuration fail-closed.
func signAndVerifyConfigYAML(cfgPath, sigPath string, cfg config.VerticalConfig, priv ed25519.PrivateKey) error {
	cfg.Normalize()
	if err := config.Validate(cfg); err != nil {
		return fmt.Errorf("validate config: %w", err)
	}
	yamlBytes, err := yaml.Marshal(&cfg)
	if err != nil {
		return fmt.Errorf("marshal config.yaml: %w", err)
	}
	sigHex := hex.EncodeToString(ed25519.Sign(priv, yamlBytes))

	if err := atomicWriteFile(cfgPath, yamlBytes, 0o600); err != nil {
		return fmt.Errorf("write config.yaml: %w", err)
	}
	if err := atomicWriteFile(sigPath, []byte(sigHex+"\n"), 0o600); err != nil {
		return fmt.Errorf("write config.yaml.sig: %w", err)
	}

	pub := priv.Public().(ed25519.PublicKey)
	if _, err := config.LoadAndVerifyYAML(cfgPath, config.LoadOptions{
		RequireSignedConfig:  true,
		TrustedConfigPubKeys: []ed25519.PublicKey{pub},
	}); err != nil {
		return fmt.Errorf("post-write signed config verification failed: %w", err)
	}
	return nil
}

// loadSignedSkillsDir deterministically loads paired <name>.manifest.json and <name>.wasm
// artifacts from dir. Cryptographic verification is enforced fail-closed by runtime.Builder.
func loadSignedSkillsDir(dir string) ([]kernel.SkillBundle, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(trimmed)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read skills dir %q: %w", trimmed, err)
	}
	var manifestNames []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".manifest.json") {
			manifestNames = append(manifestNames, entry.Name())
		}
	}
	sort.Strings(manifestNames)

	bundles := make([]kernel.SkillBundle, 0, len(manifestNames))
	for _, mfName := range manifestNames {
		base := strings.TrimSuffix(mfName, ".manifest.json")
		rawManifest, err := os.ReadFile(filepath.Join(trimmed, mfName))
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", mfName, err)
		}
		var manifest kernel.SkillManifest
		if err := json.Unmarshal(rawManifest, &manifest); err != nil {
			return nil, fmt.Errorf("parse manifest %s: %w", mfName, err)
		}
		wasmBytes, err := os.ReadFile(filepath.Join(trimmed, base+".wasm"))
		if err != nil {
			return nil, fmt.Errorf("read paired wasm %s.wasm: %w", base, err)
		}
		bundles = append(bundles, kernel.SkillBundle{
			Manifest:    manifest,
			RawManifest: rawManifest,
			WasmBytes:   wasmBytes,
		})
	}
	return bundles, nil
}

// detectLocalOllama probes http://127.0.0.1:11434/api/tags with a bounded timeout
// and returns the preferred installed model name if local Ollama is reachable.
func detectLocalOllama(ctx context.Context, baseURL string) (model string, allModels []string, ok bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	url := strings.TrimRight(baseURL, "/") + "/api/tags"
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, false
	}
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req)
	if err != nil {
		return "", nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, false
	}
	var parsed struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Models) == 0 {
		return "", nil, false
	}
	names := make([]string, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		if n := strings.TrimSpace(m.Name); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "", nil, false
	}
	for _, pref := range []string{"qwen2.5", "qwen", "llama3", "mistral", "gemma"} {
		for _, n := range names {
			if strings.Contains(strings.ToLower(n), pref) {
				return n, names, true
			}
		}
	}
	return names[0], names, true
}
