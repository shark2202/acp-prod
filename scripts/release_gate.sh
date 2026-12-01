#!/usr/bin/env bash
# ACP Prod — release gate (D7).
#
# One reproducible, fail-closed command an operator or CI can run before a
# release. It exercises exactly the §3.8 D7 criteria:
#   1. CGO_ENABLED=0 cross-platform build (darwin/arm64 + linux/amd64)
#   2. go vet
#   3. go test -count=1 ./...
#   4. core -race (scheduler, webhook-matcher, api, app)
#   5. dependency direction (scripts/check_deps.sh)
#   6. contract closure (contracts/check_closure.py)
#   7. contract/behavior consistency (contracts/check_consistency.py)
#   8. migration up -> down -> up roundtrip
#   9. OpenAPI document parses
# Any failure exits non-zero; success prints "RELEASE GATE: PASS".
set -Eeuo pipefail

cd "$(dirname "$0")/.."

fail() { echo "RELEASE GATE: FAIL ($1)" >&2; exit 1; }
trap 'fail "line $LINENO: $BASH_COMMAND"' ERR

step() { echo "==> $*"; }

require() { command -v "$1" >/dev/null 2>&1 || fail "missing tool: $1"; }

require go
require python3
require sqlite3

step "1/9 CGO_ENABLED=0 cross-platform build (darwin/arm64, linux/amd64)"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...

step "2/9 go vet"
go vet ./...

step "3/9 go test -count=1 ./..."
go test -count=1 ./...

step "4/9 core -race"
go test -count=1 -race ./internal/scheduler/ ./internal/webhook-matcher/ ./internal/api/ ./internal/app/

step "5/9 dependency direction"
bash scripts/check_deps.sh

step "6/9 contract closure"
python3 contracts/check_closure.py

step "7/9 contract consistency"
python3 contracts/check_consistency.py

step "8/9 migration up -> down -> up roundtrip"
# One sqlite3 process = one in-memory DB, so up/down/up run against the same
# schema state. A clean roundtrip proves down.sql fully reverses up.sql.
{ cat internal/platform/migrate/sql/0001_init.up.sql
  cat internal/platform/migrate/sql/0001_init.down.sql
  cat internal/platform/migrate/sql/0001_init.up.sql
} | sqlite3 :memory: >/dev/null

step "9/9 OpenAPI + alerts parse"
python3 - <<'PY'
import sys, yaml
for path in ("contracts/openapi.yaml", "alerts.yml"):
    try:
        yaml.safe_load(open(path))
    except Exception as e:  # noqa: BLE001
        sys.exit(f"parse failed for {path}: {e}")
print("openapi.yaml + alerts.yml parse OK")
PY

echo "RELEASE GATE: PASS"
