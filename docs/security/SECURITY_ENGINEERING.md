# Vraxter Security Engineering & SSDLC Guide

**Version:** `v1.6.0` (Phase P3 — Validation & Production Readiness)

---

## 1. Secure Software Development Lifecycle (SSDLC)

Every commit and release across the 5 Vraxter repositories (`core`, `vraxter`, `sdks`, `ui`, `hub`) passes automated CI guardrails before merge or tag publication:

1. **Pure-Go Static Builds (`CGO_ENABLED=0`):** Eliminates C/C++ memory-safety vulnerabilities in the core binary and enables reproducible cross-compilation across `linux/amd64`, `linux/arm64`, `darwin/arm64`, and `windows/amd64`.
2. **Architectural Guardrails (CI-Enforced in `vraxter/core`):**
   - Every non-test, non-`.pb.go` Go file strictly `<= 350` lines (`cmd/vraxterctl/main.go <= 250` lines) to preserve auditability.
   - `pkg/kernel` strictly **Go stdlib-only** (zero external dependencies).
   - Zero `internal/*` imports from `pkg/*`, `cmd/*`, or `examples/*`.
   - Zero UI/TUI/Markdown dependencies permitted in `vraxter/core/go.mod`.
   - Protobuf schema discipline: `buf lint` + `buf breaking --against origin/main`.
3. **Static & Dynamic Verification:**
   - `go vet ./...` on every PR and platform.
   - `go test -race ./...` on Linux AMD64 reference runner, plus native test execution on Windows AMD64, Linux ARM64 (`ubuntu-24.04-arm`), and macOS ARM64 (`macos-14`).
   - Minimum **`>= 80%` statement coverage** enforced in CI on `vraxter/internal/cli` (currently `81.0%`; `internal/web` `85.0%`).
   - Static AST guardrail test on `vraxter/internal/web/bff.go` guaranteeing zero imports of `os`, `database/sql`, or `pkg/config`.
   - Compile-time chaos failpoints strictly gated behind `//go:build chaos` + `go tool nm` verification confirming **zero failpoint symbols** in production binaries.

---

## 2. Dependency Hygiene & Vulnerability Management

- Automated `govulncheck ./...` runs on every PR in CI across `core`, `vraxter`, and `sdks` targeting Go `1.26` patched stdlib (**0 open CVEs**).
- Minimal dependency graph: pure-Go SQLite (`modernc.org/sqlite`), Wazero (`github.com/tetratelabs/wazero`), gRPC/protobuf, CEL-Go, and YAML v3.
- Any dependency upgrade or CVE advisory triggers immediate patch release and offline-verified rebuild.

---

## 3. Supply Chain Integrity & Release Provenance

Every official release (`vraxter/core`, `vraxter/vraxter`, `vraxter/sdks`, `vraxter/hub`) publishes:
1. Reproducible `-trimpath` static binaries (`CGO_ENABLED=0`).
2. **CycloneDX 1.5 SBOM** (`*_sbom.cdx.json`).
3. **`SHA256SUMS.txt`** signed with:
   - **Offline Ed25519 signature (`SHA256SUMS.txt.sig`)** verifiable in air-gapped environments via `vraxter verify-release` (pinned pubkey `12d2347d6d87fd249395d99b9a099367330bcd57b1d0fa58ae2651dc2570e294`).
   - **Complementary Sigstore Cosign keyless bundle** (`SHA256SUMS.txt.sigstore.json`) for online transparency log verification.

---

## 4. Secure Coding & Diagnostic Rules

- **Fail-Closed Default:** Unknown roles, missing policies, corrupted DB/ledger, tampered AOT caches, unwritable audit sinks, invalid signatures, and unknown external effects ALWAYS fail closed.
- **Secret Handling:** Zero private keys or plaintext secrets in logs, errors, metrics, or `vraxter diag bundle` archives; ephemeral key buffers wiped via `zeroBytes()`.
- **Low-Cardinality Telemetry:** Prometheus `/metrics` strictly forbids `objective_id`, `session_id`, `principal_id`, `approval_id`, `operation_id`, `user_id`, and `nonce` labels.

---

## 5. Vulnerability Disclosure & Incident Response

- Security issues are triaged by severity (CVSS + operational blast radius):
  - **Critical / High:** Patch target <= 7 days; blocks production release promotion (**0 open Critical/High gate**).
  - **Medium:** Patch target <= 30 days.
  - **Low / Informational:** Tracked in backlog or formally documented as accepted residual risk with expiration review date.
- Every security fix ships with a permanent regression test (unit, adversarial, chaos, or fuzz corpus entry).
