package otsidecar

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOTSidecar_Allowlist_ReadWriteSep_PhysicalBounds_Fencing_AndFailSafeOnDisconnect(t *testing.T) {
	a, err := NewAdapter(Config{
		SidecarID:        "ot-plc-01",
		Protocol:         "modbus_tcp_registers",
		AuthToken:        "ipc-secret-token",
		AllowWrites:      true,
		HeartbeatTimeout: 180 * time.Millisecond,
		Registers: []RegisterSpec{
			{Address: 100, Name: "boiler_temp_c", Unit: "C", Writable: false, MinValue: 0, MaxValue: 200, SafeIdleValue: 65},
			{Address: 200, Name: "cooling_valve_pct", Unit: "%", Writable: true, MinValue: 0, MaxValue: 100, SafeIdleValue: 0},
		},
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	defer a.Close()

	call := func(path, body, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		if tok != "" {
			req.Header.Set("X-Vraxter-Sidecar-Token", tok)
		}
		rec := httptest.NewRecorder()
		a.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated IPC MUST fail with 401.
	if r := call("/read", `{"address":100}`, "wrong"); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad IPC token, got %d", r.Code)
	}

	// 2. Allowlisted read succeeds; non-allowlisted register rejected with 403.
	if r := call("/read", `{"address":100}`, "ipc-secret-token"); r.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowlisted read, got %d %s", r.Code, r.Body.String())
	}
	if r := call("/read", `{"address":999}`, "ipc-secret-token"); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-allowlisted register, got %d", r.Code)
	}

	// 3. Strict Read/Write separation: writing to read-only register 100 rejected with 403.
	if r := call("/write", `{"address":100,"value":80,"fencing_token":1}`, "ipc-secret-token"); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 writing read-only register, got %d", r.Code)
	}

	// 4. Physical parameter bounds: value 150 > MaxValue 100 rejected fail-closed with 400!
	if r := call("/write", `{"address":200,"value":150,"fencing_token":1}`, "ipc-secret-token"); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on out-of-range physical value, got %d", r.Code)
	}

	// 5. Valid write with FencingToken=2 succeeds; stale FencingToken=1 rejected with 409!
	if r := call("/write", `{"address":200,"value":55,"fencing_token":2}`, "ipc-secret-token"); r.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid write, got %d %s", r.Code, r.Body.String())
	}
	if r := call("/write", `{"address":200,"value":40,"fencing_token":1}`, "ipc-secret-token"); r.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale fencing token, got %d", r.Code)
	}

	// 6. Fail-safe on heartbeat timeout (simulated upstream disconnect):
	// Wait past 180ms timeout -> actuator 200 MUST automatically return to SafeIdleValue (0) and block writes!
	time.Sleep(300 * time.Millisecond)
	stRec := call("/status", `{}`, "ipc-secret-token")
	var st struct {
		FailSafeActive bool             `json:"fail_safe_active"`
		Registers      map[uint16]int64 `json:"registers"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if !st.FailSafeActive || st.Registers[200] != 0 {
		t.Fatalf("FAIL-SAFE VIOLATION: expected fail_safe_active=true and valve=0, got %+v", st)
	}
	if r := call("/write", `{"address":200,"value":25,"fencing_token":3}`, "ipc-secret-token"); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 blocking writes during FAIL_SAFE_ACTIVE, got %d", r.Code)
	}

	// 7. Full request/response audit log recorded inside sidecar.
	audRec := call("/audit", `{}`, "ipc-secret-token")
	var events []AuditEvent
	_ = json.Unmarshal(audRec.Body.Bytes(), &events)
	if len(events) < 7 {
		t.Fatalf("expected >=7 audited OT events, got %d", len(events))
	}
}
