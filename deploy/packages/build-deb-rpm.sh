#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-1.5.0}"
ARCH="${2:-amd64}"
OUT_DIR="${3:-dist/packages}"
mkdir -p "${OUT_DIR}"

CGO_ENABLED=0 GOOS=linux GOARCH="${ARCH}" go build \
  -trimpath \
  -ldflags="-s -w -X main.version=${VERSION}" \
  -o "${OUT_DIR}/vraxter" ./cmd/vraxter

cat > "${OUT_DIR}/nfpm.yaml" <<EOF
name: vraxter
arch: ${ARCH}
platform: linux
version: ${VERSION}
section: admin
priority: optional
maintainer: Vraxter LLC <security@vraxter.io>
description: Vraxter Sovereign Execution Trust Kernel
homepage: https://github.com/vraxter/vraxter
license: Apache-2.0
contents:
  - src: ${OUT_DIR}/vraxter
    dst: /usr/local/bin/vraxter
    file_info:
      mode: 0755
  - src: deploy/systemd/vraxterd.service
    dst: /lib/systemd/system/vraxterd.service
    file_info:
      mode: 0644
EOF

if command -v nfpm >/dev/null 2>&1; then
  nfpm pkg --config "${OUT_DIR}/nfpm.yaml" --packager deb --target "${OUT_DIR}/vraxter_${VERSION}_linux_${ARCH}.deb"
  nfpm pkg --config "${OUT_DIR}/nfpm.yaml" --packager rpm --target "${OUT_DIR}/vraxter_${VERSION}_linux_${ARCH}.rpm"
  echo "Built .deb and .rpm packages in ${OUT_DIR}"
else
  echo "nfpm not installed; generated reproducible nfpm.yaml and static binary in ${OUT_DIR}"
fi
