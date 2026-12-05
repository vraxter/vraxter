# Vraxter Threat Model (STRIDE, Attack Trees, TCB & Residual Risks)

**Version:** `v1.6.0` (Phase P3 — Validation & Production Readiness)  
**Scope:** `vraxter/core`, `vraxter/vraxter` (CLI, Daemon, Admin Web BFF), `vraxter/sdks`, `vraxter/ui`, `vraxter/hub`.

---

## 1. Protected Assets

1. **Execution Authority:** Only explicitly policy-authorized (and HITL-approved when required) WASM skills may execute with scoped inputs and secrets.
2. **Cryptographic Root Keys:** `master.key` (AES-256-GCM / HKDF field encryption), `audit.key` (Ed25519 AuditLedger & EvidenceBundle signing), `config_admin.key` (off-host Ed25519 config authority), approver personal Ed25519 keys, and mTLS CA/leaf certificates.
3. **Forensic Audit Integrity:** Tamper-evident dual-sink `AuditLedger` (SQLite WAL + rotating `audit.jsonl`) and optional external WORM anchor receipts.
4. **Operational State Consistency:** 4-state `operations` records, `Objective` / immutable `PlanVersion` / `WorkflowNode` state, persistent revocations, and monotonic `node_generation`.
5. **Secrets & Sensitive Payloads:** AES-256-GCM encrypted `SecretStore`, session turns, and configuration history.

---

## 2. Trust Boundaries & Actors

| Boundary | Separation Enforced |
| --- | --- |
| **B1: Operator / External Client ↔ Daemon Transport** | Local UDS (`0600`/`0660`, OS `SO_PEERCRED`/Windows SID mapped fail-closed) or TCP **mTLS 1.3** (`SPIFFE`/X.509 CN+OU) with live revocation check (`principal` + `cert_serial`). |
| **B2: Admin Web BFF ↔ Daemon** | Strictly gRPC-only (static AST guardrail forbids `os`, `database/sql`, `pkg/config`). Session cookie `HttpOnly; SameSite=Strict`, `X-CSRF-Token`, session TTL, active revocation. |
| **B3: Cognitive Planner (LLM) ↔ Trust Kernel** | LLM outputs are **untrusted proposals** only. Planner never executes, never authorizes, and loses flow control once the Workflow Engine validates and persists the DAG. |
| **B4: Trust Kernel ↔ WASM Skill Sandbox** | Pure-Go Wazero sandbox, mandatory Ed25519 manifest + SHA-256 binary verification, WASI import allowlist (`wasmcheck`), bytecode fuel instrumentation (`fuel_rewrite`), strict memory/disk/timeout limits, zero ambient network (`NetShield` egress allowlist + anti-SSRF + anti-DNS-rebinding). |
| **B5: Production Host ↔ Off-Host Custody** | `config_admin.key` removed from production host (*Prepare → Sign Offline → Apply*); external WORM anchor sink detects local truncation/forks. |

---

## 3. STRIDE Analysis by Component

| Component | S (Spoofing) | T (Tampering) | R (Repudiation) | I (Info Disclosure) | D (Denial of Service) | E (Elevation of Privilege) |
| --- | --- | --- | --- | --- | --- | --- |
| **Transport (UDS / mTLS)** | OS peercred / mTLS 1.3 + live revocation check. | TLS 1.3 integrity; bounded `MaxRecvMsgBytes`. | `AUDIT_ACCESS_DENIED` fail-closed on auth/scope fail. | No plaintext TCP; minimal `/healthz` & `/readyz`. | `MaxConcurrentStreams`, message size caps. | Default-deny per-method RBAC + separated admin roles (`identity_admin`, `policy_admin`, `crypto_admin`). |
| **PolicyGate & HITL** | Personal Ed25519 `SignedApprovalObject` (`vraxter.approval.v1`) separated from transport. | `action_hash`, `policy_hash`, `execution_context_hash`, `plan_hash` binding. | Audit-Before-Act + persisted approver pubkey & sig. | Approval nonces hidden from `viewer` role. | CEL `cel.CostLimit` prevents expression DoS. | Mandatory four-eyes in `production`; `--profile production` floor prevents config downgrade. |
| **WASM Sandbox & NetShield** | Ed25519 skill signature + SHA-256 binary pin + `.vxvert` compat check. | Authenticated AOT cache keyed by `(kernel_ver, wasm_sha256, limits_hash)` + 1-byte tamper wipe. | Node `input_sha256`/`output_sha256` (JCS) in `EvidenceBundle`. | Secret redaction + zero host env/FS leakage. | Bytecode fuel limit, memory page cap, disk/file/stdout caps, hard timeout. | `wasmcheck` forbids unauthorized WASI imports; `NetShield` blocks RFC1918/link-local/metadata SSRF & redirects. |
| **Persistence & AuditLedger** | AEAD AAD binds `(table, row_id, field, key_version)`. | SHA-256 hash chain + Ed25519 sig per entry + dual-sink verify + WORM anchor anti-fork. | Monotonic `seq` + `node_generation` across backup/restore. | AES-256-GCM encrypted secrets, turns & config history. | SQLite WAL + bounded JSONL rotation (`audit.jsonl.*`). | Fail-closed boot on DB/ledger corruption (never silently rebuilt). |
| **Admin Web BFF** | CSPRNG session token + constant-time login compare. | Mandatory `X-CSRF-Token` on all mutating endpoints (403). | Every mutation proxied over audited gRPC `AdminService`/`ApprovalService`. | `CSP`, `X-Frame-Options: DENY`, `nosniff`, zero disk reads. | `MaxBytesReader` (1 MiB), RPC timeouts. | Zero privileged routes; inherits caller gRPC RBAC & daemon revocations. |

