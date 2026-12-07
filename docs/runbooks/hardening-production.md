# Runbook: Production Hardening

**Verified against:** `vraxter v1.14.3` (`core v1.9.2`, `ui v1.7.0`)

## 1. Mandatory Production Profile Floor

Always launch the daemon with `--profile production` (or `VRAXTER_PROFILE=production`) so config files cannot downgrade governance to `dev` or `single_operator`:
- Enforces mandatory four-eyes approval (`four_eyes.enabled: true`, `enforcement: mandatory`).
- Requires Ed25519-signed `config.yaml.sig`.
- Rejects untrusted or ephemeral skills unless explicitly authorized.

## 2. Keep `config_admin.key` Off-Host (Prepare → Sign Offline → Apply)

Remove `config_admin.key` from the production host (`vraxter doctor` warns if present) and leave only `config_admin.pub` on disk:

1. **Prepare (`policy_admin` on host/staging):**
   ```bash
   vraxter --home /var/lib/vraxter config prepare --next next-config.yaml --out proposal.json --author alice --reason "CHG-1042"
   ```
2. **Sign Offline (air-gapped custodian holding `config_admin.key`):**
   ```bash
   vraxter config sign-proposal --in proposal.json --key /secure-usb/config_admin.key --out proposal.signed.json
   ```
3. **Apply (`policy_admin` over gRPC):**
   ```bash
   vraxter --home /var/lib/vraxter config apply-proposal --file proposal.signed.json
   ```
   > **Trust Anchor Enforcement (`A2-SEC-01`):** The daemon ignores caller-supplied `--pubkey` values during `ApplySignedProposal` and validates signatures strictly against `security.trusted_config_pub_keys` loaded in the active signed `config.yaml` (fail-closed if empty).

## 3. Administrative Role Separation

Never assign all operators `security_admin`. Separate duties using:
- `identity_admin`: operator & session revocations (`vraxter admin revoke --kind principal|session`).
- `policy_admin`: config proposals, rollbacks, and vertical installation.
- `crypto_admin`: certificate/public-key revocations (`cert_serial`, `public_key`) and external WORM ledger anchoring.
- `operator` / `viewer`: day-to-day objective execution and read-only inspection.

## 4. Personal Ed25519 Signed Approvals (7-Field Cryptographic Binding)

Enroll each approver's personal `approver_pub_key_hex` in `security.rbac.bindings`. Once enrolled, unsigned approvals are rejected fail-closed with `ErrApprovalSignatureInvalid`. Approvers sign each ticket canonically (`vraxter.approval.v1`), binding ticket ID, decision ID, action/plan hash, requester, approver, tenant/vertical, policy/execution hashes, nonce, and expiry:

```bash
vraxter approval sign \
  --approval-id <approval-id> \
  --decision-id <decision-id> \
  --tenant default \
  --vertical secops \
  --action-hash <action-hash> \
  --requested-by alice \
  --approver bob \
  --nonce <nonce> \
  --policy-hash <policy-hash> \
  --exec-hash <execution-context-hash> \
  --expires-at <rfc3339nano-timestamp> \
  --key ~/.keys/bob.ed25519 \
  --out signed-approval.json

vraxter --home /var/lib/vraxter approval approve --nonce <nonce> --signed-approval signed-approval.json <approval-id>
```

Add `--plan-hash <plan-hash>` when approving plan-bound executions.

## 5. Explicit UDS Impersonation Contract (`x-vraxter-act-as`)

Identity delegation over local UDS (required when colocating `vraxter web`) is **default-deny** even for `security_admin`. Opt in explicitly in signed `config.yaml` with tight bounds:

```yaml
security:
  impersonation:
    enabled: true
    allowed_delegators: ["local-admin"]
    allowed_tenants: ["default"]
    allowed_verticals: ["secops"]
    max_role: operator
    allow_mutations: true
    max_ttl: 5m
```

## 6. Secure Admin Web Console BFF, OIDC PKCE & Observability

Run `vraxter web` strictly behind a TLS-terminating reverse proxy using `--web-config bff.yaml` and `--secure-cookies` (never pass client secrets via CLI flags or YAML; inject `VRAXTER_OIDC_CLIENT_SECRET` strictly from environment):

```yaml
# bff.yaml
listen: 127.0.0.1:8088
session_ttl: 15m
secure_cookies: true
oidc:
  issuer: https://idp.example.com/realms/vraxter
  client_id: vraxter-console
  redirect_uri: https://console.example.com/api/auth/oidc/callback
  claim: email
  require_email_verified: true
  jwks_url: https://idp.example.com/realms/vraxter/protocol/openid-connect/certs
  disable_bootstrap_login: true
  state_db: /var/lib/vraxter/bff_state.db
```

```bash
export VRAXTER_OIDC_CLIENT_SECRET="<secret-from-vault>"
vraxter --home /var/lib/vraxter --tenant default --vertical secops web --web-config /etc/vraxter/bff.yaml
```

- When `disable_bootstrap_login: true`, `vraxter web` omits `bootstrap_token` from stdout and disables local token login.
- `vraxter web` auto-derives `TrustedAuditPubKeyHex` from `<home>/audit.key` (or pass `--trusted-audit-pubkey <64-hex>`) so evidence verification never falls back to self-signed bundle keys.
- Verify offline delegation chains with local revocation checks via:
  ```bash
  vraxter delegate verify --chain chain.json --pubkeys node-a=<hex> --recipient node-b --revocations-home /var/lib/vraxter
  ```
- Bind `--obs-listen 127.0.0.1:9090` on loopback or an internal scrape network (`/healthz` and `/readyz` expose zero internal metadata).
