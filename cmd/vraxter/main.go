// Command vraxter is the single unified sovereign Trust Kernel binary
// combining node bootstrap (init), headless daemon (up), operator TUI
// workstation (tui), signed Hub skill management (skill), and gRPC ops CLI.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/vraxter/vraxter/internal/cli"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	info := cli.BuildInfo{Version: version, Commit: commit, Date: date}
	if err := cli.Execute(ctx, info, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "vraxter error: %v\n", err)
		os.Exit(1)
	}
}
