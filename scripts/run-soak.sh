#!/usr/bin/env bash
# Production 72h / 7-day Linux Soak Test Runner for Vraxter Core
# Usage:
#   ./scripts/run-soak.sh 72h ./soak-72h-out
#   ./scripts/run-soak.sh 168h ./soak-7d-out
set -euo pipefail

DURATION="${1:-72h}"
OUT_DIR="${2:-./soak-report-$(date -u +%Y%m%dT%H%M%SZ)}"
WORKERS="${3:-4}"
CORE_DIR="${VRAXTER_CORE_DIR:-../vraxter-core}"

mkdir -p "${OUT_DIR}"
echo "Starting Vraxter Soak Test: duration=${DURATION} workers=${WORKERS} out=${OUT_DIR}"

cd "${CORE_DIR}"
CGO_ENABLED=0 go test -v -timeout 0 ./test/soak \
  -run TestP3_SoakSustainedMixedWorkload \
  -soak.duration="${DURATION}" \
  -soak.workers="${WORKERS}" \
  -soak.outdir="$(cd - >/dev/null && realpath "${OUT_DIR}")" \
  | tee "${OUT_DIR}/soak.log"

if command -v go >/dev/null 2>&1 && [ -f "${OUT_DIR}/heap_start.pprof" ] && [ -f "${OUT_DIR}/heap_end.pprof" ]; then
  go tool pprof -top -diff_base="${OUT_DIR}/heap_start.pprof" "${OUT_DIR}/heap_end.pprof" > "${OUT_DIR}/heap_diff.txt" || true
fi
echo "Soak complete. Report: ${OUT_DIR}/soak_report.json"
