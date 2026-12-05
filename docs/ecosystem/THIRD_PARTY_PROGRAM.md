# Vraxter Third-Party Skill & Integrator Ecosystem Program (P4.4B)

**Version:** `v1.7.0`

---

## Core Principle: Signed Skill ≠ Certified Skill

Vraxter strictly separates **four independent trust dimensions** so organizations never confuse cryptographic authorship with security assurance:

| Tier | What It Proves | Verification Mechanism | What It Does **NOT** Prove |
| :---: | --- | --- | --- |
| **1. Provenance** | Who signed the `.vxpkg` / `.vxvert` artifact and that bytes were not altered in transit. | Ed25519 signature + SHA-256 binary digest (`vxpkg verify`, `vraxter vertical verify`). | Does NOT prove the code is bug-free or benign. |
| **2. Technical Conformance** | Skill conforms to WASI Preview 1 ABI, `wasmcheck` allowed imports, JSON Schema Draft-07 I/O contracts, and resource/idempotency declarations. | Automated `sdks/conformance` suite + `vxpkg inspect` + `vraxter vertical verify` semantic capability checks. | Does NOT replace adversarial security review. |
| **3. Security Review** | Source/binary reviewed against Vraxter's threat model (no secret leaks, bounded memory/fuel, safe error handling, minimal `NetShield` egress). | Documented security review report + fuzzing + reproducible source-to-WASM build verification. | Does NOT cover customer-specific operational integration. |
| **4. Integrator Certification** | Vertical solution and operational workflows validated end-to-end for a specific domain/compliance profile. | Formal integrator accreditation + customer staging pilot sign-off. | Does NOT bypass customer's local `PolicyGate` or HITL governance. |

---

## Supported Skill SDKs

| Language | SDK Path | Target | External Deps | Parity Status |
| --- | --- | --- | :---: | --- |
| **Go** | `vraxter/sdks/go` | `GOOS=wasip1 GOARCH=wasm` | **0** (stdlib-only) | Full parity (`vxpkg`, signing, conformance, Wazero) |
| **Rust** | `vraxter/sdks/rust/vraxter-sdk` | `wasm32-wasip1` | **0** (Rust `std`-only, air-gap safe) | Full parity (`vxpkg`, signing, conformance, Wazero — `sensor-guard-rs` reference skill) |
| **C / Zig** | Planned only on real customer demand | `wasm32-wasi` | — | Deferred per roadmap discipline |
