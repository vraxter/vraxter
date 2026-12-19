package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"google.golang.org/grpc"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
)

func runOpsCommand(ctx context.Context, cmd string, g GlobalOptions, paths NodePaths, args []string, stdout, stderr io.Writer) error {
	if cmd == "audit" && isAuditVerifyOffline(args) {
		return runAuditVerifyOffline(ctx, paths, args[1:], stdout, stderr)
	}
	conn, err := dialDaemon(g, paths)
	if err != nil {
		return err
	}
	defer conn.Close()

	rCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()

	switch cmd {
	case "health", "status":
		resp, err := vraxterv1.NewConfigServiceClient(conn).GetHealth(rCtx, &vraxterv1.GetHealthRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical,
		})
		return printProtoJSON(stdout, resp, err)
	case "config":
		if len(args) > 0 && args[0] != "get" {
			return errors.New("usage: vraxter config [get]")
		}
		resp, err := vraxterv1.NewConfigServiceClient(conn).GetConfig(rCtx, &vraxterv1.GetConfigRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical,
		})
		return printProtoJSON(stdout, resp, err)
	case "audit":
		return runAuditOps(rCtx, conn, g, args, stdout, stderr)
	case "topo":
		return runTopoOps(rCtx, conn, g, args, stdout, stderr)
	case "playbook":
		return runPlaybookOps(rCtx, conn, g, args, stdout, stderr)
	case "session":
		return runSessionOps(rCtx, conn, g, args, stdout, stderr)
	case "approval":
		return runApprovalOps(rCtx, conn, g, args, stdout, stderr)
	default:
		return fmt.Errorf("unknown ops command %q", cmd)
	}
}

func runAuditOps(ctx context.Context, conn *grpc.ClientConn, g GlobalOptions, args []string, stdout, stderr io.Writer) error {
	sub := "verify"
	rest := args
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	cli := vraxterv1.NewAuditServiceClient(conn)
	switch sub {
	case "verify":
		resp, err := cli.VerifyChain(ctx, &vraxterv1.VerifyChainRequest{TenantId: g.Tenant, VerticalId: g.Vertical})
		if pErr := printProtoJSON(stdout, resp, err); pErr != nil {
			return pErr
		}
		if !resp.GetValid() || !resp.GetDualSinkConsistent() {
			return fmt.Errorf("audit chain verification failed (broken_at_seq=%d): %s", resp.GetBrokenAtSeq(), resp.GetFailureReason())
		}
		return nil
	case "query":
		fs := flag.NewFlagSet("vraxter audit query", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var kind string
		var afterSeq uint64
		var limit int
		fs.StringVar(&kind, "kind", "", "audit event kind filter")
		fs.Uint64Var(&afterSeq, "after-seq", 0, "entries strictly after sequence")
		fs.IntVar(&limit, "limit", 25, "max entries")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resp, err := cli.QueryAudit(ctx, &vraxterv1.QueryAuditRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Kind: kind, AfterSeq: afterSeq, Limit: int32(limit),
		})
		return printProtoJSON(stdout, resp, err)
	default:
		return errors.New("usage: vraxter audit <verify | query [--kind K] [--after-seq N] [--limit N]>")
	}
}

