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
	"strings"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
	"github.com/vraxter/core/pkg/config"
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func runAdminCommand(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter admin <revoke | revocations>")
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	cli := vraxterv1.NewAdminServiceClient(conn)

	switch args[0] {
	case "revoke":
		fs := flag.NewFlagSet("vraxter admin revoke", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var kind, subject, reason string
		fs.StringVar(&kind, "kind", "principal", "revocation kind (principal|cert_serial|public_key|session)")
		fs.StringVar(&subject, "subject", "", "subject ID / cert serial / pubkey hex / session ID to revoke")
		fs.StringVar(&reason, "reason", "revoked via vraxter CLI", "audit reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(subject) == "" {
			return errors.New("usage: vraxter admin revoke --kind KIND --subject SUBJECT [--reason R]")
		}
		resp, err := cli.Revoke(rCtx, &vraxterv1.RevokeRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical,
			Kind: kind, Subject: subject, Reason: reason,
		})
		if err != nil {
			return err
		}
		return printRawPrettyJSON(stdout, resp.GetRevocationJson())

	case "revocations":
		fs := flag.NewFlagSet("vraxter admin revocations", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var kind string
		fs.StringVar(&kind, "kind", "", "optional revocation kind filter")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		resp, err := cli.ListRevocations(rCtx, &vraxterv1.ListRevocationsRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Kind: kind,
		})
		if err != nil {
			return err
		}
		return printRawPrettyJSON(stdout, resp.GetRevocationsJson())

	default:
		return errors.New("usage: vraxter admin <revoke | revocations>")
	}
}

