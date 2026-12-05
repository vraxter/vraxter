# ADR-P4.4A: Runtime & ABI Extensibility (WASI Preview 1 + Versioned Capability Bus + Isolated Sidecars vs WASI Component Model / WIT)

**Status:** Accepted (`v1.7.0`)  
**Context:** P4.4A requires evaluating WASI Component Model / WIT against Vraxter's pure-Go (`CGO_ENABLED=0`) Wazero sandbox without introducing implicit capabilities or CGo/Rust host runtime dependencies.

---

## Decision

1. **Keep WASI Preview 1 (`wasm32-wasip1`) + strict `wasmcheck` import allowlist + bytecode `fuel_rewrite` as the mandatory WASM Skill ABI** for all in-sandbox skills (Go, TinyGo, and Rust `vraxter-sdk`).
2. **Do NOT adopt WASI Component Model / WIT inside `vraxter/core` at `v1.7.0`**, because:
   - Wazero (`CGO_ENABLED=0` pure Go) does not yet provide stable, production-audited Component Model / WIT host support without introducing external CGo/Rust FFI runtimes (`wasmtime-go`), which would violate Vraxter's pure-Go memory-safety and reproducible static-build invariants.
   - All current operational multi-language skill needs (structured JSON envelopes, deterministic schemas, typed DAG `FieldMapping`, and zero-dependency Go/Rust SDKs) are cleanly solved by **versioned capability contracts over WASI Preview 1**.
3. **Use Isolated Protocol-Specific IPC Sidecars (`cmd/vraxter-ot-sidecar`) for stateful or hardware/OT protocols** (Modbus, OPC UA, MQTT, CAN):
   - Runs in a dedicated OS process outside the Trust Kernel and outside hard real-time PLC safety loops.
   - Enforces authenticated IPC, per-operation allowlists, read/write separation, physical range bounds, monotonic fencing tokens, and automatic fail-safe on disconnect.

## Re-Evaluation Trigger

Re-evaluate WASI Component Model / WIT **only** when a pure-Go (`CGO_ENABLED=0`) Wazero release provides audited Component Model support AND a concrete skill requirement cannot be expressed cleanly via versioned JSON/capability contracts or isolated sidecars.
