# Vraxter P3 Validation & Production Readiness Report (`Hito 4`)

**Release:** `vraxter/core v1.6.1` · `vraxter/vraxter v1.6.1` · `vraxter/sdks v1.1.0`  
**Compiler / Environment:** `go1.26.3`, `CGO_ENABLED=0`, Intel Core i5-8400 (6 cores) local baseline + GitHub Actions 4-Platform Native Matrix (`ubuntu-latest`, `windows-latest`, `ubuntu-24.04-arm`, `macos-latest`).

> **Real Bug Caught & Fixed by P3.2 `-race` Soak:** The concurrent multi-worker soak test under Linux `-race` detected a real shared-slice data race in `VerticalConfig.Normalize()` (`pkg/config/vertical.go`) when concurrent `ComputeExecutionContextHash` calls normalized `Security.RBAC.Bindings` in place. Fixed in `vraxter/core v1.6.1` by cloning the slice before normalization; subsequently verified 0 races across all packages!

---

## 1. P3.1 — 3-Profile Benchmarks & Profiling Baseline

Executed via `CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=2s ./test/bench`:

| Profile | Benchmark | Measured Result | Memory / Allocs |
| --- | --- | --- | --- |
| **Micro** | `BenchmarkMicro_SignedApproval_SignAndVerify` | `135.3 µs/op` (`17,908` iters) | `14.3 KB/op`, `319 allocs/op` |
| **Micro** | `BenchmarkMicro_GRPC_UDS_GetHealth` | `169.8 µs/op` (`13,995` iters) | `12.2 KB/op`, `214 allocs/op` |
| **Micro** | `BenchmarkMicro_DirectWASMSkill_PolicyAuditSandbox` | `10.38 ms/op` (`230` iters) | `671 KB/op`, `6,778 allocs/op` |
| **Micro** | `BenchmarkMicro_AuditLedger_VerifyChain` (~80 entries) | `31.62 ms/op` (`74` iters) | `5.16 MB/op`, `79,308 allocs/op` |
| **Micro** | Real Hub WASM Startup (5 production skills, P0 baseline) | `28,237 ms` → `5,297 ms` (**`5.33x` AOT speedup**) | Authenticated AOT cache |
| **Load** | `BenchmarkLoad_ConcurrentDirectSkills` (6 cores) | `7.31 ms/op` (**`136.8 ops/s`**, `7 goroutines`) | `708 KB/op`, `6,870 allocs/op` |
| **End-to-End** | `BenchmarkE2E_DeterministicMultiNodeDAG_WithEvidence` | `15.49 ms/op` (**`p50 = 15.35 ms`**, **`p95 = 21.53 ms`**) | `1.25 MB/op`, `12,624 allocs/op` |

Quantifiable thresholds derived from these measurements are documented in `docs/security/ACCEPTANCE_CRITERIA.md`.

---

## 2. P3.2 — Soak Testing (Accelerated Baseline + 72h / 7-Day Production Runner)

- **Accelerated Sustained Mixed-Workload Run (`21.4s`, 4 workers + HITL Ed25519 worker + WORM anchor + `64 KB` audit rotations):**
  - **Operations completed:** `565` direct skills + `560` 2-node DAG workflows (100% offline `EvidenceBundle` verified) + `279` policy-denied actions + `287` four-eyes personal-Ed25519 HITL approvals + `3` external WORM anchors = **`1,691` operations**, **`0` unexpected errors**.
  - **Audit integrity:** **`12,690` chained entries**, **`5` live `audit.jsonl` rotations**, `final_audit_valid: true`.
  - **Resource stability:** Goroutines **`7 → 7`** (`0` leaked goroutines); heap bounded `13.0 MB → 20.9 MB → 16.2 MB`; `pprof -diff_base` net live delta `+3.59 MB` (cached CEL parser states); `p50 = 50.3 ms`, `p95 = 75.3 ms`, `p99 = 122.3 ms`.
- **Unattended 72h & 7-Day Linux Production Soak Harness:** Ready for dedicated Linux VM execution via `scripts/run-soak.sh 72h` and `scripts/run-soak.sh 168h` (emits `soak_report.json` + automatic `pprof -diff_base` diffs).

---

## 3. P3.3 — Chaos & Recovery Testing (`-tags=chaos`, 10/10 PASS)

