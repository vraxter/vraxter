# Progressive 4-Stage External Pilot Playbook (P3.6)

**Version:** `v1.6.0` (Phase P3 — Validation & Production Readiness)

---

## Stage Progression Overview

External adoption progresses through **4 explicit stages**. Advancing to the next stage requires passing every exit criterion and signing a formal Go/No-Go checklist.

| Stage | Environment & Blast Radius | Allowed Capabilities | Mandatory Governance Controls |
| :---: | --- | --- | --- |
| **1. External PoC** | Isolated sandbox / lab VM (Linux `systemd` or Windows Service) | Read-only official Hub skills (`http-security-audit`, `secret-leak-scanner`, `k8s-cis-audit`, `sbom-compliance-audit`) | `single_operator` or `production`, offline release verification (`vraxter verify-release`), zero-LLM deterministic workflows + offline `vraxter evidence verify`. |
| **2. Non-Production Pilot** | Real staging / pre-production infrastructure (**zero destructive actions**) | Read-only diagnostics + non-destructive staging verifiers | `--profile production`, `config_admin.key` off-host (*Prepare → Sign Offline → Apply*), separated admin roles (`identity_admin`, `policy_admin`, `crypto_admin`), air-gapped `.vxvert` mirror install, Prometheus `/metrics` + `/healthz`/`/readyz` scraping. |
| **3. Restricted Operational Pilot** | Real target environment with bounded low-risk actions | Read-only + explicitly allowlisted low-risk mutating skills with post-action verifier nodes | Mandatory four-eyes HITL + personal Ed25519 `vraxter.approval.v1` signing, external WORM anchor sink enabled (`assurance_level: "externally_anchored"`), backup/restore DR drill + orphan reconciliation drill completed. |
| **4. Enterprise Production** | Mission-critical production infrastructure | Full customer-approved vertical capabilities | All Stage 3 controls + 0 Critical/High open findings from independent white-box audit + 72 h & 7-day Linux soak sign-off + documented SLA/runbook ownership. |

---

## Mandatory Pilot Validation Checklist (Stages 1 → 3)

1. **Zero-Internals Installation & Operation:** Customer ops team installs via `systemd` / Windows Service / distroless container without manually editing YAML, CEL, or private keys on the host.
2. **Off-Host Config Custody:** Customer validates `config_admin.key` is absent from production host (`vraxter doctor` passes with 0 warnings) and completes at least one *Prepare → Sign Offline → Apply* cycle plus one `config rollback`.
3. **Human Approval & Revocation Drill:** Customer executes a mutating workflow with four-eyes personal Ed25519 approval, then revokes a test operator and verifies immediate stream termination + persistence across service restart.
4. **Offline / Air-Gap Resilience:** Customer verifies offline commercial license (`vraxter license verify`), syncs/verifies an offline `.vxvert` mirror (`vraxter mirror verify`), and verifies an `EvidenceBundle` on an air-gapped auditor workstation (`vraxter evidence verify`).
5. **DR & Diagnostic Hygiene:** Customer runs `vraxter backup create` → `vraxter backup restore` (confirming generation bump & stale approval invalidation) and verifies `vraxter diag bundle` contains zero secrets or private keys.
