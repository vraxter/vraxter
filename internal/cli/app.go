package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"runtime"
	"time"
)

// BuildInfo carries version metadata injected at link time via -ldflags.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// Execute parses global flags and dispatches the unified vraxter CLI subcommand.
// Running bare `vraxter` (no subcommand) launches the Sophisticated Kernel TUI
// workstation (auto-attaching to the local daemon or starting an embedded node).
func Execute(ctx context.Context, info BuildInfo, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var g GlobalOptions
	fs.StringVar(&g.Home, "home", "", "Vraxter node home directory (default: $VRAXTER_HOME or ~/.vraxter)")
	fs.StringVar(&g.UDS, "uds", "", "Unix domain socket path (default: <home>/vraxterd.sock)")
	fs.StringVar(&g.Addr, "addr", "", "remote TCP mTLS 1.3 address (host:port)")
	fs.StringVar(&g.CA, "ca", "", "mTLS server CA PEM path")
	fs.StringVar(&g.Cert, "cert", "", "mTLS client certificate PEM path")
	fs.StringVar(&g.Key, "key", "", "mTLS client private key PEM path")
	fs.StringVar(&g.ServerName, "server-name", "localhost", "mTLS TLS server name")
	fs.StringVar(&g.Tenant, "tenant", "", "target tenant ID (default: configured tenant_id in config.yaml or default)")
	fs.StringVar(&g.Vertical, "vertical", "", "target vertical ID (default: configured vertical_id in config.yaml)")
	fs.DurationVar(&g.Timeout, "timeout", 30*time.Second, "RPC timeout")
	fs.Usage = func() { writeHelp(stderr, info) }

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	paths, err := ResolveNodePaths(g.Home)
	if err != nil {
		return err
	}
	g.Tenant, g.Vertical = resolveDefaultScope(paths, g.Tenant, g.Vertical)

	rem := fs.Args()
	if len(rem) == 0 {
		return runTUI(ctx, g, paths, nil, stderr)
	}

	cmd, subArgs := rem[0], rem[1:]
	switch cmd {
	case "help", "-h", "--help":
		writeHelp(stdout, info)
		return nil
	case "version", "-v", "--version":
		_, err := fmt.Fprintf(stdout, "vraxter %s (commit %s, built %s, %s/%s)\n",
			info.Version, info.Commit, info.Date, runtime.GOOS, runtime.GOARCH)
		return err
	case "init":
		return runInit(ctx, paths, subArgs, stdin, stdout, stderr)
	case "up", "daemon":
		return runDaemon(ctx, info, paths, subArgs, stdout, stderr)
	case "tui":
		return runTUI(ctx, g, paths, subArgs, stderr)
	case "skill":
		return runSkill(ctx, g, paths, subArgs, stdout, stderr)
	case "workflow":
		return runWorkflowCommand(ctx, g, paths, subArgs, stdout, stderr)
	case "objective":
		return runObjectiveCommand(ctx, g, paths, subArgs, stdout, stderr)
	case "evidence":
		return runEvidenceCommand(ctx, g, paths, subArgs, stdout, stderr)
	case "backup":
		return runBackupCommand(ctx, info, paths, subArgs, stdout, stderr)
	case "verify-release":
		return runVerifyRelease(subArgs, stdout, stderr)
	case "config":
		if len(subArgs) > 0 && (subArgs[0] == "validate" || subArgs[0] == "sign") {
			return runConfigLocal(paths, subArgs, stdout, stderr)
		}
		if len(subArgs) > 0 && (subArgs[0] == "history" || subArgs[0] == "diff" || subArgs[0] == "rollback" || subArgs[0] == "prepare" || subArgs[0] == "sign-proposal" || subArgs[0] == "apply-proposal") {
			return runConfigP2Command(ctx, g, paths, subArgs, stdout, stderr)
		}
		return runOpsCommand(ctx, cmd, g, paths, subArgs, stdout, stderr)
	case "admin":
		return runAdminCommand(ctx, g, paths, subArgs, stdout, stderr)
	case "vertical":
		return runVerticalCommand(paths, subArgs, stdout, stderr)
	case "mirror":
		return runMirrorCommand(subArgs, stdout, stderr)
	case "license":
		return runLicenseCommand(subArgs, stdout, stderr)
	case "doctor":
		return runDoctorCommand(paths, stdout)
	case "diag":
		return runDiagCommand(paths, info, subArgs, stdout, stderr)
	case "web":
		return runWebCommand(ctx, g, paths, subArgs, stdout, stderr)
	case "delegate":
		return runDelegateCommand(subArgs, stdout, stderr)
	case "iam":
		return runIAMCommand(subArgs, stdout, stderr)
	case "audit":
		if len(subArgs) > 0 && (subArgs[0] == "orphans" || subArgs[0] == "reconcile") {
			return runAuditLocalOrphans(ctx, info, g, paths, subArgs, stdout, stderr)
		}
		return runOpsCommand(ctx, cmd, g, paths, subArgs, stdout, stderr)
	case "approval":
		if len(subArgs) > 0 && subArgs[0] == "sign" {
			return runApprovalSignLocal(subArgs[1:], stdout, stderr)
		}
		return runOpsCommand(ctx, cmd, g, paths, subArgs, stdout, stderr)
	case "health", "status", "topo", "playbook", "session":
		return runOpsCommand(ctx, cmd, g, paths, subArgs, stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q (run 'vraxter help' for available commands)", cmd)
	}
}

func writeHelp(w io.Writer, info BuildInfo) {
	fmt.Fprintf(w, `═(●)═ Vraxter — Sovereign Execution Trust Kernel (%s)

Usage:
  vraxter [global flags] [command] [command flags]

Core Commands:
  (no command)    Launch the Sophisticated Kernel TUI (attaches to local daemon or starts embedded kernel)
  init            Bootstrap ~/.vraxter with Ed25519 keys, encrypted vault, and signed config.yaml
  up, daemon      Start the headless Trust Kernel gRPC daemon over UDS and/or mTLS 1.3
  tui             Launch the interactive TUI workstation explicitly
  skill           Manage & run verified WASM skills (search|install|list|inspect|load|run)
  workflow        Execute deterministic multi-step DAG workflows without LLM (run)
  objective       Manage persistent Objectives & capabilities (create|get|list|resume|abort|capabilities)
  evidence        Export or verify signed Evidence Bundles offline (export|verify)

Operations Commands:
  status, health  Check Trust Kernel health, Airgap posture, AuditLedger, and Cognitive Circuit
  audit           Verify Ed25519 chain, query entries, or reconcile orphans (verify|query|orphans|reconcile)
  backup          Create quiesced signed backups or restore with generation bump (create|restore)
  verify-release  Verify SHA256SUMS.txt + Ed25519 release signature offline (air-gap safe)
  topo            Query Blast Radius or upsert TopologyStore snapshots (blast|get|upsert)
  playbook        Search offline FTS5 runbooks or promote sessions (search|save|promote)
  session         Manage encrypted sessions & converse via CLI (list|create|get|ask)
  approval        Inspect, sign, and resolve HITL approval tickets (list|sign|approve|reject)
  config          Manage versioned & offline-signed config (get|validate|sign|history|diff|rollback|prepare|sign-proposal|apply-proposal)
  admin           Revoke principals/certs/keys/sessions & list revocations (revoke|revocations)
  vertical        Pack, verify, and install signed .vxvert verticals (pack|verify|install)
  mirror          Sync & verify air-gapped local artifact mirrors (sync|verify)
  license         Sign, inspect, and verify offline commercial licenses (sign|inspect|verify)
  doctor          Run local node security, config, key, and daemon diagnostics
  diag            Export sanitized zero-secret diagnostic bundle (bundle)
  web             Start the strictly gRPC-only Admin Web Console BFF
  delegate        Issue & verify attenuated cross-node delegations (issue|verify)
  iam             Generate emergency break-glass credentials during IdP outage (break-glass)
  version         Print build version and platform info

Global Flags:
  --home DIR      Node home directory (default: $VRAXTER_HOME or ~/.vraxter)
  --uds PATH      Connect via Unix domain socket (default: <home>/vraxterd.sock)
  --addr HOST     Connect via TCP mTLS 1.3 (requires --ca, --cert, --key)
  --tenant ID     Target tenant ID (default: config.yaml tenant_id or default)
  --vertical ID   Target vertical ID (default: config.yaml vertical_id)
  --timeout DUR   gRPC request timeout (default: 30s)

Quickstart:
  vraxter init --yes
  vraxter
`, info.Version)
}