func runConfigP2Command(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter config <get|validate|sign|history|diff|rollback|prepare|sign-proposal|apply-proposal>")
	}
	switch args[0] {
	case "prepare":
		fs := flag.NewFlagSet("vraxter config prepare", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var basePath, nextPath, outPath, author, reason string
		fs.StringVar(&basePath, "base", paths.ConfigPath, "current base config.yaml path")
		fs.StringVar(&nextPath, "next", "", "proposed next config.yaml path")
		fs.StringVar(&outPath, "out", "", "output ConfigProposal JSON path")
		fs.StringVar(&author, "author", "policy-admin", "proposal author")
		fs.StringVar(&reason, "reason", "config update proposal", "audit reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(nextPath) == "" || strings.TrimSpace(outPath) == "" {
			return errors.New("usage: vraxter config prepare --next FILE --out PROPOSAL.json [--base FILE] [--author A] [--reason R]")
		}
		baseBytes, err := os.ReadFile(basePath)
		if err != nil {
			return fmt.Errorf("read base config: %w", err)
		}
		nextBytes, err := os.ReadFile(nextPath)
		if err != nil {
			return fmt.Errorf("read next config: %w", err)
		}
		baseCfg, err := config.DecodeYAMLStrict(baseBytes)
		if err != nil {
			return fmt.Errorf("decode base config: %w", err)
		}
		nextCfg, err := config.DecodeYAMLStrict(nextBytes)
		if err != nil {
			return fmt.Errorf("decode next config: %w", err)
		}
		prop, err := runtime.PrepareConfigProposal(baseCfg, nextCfg, author, reason)
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(prop, "", "  ")
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{
			"status":               "prepared",
			"proposal_id":          prop.ProposalID,
			"base_config_hash":     prop.BaseConfigHash,
			"proposed_config_hash": prop.ProposedConfigHash,
			"out":                  outPath,
		})

	case "sign-proposal":
		fs := flag.NewFlagSet("vraxter config sign-proposal", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var inPath, keyPath, outPath string
		fs.StringVar(&inPath, "in", "", "unsigned ConfigProposal JSON path")
		fs.StringVar(&keyPath, "key", "", "off-host Ed25519 config_admin.key path")
		fs.StringVar(&outPath, "out", "", "signed ConfigProposal JSON output path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(inPath) == "" || strings.TrimSpace(keyPath) == "" || strings.TrimSpace(outPath) == "" {
			return errors.New("usage: vraxter config sign-proposal --in PROPOSAL.json --key config_admin.key --out SIGNED.json")
		}
		rawIn, err := os.ReadFile(inPath)
		if err != nil {
			return err
		}
		var prop kernel.ConfigProposal
		if err := json.Unmarshal(rawIn, &prop); err != nil {
			return fmt.Errorf("parse proposal JSON: %w", err)
		}
		privBytes, err := loadEd25519PrivateKey(keyPath)
		if err != nil || len(privBytes) != ed25519.PrivateKeySize {
			return fmt.Errorf("load config_admin private key: %w", err)
		}
		defer zeroBytes(privBytes)
		signed, err := runtime.SignConfigProposalOffline(prop, ed25519.PrivateKey(privBytes))
		if err != nil {
			return err
		}
		rawOut, _ := json.MarshalIndent(signed, "", "  ")
		if err := os.WriteFile(outPath, rawOut, 0o600); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{
			"status":         "signed_offline",
			"proposal_id":    signed.ProposalID,
			"signer_pub_key": signed.OfflineSignerPubKey,
			"out":            outPath,
		})

	case "history", "diff", "rollback", "apply-proposal":
		conn, err := dialDaemon(g, paths)
		if err != nil {
			return err
		}
		defer conn.Close()
		rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
		defer cancel()
		cli := vraxterv1.NewAdminServiceClient(conn)

		switch args[0] {
		case "history":
			fs := flag.NewFlagSet("vraxter config history", flag.ContinueOnError)
			fs.SetOutput(stderr)
			var limit int
			fs.IntVar(&limit, "limit", 25, "max config versions")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			resp, err := cli.ConfigHistory(rCtx, &vraxterv1.ConfigHistoryRequest{
				TenantId: g.Tenant, VerticalId: g.Vertical, Limit: int32(limit),
			})
			if err != nil {
				return err
			}
			return printRawPrettyJSON(stdout, resp.GetVersionsJson())

		case "diff":
			fs := flag.NewFlagSet("vraxter config diff", flag.ContinueOnError)
			fs.SetOutput(stderr)
			var fromV, toV int
			fs.IntVar(&fromV, "from", 1, "from config version")
			fs.IntVar(&toV, "to", 2, "to config version")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			resp, err := cli.ConfigDiff(rCtx, &vraxterv1.ConfigDiffRequest{
				TenantId: g.Tenant, VerticalId: g.Vertical, FromVersion: int32(fromV), ToVersion: int32(toV),
			})
			if err != nil {
				return err
			}
			return printRawPrettyJSON(stdout, resp.GetDiffsJson())

		case "rollback":
			fs := flag.NewFlagSet("vraxter config rollback", flag.ContinueOnError)
			fs.SetOutput(stderr)
			var targetV int
			var reason string
			fs.IntVar(&targetV, "version", 0, "target config version to restore")
			fs.StringVar(&reason, "reason", "audited rollback via CLI", "rollback reason")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			if targetV <= 0 {
				return errors.New("usage: vraxter config rollback --version N [--reason R]")
			}
			resp, err := cli.ConfigRollback(rCtx, &vraxterv1.ConfigRollbackRequest{
				TenantId: g.Tenant, VerticalId: g.Vertical, TargetVersion: int32(targetV), Reason: reason,
			})
			if err != nil {
				return err
			}
			return printRawPrettyJSON(stdout, resp.GetVersionJson())

		case "apply-proposal":
			fs := flag.NewFlagSet("vraxter config apply-proposal", flag.ContinueOnError)
			fs.SetOutput(stderr)
			var filePath, pubPath string
			fs.StringVar(&filePath, "file", "", "signed ConfigProposal JSON path")
			fs.StringVar(&pubPath, "pubkey", paths.ConfigPubPath, "trusted config_admin.pub path")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			if strings.TrimSpace(filePath) == "" {
				return errors.New("usage: vraxter config apply-proposal --file SIGNED.json [--pubkey config_admin.pub]")
			}
			propRaw, err := os.ReadFile(filePath)
			if err != nil {
				return err
			}
			pubBytes, err := loadEd25519PublicKey(pubPath)
			if err != nil || len(pubBytes) != ed25519.PublicKeySize {
				return fmt.Errorf("load trusted config_admin public key: %w", err)
			}
			resp, err := cli.ApplySignedProposal(rCtx, &vraxterv1.ApplySignedProposalRequest{
				TenantId:         g.Tenant,
				VerticalId:       g.Vertical,
				ProposalJson:     propRaw,
				TrustedPubkeyHex: []string{hex.EncodeToString(pubBytes)},
			})
			if err != nil {
				return err
			}
			return printRawPrettyJSON(stdout, resp.GetVersionJson())
		}
	}
	return errors.New("unknown config subcommand")
}

