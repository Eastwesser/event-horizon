#!/usr/bin/env bash
# SEC-TEST-3 (slice): gosec via golangci-lint on money/auth edge services only.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if ! command -v golangci-lint >/dev/null 2>&1; then
  echo "golangci-lint not found; install from https://golangci-lint.run/welcome/install/"
  exit 1
fi

DIRS=(
  services/gateway
  services/shop
  services/auth
  services/billing
  services/payment
)

for d in "${DIRS[@]}"; do
  echo "===== gosec: $d ====="
  (cd "$d" && golangci-lint run --disable-all -E gosec ./...)
done

echo "gosec gate OK"