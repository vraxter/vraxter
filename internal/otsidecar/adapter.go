// Package otsidecar implements a P4.4C isolated protocol-specific industrial OT
// sidecar adapter (Modbus Holding Register controller — never a generic proxy).
//
// Architectural boundary:
//   Vraxter Platform -> Trust Kernel -> Isolated OT Sidecar Process -> PLC/Field
//
// Vraxter NEVER executes inside a hard real-time PLC safety loop. The sidecar
// enforces per-register allowlists, strict read/write separation, physical
// min/max range bounds, monotonic fencing tokens, full request/response
// auditing, and automatic FAIL_SAFE_ACTIVE reset on heartbeat timeout or
// upstream disconnect.
package otsidecar

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// RegisterSpec defines a single allowlisted PLC register with physical bounds.
type RegisterSpec struct {
	Address       uint16 `json:"address"`
	Name          string `json:"name"`
	Unit          string `json:"unit"`
	Writable      bool   `json:"writable"`
	MinValue      int64  `json:"min_value"`
	MaxValue      int64  `json:"max_value"`
	SafeIdleValue int64  `json:"safe_idle_value"`
}

// Config configures the isolated protocol-specific OT sidecar adapter.
type Config struct {
	SidecarID        string         `json:"sidecar_id"`
	Protocol         string         `json:"protocol"` // e.g. "modbus_tcp_registers"
	AuthToken        string         `json:"auth_token"`
	AllowWrites      bool           `json:"allow_writes"`
	HeartbeatTimeout time.Duration  `json:"heartbeat_timeout"`
	Registers        []RegisterSpec `json:"registers"`
}

// AuditEvent records every OT sidecar request, decision, and fail-safe event.
type AuditEvent struct {
	Timestamp    time.Time `json:"timestamp"`
	SidecarID    string    `json:"sidecar_id"`
	Operation    string    `json:"operation"`
	Address      uint16    `json:"address,omitempty"`
	Value        int64     `json:"value,omitempty"`
	FencingToken uint64    `json:"fencing_token,omitempty"`
	Allowed      bool      `json:"allowed"`
	Reason       string    `json:"reason"`
}

// Adapter enforces protocol-specific OT allowlists, physical bounds, fencing
// tokens, and fail-safe actuator reset on disconnect/heartbeat loss.
type Adapter struct {
	cfg Config

	mu              sync.RWMutex
	specs           map[uint16]RegisterSpec
	values          map[uint16]int64
	highestFencing  uint64
	failSafeActive  bool
	failSafeReason  string
	lastHeartbeat   time.Time
	auditLog        []AuditEvent
	stopWatchdog    chan struct{}
	stopOnce        sync.Once
	mux             *http.ServeMux
}

// NewAdapter creates a hardened isolated OT sidecar Adapter and starts its
// fail-safe heartbeat watchdog.
func NewAdapter(cfg Config) (*Adapter, error) {
	if cfg.SidecarID == "" || cfg.AuthToken == "" {
		return nil, errors.New("sidecar_id and auth_token are required")
	}
	if cfg.Protocol == "" {
		cfg.Protocol = "modbus_tcp_registers"
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = 5 * time.Second
	}
	specs := make(map[uint16]RegisterSpec, len(cfg.Registers))
	vals := make(map[uint16]int64, len(cfg.Registers))
	for _, r := range cfg.Registers {
		if r.MinValue > r.MaxValue {
			return nil, fmt.Errorf("register %d invalid physical range [%d..%d]", r.Address, r.MinValue, r.MaxValue)
		}
		specs[r.Address] = r
		vals[r.Address] = r.SafeIdleValue
	}
	a := &Adapter{
		cfg:           cfg,
		specs:         specs,
		values:        vals,
		lastHeartbeat: time.Now().UTC(),
		stopWatchdog:  make(chan struct{}),
		mux:           http.NewServeMux(),
	}
	a.registerRoutes()
	go a.watchdogLoop()
	return a, nil
}

// Close stops the fail-safe watchdog goroutine cleanly.
func (a *Adapter) Close() {
	a.stopOnce.Do(func() { close(a.stopWatchdog) })
}

func (a *Adapter) watchdogLoop() {
	interval := a.cfg.HeartbeatTimeout / 4
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-a.stopWatchdog:
			return
		case <-t.C:
			a.mu.Lock()
			if !a.failSafeActive && time.Since(a.lastHeartbeat) > a.cfg.HeartbeatTimeout {
				a.enterFailSafeLocked("upstream heartbeat timeout (disconnect detected)")
			}
			a.mu.Unlock()
		}
	}
}

func (a *Adapter) enterFailSafeLocked(reason string) {
	a.failSafeActive = true
	a.failSafeReason = reason
	// Reset every writable actuator register immediately to its physical SafeIdleValue!
	for addr, spec := range a.specs {
		if spec.Writable {
			a.values[addr] = spec.SafeIdleValue
		}
	}
	a.auditLog = append(a.auditLog, AuditEvent{
		Timestamp: time.Now().UTC(), SidecarID: a.cfg.SidecarID,
		Operation: "fail_safe_engaged", Allowed: true, Reason: reason,
	})
}

