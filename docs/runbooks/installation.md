# Runbook: Installation (Linux, Windows, Air-Gapped & Containers)

## 1. Verify Release Artifacts Offline

Before installing any Vraxter binary, verify `SHA256SUMS.txt` and its Ed25519 signature (`SHA256SUMS.txt.sig`) completely offline:

```bash
vraxter verify-release --dir ./release-v1.5.0
```

## 2. Bootstrap Node Home

```bash
sudo useradd --system --home-dir /var/lib/vraxter --create-home --shell /usr/sbin/nologin vraxter
sudo -u vraxter vraxter --home /var/lib/vraxter init --yes --vertical secops
```

## 3. Native Service Installation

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

## 4. Verify Health & Diagnostics

```bash
vraxter --home /var/lib/vraxter doctor
curl -s http://127.0.0.1:9090/healthz   # {"status":"ok"}
curl -s http://127.0.0.1:9090/readyz    # {"status":"ready"}
```
