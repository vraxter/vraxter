# Vraxter (`github.com/vraxter/vraxter`)

**Unified Distribution Binary & Coordinated Release Hub for the Vraxter Sovereign Execution-Trust Platform.**

This repository serves two roles:
1. **Single Unified Binary (`vraxter`)** *(P2)*: bundles `vraxter-core` (daemon + kernel), `vraxter-ui` (Sophisticated Kernel TUI), and `vraxter-hub/client` (signed skill installer) into one pure-Go (`CGO_ENABLED=0`) executable (`vraxter init`, `vraxter up`, `vraxter tui`, `vraxter skill`, `vraxter audit`, `vraxter topo`, `vraxter playbook`).
2. **One-Command Release Orchestrator**: cuts coordinated SemVer releases across `vraxter/core`, `vraxter/sdks`, `vraxter/hub`, `vraxter/ui`, and `vraxter/vraxter` in strict topological order without manually building 5 repositories.

> Looking for the previous-generation monolith? It was archived at [`vraxter/vraxter-legacy`](https://github.com/vraxter/vraxter-legacy).

---

## 1-Command Release Flow (Zero Manual 5-Repo Builds)

GitHub Actions compiles all static `CGO_ENABLED=0` cross-platform binaries (`linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64`) and `SHA256SUMS.txt` automatically on tag push.

### Option A — Local 1-Command Release (PowerShell / Bash)

```powershell
# Preview which repos have unreleased commits since their last tag (no push)
.\scripts\release.ps1 -Version v1.2.0 -DryRun

# Smart release: only tests, bumps go.mod, tags & publishes repos that actually changed
.\scripts\release.ps1 -Version v1.2.0

# Force a synchronized version tag across all 5 repos
.\scripts\release.ps1 -Version v1.2.0 -All
```

Linux / macOS:
```bash
./scripts/release.sh v1.2.0 --dry-run
./scripts/release.sh v1.2.0
```

### Option B — 1-Click Cloud Release Train (GitHub Actions)

1. Add repository secret **`VRAXTER_ORG_TOKEN`** (fine-grained or classic PAT with `Contents: write` across `vraxter/*`).
2. Go to **Actions → Release Train → Run workflow**, enter `version` (e.g., `v1.2.0`), and click **Run workflow**.

---

## Ecosystem Dependency Order

```text
1. vraxter/core   (vX.Y.Z)
2. vraxter/sdks   (vX.Y.Z + go/vX.Y.Z)      &  vraxter/hub (vX.Y.Z + client/vX.Y.Z)
3. vraxter/ui     (auto-bumps core -> vX.Y.Z, tags vX.Y.Z)
4. vraxter/vraxter (auto-bumps core/ui/hub -> vX.Y.Z, builds unified binary & publishes release)
```