func runApprovalSignLocal(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter approval sign", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var approvalID, decisionID, tenant, vertical, policyHash, execHash, actionHash, planHash, nonce, reqBy, approvedBy, decision, expiresAt, keyPath, outPath string
	fs.StringVar(&approvalID, "approval-id", "", "approval ticket ID")
	fs.StringVar(&decisionID, "decision-id", "", "ticket decision_id")
	fs.StringVar(&tenant, "tenant", "default", "tenant ID")
	fs.StringVar(&vertical, "vertical", "", "vertical ID")
	fs.StringVar(&policyHash, "policy-hash", "", "ticket policy_hash")
	fs.StringVar(&execHash, "exec-hash", "", "ticket execution_context_hash")
	fs.StringVar(&actionHash, "action-hash", "", "ticket action_hash")
	fs.StringVar(&planHash, "plan-hash", "", "optional execution plan_hash")
	fs.StringVar(&nonce, "nonce", "", "ticket nonce")
	fs.StringVar(&reqBy, "requested-by", "", "requester principal ID")
	fs.StringVar(&approvedBy, "approver", "", "approver principal ID")
	fs.StringVar(&decision, "decision", "approve", "approve|reject")
	fs.StringVar(&expiresAt, "expires-at", "", "ticket expires_at RFC3339Nano timestamp")
	fs.StringVar(&keyPath, "key", "", "approver personal Ed25519 private key file")
	fs.StringVar(&outPath, "out", "", "output SignedApprovalObject JSON file (optional, defaults to stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(approvalID) == "" || strings.TrimSpace(keyPath) == "" || strings.TrimSpace(approvedBy) == "" {
		return errors.New("usage: vraxter approval sign --approval-id ID --decision-id DID --action-hash H --requested-by REQ --approver USER --nonce N --policy-hash H --exec-hash H --expires-at TS --key FILE [--plan-hash H] [--out FILE]")
	}
	privBytes, err := loadEd25519PrivateKey(keyPath)
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		return fmt.Errorf("load approver Ed25519 key: %w", err)
	}
	defer zeroBytes(privBytes)

	signed, err := runtime.SignApprovalObject(ed25519.PrivateKey(privBytes), kernel.SignedApprovalObject{
		DomainSeparator:      kernel.ApprovalDomainSeparator,
		ApprovalID:           approvalID,
		DecisionID:           decisionID,
		TenantID:             tenant,
		VerticalID:           vertical,
		PolicyHash:           policyHash,
		ExecutionContextHash: execHash,
		ActionHash:           actionHash,
		PlanHash:             planHash,
		Nonce:                nonce,
		RequestedBy:          reqBy,
		ApprovedBy:           approvedBy,
		Decision:             kernel.ApprovalDecision(decision),
		ExpiresAt:            expiresAt,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(outPath) != "" {
		raw, _ := json.MarshalIndent(signed, "", "  ")
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			return err
		}
	}
	return printAnyJSON(stdout, signed)
}

func printRawPrettyJSON(w io.Writer, raw []byte) error {
	if len(raw) == 0 {
		_, err := fmt.Fprintln(w, "null")
		return err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		_, wErr := fmt.Fprintln(w, string(raw))
		return wErr
	}
	return printAnyJSON(w, v)
}
