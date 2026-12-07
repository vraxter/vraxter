# Runbook: Upgrade & Schema Migrations

**Verified against:** `vraxter v1.14.3` (`core v1.9.2`, `ui v1.7.0`)

## 1. Pre-Upgrade Checklist

1. Verify current dual-sink audit chain integrity:
   ```bash
   vraxter --home /var/lib/vraxter audit verify
   ```
2. Export a quiesced, signed backup snapshot directory before replacing the binary:
   ```bash
   vraxter --home /var/lib/vraxter backup create --out /var/backups/vraxter-pre-upgrade-$(date -u +%Y%m%dT%H%M%SZ)
   ```
3. Verify the target release archive and Ed25519 signature offline:
   ```bash
   vraxter verify-release \
     --sums ./release-new/SHA256SUMS.txt \
     --sig  ./release-new/SHA256SUMS.txt.sig \
     --dir  ./release-new \
     --allow-partial
   ```

## 2. Performing the Upgrade

1. Stop the daemon cleanly (`systemctl stop vraxterd` on Linux or `Stop-Service VraxterKernel` on Windows).
2. Replace the `vraxter` binary with the verified binary and check `vraxter version`.
3. Start the daemon (`vraxter --home /var/lib/vraxter up` or via service manager):
   - SQLite migrations run transactionally on boot (`PRAGMA quick_check` enabled by default).
   - Startup `AuditLedger` verification streams SQLite and JSONL in `O(1)` RAM with bounded parallel Ed25519 batching.
   - Wazero AOT cache is keyed by `(kernel_version, wasm_sha256, limits_hash)` and automatically re-compiles on version change.
4. Confirm readiness and audit integrity:
   ```bash
   vraxter --home /var/lib/vraxter doctor
   vraxter --home /var/lib/vraxter status
   vraxter --home /var/lib/vraxter audit verify
   ```

## 3. Binary & Data Rollback

If an upgrade introduces an operational regression after schema migrations:
1. Stop the daemon.
2. Restore the previous verified `vraxter` binary.
3. Restore the pre-upgrade signed backup snapshot directory:
   ```bash
   vraxter --home /var/lib/vraxter backup restore --from /var/backups/vraxter-pre-upgrade-<timestamp>
   ```
4. Start the previous binary and run `vraxter --home /var/lib/vraxter audit verify`.

## 4. Configuration Rollback (Live Node)

If a configuration proposal causes operational regression, roll back to a previous immutable canonical version:

```bash
vraxter --home /var/lib/vraxter config history
vraxter --home /var/lib/vraxter config diff --from 1 --to 2
vraxter --home /var/lib/vraxter config rollback --version 1 --reason "revert regression"
```