---

## 4. Critical Attack Trees

1. **Unauthorized Execution via Prompt Injection / Rogue Planner:**
   - *Goal:* Force execution of destructive skill or exfiltration.
   - *Mitigations:* Planner can only emit a candidate DAG → `ValidateDAG` + Draft-07 schema validation → `PolicyGate` default-deny + `require_approval` → `PlanGate` WYSIWYS + four-eyes + personal Ed25519 approval → `NetShield` zero-egress/allowlist → Audit-Before-Act.
2. **Approval Replay Across Tenant, Context, or Post-Restore Rollback:**
   - *Goal:* Reuse a legitimate approval ticket on another target/tenant or after restoring an older snapshot.
   - *Mitigations:* Single-use CSPRNG nonce + strict binding to `(tenant_id, vertical_id, policy_hash, execution_context_hash, action_hash, expires_at)` + `RestoreConsistentBackup` advances external monotonic `node_generation.state` and invalidates all pending approvals/plans.
3. **Host Compromise / Local Audit Truncation:**
   - *Goal:* Delete or rewrite local `state.db` and `audit.jsonl` with compromised host `audit.key`.
   - *Mitigations:* Honest `assurance_level` distinction (`local_host_key` vs `externally_anchored`); external append-only WORM anchor detects `node_generation` regression, `seq` truncation, and hash forks fail-closed (`ErrAnchorForkDetected`).

---

## 5. Explicit Trusted Computing Base (TCB)

- Go 1.26 standard library & pure-Go runtime (`CGO_ENABLED=0`).
- `vraxter/core` Trust Kernel: `pkg/kernel` (stdlib-only), `pkg/config`, `internal/crypto`, `internal/audit`, `internal/policy`, `internal/sandbox` (Wazero + `wasmcheck` + `fuel_rewrite`), `internal/netshield`, `internal/storage`, `internal/transport`, `internal/workflow`, `internal/objective`, `internal/anchor`.
- Host OS kernel (process isolation, UDS peer credentials, filesystem ACLs) and external key custody (off-host `config_admin.key`, external WORM anchor sink).

---

## 6. Assumptions & Residual Risks

- **Compromised OS `root` / `SYSTEM` on host:** If an attacker controls the host OS kernel/root, in-memory keys (`master.key`, `audit.key`) are exposed. *Mitigation:* External WORM anchoring detects historical log tampering; off-host `config_admin.key` protects config signing authority; HSM/KMS integration planned for enterprise custody extensions.
- **Valid Skill Signature ≠ Bug-Free Skill Code:** An Ed25519 signature proves publisher provenance and integrity, not absence of logic bugs inside a WASM binary. *Mitigation:* Wazero capability sandbox, fuel/memory/timeout limits, `NetShield`, and `PolicyGate` bound blast radius.
- **Offline Wall-Clock Trust:** Air-gapped nodes cannot cryptographically prove wall-clock time without an external TSA/NTP trust root. *Mitigation:* Monotonic security generation (`node_generation`/`seq`) never relies on wall-clock time; licensing uses non-destructive 3-level anomaly handling.
