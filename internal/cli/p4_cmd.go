package cli

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func runDelegateCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter delegate <issue | verify>")
	}
	switch args[0] {
	case "issue":
		fs := flag.NewFlagSet("vraxter delegate issue", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var fromNode, toNode, principal, tenant, vertical, orgID, targetsCSV, parentPath, keyPath, outPath string
		var readOnly bool
		var maxDepth int
		var ttl time.Duration
		fs.StringVar(&fromNode, "from", "", "issuer node ID")
		fs.StringVar(&toNode, "to", "", "recipient node ID")
		fs.StringVar(&principal, "principal", "", "origin principal ID")
		fs.StringVar(&tenant, "tenant", "default", "tenant ID")
		fs.StringVar(&vertical, "vertical", "secops", "vertical ID")
		fs.StringVar(&orgID, "org", "", "optional organization ID")
		fs.StringVar(&targetsCSV, "targets", "", "comma-separated allowed targets")
		fs.BoolVar(&readOnly, "read-only", false, "restrict delegation to read-only skills")
		fs.IntVar(&maxDepth, "max-depth", 0, "max re-delegation depth (default 0 = no re-delegation)")
		fs.DurationVar(&ttl, "ttl", 15*time.Minute, "delegation validity duration")
		fs.StringVar(&parentPath, "parent", "", "optional parent DelegationToken JSON for attenuated re-delegation")
		fs.StringVar(&keyPath, "key", "", "issuer node Ed25519 private key file")
		fs.StringVar(&outPath, "out", "", "output DelegationToken JSON path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fromNode == "" || toNode == "" || principal == "" || keyPath == "" || outPath == "" {
			return errors.New("usage: vraxter delegate issue --from A --to B --principal P --key KEY --out FILE [--targets a,b] [--read-only] [--max-depth 0] [--parent FILE]")
		}
		priv, err := loadEd25519PrivateKey(keyPath)
		if err != nil || len(priv) != ed25519.PrivateKeySize {
			return fmt.Errorf("load issuer key: %w", err)
		}
		defer zeroBytes(priv)

		var parent *kernel.DelegationToken
		if strings.TrimSpace(parentPath) != "" {
			rawP, err := os.ReadFile(parentPath)
			if err != nil {
				return err
			}
			var p kernel.DelegationToken
			if err := json.Unmarshal(rawP, &p); err != nil {
				return err
			}
			parent = &p
		}
		var targets []string
		for _, t := range strings.Split(targetsCSV, ",") {
			if tr := strings.TrimSpace(t); tr != "" {
				targets = append(targets, tr)
			}
		}
		now := time.Now().UTC()
		tok, err := runtime.IssueDelegation(ed25519.PrivateKey(priv), parent, kernel.DelegationToken{
			OrganizationID: orgID, TenantID: tenant, VerticalID: vertical,
			IssuerNodeID: fromNode, RecipientNodeID: toNode, OriginPrincipal: principal,
			IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(ttl),
			Attenuation: kernel.DelegationAttenuation{
				AllowedTargets: targets, ReadOnlyOnly: readOnly, MaxDelegationDepth: maxDepth,
			},
		})
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(tok, "", "  ")
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{
			"status": "issued", "delegation_id": tok.DelegationID, "depth": tok.Depth, "out": outPath,
		})

	case "verify":
		fs := flag.NewFlagSet("vraxter delegate verify", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var chainPath, pubKeysCSV, recipient, revHome string
		fs.StringVar(&chainPath, "chain", "", "JSON file containing a DelegationToken or []DelegationToken chain")
		fs.StringVar(&pubKeysCSV, "pubkeys", "", "comma-separated node_id=ed25519_pubkey_hex pairs")
		fs.StringVar(&recipient, "recipient", "", "expected final recipient node ID")
		fs.StringVar(&revHome, "revocations-home", "", "optional Vraxter node home directory to check local SQLite revocations read-only")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if chainPath == "" || pubKeysCSV == "" {
			return errors.New("usage: vraxter delegate verify --chain FILE.json --pubkeys nodeA=HEX[,nodeB=HEX] [--recipient NODE] [--revocations-home DIR]")
		}
		raw, err := os.ReadFile(chainPath)
		if err != nil {
			return err
		}
		var chain []kernel.DelegationToken
		if err := json.Unmarshal(raw, &chain); err != nil {
			var single kernel.DelegationToken
			if err2 := json.Unmarshal(raw, &single); err2 != nil {
				return fmt.Errorf("parse delegation chain: %w", err)
			}
			chain = []kernel.DelegationToken{single}
		}
		trusted := make(map[string]ed25519.PublicKey)
		for _, pair := range strings.Split(pubKeysCSV, ",") {
			id, hexPub, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if !ok {
				return fmt.Errorf("invalid pubkey pair %q", pair)
			}
			b, err := hex.DecodeString(strings.TrimSpace(hexPub))
			if err != nil || len(b) != ed25519.PublicKeySize {
				return fmt.Errorf("invalid Ed25519 pubkey for %q", id)
			}
			trusted[strings.TrimSpace(id)] = ed25519.PublicKey(b)
		}
		leaf, err := runtime.VerifyDelegationChain(chain, trusted, recipient, time.Now().UTC())
		if err != nil {
			return err
		}
		out := map[string]any{
			"verified": true, "hops": len(chain), "delegation_id": leaf.DelegationID,
			"recipient_node_id": leaf.RecipientNodeID, "read_only_only": leaf.Attenuation.ReadOnlyOnly,
		}
		if strings.TrimSpace(revHome) != "" {
			if err := verifyChainAgainstLocalRevocations(revHome, chain); err != nil {
				return err
			}
			out["revocation_check"] = "local_sqlite_verified"
		} else {
			out["revocation_check"] = "offline_stateless"
			out["warning"] = "revocations were not checked offline; pass --revocations-home or verify online via daemon"
		}
		return printAnyJSON(stdout, out)
	default:
		return errors.New("usage: vraxter delegate <issue | verify>")
	}
}

func runIAMCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "break-glass" {
		return errors.New("usage: vraxter iam break-glass --principal ID --vertical V --reason R --key PRIV --out FILE")
	}
	fs := flag.NewFlagSet("vraxter iam break-glass", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var principal, tenant, vertical, orgID, reason, keyPath, outPath string
	var ttl time.Duration
	fs.StringVar(&principal, "principal", "", "enrolled break-glass principal ID")
	fs.StringVar(&tenant, "tenant", "default", "tenant ID")
	fs.StringVar(&vertical, "vertical", "secops", "vertical ID")
	fs.StringVar(&orgID, "org", "", "optional organization ID")
	fs.StringVar(&reason, "reason", "", "mandatory incident/emergency justification")
	fs.DurationVar(&ttl, "ttl", 15*time.Minute, "short-lived break-glass TTL")
	fs.StringVar(&keyPath, "key", "", "pre-enrolled break-glass Ed25519 private key")
	fs.StringVar(&outPath, "out", "", "output BreakGlassChallenge JSON file")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if principal == "" || reason == "" || keyPath == "" || outPath == "" {
		return errors.New("usage: vraxter iam break-glass --principal ID --reason R --key PRIV --out FILE")
	}
	priv, err := loadEd25519PrivateKey(keyPath)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("load break-glass key: %w", err)
	}
	defer zeroBytes(priv)
	now := time.Now().UTC()
	ch, err := runtime.SignBreakGlassChallenge(ed25519.PrivateKey(priv), runtime.BreakGlassChallenge{
		PrincipalID: principal, OrganizationID: orgID, TenantID: tenant, VerticalID: vertical,
		Reason: reason, IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(ttl),
	})
	if err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(ch, "", "  ")
	if err := os.WriteFile(outPath, raw, 0o600); err != nil {
		return err
	}
	return printAnyJSON(stdout, map[string]any{
		"status": "signed_break_glass", "principal_id": ch.PrincipalID, "out": outPath,
	})
}

func verifyChainAgainstLocalRevocations(homeDir string, chain []kernel.DelegationToken) error {
	paths, err := ResolveNodePaths(homeDir)
	if err != nil {
		return err
	}
	var dbPath string
	for _, cand := range []string{
		filepath.Join(paths.HomeDir, "state.db"),
		filepath.Join(paths.HomeDir, "data", "vraxter.db"),
		filepath.Join(paths.HomeDir, "vraxter.db"),
	} {
		if _, err := os.Stat(cand); err == nil {
			dbPath = cand
			break
		}
	}
	if dbPath == "" {
		return fmt.Errorf("open revocations db under %s: state.db not found", paths.HomeDir)
	}
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open read-only revocations db: %w", err)
	}
	defer db.Close()
	for i, hop := range chain {
		for _, chk := range []struct{ kind, subj string }{
			{string(kernel.RevocationPublicKey), strings.ToLower(strings.TrimSpace(hop.IssuerPubKey))},
			{string(kernel.RevocationPrincipal), strings.TrimSpace(hop.OriginPrincipal)},
		} {
			var count int
			err := db.QueryRow(
				`SELECT COUNT(*) FROM revocations WHERE tenant_id = ? AND vertical_id = ? AND kind = ? AND LOWER(subject) = LOWER(?)`,
				kernel.NormalizeTenantID(hop.TenantID), strings.TrimSpace(hop.VerticalID), chk.kind, chk.subj,
			).Scan(&count)
			if err != nil {
				return fmt.Errorf("check revocation hop %d (%s): %w", i, chk.kind, err)
			}
			if count > 0 {
				return fmt.Errorf("delegation hop %d rejected: %s %q is revoked in %s", i, chk.kind, chk.subj, homeDir)
			}
		}
	}
	return nil
}
