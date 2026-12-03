package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/vraxter/ui/rpc"
	"github.com/vraxter/ui/tui"
)

func runTUI(ctx context.Context, g GlobalOptions, paths NodePaths, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter tui", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		operator string
		refresh  time.Duration
		noEmbed  bool
		localUDS string
		localAdr string
	)
	fs.StringVar(&operator, "operator", strings.TrimSpace(os.Getenv("VRAXTER_OPERATOR")), "operator display name in Hero card")
	fs.DurationVar(&refresh, "refresh", tui.DefaultRefreshInterval, "health/config refresh interval")
	fs.BoolVar(&noEmbed, "no-embed", false, "disable automatic in-process kernel startup when no local daemon is running")
	fs.StringVar(&localUDS, "uds", "", "override UDS socket path")
	fs.StringVar(&localAdr, "addr", "", "override TCP mTLS address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(localUDS) != "" {
		g.UDS = localUDS
	}
	if strings.TrimSpace(localAdr) != "" {
		g.Addr = localAdr
	}

	explicitRemote := strings.TrimSpace(g.UDS) != "" || strings.TrimSpace(g.Addr) != ""
	udsPath, mtlsAddr := g.resolveDialTarget(paths)

	var embedded *runningNode
	if !explicitRemote && mtlsAddr == "" && !isSocketAlive(udsPath) {
		if noEmbed || !paths.Initialized() {
			return fmt.Errorf("no running Vraxter daemon found at %s (run 'vraxter init --yes' first, start 'vraxter up', or pass --uds / --addr)", udsPath)
		}
		var d daemonConfig
		applyDaemonPathDefaults(&d, paths)
		fmt.Fprintf(stderr, "Starting embedded Vraxter Trust Kernel from %s...\n", paths.HomeDir)
		node, err := startNodeDaemon(ctx, d)
		if err != nil {
			return fmt.Errorf("auto-start embedded kernel: %w", err)
		}
		embedded = node
		defer func() { _ = embedded.Stop() }()
		if node.udsPath != "" {
			udsPath = node.udsPath
		}
		if g.Vertical == "" {
			g.Vertical = node.cfg.VerticalID
		}
		if g.Tenant == "" {
			g.Tenant = node.cfg.TenantID
		}
	}

	hasMTLS := mtlsAddr != "" || g.CA != "" || g.Cert != "" || g.Key != ""
	rawEndpoint := udsPath
	if mtlsAddr != "" {
		rawEndpoint = mtlsAddr
	}
	endpoint := normalizeUIEndpoint(rawEndpoint, hasMTLS)

	tenant := strings.TrimSpace(g.Tenant)
	if tenant == "" {
		tenant = rpc.DefaultTenantID
	}
	opts := tui.Options{
		Transport: rpc.Config{
			Endpoint: endpoint,
			Scope:    rpc.Scope{TenantID: tenant, VerticalID: g.Vertical},
			MTLS: rpc.MTLSConfig{
				CACertPath:     g.CA,
				ClientCertPath: g.Cert,
				ClientKeyPath:  g.Key,
				ServerName:     g.ServerName,
			},
		},
		OperatorName:    operator,
		RefreshInterval: refresh,
	}
	return tui.Run(ctx, opts)
}
