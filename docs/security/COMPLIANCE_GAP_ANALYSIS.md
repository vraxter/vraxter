# Vraxter Compliance Gap Analysis (ISO/IEC 27001, SOC 2, IEC 62443)

**Version:** `v1.6.0` (Phase P3 — Validation & Production Readiness)  
**Disclaimer:** This document is an engineering gap analysis and control mapping, **not** a formal compliance certification. Final certification depends on customer organizational controls, physical security, and accredited third-party assessment.

---

## 1. Shared Responsibility Matrix

| Control Area | Vraxter Platform Responsibility | Customer / Operator Responsibility |
| --- | --- | --- |
| **Execution Governance & Sandboxing** | PolicyGate, PlanGate, four-eyes HITL, Wazero WASM isolation, NetShield, Audit-Before-Act. | Authoring domain policy rules, enrolling approver Ed25519 keys, enforcing `--profile production`. |
| **Identity & Access Control** | UDS peercred / mTLS 1.3 auth, separated admin roles (`identity_admin`, `policy_admin`, `crypto_admin`), persistent revocation. | Issuing/rotating organizational X.509 PKI, onboarding/offboarding operators, triggering timely revocations. |
| **Key Custody** | Supporting off-host `config_admin.key` (*Prepare → Sign Offline → Apply*) & AES-256-GCM at-rest encryption. | Physical/HSM custody of `master.key`, `config_admin.key`, CA keys, and approver personal keys. |
| **Forensic Logging & Integrity** | Dual-sink hash-chained Ed25519 `AuditLedger`, signed `EvidenceBundle`, optional WORM anchor anti-fork. | Operating an independent external WORM anchor sink, archival retention, SIEM ingestion. |
| **Availability, Backup & DR** | Quiesced signed backups, generation-bumped restore invalidating old approvals, runbooks, health probes. | Scheduling off-host backups, testing DR drills, OS patching, disk/network redundancy. |

---

## 2. Control Mapping & Gap Status

### A. ISO/IEC 27001:2022

| Control | Requirement Summary | Status | Vraxter Artifact / Evidence | Remaining Gap / Next Step |
| --- | --- | --- | --- | --- |
| **A.5.15 / A.5.18** | Access control & rights management | **Implemented** | Separated roles (`identity_admin`/`policy_admin`/`crypto_admin`), default-deny gRPC RBAC, live persistent revocation. | Enterprise OIDC/SAML/LDAP mapping scheduled in **P4.3**. |
| **A.8.5** | Secure authentication | **Implemented** | mTLS 1.3 + OS UDS peercred + personal Ed25519 transaction signing (`vraxter.approval.v1`). | Hardware FIDO2/YubiKey signing provider planned as post-P3 custody extension. |
| **A.8.15** | Logging & tamper protection | **Implemented** | Dual-sink Ed25519 `AuditLedger`, Audit-Before-Act, WORM anchor fork detection (`ErrAnchorForkDetected`). | Customer must deploy external WORM sink for non-host-root assurance. |
| **A.8.24** | Use of cryptography | **Implemented** | Ed25519, SHA-256, AES-256-GCM, HKDF-SHA256, TLS 1.3 only, RFC 8785 JCS. | FIPS 140-3 validated crypto module build option (future enterprise track). |
| **A.8.13** | Information backup | **Implemented** | `backup create` / `backup restore` with monotonic `node_generation` & approval invalidation. | Customer backup schedule & off-site vaulting. |
| **A.8.25 / A.8.28** | Secure development & supply chain | **Implemented** | Pure Go, `govulncheck` 0-CVE, Ed25519+Cosign releases, CycloneDX 1.5 SBOM, continuous fuzzing. | Independent third-party white-box audit execution (**P3.6** handoff ready). |

### B. SOC 2 (Trust Services Criteria — Security, Availability, Processing Integrity)

| Criterion | Status | Vraxter Evidence | Remaining Gap |
| --- | --- | --- | --- |
| **CC6.1 / CC6.2 (Logical Access & Revocation)** | **Implemented** | mTLS 1.3 / UDS peercred, separated admin roles, immediate stream termination + restart-persistent revocation. | External IdP federation (**P4.3**). |
| **CC6.6 / CC6.7 (Boundary & Transmission Security)** | **Implemented** | TLS 1.3 mandatory, `NetShield` SSRF/DNS-rebinding protection, gRPC-only Web BFF with CSRF/HttpOnly/SameSite. | Customer TLS ingress termination for Admin Web BFF. |
| **CC7.2 / CC7.3 (Monitoring & Anomaly Detection)** | **Implemented** | `/healthz`, `/readyz`, low-cardinality `/metrics`, `vraxter doctor`, `AUDIT_ANCHOR_FORK_DETECTED`, `AUDIT_CLOCK_ANOMALY`. | Alerting rules wired to customer Prometheus/Alertmanager. |
| **CC8.1 (Change Management)** | **Implemented** | Immutable versioned configs (`config history/diff/rollback`), off-host signed proposals (`Prepare → Sign Offline → Apply`). | Organizational change-ticket process (customer side). |
| **PI1.1–PI1.4 (Processing Integrity)** | **Implemented** | Deterministic DAG engine, Draft-07 schema validation, pure Evaluator, 4-state operations blocking unknown auto-retry, signed `EvidenceBundle`. | Full 72h/7-day production Linux soak sign-off (**P3.2** harness ready). |

### C. IEC 62443 (Industrial Automation & Control Systems Security — Readiness Assessment)

| Requirement | Status | Vraxter Evidence | Remaining Gap |
| --- | --- | --- | --- |
| **SR 1.1 / SR 1.2 (Human & Software Identification)** | **Implemented** | Personal Ed25519 approver keys, X.509 mTLS, Ed25519 signed skills & `.vxvert` packages. | Industrial device identity / SPIFFE integration (**P4.1/P4.4**). |
| **SR 2.1 (Authorization Enforcement)** | **Implemented** | Default-deny `PolicyGate`, four-eyes mandatory in `production`, capability separation. | Protocol-specific OT read/write sidecar adapters (**P4.4C**). |
| **SR 3.4 / SR 3.9 (Integrity & Audit Protection)** | **Implemented** | Fail-closed DB/ledger corruption detection, WORM anchoring, offline `verify-release`. | Dedicated hardware root of trust / HSM option. |
| **SR 5.1 (Network Segmentation / Air-Gap)** | **Implemented** | Airgap-first design, zero phone-home offline licensing, offline `vraxter mirror sync/verify`. | OT zone/conduit physical deployment (customer side). |
| **SR 7.1 / SR 7.3 (DoS Protection & Backup)** | **Implemented** | Bytecode WASM fuel, memory/disk/timeout caps, CEL cost limits, quiesced backup/restore. | **Strict boundary:** Vraxter never runs inside hard real-time PLC safety loops (**P4.4C**). |
