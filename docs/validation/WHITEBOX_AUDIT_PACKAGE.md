# Independent White-Box Security Audit Readiness Package (P3.6)

**Target Release:** `vraxter/core v1.6.0` · `vraxter/vraxter v1.6.0` · `vraxter/sdks v1.1.0`  
**Build Profile:** Pure Go (`CGO_ENABLED=0`), Go `1.26.x`, reproducible `-trimpath` static binaries.

---

## 1. Auditor Handoff Bundle

Everything an independent third-party white-box auditor & pentest team needs to audit Vraxter without friction:

| Artifact | Location |
| --- | --- |
| **Threat Model (STRIDE, Attack Trees, TCB)** | `docs/security/THREAT_MODEL.md` |
| **Security Engineering & SSDLC** | `docs/security/SECURITY_ENGINEERING.md` |
| **Compliance Gap Analysis (ISO 27001 / SOC 2 / IEC 62443)** | `docs/security/COMPLIANCE_GAP_ANALYSIS.md` |
| **Quantifiable Acceptance Criteria** | `docs/security/ACCEPTANCE_CRITERIA.md` |
| **Validation Report (Benchmarks, Soak, Chaos, Fuzz, 4-Platform)** | `docs/validation/P3_VALIDATION_REPORT.md` |
| **Source Repositories (Public, Signed Releases + CycloneDX 1.5 SBOM)** | `github.com/vraxter/{core,vraxter,sdks,ui,hub}` |
| **Offline Release Verification Command** | `vraxter verify-release --dir <release-dir> --sums SHA256SUMS.txt --sig SHA256SUMS.txt.sig` |

---

## 2. Mandatory 7-Area White-Box Audit Scope

| # | Audit Domain | Primary Source Paths (TCB) | Key Security Properties to Attack & Verify |
| :---: | --- | --- | --- |
| **1** | **WASM Sandbox, Fuel & Isolation** | `core/internal/sandbox/{wasmcheck.go,fuel_rewrite.go,executor.go,aot_cache.go}` | WASI import allowlist enforcement, bytecode fuel exhaustion DoS resistance, memory/disk/stdout/timeout caps, AOT cache tamper detection (`1-byte` flip wipes & recompiles). |
| **2** | **NetShield, SSRF & DNS Rebinding** | `core/internal/netshield/` | Zero-egress default, explicit host/CIDR allowlist, RFC1918/loopback/link-local/cloud metadata (`169.254.169.254`) blocking, DNS rebinding pinning, HTTP redirect blocking. |
| **3** | **PolicyGate, RBAC, PlanGate & HITL** | `core/internal/policy/`, `core/internal/objective/node_exec.go` | Default-deny evaluation, single execution route (`ExecuteSkill` = 1-node Objective), CEL cost limits, mandatory four-eyes in `production`, personal Ed25519 `vraxter.approval.v1` signature & cross-tenant/context replay rejection. |
| **4** | **Cryptography & Dual-Sink AuditLedger** | `core/internal/crypto/`, `core/internal/audit/`, `core/internal/anchor/` | AES-256-GCM AAD binding, HKDF key derivation, RFC 8785 JCS canonicalization, SHA-256 + Ed25519 hash chain, dual-sink SQLite+JSONL verification, external WORM anchor anti-fork detection (`ErrAnchorForkDetected`). |
| **5** | **mTLS 1.3, UDS PeerCred, Revocation & Web BFF** | `core/internal/transport/`, `vraxter/internal/web/bff.go` | TLS 1.3 minimum, X.509 SPIFFE/Subject extraction, OS UID/SID peer mapping, separated admin roles (`identity_admin`, `policy_admin`, `crypto_admin`), persistent revocation closing active streams, Web BFF strict gRPC-only + CSRF + HttpOnly/SameSite + session TTL/revocation. |
| **6** | **Crash Recovery & 4-State Consistency** | `core/internal/objective/`, `core/pkg/runtime/backup*.go`, `core/test/chaos/` | `external_effect_state == unknown` unconditionally blocking auto-retry (even if `retry_safe=true`), fail-closed DB/ledger corruption detection, monotonic `node_generation` bump + approval invalidation on restore, zero `-tags=chaos` symbols in production binaries. |
| **7** | **Supply Chain, Verticals & Offline Licensing** | `core/internal/verticalpkg/`, `core/internal/license/`, `sdks/go/vxpkg/`, `vraxter/internal/cli/verify_release.go` | `.vxpkg` & `.vxvert` Ed25519 signature + secret-freedom + semantic capability compatibility checks, offline `verify-release`, non-destructive 3-level offline clock licensing. |

---

## 3. Reproducible Verification Commands for Auditors

```bash
# 1. Core full test suite (with race detector) + architectural guardrails
cd vraxter-core && go test -race -count=1 ./...

# 2. All 10 Chaos & Recovery failpoint scenarios + verify zero chaos symbols in prod build
CGO_ENABLED=0 go test -tags=chaos -v -count=1 ./test/chaos
CGO_ENABLED=0 go build -o /tmp/vraxterd-prod ./cmd/vraxterd
go tool nm /tmp/vraxterd-prod | grep -E 'ArmCrash|ArmError|ErrChaosCrash' && exit 1 || echo "CLEAN"

# 3. 3-Profile Benchmarks & Soak Harness
CGO_ENABLED=0 go test -run='^$' -bench=. -benchmem -benchtime=2s ./test/bench
CGO_ENABLED=0 go test -v ./test/soak -run TestP3_SoakSustainedMixedWorkload -soak.duration=60s

# 4. Vraxter CLI + Admin Web BFF security & AST zero-disk-access tests
cd ../vraxter && go test -race -cover -count=1 ./...
govulncheck ./...
```

---

## 4. Formal Finding Management & Production Promotion Gate

- **Production Blocker Gate:** **0 Critical** and **0 High** findings open.
- **Retest Mandate:** Every Critical, High, or Medium remediation requires an automated regression test (unit, adversarial, chaos, or fuzz corpus) AND independent auditor retest sign-off.
- **Residual Risk & Exceptions:** Any accepted Medium/Low residual risk or temporary exception MUST record: `(finding_id, technical_justification, compensating_control, owner, expiration_date <= 90 days)`.
