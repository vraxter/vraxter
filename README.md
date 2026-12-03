# ═(●)═ Vraxter

**Vraxter** is the single unified binary distribution and release orchestrator for the **Sovereign Execution Trust Kernel** ecosystem — combining the Zero-Egress Trust Kernel (`vraxter/core`), the *Sophisticated Kernel* operator TUI (`vraxter/ui`), and cryptographically verified WASM skill installation (`vraxter/hub`) into one pure-Go (`CGO_ENABLED=0`) executable with zero runtime dependencies.

## Quickstart (2 Commands)

```bash
# 1. Bootstrap ~/.vraxter with Ed25519 keys, AES-256-GCM vault, signed config.yaml,
#    and automatic local Ollama detection:
vraxter init --yes

# 2. Launch the TUI workstation (auto-attaches to local daemon or starts an embedded kernel):
vraxter
```

## Commands

| Command | Purpose |
| :--- | :--- |
| `vraxter` / `vraxter tui` | Launch the *Sophisticated Kernel* TUI workstation (auto-starts embedded kernel if daemon isn't running) |
| `vraxter init [--yes]` | Initialize `~/.vraxter` with CSPRNG `master.key`, Ed25519 `audit.key` & `config_admin.key`, signed `config.yaml` |
| `vraxter up` / `vraxter daemon` | Run the headless Trust Kernel gRPC daemon over UDS and/or TCP mTLS 1.3 |
| `vraxter skill search\|install\|list\|inspect\|load` | Search & install Ed25519-verified WASM skills from Vraxter Hub (online HTTPS or air-gap `file://` mirror) |
| `vraxter status` / `vraxter health` | Inspect kernel readiness, Airgap posture, AuditLedger integrity, and Cognitive Circuit |
| `vraxter audit verify\|query` | Verify Ed25519 dual-sink hash chain or query forensic entries |
| `vraxter topo blast\|get\|upsert` | Query TopologyStore Blast Radius or upsert asset snapshots |
| `vraxter playbook search\|save\|promote` | Search offline FTS5 verified runbooks or promote closed sessions |
| `vraxter session list\|create\|get\|ask` | Manage encrypted collaborative sessions and run CLI turns |
| `vraxter approval list\|approve\|reject` | Inspect and resolve pending HITL approval tickets |
| `vraxter config get` | Inspect active sanitized runtime configuration |

## Installing Verified Skills (Air-Gap or HTTPS)

```bash
# Search a local air-gapped Hub mirror or HTTPS registry:
vraxter skill search --registry file:///path/to/hub/registry

# Verify Ed25519 + SHA-256, install atomically into ~/.vraxter/skills,
# optionally authorize an explicit PolicyRule in signed config.yaml, and hot-load:
vraxter skill install --registry file:///path/to/hub/registry --allow tls-cert-audit
```

## Ecosystem Repositories

| Repository | Responsibility |
| :--- | :--- |
| **`vraxter/vraxter`** *(this repo)* | Unified `vraxter` binary, cross-platform releases, and 1-command Release Train |
| `vraxter/core` | Sovereign Trust Kernel, Wazero WASM sandbox, CEL PolicyGate, Ed25519 AuditLedger, gRPC |
| `vraxter/ui` | *Sophisticated Kernel* TUI (`vraxter-ui`), PlanGate WYSIWYS, and Web Console |
| `vraxter/sdks` | WASM Skill SDKs (`go/`), ABI conformance suite, and `vxpkg` signer |
| `vraxter/hub` | Ed25519-signed WASM Skill Registry, `client/`, `vxhub`, and Astro catalog |
| `vraxter/vraxter-legacy` | Archived pre-modularization repository |

## 1-Command Ecosystem Release Train

Release all changed repositories in dependency order (`core` → `sdks` & `hub` → `ui` → `vraxter`) with automatic `go.mod` bumps, `CGO_ENABLED=0` tests, and multi-platform GitHub Release builds:

```powershell
# Preview (dry run)
.\scripts\release.ps1 -Version v1.3.0 -DryRun

# Execute release
.\scripts\release.ps1 -Version v1.3.0
```

Or run **Actions → Vraxter Release Train → Run workflow** from GitHub UI.
