# Runbook: Installation (Linux, Windows, Air-Gapped & Containers)

**Verified against:** `vraxter v1.14.3` (`core v1.9.2`, `ui v1.7.0`)

## 1. Verify Release Artifacts Offline

Before installing any Vraxter binary, verify `SHA256SUMS.txt` and its Ed25519 signature (`SHA256SUMS.txt.sig`) completely offline against the pinned official release public key (`12d2347d6d87fd249395d99b9a099367330bcd57b1d0fa58ae2651dc2570e294`):

```bash
# When only a single-platform archive + SBOM are present in the directory:
vraxter verify-release \
  --sums ./release-v1.14.3/SHA256SUMS.txt \
  --sig  ./release-v1.14.3/SHA256SUMS.txt.sig \
  --dir  ./release-v1.14.3 \
  --allow-partial
```

Omit `--allow-partial` if every platform archive listed in `SHA256SUMS.txt` is present in `--dir`.

## 2. Bootstrap Node Home

Standard deterministic node:
```bash
sudo useradd --system --home-dir /var/lib/vraxter --create-home --shell /usr/sbin/nologin vraxter
sudo -u vraxter vraxter init --yes --no-detect-ollama --profile deterministic --vertical secops --dir /var/lib/vraxter
```

Air-gapped node (`airgap_mode: true`, `network.default_mode: none`):
```bash
sudo -u vraxter vraxter init --yes --no-detect-ollama --profile airgap --vertical secops --dir /var/lib/vraxter
```

Validate the signed configuration offline before first start:
```bash
vraxter --home /var/lib/vraxter config validate
```

## 3. Native Service Installation

> **Note:** Native OS service wrappers (`systemd` unit / Windows Service installer) require root/Administrator privileges on target hosts and should be validated in staging before production rollout.

### Linux (systemd)
```bash
sudo cp deploy/systemd/vraxterd.service /lib/systemd/system/vraxterd.service
sudo systemctl daemon-reload
sudo systemctl enable --now vraxterd
```

### Windows Service
```powershell
.\deploy\windows\install-service.ps1 -BinaryPath "C:\Program Files\Vraxter\vraxter.exe" -HomeDir "C:\ProgramData\Vraxter"
```

### Air-Gapped Verticals & Skills Mirror
1. On a staging workstation, sync verified `.vxvert` and `.wasm`/`.json` artifacts:
   ```bash
   vraxter mirror sync --from ./staged-artifacts --to ./usb-mirror
   ```
2. On the air-gapped target host, verify checksums and install:
   ```bash
   vraxter mirror verify --dir /mnt/usb-mirror
   vraxter --home /var/lib/vraxter vertical install --file /mnt/usb-mirror/secops.vxvert --pubkey /etc/vraxter/vertical.pub
   ```

## 4. Verify Health, Audit Ledger & Diagnostics

```bash
vraxter --home /var/lib/vraxter doctor
vraxter --home /var/lib/vraxter status
vraxter --home /var/lib/vraxter audit verify

# If --obs-listen 127.0.0.1:9090 is enabled on vraxter up:
curl -s http://127.0.0.1:9090/healthz   # {"status":"ok"}
curl -s http://127.0.0.1:9090/readyz    # {"status":"ready"}
```
