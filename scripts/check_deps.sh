#!/usr/bin/env bash
# Dependency-direction gate for A0 (implementation-plan.md A0-2/A0-3, P4).
# Exits non-zero on any violation. bash 3.2 compatible (no associative arrays).
set -euo pipefail
cd "$(dirname "$0")/.."

MODULES="agent-adapter supervisor turn-queue scheduler event-bus-outbox resource-store config-reconciler secret-resolver authn-authz webhook-matcher sender-transport channel-host sentinel-evaluator notifier mcp-adapter approval-service plugin-host cli observer object-store"
# Regex of every module import path (used to detect cross-module imports).
MOD_REGEX="acpprod/internal/(agent-adapter|supervisor|turn-queue|scheduler|event-bus-outbox|resource-store|config-reconciler|secret-resolver|authn-authz|webhook-matcher|sender-transport|channel-host|sentinel-evaluator|notifier|mcp-adapter|approval-service|plugin-host|cli|observer|object-store)"

fail=0

# --- A0-2: the ports package must not import os / database/sql / fsnotify -----
forbidden=$(go list -deps ./internal/ports | grep -E '^(os|database/sql|github.com/fsnotify/fsnotify)$' || true)
if [ -n "$forbidden" ]; then
  echo "FAIL A0-2: internal/ports transitively imports:"
  echo "$forbidden" | sed 's/^/  - /'
  fail=1
else
  echo "OK  A0-2: internal/ports deps clean (no os/database-sql/fsnotify)"
fi

# --- A0-3: the 20 implementation packages must not import each other --------
for m in $MODULES; do
  if [ ! -d "internal/$m" ]; then
    echo "FAIL A0-3: missing module package internal/$m"
    fail=1
    continue
  fi
  bad=$(go list -f '{{join .Imports "\n"}}' "./internal/$m" 2>/dev/null \
        | grep -E "^${MOD_REGEX}$" \
        | grep -v "^acpprod/internal/${m}$" || true)
  if [ -n "$bad" ]; then
    echo "FAIL A0-3: internal/$m imports sibling module(s):"
    echo "$bad" | sed 's/^/  - /'
    fail=1
  fi
done
[ $fail -eq 0 ] && echo "OK  A0-3: no cross-module imports among 20 packages"

# --- A0-3 (access): internal/api must import only ports, never */impl --------
if [ -d internal/api ]; then
  bad=$(go list -f '{{join .Imports "\n"}}' ./internal/api 2>/dev/null \
        | grep -E 'acpprod/internal/' | grep -v 'acpprod/internal/ports' || true)
  if [ -n "$bad" ]; then
    echo "FAIL A0-3: internal/api imports implementation packages:"
    echo "$bad" | sed 's/^/  - /'
    fail=1
  else
    echo "OK  A0-3: internal/api imports only ports"
  fi
fi

if [ $fail -ne 0 ]; then
  echo "DEP DIRECTION: FAIL"
  exit 1
fi
echo "DEP DIRECTION: PASS"
