# Vraxter Quantifiable Acceptance Criteria (Derived from P3.1 Empirical Baseline)

**Version:** `v1.6.0` (Phase P3 — Validation & Production Readiness)  
**Baseline Hardware:** Intel Core i5-8400 (6 cores @ 2.80 GHz), Windows/amd64, Go `1.26.3`, `CGO_ENABLED=0` (pure Go SQLite WAL + Wazero + Ed25519).

---

## 1. Empirical P3.1 Baseline Measurements

All thresholds below are **derived directly from measured P3.1 & P3.2 baselines** (never arbitrary guesses):

| Profile | Benchmark / Workload | Measured Baseline | Allocation / Memory | Derived Production Acceptance Threshold |
| --- | --- | --- | --- | --- |
| **Micro** | `SignedApproval` Sign + Verify (`vraxter.approval.v1` JCS + Ed25519) | **`0.135 ms/op`** | `14.3 KB`, `319 allocs` | `p95 <= 1.0 ms/op` |
| **Micro** | gRPC UDS Authenticated `GetHealth` | **`0.170 ms/op`** | `12.2 KB`, `214 allocs` | `p95 <= 2.0 ms/op` |
| **Micro** | Direct WASM Skill (unified Objective → Plan v1 → PolicyGate → Audit → Wazero → Evidence) | **`10.38 ms/op`** | `671 KB`, `6,778 allocs` | `p95 <= 35 ms/op` (simple skill, local SQLite WAL) |
| **Micro** | `AuditLedger` Dual-Sink Chain Verify (~80 entries) | **`31.62 ms/op`** | `5.16 MB` | `<= 0.5 ms/entry` linear scaling |
| **Micro** | Real Hub WASM Startup (5 MB-scale skills, Cold vs Warm AOT — P0 baseline) | `28,237 ms` → **`5,297 ms`** (**`5.33x`**) | Bounded disk AOT cache | Warm AOT speedup `>= 3.0x` on production Go/TinyGo WASM bundles |
| **Load** | 6-Core Concurrent Direct Skills (`BenchmarkLoad_ConcurrentDirectSkills`) | **`7.31 ms/op`** (**`136.8 ops/s`**) | `7 goroutines` | Throughput `>= 75 ops/s` on 4+ cores; **0 goroutine leaks** |
| **E2E** | 2-Node Deterministic DAG + Typed Mapping + Pure CEL `when` + AcceptanceCriteria + Signed `EvidenceBundle` + Offline Verify | **`15.49 ms/op`** (`p50 = 15.35 ms`, **`p95 = 21.53 ms`**) | `1.25 MB`, `12,624 allocs` | **`p50 <= 30 ms`**, **`p95 <= 60 ms`** (zero-LLM deterministic baseline) |
| **Soak (Accel.)** | 21.4 s Mixed Load (4 workers + HITL Ed25519 + WORM anchor + 5 log rotations) | `1,691` ops (`565` direct, `560` DAG, `279` denied, `287` HITL), `12,690` audit entries | Heap bounded `13–21 MB`, goroutines **`7 → 7`** (`0` leak), `p95 = 75.3 ms`, `p99 = 122.3 ms` | **0 unexpected errors**, **0 audit chain failures**, goroutine delta `<= +12` post-GC, bounded heap growth across 72 h / 7 d runs |

---

## 2. Security, Recovery & Reliability Gates (Non-Negotiable)

| Gate | Requirement | Verification Mechanism |
| --- | --- | --- |
| **Zero Unauthorized Executions** | `0` executions outside valid policy + HITL authorization across adversarial, load, soak, and chaos tests. | `vraxter/core/test/adversarial`, `test/chaos`, `test/soak`. |
| **Fail-Closed Indeterminate Recovery** | `0` automatic retries when `external_effect_state == unknown` (even if `retry_safe=true`), requiring explicit reconciliation. | `TestP3_ChaosScenarios_1_To_4_Failpoints` (Scenario 3). |
| **Fail-Closed Corruption & Full Disk** | SQLite corruption, `AuditLedger` tampering, and unwritable audit sinks MUST fail closed and never silently rebuild state. | `TestP3_ChaosScenarios_5_To_10_InfraCorruptionNetworkAndRestore` (Scenarios 6–8). |
| **Backup/Restore Anti-Replay** | Restore MUST advance external `node_generation` monotonically and invalidate all pre-restore pending approvals. | `TestP3_ChaosScenarios_5_To_10_InfraCorruptionNetworkAndRestore` (Scenario 10). |
| **Zero Chaos Code in Prod** | Production binaries built without `-tags=chaos` MUST contain zero failpoint symbols. | `go tool nm` CI check in `nightly-validation.yml`. |
| **Fuzzing Stability** | `0` crashes/panics across all 7 attack surfaces (`fuel_rewrite`, `wasmcheck`, `canonical.go`, `YAML/config`, `NetShield`, `.vxpkg`, `gRPC/mTLS`). | `nightly-validation.yml` continuous fuzzing job. |
| **Zero Critical/High Open Findings** | `0` open Critical or High vulnerabilities in `govulncheck` and independent white-box audit before enterprise production promotion. | CI `govulncheck` + `WHITEBOX_AUDIT_PACKAGE.md`. |
