#!/usr/bin/env bash
# Pre-commit scans. Reports go to scans/, which is never committed.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p scans
status=0
run() {
  local name=$1
  shift
  if "$@" >"scans/$name.log" 2>&1; then
    echo "ok    $name"
  else
    echo "FAIL  $name (see scans/$name.log)"
    status=1
  fi
}
run secrets-history gitleaks git --redact --no-banner .
run secrets-staged gitleaks git --staged --redact --no-banner .
run govulncheck govulncheck ./...
run gosec gosec -quiet -severity medium ./...
run trivy docker run --rm -v "$PWD:/src:ro" aquasec/trivy:latest fs --quiet \
  --scanners vuln,secret,misconfig --severity HIGH,CRITICAL --exit-code 1 \
  --skip-dirs /src/scans /src
exit $status
