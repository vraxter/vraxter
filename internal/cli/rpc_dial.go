package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// GlobalOptions holds shared CLI transport & scope flags across subcommands.
type GlobalOptions struct {
	Home       string
	UDS        string
	Addr       string
	Cert       string
	Key        string
	CA         string
	ServerName string
	Tenant     string
	Vertical   string
	Timeout    time.Duration
}

func (g GlobalOptions) resolveDialTarget(paths NodePaths) (udsPath, mtlsAddr string) {
	if strings.TrimSpace(g.UDS) != "" {
		return strings.TrimSpace(g.UDS), ""
	}
	if strings.TrimSpace(g.Addr) != "" {
		return "", strings.TrimSpace(g.Addr)
	}
	if env := strings.TrimSpace(os.Getenv("VRAXTER_UDS")); env != "" {
		return env, ""
	}
	if env := strings.TrimSpace(os.Getenv("VRAXTER_ADDR")); env != "" {
		if strings.HasPrefix(env, "unix://") {
			return strings.TrimPrefix(env, "unix://"), ""
		}
		if strings.HasSuffix(strings.ToLower(env), ".sock") {
			return env, ""
		}
		return "", strings.TrimPrefix(env, "mtls://")
	}
	if cfgSock := configuredUDSSocketPath(paths.ConfigPath); cfgSock != "" {
		return cfgSock, ""
	}
	return paths.SocketPath, ""
}

func dialDaemon(g GlobalOptions, paths NodePaths) (*grpc.ClientConn, error) {
	callOpts := grpc.WithDefaultCallOptions(
		grpc.MaxCallRecvMsgSize(32<<20),
		grpc.MaxCallSendMsgSize(32<<20),
	)
	uds, addr := g.resolveDialTarget(paths)
	if uds != "" {
		return grpc.NewClient("passthrough:///unix",
			callOpts,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", uds)
			}),
		)
	}
	if addr == "" {
		return nil, errors.New("either --uds, --addr, or an initialized node at ~/.vraxter is required")
	}
	cert, err := tls.LoadX509KeyPair(g.Cert, g.Key)
	if err != nil {
		return nil, fmt.Errorf("load client keypair: %w", err)
	}
	caPEM, err := os.ReadFile(g.CA)
	if err != nil {
		return nil, fmt.Errorf("read CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("invalid CA PEM")
	}
	serverName := strings.TrimSpace(g.ServerName)
	if serverName == "" {
		serverName = "localhost"
	}
	creds := credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		ServerName:   serverName,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
	})
	return grpc.NewClient(addr, callOpts, grpc.WithTransportCredentials(creds))
}

func isSocketAlive(sockPath string) bool {
	if strings.TrimSpace(sockPath) == "" {
		return false
	}
	conn, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func normalizeUIEndpoint(raw string, hasMTLS bool) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "unix://") || strings.HasPrefix(trimmed, "mtls://") || trimmed == "bufconn" {
		return trimmed
	}
	isPath := strings.ContainsAny(trimmed, `/\`) || strings.HasSuffix(strings.ToLower(trimmed), ".sock")
	if isPath && !hasMTLS {
		slashed := strings.ReplaceAll(filepath.ToSlash(trimmed), `\`, "/")
		if !strings.HasPrefix(slashed, "/") {
			slashed = "/" + slashed
		}
		return "unix://" + slashed
	}
	return "mtls://" + trimmed
}

func printProtoJSON(w io.Writer, msg proto.Message, err error) error {
	if err != nil {
		return err
	}
	b, mErr := (protojson.MarshalOptions{
		Multiline:       true,
		Indent:          "  ",
		UseProtoNames:   true,
		EmitUnpopulated: false,
	}).Marshal(msg)
	if mErr != nil {
		return mErr
	}
	_, wErr := fmt.Fprintln(w, string(b))
	return wErr
}

func printAnyJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