func runTopoOps(ctx context.Context, conn *grpc.ClientConn, g GlobalOptions, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter topo <blast | get | upsert>")
	}
	cli := vraxterv1.NewTopologyServiceClient(conn)
	switch args[0] {
	case "blast":
		fs := flag.NewFlagSet("vraxter topo blast", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var depth int
		fs.IntVar(&depth, "depth", 3, "max traversal depth")
		pos, err := parseFlagsInterleaved(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) == 0 {
			return errors.New("usage: vraxter topo blast [--depth N] <root-node-id>")
		}
		resp, err := cli.QueryBlastRadius(ctx, &vraxterv1.QueryBlastRadiusRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, RootNodeId: pos[0], MaxDepth: int32(depth),
		})
		return printProtoJSON(stdout, resp, err)
	case "get":
		if len(args) < 2 {
			return errors.New("usage: vraxter topo get <node-id>")
		}
		resp, err := cli.GetNode(ctx, &vraxterv1.GetNodeRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, NodeId: args[1],
		})
		return printProtoJSON(stdout, resp, err)
	case "upsert":
		fs := flag.NewFlagSet("vraxter topo upsert", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var filePath, rawJSON string
		fs.StringVar(&filePath, "file", "", "topology snapshot JSON file")
		fs.StringVar(&rawJSON, "json", "", "inline topology snapshot JSON")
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
		var snap struct {
			Nodes []struct {
				NodeID        string          `json:"node_id"`
				Kind          string          `json:"kind"`
				ConfigHash    string          `json:"config_hash"`
				Attributes    json.RawMessage `json:"attributes"`
				ExposedPublic bool            `json:"exposed_public"`
			} `json:"nodes"`
			Edges []struct {
				SrcNodeID string `json:"src_node_id"`
				Relation  string `json:"relation"`
				DstNodeID string `json:"dst_node_id"`
			} `json:"edges"`
		}
		if err := json.Unmarshal(data, &snap); err != nil {
			return fmt.Errorf("parse topology JSON: %w", err)
		}
		req := &vraxterv1.UpsertSnapshotRequest{TenantId: g.Tenant, VerticalId: g.Vertical}
		for _, n := range snap.Nodes {
			req.Nodes = append(req.Nodes, &vraxterv1.AssetNode{
				NodeId: n.NodeID, Kind: n.Kind, ConfigHash: n.ConfigHash,
				AttributesJson: []byte(n.Attributes), ExposedPublic: n.ExposedPublic,
			})
		}
		for _, e := range snap.Edges {
			req.Edges = append(req.Edges, &vraxterv1.AssetEdge{
				SrcNodeId: e.SrcNodeID, Relation: e.Relation, DstNodeId: e.DstNodeID,
			})
		}
		resp, err := cli.UpsertSnapshot(ctx, req)
		return printProtoJSON(stdout, resp, err)
	default:
		return fmt.Errorf("unknown topo subcommand %q", args[0])
	}
}

func runPlaybookOps(ctx context.Context, conn *grpc.ClientConn, g GlobalOptions, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter playbook <search | save | promote>")
	}
	cli := vraxterv1.NewPlaybookServiceClient(conn)
	switch args[0] {
	case "search":
		fs := flag.NewFlagSet("vraxter playbook search", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var limit int
		fs.IntVar(&limit, "limit", 10, "max playbooks")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		resp, err := cli.SearchPlaybooks(ctx, &vraxterv1.SearchPlaybooksRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Query: strings.Join(fs.Args(), " "), Limit: int32(limit),
		})
		return printProtoJSON(stdout, resp, err)
	case "save":
		fs := flag.NewFlagSet("vraxter playbook save", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var title, resolution, tags string
		fs.StringVar(&title, "title", "", "playbook title")
		fs.StringVar(&resolution, "resolution", "", "verified resolution markdown")
		fs.StringVar(&tags, "tags", "", "comma-separated tags")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var tagList []string
		for _, t := range strings.Split(tags, ",") {
			if tr := strings.TrimSpace(t); tr != "" {
				tagList = append(tagList, tr)
			}
		}
		resp, err := cli.SavePlaybook(ctx, &vraxterv1.SavePlaybookRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Title: title, Resolution: resolution, Tags: tagList,
		})
		return printProtoJSON(stdout, resp, err)
	case "promote":
		fs := flag.NewFlagSet("vraxter playbook promote", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var title, resolution, tags string
		fs.StringVar(&title, "title", "", "playbook title")
		fs.StringVar(&resolution, "resolution", "", "optional resolution override")
		fs.StringVar(&tags, "tags", "", "comma-separated tags")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: vraxter playbook promote [--title T] [--tags a,b] <session-id>")
		}
		var tagList []string
		for _, t := range strings.Split(tags, ",") {
			if tr := strings.TrimSpace(t); tr != "" {
				tagList = append(tagList, tr)
			}
		}
		resp, err := cli.PromoteSession(ctx, &vraxterv1.PromoteSessionRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, SessionId: fs.Arg(0),
			Title: title, Tags: tagList, ResolutionOverride: resolution,
		})
		return printProtoJSON(stdout, resp, err)
	default:
		return fmt.Errorf("unknown playbook subcommand %q", args[0])
	}
}