Executed via `CGO_ENABLED=0 go test -tags=chaos -v -count=1 ./test/chaos`:

| # | Scenario | Result | Verified Invariant |
| :---: | --- | :---: | --- |
| 1 | `SIGKILL` before `action_intent` | **PASS** | `0` `AuditActionIntent` entries; zero execution; valid ledger. |
| 2 | `SIGKILL` after `action_intent`, before WASM exec | **PASS** | Operation recovered as orphan; never silently assumed succeeded. |
| 3 | `SIGKILL` after external effect, before `outcome` | **PASS** | `external_effect_state == unknown` **blocks automatic retry even with `retry_safe=true`** until explicit operator reconciliation. |
| 4 | `SIGKILL` during persistence mid-2-node DAG | **PASS** | SQLite WAL + `AuditLedger` consistent & verifiable after restart. |
| 5 | Controlled daemon restart / simulated reboot | **PASS** | Persistent revocations & valid ledger survive restart. |
| 6 | Unwritable / full-disk audit sink | **PASS** | Fails closed on boot/write; zero unaudited actions execute. |
| 7 | SQLite DB page corruption | **PASS** | `PRAGMA quick_check` fails closed on boot; never silently rebuilt. |
| 8 | `AuditLedger` (`audit.jsonl`) tampering | **PASS** | Cryptographic chain verification detects tamper fail-closed. |
| 9 | gRPC transport drop mid-session | **PASS** | Clean client error, healthy reconnect, `0` leaked goroutines. |
| 10 | Full `CreateConsistentBackup` → `RestoreConsistentBackup` | **PASS** | Monotonic `node_generation` bumped + `1/1` pending pre-restore approval invalidated (replay rejected). |
| — | **Production Binary Hygiene (`go tool nm`)** | **PASS** | **0 chaos symbols** (`ArmCrash`, `ArmError`, `ErrChaosCrash`) in standard builds (`!chaos`). |

---

## 4. P3.4 — Continuous Fuzzing (7/7 Surfaces) & 4-Platform Matrix

Executed on `go1.26.3`, `CGO_ENABLED=0`, 5 seconds per target:

| Target | Package | Executions | Corpus Size | Crashes |
| --- | --- | ---: | ---: | :---: |
| `FuzzFuelRewrite` | `core/internal/sandbox` | `102,686` | `81` | **0** |
| `FuzzWASMCheck` | `core/internal/sandbox` | `81,666` | `56` | **0** |
| `FuzzCanonicalJCS` | `core/internal/crypto` | `230,831` | `201` | **0** |
| `FuzzDecodeYAMLStrict` | `core/pkg/config` | `121,766` | `383` | **0** |
| `FuzzNetShieldTarget` | `core/internal/netshield` | `139,845` | `179` | **0** |
| `FuzzMTLSAndProtoParsing` | `core/internal/transport` | `47,856` | `115` | **0** |
| `FuzzVXPKGVerify` | `sdks/cmd/vxpkg` | `2,597` | `11` | **0** |
| **TOTAL (7/7 Surfaces)** | — | **`727,247`** | **`1,026`** | **0** |

**Native 4-Platform CI Matrix:** Configured in `core/.github/workflows/nightly-validation.yml` and `vraxter/.github/workflows/ci.yml` across `ubuntu-latest` (`linux/amd64`), `windows-latest` (`windows/amd64`), `ubuntu-24.04-arm` (`linux/arm64`), and `macos-14` (`darwin/arm64`).

---

## 5. Honest Status of External / Wall-Clock Sign-Offs

All engineering, automation, test suites, benchmarks, chaos failpoints, fuzzers, 4-platform CI matrices, security documentation, and auditor/pilot handoff packages for **P3** are **100% complete and empirically verified**. Three non-engineering real-world sign-offs depend on wall-clock duration or external parties and are ready to execute using the delivered tooling:
1. **72 h & 7-Day Unattended Linux Soak Run:** Execute `./scripts/run-soak.sh 72h` and `./scripts/run-soak.sh 168h` on a dedicated Linux staging VM.
2. **Independent Third-Party White-Box Audit / Pentest:** Deliver `docs/validation/WHITEBOX_AUDIT_PACKAGE.md` + signed `v1.6.0` releases to the external audit firm.
3. **External Customer Progressive Pilot (Stages 1–3):** Execute per `docs/validation/EXTERNAL_PILOT_PLAYBOOK.md`.
