# Runbook: Backup, Restore & Disaster Recovery

## Quiesced Encrypted Backup

Create a quiesced SQLite + JSONL audit + signed configuration backup without shutting down for long periods:

```bash
vraxter --home /var/lib/vraxter backup create --out /var/backups/vraxter-$(date -u +%Y%m%dT%H%M%SZ).tar.gz
```

> **Key Custody Warning:** Keep `master.key` and `config_admin.key` in separate HSM/offline custody — NEVER store `master.key` alongside the backup archive on the same media.

## Restore with Monotonic Node Generation Bump

Restoring from a backup automatically increments `node_generation` to prevent silent replay or rollback of security state:

```bash
vraxter --home /var/lib/vraxter backup restore --archive /var/backups/vraxter-backup.tar.gz
```

## Post-Restore Verification & Orphan Reconciliation

1. Inspect interrupted/indeterminate operations before resuming workflows:
   ```bash
   vraxter --home /var/lib/vraxter audit orphans
   ```
2. Explicitly reconcile any `indeterminate` node (`external_effect_state == unknown`) after verifying external target state:
   ```bash
   vraxter --home /var/lib/vraxter audit reconcile --op <operation-id> --outcome succeeded --reason "verified on target"
   ```
3. Verify AuditLedger integrity and external WORM anchor continuity:
   ```bash
   vraxter --home /var/lib/vraxter audit verify
   ```

## Sanitized Diagnostic Export (Support / Incident Triage)

Export a diagnostic archive guaranteed to strip all secrets, private keys, and raw databases:
```bash
vraxter --home /var/lib/vraxter diag bundle --out /tmp/vraxter-diag.tar.gz
```
