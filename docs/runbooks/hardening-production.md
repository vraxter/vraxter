# Runbook: Production Hardening

## 1. Mandatory Production Profile Floor

Always launch the service with `--profile production` (or `VRAXTER_PROFILE=production`) so config files cannot downgrade governance to `dev` or `single_operator`:
- Enforces mandatory four-eyes approval (`four_eyes.enabled: true`, `enforcement: mandatory`).
- Requires Ed25519-signed `config.yaml.sig`.
- Rejects untrusted or ephemeral skills unless explicitly authorized.

## 2. Keep `config_admin.key` Off-Host (Prepare → Sign Offline → Apply)

Remove `config_admin.key` from the production host (`vraxter doctor` warns if present) and leave only `config_admin.pub` on disk:

1. **Prepare (policy_admin on host/staging):**
   ```bash
   vraxter config prepare --next next-config.yaml --out proposal.json --author alice --reason "CHG-1042"
   ```
2. **Sign Offline (air-gapped custodian holding `config_admin.key`):**
   ```bash
   vraxter config sign-proposal --in proposal.json --key /secure-usb/config_admin.key --out proposal.signed.json
   ```
3. **Apply (policy_admin over gRPC):**
   ```bash
   vraxter config apply-proposal --file proposal.signed.json --pubkey /var/lib/vraxter/config_admin.pub
   ```

## 3. Administrative Role Separation

Never assign all operators `security_admin`. Separate duties using:
- `identity_admin`: operator & session revocations (`vraxter admin revoke --kind principal|session`).
- `policy_admin`: config proposals, rollbacks, and vertical installation.
- `crypto_admin`: certificate/public-key revocations (`cert_serial`, `public_key`) and external WORM ledger anchoring.
- `operator` / `viewer`: day-to-day objective execution and read-only inspection.

## 4. Personal Ed25519 Signed Approvals

Enroll each approver's personal `approver_pub_key_hex` in `security.rbac.bindings`. Once enrolled, unsigned approvals are rejected fail-closed with `ErrApprovalSignatureInvalid`. Approvers sign each ticket canonically (`vraxter.approval.v1`):
```bash
vraxter approval sign --approval-id <id> --approver bob --nonce <nonce> --policy-hash <h> --exec-hash <h> --expires-at <ts> --key ~/.keys/bob.ed25519 --out signed.json
vraxter approval approve --nonce <nonce> --signed-approval signed.json <id>
```

## 5. Secure Admin Web Console BFF & Observability

- Run `vraxter web --listen 127.0.0.1:8088 --secure-cookies` strictly behind a TLS-terminating reverse proxy. The BFF talks exclusively via gRPC and never reads local SQLite or key files.
- Bind `--obs-listen 127.0.0.1:9090` on loopback or an internal scrape network. `/healthz` and `/readyz` expose zero internal metadata, and `/metrics` enforces strict low-cardinality labels.
