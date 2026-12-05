package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vraxter/vraxter/internal/otsidecar"
)

func main() {
	var listenAddr, sidecarID, token string
	var allowWrites bool
	var hbTimeout time.Duration
	flag.StringVar(&listenAddr, "listen", "127.0.0.1:19100", "loopback IPC listen address")
	flag.StringVar(&sidecarID, "id", "ot-modbus-01", "isolated sidecar identity")
	flag.StringVar(&token, "token", "", "mandatory IPC authentication token")
	flag.BoolVar(&allowWrites, "allow-writes", false, "enable write operations on writable registers (default read-only)")
	flag.DurationVar(&hbTimeout, "heartbeat-timeout", 5*time.Second, "fail-safe disconnect timeout")
	flag.Parse()

	if token == "" {
		fmt.Fprintln(os.Stderr, "error: --token is required for authenticated OT sidecar IPC")
		os.Exit(2)
	}
	adapter, err := otsidecar.NewAdapter(otsidecar.Config{
		SidecarID:        sidecarID,
		Protocol:         "modbus_tcp_registers",
		AuthToken:        token,
		AllowWrites:      allowWrites,
		HeartbeatTimeout: hbTimeout,
		Registers: []otsidecar.RegisterSpec{
			{Address: 100, Name: "boiler_temp_c", Unit: "C", Writable: false, MinValue: 0, MaxValue: 200, SafeIdleValue: 62},
			{Address: 200, Name: "cooling_valve_pct", Unit: "%", Writable: true, MinValue: 0, MaxValue: 100, SafeIdleValue: 0},
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init sidecar: %v\n", err)
		os.Exit(1)
	}
	defer adapter.Close()

	srv := &http.Server{Addr: listenAddr, Handler: adapter, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shCtx)
		cancel()
	}()

	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"status": "listening", "sidecar_id": sidecarID, "addr": listenAddr, "allow_writes": allowWrites,
	})
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "sidecar error: %v\n", err)
		os.Exit(1)
	}
}
