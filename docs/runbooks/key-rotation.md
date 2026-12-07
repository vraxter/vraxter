# Runbook: Cryptographic Key Rotation & Revocation

**Verified against:** `vraxter v1.14.3` (`core v1.9.2`, `ui v1.7.0`)

This runbook covers the four cryptographic key classes managed by a Vraxter single-node deployment and explicitly states which procedures have live automated verification vs which require a cold cutover.

---

## 1. Approver Personal Ed25519 Key Rotation (Verified in Assessment P1 `C1-02`)

Use this procedure for scheduled rotation or suspected compromise of an approver's personal HITL signing key.

1. **Generate a new Ed25519 keypair** on the approver's trusted workstation (never on the production node).
2. **Prepare a config update** replacing `approver_pub_key_hex` for that principal in `security.rbac.bindings`, sign it offline with `config_admin.key`, and apply via `vraxter config apply-proposal`:
   ```bash
   vraxter --home /var/lib/vraxter config prepare --next next-config.yaml --out proposal.json --author policy-ops --reason "rotate bob approver key"
   vraxter config sign-proposal --in proposal.json --key /secure-usb/config_admin.key --out proposal.signed.json
   vraxter --home /var/lib/vraxter config apply-proposal --file proposal.signed.json
   ```
3. **If the old key was compromised (or for immediate hard cutover), revoke the old public key** (`crypto_admin` or `security_admin`):
   ```bash
   vraxter --home /var/lib/vraxter admin revoke \
     --kind public_key \
     --subject <old-64-char-hex-pubkey> \
     --reason "approver key rotated"
   ```
4. **Verify:** Confirm old key appears in `vraxter --home /var/lib/vraxter admin revocations`. Any approval signed with the old key is rejected fail-closed immediately and across restarts.

---

## 2. Config Admin Key (`config_admin.key`) Staged Rotation

Because `ApplySignedProposal` validates signatures strictly against `security.trusted_config_pub_keys` (`A2-SEC-01`), rotate `config_admin.key` in two atomic proposals with zero trust gap:

1. **Generate new Ed25519 keypair off-host** (`config_admin_v2.key` / `config_admin_v2.pub`).
2. **Proposal 1 (Add New Key — Overlap Window):** Add the new 64-char hex pubkey to `security.trusted_config_pub_keys` alongside the old pubkey. Sign offline with the **old** `config_admin.key` and apply with `vraxter config apply-proposal`.
3. **Proposal 2 (Remove Old Key):** Remove the old pubkey from `security.trusted_config_pub_keys`, sign offline with the **new** `config_admin_v2.key`, and apply.
4. **Update on-disk `config_admin.pub`** to `config_admin_v2.pub`, re-sign `config.yaml.sig` if restarting from file, and validate offline with `vraxter --home /var/lib/vraxter config validate`.
5. **If compromised**, also revoke the old pubkey via `vraxter admin revoke --kind public_key --subject <old-hex> --reason "config_admin compromise"`.

> **Validation Status:** Overlap-proposal pattern follows `ApplySignedProposal` verification semantics (`core v1.9.2`); full end-to-end two-proposal CLI drill should be rehearsed in staging before production cutover.

---

## 3. Trusted Skill Author Key Rotation (`trusted_skill_pub_keys`)

1. Add the new author Ed25519 pubkey to `security.trusted_skill_pub_keys` via a signed config proposal.
2. Re-sign and reload WASM skill bundles with the new author key (`vraxter skill load`).
3. Remove the retired pubkey via a second signed config proposal.
4. **Emergency Compromise Response:** Revoking an author's public key immediately blocks `VerifyBundle` / `LoadBundle` for any skill signed by that key:
   ```bash
   vraxter --home /var/lib/vraxter admin revoke \
     --kind public_key \
     --subject <compromised-author-pubkey-hex> \
     --reason "skill signing key compromised"
   ```

---

## 4. Node Audit Key (`audit.key`) & Vault Master Key (`master.key`) — Cold Epoch Cutover Only

> **Important Architectural Boundary:** Vraxter v1.14.3 does **not** implement online live re-keying of `audit.key` or `master.key` in place. Do not overwrite `audit.key` or `master.key` on an existing populated `state.db` / `audit.jsonl`, or the node will fail closed on startup (`ErrAuditTampered` / vault decryption error).

### `audit.key` Epoch Rollover (Cold Cutover)
1. Stop the daemon cleanly.
2. Run `vraxter --home /var/lib/vraxter audit verify` and export a final signed backup snapshot (`vraxter backup create --out <archive-dir>`).
3. Archive the old `audit.pub` alongside the backup snapshot so historical `audit.jsonl` / `state.db` and `EvidenceBundle` exports remain independently verifiable offline forever.
4. Provision a fresh node epoch with a new `audit.key` and migrate configuration/bindings.

### `master.key` Compromise / Rotation
1. Treat `master.key` compromise as a full secret-vault compromise: rotate all downstream external credentials stored in the vault first.
2. Stop the daemon, take an encrypted forensic archive if required, bootstrap a new node home with a fresh 32-byte CSPRNG `master.key`, and re-enroll rotated secrets.
