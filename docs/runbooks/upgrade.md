# Runbook: Upgrade & Schema Migrations

## Pre-Upgrade Checklist

1. Verify current audit chain integrity:
   ```bash
   vraxter --home /var/lib/vraxter audit verify
   ```
2. Export a quiesced, signed backup before touching the binary:
   ```bash
   vraxter --home /var/lib/vraxter backup create --out /var/backups/vraxter-pre-upgrade.tar.gz
   ```
3. Verify the target release offline (`vraxter verify-release --dir ./release-new`).

## Performing the Upgrade

1. Stop the daemon cleanly (`systemctl stop vraxterd` or `Stop-Service VraxterKernel`).
2. Replace `/usr/local/bin/vraxter` with the verified binary.
3. Start the daemon (`systemctl start vraxterd`).
   - SQLite migrations run transactionally on boot (`PRAGMA quick_check` enabled by default).
   - Wazero AOT cache is keyed by `(kernel_version, wasm_sha256, limits_hash)` and automatically re-compiles on version change.
4. Confirm readiness and audit chain:
   ```bash
   vraxter --home /var/lib/vraxter doctor
   vraxter --home /var/lib/vraxter audit verify
   ```

## Configuration Rollback

If a configuration change causes operational regression, roll back to a previous immutable canonical version:
```bash
vraxter --home /var/lib/vraxter config history
vraxter --home /var/lib/vraxter config diff --from 1 --to 2
vraxter --home /var/lib/vraxter config rollback --version 1 --reason "revert regression"
```
