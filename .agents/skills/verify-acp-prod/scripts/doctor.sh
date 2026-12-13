#!/usr/bin/env bash
# Read-only verdict: is this instance worth driving?
set -uo pipefail
: "${WORK_DIR:?source \$WORK_DIR/env.sh first (printed by up.sh)}"
fail=0
show() { printf '%-28s %s\n' "$1" "$2"; }

if kill -0 "${SERVER_PID:-0}" 2>/dev/null; then show "process $SERVER_PID" "alive"; else show "process $SERVER_PID" "DEAD"; fail=1; fi
code=$(curl -s -o /dev/null -w '%{http_code}' "$BASE_URL/healthz"); [ "$code" = 200 ] && show healthz 200 || { show healthz "$code"; fail=1; }
code=$(curl -s -o /dev/null -w '%{http_code}' "$BASE_URL/readyz");  [ "$code" = 200 ] && show readyz 200  || { show readyz "$code"; fail=1; }
body=$(curl -s -w '\n%{http_code}' -H "Authorization: Bearer $TOKEN" "$BASE_URL/v1/whoami")
code=$(printf '%s' "$body" | tail -1); ident=$(printf '%s' "$body" | sed '$d')
[ "$code" = 200 ] && show whoami "200 $ident" || { show whoami "$code (token/base-url mismatch?)"; fail=1; }

[ "$fail" = 0 ] && echo "DOCTOR: OK ($BASE_URL)" || echo "DOCTOR: FAIL — relaunch, do not keep driving"
exit "$fail"