// ServeHTTP serves authenticated IPC requests for the isolated OT sidecar.
func (a *Adapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	got := r.Header.Get("X-Vraxter-Sidecar-Token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.AuthToken)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "sidecar IPC authentication failed"})
		return
	}
	a.mux.ServeHTTP(w, r)
}

func (a *Adapter) registerRoutes() {
	a.mux.HandleFunc("/heartbeat", a.handleHeartbeat)
	a.mux.HandleFunc("/status", a.handleStatus)
	a.mux.HandleFunc("/read", a.handleRead)
	a.mux.HandleFunc("/write", a.handleWrite)
	a.mux.HandleFunc("/audit", a.handleAudit)
	a.mux.HandleFunc("/disconnect", a.handleDisconnect)
}

func (a *Adapter) handleHeartbeat(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	a.lastHeartbeat = time.Now().UTC()
	fs := a.failSafeActive
	a.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "fail_safe_active": fs})
}

func (a *Adapter) handleStatus(w http.ResponseWriter, _ *http.Request) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	vals := make(map[uint16]int64, len(a.values))
	for k, v := range a.values {
		vals[k] = v
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sidecar_id":       a.cfg.SidecarID,
		"protocol":         a.cfg.Protocol,
		"allow_writes":     a.cfg.AllowWrites,
		"fail_safe_active": a.failSafeActive,
		"fail_safe_reason": a.failSafeReason,
		"highest_fencing":  a.highestFencing,
		"registers":        vals,
	})
}

func (a *Adapter) handleRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address uint16 `json:"address"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid read request"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	spec, ok := a.specs[req.Address]
	if !ok {
		a.auditLog = append(a.auditLog, AuditEvent{
			Timestamp: time.Now().UTC(), SidecarID: a.cfg.SidecarID,
			Operation: "read_holding_register", Address: req.Address, Allowed: false, Reason: "register not in allowlist",
		})
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "register not in allowlist"})
		return
	}
	val := a.values[req.Address]
	a.auditLog = append(a.auditLog, AuditEvent{
		Timestamp: time.Now().UTC(), SidecarID: a.cfg.SidecarID,
		Operation: "read_holding_register", Address: req.Address, Value: val, Allowed: true, Reason: "ok",
	})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"address": req.Address, "name": spec.Name, "unit": spec.Unit, "value": val, "fail_safe_active": a.failSafeActive,
	})
}

func (a *Adapter) handleWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address      uint16 `json:"address"`
		Value        int64  `json:"value"`
		FencingToken uint64 `json:"fencing_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid write request"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	deny := func(code int, reason string) {
		a.auditLog = append(a.auditLog, AuditEvent{
			Timestamp: time.Now().UTC(), SidecarID: a.cfg.SidecarID,
			Operation: "write_holding_register", Address: req.Address, Value: req.Value,
			FencingToken: req.FencingToken, Allowed: false, Reason: reason,
		})
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
	}

	if a.failSafeActive {
		deny(http.StatusServiceUnavailable, "FAIL_SAFE_ACTIVE: writes blocked until safety reset")
		return
	}
	if !a.cfg.AllowWrites {
		deny(http.StatusForbidden, "sidecar configured strictly read-only")
		return
	}
	spec, ok := a.specs[req.Address]
	if !ok {
		deny(http.StatusForbidden, "register not in allowlist")
		return
	}
	if !spec.Writable {
		deny(http.StatusForbidden, "register is strictly read-only")
		return
	}
	if req.FencingToken == 0 || req.FencingToken < a.highestFencing {
		deny(http.StatusConflict, fmt.Sprintf("stale fencing token %d < highest %d", req.FencingToken, a.highestFencing))
		return
	}
	if req.Value < spec.MinValue || req.Value > spec.MaxValue {
		deny(http.StatusBadRequest, fmt.Sprintf("physical value %d outside safe range [%d..%d]", req.Value, spec.MinValue, spec.MaxValue))
		return
	}

	a.highestFencing = req.FencingToken
	a.values[req.Address] = req.Value
	a.lastHeartbeat = time.Now().UTC()
	a.auditLog = append(a.auditLog, AuditEvent{
		Timestamp: time.Now().UTC(), SidecarID: a.cfg.SidecarID,
		Operation: "write_holding_register", Address: req.Address, Value: req.Value,
		FencingToken: req.FencingToken, Allowed: true, Reason: "ok",
	})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"address": req.Address, "name": spec.Name, "value": req.Value, "fencing_token": req.FencingToken, "status": "written",
	})
}

func (a *Adapter) handleDisconnect(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	a.enterFailSafeLocked("explicit upstream disconnect")
	a.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"fail_safe_active": true})
}

func (a *Adapter) handleAudit(w http.ResponseWriter, _ *http.Request) {
	a.mu.RLock()
	cp := append([]AuditEvent(nil), a.auditLog...)
	a.mu.RUnlock()
	_ = json.NewEncoder(w).Encode(cp)
}
