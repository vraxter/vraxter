# Runbook: Backup, Restore & Disaster Recovery

**Verified against:** `vraxter v1.14.3` (`core v1.9.2`, `ui v1.7.0`)

## 1. Quiesced Signed Backup

Create a quiesced, dual-sink consistent snapshot directory containing `state.db`, `audit.jsonl`, and an Ed25519-signed `backup_manifest.json` (`sqlite_sha256`, `audit_sha256`, `signature`):

```bash
vraxter --home /var/lib/vraxter backup create --out /var/backups/vraxter-$(date -u +%Y%m%dT%H%M%SZ)
```

- `--out` specifies a **snapshot directory** (not a `.tar.gz` file).
- By default `--signing-key` uses `<home>/audit.key`; pass `--signing-key /path/to/backup.key` to sign with a dedicated backup key.

> **Key Custody Warning:** Keep `master.key`, `audit.key`, and `config_admin.key` in separate HSM/offline custody — NEVER store private keys alongside the backup snapshot on the same media.

## 2. Restore with Monotonic Node Generation Bump

Stop the daemon before restoring, then restore from the verified snapshot directory using `--from`:

```bash
vraxter --home /var/lib/vraxter backup restore --from /var/backups/vraxter-20261206T220000Z
```

- Pass `--manifest-pubkey <pubkey_hex_or_file>` when verifying against a dedicated backup signing key (defaults to the public key derived from `<home>/audit.key`).
- Restore fails closed on any tamper, missing file, or untrusted signature (`state.db SHA-256 mismatch`, `audit.jsonl SHA-256 mismatch`, or `backup manifest Ed25519 signature invalid`).
- Restoring automatically increments `node_generation` monotonically (`previous_generation → new_generation`) and invalidates prior-generation pending approvals and plans (`approvals_invalidated`, `plans_invalidated`).

> **Anti-Rollback Boundary:** Untrusted or altered backups are rejected cryptographically. However, restoring an *older* snapshot that was legitimately signed by the trusted backup key succeeds and bumps `node_generation`. To prevent authorized-key rollback to an older snapshot, pin the minimum accepted `node_generation` or latest audit sequence (`last_seq`) in an off-host WORM anchor and compare it before restarting the daemon.

## 3. Post-Restore Verification & Orphan Reconciliation

Start the daemon, then verify state before resuming automated operations:

1. Inspect interrupted/indeterminate operations (`external_effect_state == unknown`):
   ```bash
   vraxter --home /var/lib/vraxter audit orphans
   ```
2. Explicitly reconcile any `indeterminate` operation ONLY after verifying the real external target state:
   ```bash
   vraxter --home /var/lib/vraxter audit reconcile --op <operation-id> --outcome succeeded --reason "verified on target"
   ```
3. Verify the full Ed25519 dual-sink `AuditLedger` (streaming `O(1)` RAM verification — online against running daemon, or strictly offline read-only without starting a daemon):
   ```bash
   vraxter --home /var/lib/vraxter audit verify
   vraxter --home /var/lib/vraxter audit verify --offline --pubkey <audit-pubkey-hex-or-file>
   ```
4. Confirm persisted revocations survived restore:
   ```bash
   vraxter --home /var/lib/vraxter admin revocations
   ```

## 4. Sanitized Diagnostic Export (Support / Incident Triage)

Export a diagnostic `.tar.gz` archive guaranteed to strip secrets, private keys, and raw databases:

```bash
vraxter --home /var/lib/vraxter diag bundle --out /tmp/vraxter-diag.tar.gz
```
