package cli

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	vruntime "github.com/vraxter/core/pkg/runtime"

	"github.com/vraxter/ui/web"
)

func runVerticalCommand(paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter vertical <pack | verify | install>")
	}
	switch args[0] {
	case "pack":
		fs := flag.NewFlagSet("vraxter vertical pack", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var manifestPath, keyPath, outPath string
		fs.StringVar(&manifestPath, "manifest", "", "vertical manifest JSON path")
		fs.StringVar(&keyPath, "key", "", "Ed25519 signing private key path")
		fs.StringVar(&outPath, "out", "", "output .vxvert file path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if manifestPath == "" || keyPath == "" || outPath == "" {
			return errors.New("usage: vraxter vertical pack --manifest FILE --key KEY --out FILE.vxvert")
		}
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			return err
		}
		var m kernel.VerticalPackageManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		priv, err := loadEd25519PrivateKey(keyPath)
		if err != nil || len(priv) != ed25519.PrivateKeySize {
			return fmt.Errorf("load signing key: %w", err)
		}
		defer zeroBytes(priv)
		packed, err := vruntime.PackVerticalPackage(m, ed25519.PrivateKey(priv))
		if err != nil {
			return err
		}
		if err := os.WriteFile(outPath, packed, 0o644); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{"status": "packed", "name": m.Name, "version": m.Version, "out": outPath})

	case "verify", "install":
		fs := flag.NewFlagSet("vraxter vertical "+args[0], flag.ContinueOnError)
		fs.SetOutput(stderr)
		var filePath, pubPath, coreVer string
		fs.StringVar(&filePath, "file", "", "signed .vxvert package path")
		fs.StringVar(&pubPath, "pubkey", "", "trusted Ed25519 public key path")
		fs.StringVar(&coreVer, "core-version", "1.5.0", "target vraxter-core semver for compatibility check")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if filePath == "" || pubPath == "" {
			return fmt.Errorf("usage: vraxter vertical %s --file FILE.vxvert --pubkey PUB [--core-version V]", args[0])
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		pub, err := loadEd25519PublicKey(pubPath)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return fmt.Errorf("load trusted public key: %w", err)
		}
		availCaps := discoverLocalSkillCaps(paths.SkillsDir)
		m, err := vruntime.VerifyVerticalPackage(raw, []ed25519.PublicKey{ed25519.PublicKey(pub)}, coreVer, availCaps)
		if err != nil {
			return err
		}
		if args[0] == "install" {
			vertDir := filepath.Join(paths.HomeDir, "verticals")
			if err := os.MkdirAll(vertDir, 0o700); err != nil {
				return err
			}
			dst := filepath.Join(vertDir, fmt.Sprintf("%s-%s.vxvert", m.Name, m.Version))
			if err := os.WriteFile(dst, raw, 0o600); err != nil {
				return err
			}
			return printAnyJSON(stdout, map[string]any{
				"status": "installed", "name": m.Name, "version": m.Version, "path": dst,
			})
		}
		return printAnyJSON(stdout, map[string]any{
			"verified": true, "name": m.Name, "version": m.Version, "abi_version": m.ABIVersion,
		})
	default:
		return errors.New("usage: vraxter vertical <pack | verify | install>")
	}
}

func discoverLocalSkillCaps(skillsDir string) []kernel.CapabilityMetadata {
	bundles, err := loadSignedSkillsDir(skillsDir)
	if err != nil {
		return nil
	}
	out := make([]kernel.CapabilityMetadata, 0, len(bundles))
	for _, b := range bundles {
		out = append(out, kernel.CapabilityMetadata{
			CapabilityID:    b.Manifest.Name,
			ProviderName:    b.Manifest.Name,
			ProviderVersion: b.Manifest.Version,
			WASMSHA256:      b.Manifest.WasmSHA256,
			TrustTier:       b.Manifest.TrustTier,
			InputSchema:     b.Manifest.InputSchema,
			Idempotency:     b.Manifest.Idempotency,
			ReadOnly:        !b.Manifest.Idempotency.Mutating,
		})
	}
	return out
}

type mirrorIndex struct {
	SchemaVersion int               `json:"schema_version"`
	GeneratedAt   string            `json:"generated_at"`
	Files         map[string]string `json:"files"` // relpath -> sha256 hex
}

func runMirrorCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter mirror <sync | verify>")
	}
	switch args[0] {
	case "sync":
		fs := flag.NewFlagSet("vraxter mirror sync", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var fromDir, toDir string
		fs.StringVar(&fromDir, "from", "", "source directory containing verified .vxvert / skill artifacts")
		fs.StringVar(&toDir, "to", "", "destination offline mirror directory")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fromDir == "" || toDir == "" {
			return errors.New("usage: vraxter mirror sync --from SRC --to DST")
		}
		if err := os.MkdirAll(toDir, 0o755); err != nil {
			return err
		}
		idx := mirrorIndex{
			SchemaVersion: 1,
			GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
			Files:         make(map[string]string),
		}
		err := filepath.WalkDir(fromDir, func(path string, d os.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() {
				return wErr
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".vxvert" && ext != ".wasm" && ext != ".json" && ext != ".sig" && ext != ".pub" {
				return nil
			}
			rel, _ := filepath.Rel(fromDir, path)
			relSlash := filepath.ToSlash(rel)
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			dst := filepath.Join(toDir, rel)
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(dst, raw, 0o644); err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			idx.Files[relSlash] = hex.EncodeToString(sum[:])
			return nil
		})
		if err != nil {
			return err
		}
		idxRaw, _ := json.MarshalIndent(idx, "", "  ")
		if err := os.WriteFile(filepath.Join(toDir, "mirror-index.json"), idxRaw, 0o644); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{"status": "synced", "files": len(idx.Files), "mirror": toDir})

	case "verify":
		fs := flag.NewFlagSet("vraxter mirror verify", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var dir string
		fs.StringVar(&dir, "dir", "", "offline mirror directory")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if dir == "" {
			return errors.New("usage: vraxter mirror verify --dir MIRROR_DIR")
		}
		rawIdx, err := os.ReadFile(filepath.Join(dir, "mirror-index.json"))
		if err != nil {
			return err
		}
		var idx mirrorIndex
		if err := json.Unmarshal(rawIdx, &idx); err != nil {
			return err
		}
		for rel, want := range idx.Files {
			raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil {
				return fmt.Errorf("missing mirrored artifact %s: %w", rel, err)
			}
			sum := sha256.Sum256(raw)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), want) {
				return fmt.Errorf("checksum mismatch on mirrored artifact %s", rel)
			}
		}
		return printAnyJSON(stdout, map[string]any{"verified": true, "files": len(idx.Files), "mirror": dir})
	default:
		return errors.New("usage: vraxter mirror <sync | verify>")
	}
}

func runLicenseCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter license <sign | inspect | verify>")
	}
	switch args[0] {
	case "sign":
		fs := flag.NewFlagSet("vraxter license sign", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var licID, licensee, edition, keyPath, outPath string
		var days, graceDays int
		fs.StringVar(&licID, "id", "lic-offline-001", "license ID")
		fs.StringVar(&licensee, "licensee", "", "customer / licensee name")
		fs.StringVar(&edition, "edition", "enterprise", "commercial edition")
		fs.IntVar(&days, "days", 365, "validity days from now")
		fs.IntVar(&graceDays, "grace-days", 14, "non-destructive grace period days")
		fs.StringVar(&keyPath, "key", "", "Ed25519 issuer private key")
		fs.StringVar(&outPath, "out", "", "output license JSON path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if licensee == "" || keyPath == "" || outPath == "" {
			return errors.New("usage: vraxter license sign --licensee NAME --key KEY --out FILE.json [--days 365] [--grace-days 14]")
		}
		priv, err := loadEd25519PrivateKey(keyPath)
		if err != nil || len(priv) != ed25519.PrivateKeySize {
			return fmt.Errorf("load issuer key: %w", err)
		}
		defer zeroBytes(priv)
		now := time.Now().UTC()
		lf, err := vruntime.SignOfflineLicense(kernel.LicensePayload{
			FormatVersion: 1, LicenseID: licID, Licensee: licensee, Product: "vraxter", Edition: edition,
			IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour), GraceDays: graceDays,
		}, ed25519.PrivateKey(priv))
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(lf, "", "  ")
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{"status": "signed", "license_id": licID, "out": outPath})

	case "inspect":
		fs := flag.NewFlagSet("vraxter license inspect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var filePath string
		fs.StringVar(&filePath, "file", "", "license JSON file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if filePath == "" {
			return errors.New("usage: vraxter license inspect --file LICENSE.json")
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		var lf kernel.LicenseFile
		if err := json.Unmarshal(raw, &lf); err != nil {
			return err
		}
		return printAnyJSON(stdout, lf.Payload)

	case "verify":
		fs := flag.NewFlagSet("vraxter license verify", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var filePath, pubPath, hwmStr, nowStr string
		fs.StringVar(&filePath, "file", "", "license JSON file")
		fs.StringVar(&pubPath, "pubkey", "", "trusted Ed25519 public key file")
		fs.StringVar(&hwmStr, "hwm", "", "optional RFC3339 high-water mark timestamp")
		fs.StringVar(&nowStr, "now", "", "optional RFC3339 observed clock override")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if filePath == "" || pubPath == "" {
			return errors.New("usage: vraxter license verify --file LICENSE.json --pubkey PUB [--hwm RFC3339]")
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		var lf kernel.LicenseFile
		if err := json.Unmarshal(raw, &lf); err != nil {
			return err
		}
		pub, err := loadEd25519PublicKey(pubPath)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return fmt.Errorf("load trusted public key: %w", err)
		}
		obs := time.Now().UTC()
		if strings.TrimSpace(nowStr) != "" {
			obs, err = time.Parse(time.RFC3339, nowStr)
			if err != nil {
				return err
			}
		}
		var hwm time.Time
		if strings.TrimSpace(hwmStr) != "" {
			hwm, err = time.Parse(time.RFC3339, hwmStr)
			if err != nil {
				return err
			}
		}
		st, _, err := vruntime.VerifyOfflineLicense(lf, []ed25519.PublicKey{ed25519.PublicKey(pub)}, obs, hwm)
		if err != nil {
			return err
		}
		return printAnyJSON(stdout, st)
	default:
		return errors.New("usage: vraxter license <sign | inspect | verify>")
	}
}

type doctorReport struct {
	Healthy  bool              `json:"healthy"`
	HomeDir  string            `json:"home_dir"`
	Platform string            `json:"platform"`
	Checks   map[string]string `json:"checks"`
	Warnings []string          `json:"warnings,omitempty"`
}

func runDoctorCommand(paths NodePaths, stdout io.Writer) error {
	rep := buildDoctorReport(paths)
	return printAnyJSON(stdout, rep)
}

func buildDoctorReport(paths NodePaths) doctorReport {
	rep := doctorReport{
		Healthy:  true,
		HomeDir:  paths.HomeDir,
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Checks:   make(map[string]string),
	}
	checkFile := func(name, p string, required bool) {
		if _, err := os.Stat(p); err != nil {
			if required {
				rep.Healthy = false
				rep.Checks[name] = "missing"
			} else {
				rep.Checks[name] = "absent"
			}
		} else {
			rep.Checks[name] = "present"
		}
	}
	checkFile("config_yaml", paths.ConfigPath, true)
	checkFile("config_sig", paths.ConfigPath+".sig", false)
	checkFile("master_key", paths.MasterKeyPath, true)
	checkFile("audit_key", paths.AuditKeyPath, false)
	checkFile("config_admin_pub", paths.ConfigPubPath, false)
	sqlitePath := filepath.Join(paths.HomeDir, "state.db")
	sockPath := paths.SocketPath
	if raw, err := os.ReadFile(paths.ConfigPath); err == nil {
		if cfg, decErr := config.DecodeYAMLStrict(raw); decErr != nil {
			rep.Healthy = false
			rep.Checks["config_valid"] = "invalid: " + decErr.Error()
		} else if valErr := config.Validate(cfg); valErr != nil {
			rep.Healthy = false
			rep.Checks["config_valid"] = "invalid: " + valErr.Error()
		} else {
			rep.Checks["config_valid"] = "ok"
			if strings.TrimSpace(cfg.Security.Crypto.SQLitePath) != "" {
				sqlitePath = strings.TrimSpace(cfg.Security.Crypto.SQLitePath)
			}
			if cfg.Transport.UDS.Enabled && strings.TrimSpace(cfg.Transport.UDS.SocketPath) != "" {
				sockPath = strings.TrimSpace(cfg.Transport.UDS.SocketPath)
			}
			if cfg.Governance.Profile.Effective() == config.ProfileProduction {
				if _, err := os.Stat(paths.ConfigKeyPath); err == nil {
					rep.Warnings = append(rep.Warnings, "config_admin.key is present on production host; move it off-host and use Prepare->Sign Offline->Apply")
				}
			}
		}
	}
	checkFile("sqlite_db", sqlitePath, false)
	if isSocketAlive(sockPath) {
		rep.Checks["daemon_uds"] = "reachable"
	} else {
		rep.Checks["daemon_uds"] = "stopped"
	}
	return rep
}

func runDiagCommand(paths NodePaths, info BuildInfo, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "bundle" {
		return errors.New("usage: vraxter diag bundle --out FILE.tar.gz")
	}
	fs := flag.NewFlagSet("vraxter diag bundle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var outPath string
	fs.StringVar(&outPath, "out", "", "output sanitized diagnostic .tar.gz path")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(outPath) == "" {
		return errors.New("usage: vraxter diag bundle --out FILE.tar.gz")
	}
	doc := buildDoctorReport(paths)
	docJSON, _ := json.MarshalIndent(doc, "", "  ")
	metaJSON, _ := json.MarshalIndent(map[string]any{
		"version":    info.Version,
		"commit":     info.Commit,
		"platform":   runtime.GOOS + "/" + runtime.GOARCH,
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"sanitized":  true,
		"note":       "Zero secrets, private keys, tokens, or raw SQLite files are included in this diagnostic bundle.",
	}, "", "  ")

	sanitizedCfg := []byte("# config.yaml absent\n")
	if rawCfg, err := os.ReadFile(paths.ConfigPath); err == nil {
		sanitizedCfg = sanitizeConfigLines(rawCfg)
	}

	entries := map[string][]byte{
		"doctor.json":          docJSON,
		"runtime-meta.json":    metaJSON,
		"config-sanitized.yml": sanitizedCfg,
	}
	names := make([]string, 0, len(entries))
	for k := range entries {
		names = append(names, k)
	}
	sort.Strings(names)

	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		data := entries[name]
		hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now().UTC()}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return err
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return printAnyJSON(stdout, map[string]any{"status": "created", "sanitized": true, "files": names, "out": outPath})
}

func sanitizeConfigLines(raw []byte) []byte {
	lines := strings.Split(string(raw), "\n")
	sensitive := []string{"secret", "token", "password", "api_key", "private_key", "master_key", "bearer"}
	for i, ln := range lines {
		low := strings.ToLower(ln)
		for _, tok := range sensitive {
			if strings.Contains(low, tok) && strings.Contains(ln, ":") {
				k, _, _ := strings.Cut(ln, ":")
				lines[i] = k + ": \"<REDACTED>\""
				break
			}
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func runWebCommand(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter web", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var listenAddr, token, hubURL, hubPub, authorPub, hubCA, webCfgPath, trustedAuditPub string
	var oidcIssuer, oidcClientID, oidcClaim, oidcJWKSFile, oidcJWKSURL, oidcRedirectURI, oidcStateDB string
	var sessionTTL time.Duration
	var secureCookies, disableBootstrap, requireEmailVerified bool
	fs.StringVar(&webCfgPath, "web-config", "", "optional YAML configuration file for BFF & OIDC settings")
	fs.StringVar(&listenAddr, "listen", "127.0.0.1:8088", "HTTP listen address for Admin Web BFF")
	fs.StringVar(&token, "token", "", "optional bootstrap login token (auto-generated CSPRNG if empty)")
	fs.DurationVar(&sessionTTL, "session-ttl", 15*time.Minute, "web session TTL")
	fs.BoolVar(&secureCookies, "secure-cookies", false, "set Secure flag on session cookies (enable behind TLS proxy)")
	fs.StringVar(&trustedAuditPub, "trusted-audit-pubkey", "", "pinned Ed25519 audit public key hex for evidence verification")
	fs.StringVar(&hubURL, "hub-url", "", "Vraxter Hub registry URL (defaults to $VRAXTER_HUB_URL or official hub)")
	fs.StringVar(&hubPub, "hub-pubkey", OfficialHubRootPubKeyHex, "pinned Vraxter Hub Ed25519 root public key hex")
	fs.StringVar(&authorPub, "author-pubkey", OfficialAuthorPubKeyHex, "pinned skill author Ed25519 public key hex (or 'any')")
	fs.StringVar(&hubCA, "hub-ca", "", "optional PEM root CA file for corporate/air-gap HTTPS Hub (or $VRAXTER_HUB_CA)")
	fs.StringVar(&oidcIssuer, "oidc-issuer", "", "Enterprise SSO OIDC expected issuer URL (iss claim)")
	fs.StringVar(&oidcClientID, "oidc-client-id", "", "Enterprise SSO OIDC expected client ID (aud claim)")
	fs.StringVar(&oidcRedirectURI, "oidc-redirect-uri", "", "OIDC Authorization Code + PKCE callback URL")
	fs.StringVar(&oidcClaim, "oidc-claim", "email", "OIDC JWT claim mapped to Vraxter RBAC principal_id")
	fs.BoolVar(&requireEmailVerified, "oidc-require-email-verified", false, "require email_verified=true when mapping by email claim")
	fs.StringVar(&oidcJWKSFile, "oidc-jwks-file", "", "pinned JWKS JSON file for offline/airgap OIDC signature verification")
	fs.StringVar(&oidcJWKSURL, "oidc-jwks-url", "", "live IdP JWKS endpoint URL for connected OIDC verification")
	fs.StringVar(&oidcStateDB, "oidc-state-db", "", "persistent SQLite DB path for OIDC PKCE state & anti-replay tracking")
	fs.BoolVar(&disableBootstrap, "disable-bootstrap-login", false, "disable bootstrap token login when Enterprise SSO OIDC is enabled")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var authEndpoint, tokenEndpoint string
	if strings.TrimSpace(webCfgPath) != "" {
		fcfg, err := loadWebBFFConfigFile(webCfgPath)
		if err != nil {
			return err
		}
		if listenAddr == "127.0.0.1:8088" && strings.TrimSpace(fcfg.Listen) != "" {
			listenAddr = strings.TrimSpace(fcfg.Listen)
		}
		if fcfg.SessionTTL != "" {
			if d, err := time.ParseDuration(fcfg.SessionTTL); err == nil && d > 0 {
				sessionTTL = d
			}
		}
		if fcfg.SecureCookies {
			secureCookies = true
		}
		if trustedAuditPub == "" {
			trustedAuditPub = strings.TrimSpace(fcfg.TrustedAuditPubKey)
		}
		if oidcIssuer == "" { oidcIssuer = fcfg.OIDC.Issuer }
		if oidcClientID == "" { oidcClientID = fcfg.OIDC.ClientID }
		if oidcRedirectURI == "" { oidcRedirectURI = fcfg.OIDC.RedirectURI }
		if oidcClaim == "email" && strings.TrimSpace(fcfg.OIDC.Claim) != "" { oidcClaim = fcfg.OIDC.Claim }
		if fcfg.OIDC.RequireEmailVerified { requireEmailVerified = true }
		if oidcJWKSFile == "" { oidcJWKSFile = fcfg.OIDC.JWKSFile }
		if oidcJWKSURL == "" { oidcJWKSURL = fcfg.OIDC.JWKSURL }
		if oidcStateDB == "" { oidcStateDB = fcfg.OIDC.StateDB }
		if fcfg.OIDC.DisableBootstrapLogin { disableBootstrap = true }
		authEndpoint = strings.TrimSpace(fcfg.OIDC.AuthorizationEndpoint)
		tokenEndpoint = strings.TrimSpace(fcfg.OIDC.TokenEndpoint)
	}
	oidcCfg, err := buildWebOIDCConfig(oidcIssuer, oidcClientID, oidcClaim, oidcJWKSFile, oidcJWKSURL, disableBootstrap)
	if err != nil {
		return err
	}
	if oidcCfg.Enabled {
		oidcCfg.RedirectURI = strings.TrimSpace(oidcRedirectURI)
		oidcCfg.AuthorizationEndpoint = authEndpoint
		oidcCfg.TokenEndpoint = tokenEndpoint
		oidcCfg.RequireEmailVerified = requireEmailVerified
		oidcCfg.ClientSecret = strings.TrimSpace(os.Getenv("VRAXTER_OIDC_CLIENT_SECRET"))
		if strings.TrimSpace(oidcStateDB) == "" && strings.TrimSpace(paths.HomeDir) != "" {
			oidcStateDB = filepath.Join(paths.HomeDir, "bff_state.db")
		}
		if strings.TrimSpace(oidcStateDB) != "" {
			st, stErr := openSQLiteOIDCStateStore(oidcStateDB)
			if stErr != nil {
				return fmt.Errorf("open OIDC state store: %w", stErr)
			}
			defer st.Close()
			oidcCfg.StateStore = st
		}
	}
	if trustedAuditPub == "" && strings.TrimSpace(paths.AuditKeyPath) != "" {
		if priv, kErr := loadEd25519PrivateKey(paths.AuditKeyPath); kErr == nil && len(priv) == ed25519.PrivateKeySize {
			pub := priv.Public().(ed25519.PublicKey)
			trustedAuditPub = hex.EncodeToString(pub)
			zeroBytes(priv)
		} else if pub, pErr := loadEd25519PublicKey(filepath.Join(paths.HomeDir, "keys", "audit.pub")); pErr == nil {
			trustedAuditPub = hex.EncodeToString(pub)
		}
	}
	if strings.TrimSpace(hubURL) == "" {
		if env := strings.TrimSpace(os.Getenv("VRAXTER_HUB_URL")); env != "" {
			hubURL = env
		} else {
			hubURL = DefaultHubRegistryURL
		}
	}
	hubCAPEM, err := loadHubCAPEM(hubCA)
	if err != nil {
		return err
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()

	bff, err := web.NewBFF(conn, web.Config{
		TenantID:              g.Tenant,
		VerticalID:            g.Vertical,
		BootstrapToken:        token,
		SessionTTL:            sessionTTL,
		SecureCookies:         secureCookies,
		RPCTimeout:            g.Timeout,
		HubRegistryURL:        hubURL,
		HubRootPubKeyHex:      hubPub,
		HubAuthorPubKeyHex:    authorPub,
		HubRootCAPEM:          hubCAPEM,
		TrustedAuditPubKeyHex: trustedAuditPub,
		OIDC:                  oidcCfg,
		VerifyEvidence: func(bundleJSON []byte, trustedPubKey []byte) error {
			var bundle kernel.EvidenceBundle
			if err := json.Unmarshal(bundleJSON, &bundle); err != nil {
				return err
			}
			return vruntime.VerifyEvidenceBundle(bundle, []ed25519.PublicKey{ed25519.PublicKey(trustedPubKey)})
		},
		PrepareConfigProposal: func(baseJSON, nextJSON []byte, author, reason string) ([]byte, error) {
			var baseCfg, nextCfg config.VerticalConfig
			if err := json.Unmarshal(baseJSON, &baseCfg); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(nextJSON, &nextCfg); err != nil {
				return nil, err
			}
			prop, err := vruntime.PrepareConfigProposal(baseCfg, nextCfg, author, reason)
			if err != nil {
				return nil, err
			}
			return json.MarshalIndent(prop, "", "  ")
		},
	})
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           bff,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if lErr := srv.ListenAndServe(); lErr != nil && !errors.Is(lErr, http.ErrServerClosed) {
			errCh <- lErr
		}
		close(errCh)
	}()
	bootstrapEnabled := !(oidcCfg.Enabled && oidcCfg.DisableBootstrap)
	listenOut := map[string]any{
		"status":            "listening",
		"mode":              "grpc_only_bff",
		"url":               "http://" + listenAddr,
		"bootstrap_enabled": bootstrapEnabled,
		"oidc_enabled":      oidcCfg.Enabled,
		"oidc_issuer":       oidcCfg.Issuer,
		"session_ttl":       sessionTTL.String(),
	}
	if bootstrapEnabled {
		listenOut["bootstrap_token"] = bff.BootstrapToken()
	}
	_ = printAnyJSON(stdout, listenOut)
	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shCtx)
	case lErr := <-errCh:
		return lErr
	}
}

func buildWebOIDCConfig(issuer, clientID, claim, jwksFile, jwksURL string, disableBootstrap bool) (web.OIDCConfig, error) {
	issuer = strings.TrimSpace(issuer)
	clientID = strings.TrimSpace(clientID)
	claim = strings.TrimSpace(claim)
	jwksFile = strings.TrimSpace(jwksFile)
	jwksURL = strings.TrimSpace(jwksURL)
	enabled := issuer != "" || clientID != "" || jwksFile != "" || jwksURL != ""
	if !enabled {
		return web.OIDCConfig{}, nil
	}
	if issuer == "" || clientID == "" {
		return web.OIDCConfig{}, errors.New("OIDC enabled requires both --oidc-issuer and --oidc-client-id (fail-closed)")
	}
	if jwksFile == "" && jwksURL == "" {
		return web.OIDCConfig{}, errors.New("OIDC enabled but neither --oidc-jwks-file nor --oidc-jwks-url was provided")
	}
	var pinned []byte
	if jwksFile != "" {
		raw, err := os.ReadFile(jwksFile)
		if err != nil {
			return web.OIDCConfig{}, fmt.Errorf("read --oidc-jwks-file: %w", err)
		}
		pinned = raw
	}
	return web.OIDCConfig{
		Enabled:          true,
		Issuer:           issuer,
		ClientID:         clientID,
		ClaimPrincipal:   claim,
		JWKSURL:          jwksURL,
		PinnedJWKSJSON:   pinned,
		DisableBootstrap: disableBootstrap,
	}, nil
}
