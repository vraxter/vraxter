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
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func runSkillRun(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter skill run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var inputJSON, inputFile, evidenceOut, idempKey string
	var secrets stringListFlag
	fs.StringVar(&inputJSON, "input", "{}", "inline JSON input payload")
	fs.StringVar(&inputFile, "input-file", "", "JSON input file path")
	fs.Var(&secrets, "secret", "repeatable secret reference name")
	fs.StringVar(&idempKey, "idempotency-key", "", "optional idempotency key")
	fs.StringVar(&evidenceOut, "evidence-out", "", "optional path to write signed EvidenceBundle JSON")
	pos, err := parseFlagsInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New("usage: vraxter skill run [--input JSON | --input-file FILE] [--evidence-out FILE] <skill-name>")
	}
	skillName := pos[0]
	payload := []byte(inputJSON)
	if strings.TrimSpace(inputFile) != "" {
		var err error
		if payload, err = os.ReadFile(inputFile); err != nil {
			return err
		}
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()

	resp, err := vraxterv1.NewSkillServiceClient(conn).ExecuteSkill(rCtx, &vraxterv1.ExecuteSkillRequest{
		TenantId: g.Tenant, VerticalId: g.Vertical, SkillName: skillName,
		InputJson: payload, SecretRefs: secrets, IdempotencyKey: idempKey,
	})
	if err != nil {
		return err
	}
	return emitObjectiveResultJSON(resp.GetResultJson(), evidenceOut, stdout)
}

func runWorkflowCommand(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "run" {
		return errors.New("usage: vraxter workflow run --file WORKFLOW.json [--evidence-out FILE]")
	}
	fs := flag.NewFlagSet("vraxter workflow run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var filePath, rawJSON, evidenceOut string
	fs.StringVar(&filePath, "file", "", "workflow Objective/DAG JSON file path")
	fs.StringVar(&rawJSON, "json", "", "inline workflow JSON spec")
	fs.StringVar(&evidenceOut, "evidence-out", "", "optional path to write signed EvidenceBundle JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	data := []byte(rawJSON)
	if strings.TrimSpace(filePath) != "" {
		var err error
		if data, err = os.ReadFile(filePath); err != nil {
			return err
		}
	}
	if len(data) == 0 {
		return errors.New("usage: vraxter workflow run --file WORKFLOW.json [--evidence-out FILE]")
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()

	resp, err := vraxterv1.NewObjectiveServiceClient(conn).CreateObjective(rCtx, &vraxterv1.CreateObjectiveRequest{
		TenantId: g.Tenant, VerticalId: g.Vertical, SpecJson: data,
	})
	if err != nil {
		return err
	}
	return emitObjectiveResultJSON(resp.GetResultJson(), evidenceOut, stdout)
}

func runObjectiveCommand(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter objective <create | get | list | resume | abort | capabilities>")
	}
	sub, rest := args[0], args[1:]
	if sub == "create" {
		return runWorkflowCommand(ctx, g, paths, append([]string{"run"}, rest...), stdout, stderr)
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()
	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	cli := vraxterv1.NewObjectiveServiceClient(conn)

	switch sub {
	case "get":
		if len(rest) == 0 {
			return errors.New("usage: vraxter objective get <objective-id>")
		}
		resp, err := cli.GetObjective(rCtx, &vraxterv1.GetObjectiveRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, ObjectiveId: rest[0],
		})
		if err != nil {
			return err
		}
		return emitObjectiveResultJSON(resp.GetResultJson(), "", stdout)
	case "list":
		fs := flag.NewFlagSet("vraxter objective list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var status string
		var limit int
		fs.StringVar(&status, "status", "", "optional objective status filter")
		fs.IntVar(&limit, "limit", 25, "max objectives")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resp, err := cli.ListObjectives(rCtx, &vraxterv1.ListObjectivesRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Status: status, Limit: int32(limit),
		})
		if err != nil {
			return err
		}
		return writePrettyRawJSON(stdout, resp.GetObjectivesJson())
	case "resume":
		fs := flag.NewFlagSet("vraxter objective resume", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var evidenceOut string
		fs.StringVar(&evidenceOut, "evidence-out", "", "optional path to write signed EvidenceBundle JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: vraxter objective resume [--evidence-out FILE] <objective-id>")
		}
		resp, err := cli.ResumeObjective(rCtx, &vraxterv1.ResumeObjectiveRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, ObjectiveId: fs.Arg(0),
		})
		if err != nil {
			return err
		}
		return emitObjectiveResultJSON(resp.GetResultJson(), evidenceOut, stdout)
	case "abort":
		fs := flag.NewFlagSet("vraxter objective abort", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var reason, evidenceOut string
		fs.StringVar(&reason, "reason", "aborted via vraxter CLI", "abort reason")
		fs.StringVar(&evidenceOut, "evidence-out", "", "optional path to write signed EvidenceBundle JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: vraxter objective abort [--reason TEXT] [--evidence-out FILE] <objective-id>")
		}
		resp, err := cli.AbortObjective(rCtx, &vraxterv1.AbortObjectiveRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, ObjectiveId: fs.Arg(0), Reason: reason,
		})
		if err != nil {
			return err
		}
		return emitObjectiveResultJSON(resp.GetResultJson(), evidenceOut, stdout)
	case "capabilities":
		resp, err := cli.ListCapabilities(rCtx, &vraxterv1.ListCapabilitiesRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical,
		})
		if err != nil {
			return err
		}
		return writePrettyRawJSON(stdout, resp.GetCapabilitiesJson())
	default:
		return fmt.Errorf("unknown objective subcommand %q", sub)
	}
}