func runSessionOps(ctx context.Context, conn *grpc.ClientConn, g GlobalOptions, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: vraxter session <list | create | get | ask>")
	}
	cli := vraxterv1.NewSessionServiceClient(conn)
	switch args[0] {
	case "list":
		resp, err := cli.ListSessions(ctx, &vraxterv1.ListSessionsRequest{TenantId: g.Tenant, VerticalId: g.Vertical})
		return printProtoJSON(stdout, resp, err)
	case "create":
		title := strings.Join(args[1:], " ")
		if title == "" {
			title = "CLI Session"
		}
		resp, err := cli.CreateSession(ctx, &vraxterv1.CreateSessionRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, Title: title,
		})
		return printProtoJSON(stdout, resp, err)
	case "get":
		if len(args) < 2 {
			return errors.New("usage: vraxter session get <session-id>")
		}
		resp, err := cli.GetSession(ctx, &vraxterv1.GetSessionRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, SessionId: args[1],
		})
		return printProtoJSON(stdout, resp, err)
	case "ask":
		fs := flag.NewFlagSet("vraxter session ask", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var sessionID, planMode string
		fs.StringVar(&sessionID, "session", "", "optional existing session ID")
		fs.StringVar(&planMode, "plan-mode", "auto", "plan mode (auto|smart|plan_first)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		msg := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(msg) == "" {
			return errors.New("usage: vraxter session ask [--session ID] [--plan-mode auto|plan_first] <message>")
		}
		resp, err := cli.Converse(ctx, &vraxterv1.ConverseRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, SessionId: sessionID, Message: msg, PlanMode: planMode,
		})
		return printProtoJSON(stdout, resp, err)
	default:
		return fmt.Errorf("unknown session subcommand %q", args[0])
	}
}

func runApprovalOps(ctx context.Context, conn *grpc.ClientConn, g GlobalOptions, args []string, stdout, stderr io.Writer) error {
	sub := "list"
	rest := args
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	cli := vraxterv1.NewApprovalServiceClient(conn)
	switch sub {
	case "list":
		resp, err := cli.ListPending(ctx, &vraxterv1.ListPendingRequest{TenantId: g.Tenant, VerticalId: g.Vertical})
		return printProtoJSON(stdout, resp, err)
	case "approve", "reject":
		fs := flag.NewFlagSet("vraxter approval "+sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		var nonce, reason, signedFile string
		fs.StringVar(&nonce, "nonce", "", "cryptographic approval nonce")
		fs.StringVar(&reason, "reason", "resolved via vraxter CLI", "audit reason")
		fs.StringVar(&signedFile, "signed-approval", "", "optional personal Ed25519 SignedApprovalObject JSON path")
		pos, err := parseFlagsInterleaved(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) == 0 || strings.TrimSpace(nonce) == "" {
			return fmt.Errorf("usage: vraxter approval %s --nonce NONCE [--reason R] [--signed-approval FILE] <approval-id>", sub)
		}
		var signedRaw []byte
		if strings.TrimSpace(signedFile) != "" {
			var rErr error
			signedRaw, rErr = os.ReadFile(signedFile)
			if rErr != nil {
				return fmt.Errorf("read signed approval: %w", rErr)
			}
		}
		resp, err := cli.ResolveApproval(ctx, &vraxterv1.ResolveApprovalRequest{
			TenantId: g.Tenant, VerticalId: g.Vertical, ApprovalId: pos[0],
			Nonce: nonce, Decision: sub, Reason: reason, SignedApprovalJson: signedRaw,
		})
		return printProtoJSON(stdout, resp, err)
	default:
		return errors.New("usage: vraxter approval <list | approve | reject>")
	}
}