func runEvidenceCommand(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter evidence <export | verify>")
	}
	switch args[0] {
	case "export":
		fs := flag.NewFlagSet("vraxter evidence export", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var outPath string
		fs.StringVar(&outPath, "out", "", "optional file path to save signed EvidenceBundle JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: vraxter evidence export [--out FILE] <objective-id>")
		}
		conn, err := dialDaemon(g, paths)
		if err != nil {
			return err
		}
		defer conn.Close()
		rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
		defer cancel()
		resp, err := vraxterv1.NewObjectiveServiceClient(conn).ExportEvidence(rCtx, &vraxterv1.ExportEvidenceRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, ObjectiveId: fs.Arg(0),
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(outPath) != "" {
			if err := atomicWriteFile(outPath, append(resp.GetBundleJson(), '\n'), 0o600); err != nil {
				return err
			}
		}
		return writePrettyRawJSON(stdout, resp.GetBundleJson())

	case "verify":
		fs := flag.NewFlagSet("vraxter evidence verify", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var filePath, pubSpec string
		fs.StringVar(&filePath, "file", "", "path to EvidenceBundle JSON file (required)")
		fs.StringVar(&pubSpec, "pubkey", "", "trusted Ed25519 audit public key (hex or file; defaults to deriving from <home>/audit.key)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(filePath) == "" && fs.NArg() > 0 {
			filePath = fs.Arg(0)
		}
		if strings.TrimSpace(filePath) == "" {
			return errors.New("usage: vraxter evidence verify --file BUNDLE.json [--pubkey HEX_OR_FILE]")
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		var bundle kernel.EvidenceBundle
		if err := json.Unmarshal(raw, &bundle); err != nil {
			return fmt.Errorf("parse evidence bundle: %w", err)
		}
		var pub ed25519.PublicKey
		if strings.TrimSpace(pubSpec) != "" {
			pub, err = loadEd25519PublicKey(pubSpec)
			if err != nil {
				return err
			}
		} else if ak, kErr := loadEd25519PrivateKey(paths.AuditKeyPath); kErr == nil && len(ak) > 0 {
			pub = ak.Public().(ed25519.PublicKey)
			zeroBytes(ak)
		} else {
			return errors.New("--pubkey is required when <home>/audit.key is not present")
		}
		if err := runtime.VerifyEvidenceBundle(bundle, []ed25519.PublicKey{pub}); err != nil {
			return err
		}
		return printAnyJSON(stdout, map[string]any{
			"valid":           true,
			"bundle_id":       bundle.BundleID,
			"objective_id":    bundle.ObjectiveID,
			"final_status":    bundle.FinalStatus,
			"assurance_level": bundle.AssuranceLevel,
			"plans_count":     len(bundle.Plans),
			"nodes_count":     len(bundle.Nodes),
			"signer_pubkey":   hex.EncodeToString(pub),
		})
	default:
		return fmt.Errorf("unknown evidence subcommand %q (expected: export, verify)", args[0])
	}
}

func emitObjectiveResultJSON(raw []byte, evidenceOut string, stdout io.Writer) error {
	if strings.TrimSpace(evidenceOut) != "" {
		var parsed kernel.ObjectiveRunResult
		if err := json.Unmarshal(raw, &parsed); err == nil && parsed.Evidence != nil {
			evBytes, _ := json.MarshalIndent(parsed.Evidence, "", "  ")
			if err := atomicWriteFile(evidenceOut, append(evBytes, '\n'), 0o600); err != nil {
				return err
			}
		}
	}
	return writePrettyRawJSON(stdout, raw)
}

func writePrettyRawJSON(w io.Writer, raw []byte) error {
	var anyVal any
	if err := json.Unmarshal(raw, &anyVal); err != nil {
		_, wErr := fmt.Fprintln(w, string(raw))
		return wErr
	}
	return printAnyJSON(w, anyVal)
}
