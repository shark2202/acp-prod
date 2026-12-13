#!/usr/bin/env bash
# Build and start an isolated acp-prod instance for verification.
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../.." && pwd)"
WORK="${ACPPROD_VERIFY_WORK:-$(mktemp -d "${TMPDIR:-/tmp}/acpprod-verify-XXXXXX")}"
BIN="$WORK/bin"; DATA="$WORK/data"; CFG="$WORK/config"
export ACP_PROD_TOKEN="${ACPPROD_VERIFY_TOKEN:-verify-token-$(date +%s)}"

mkdir -p "$BIN" "$DATA" "$CFG"

for target in "acp-prod:./cmd/server" "fake-agent:./cmd/fake-agent" "acp-mcp:./cmd/acp-mcp" "acp:./cmd/acp"; do
  name="${target%%:*}"; pkg="${target#*:}"
  ( cd "$REPO" && CGO_ENABLED=0 go build -o "$BIN/$name" "$pkg" )
done

PORT="$(python3 - <<'PY'
import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()
PY
)"
BASE="http://127.0.0.1:$PORT"

ACP_PROD_TOKEN="$ACP_PROD_TOKEN" \
ACP_PROD_RATE_LIMIT=600 \
ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE=1 \
  "$BIN/acp-prod" \
    --listen "127.0.0.1:$PORT" \
    --db "$DATA/acp.db" \
    --object-root "$DATA/objects" \
    --config-root "$CFG" \
    --agent-key fake \
    --agent-cmd "$BIN/fake-agent" \
    >"$WORK/server.log" 2>&1 &
PID=$!
echo "$PID" > "$WORK/pid"

ready() { curl -fsS -o /dev/null "$BASE/healthz" && curl -fsS -o /dev/null "$BASE/readyz"; }
for _ in $(seq 1 300); do
  if ready 2>/dev/null; then break; fi
  if ! kill -0 "$PID" 2>/dev/null; then
    echo "server exited during startup; log tail:" >&2; tail -30 "$WORK/server.log" >&2; exit 1
  fi
  sleep 0.1
done
ready 2>/dev/null || { echo "server never became ready; log tail:" >&2; tail -30 "$WORK/server.log" >&2; exit 1; }

cat > "$WORK/env.sh" <<ENV
export WORK_DIR="$WORK"
export BASE_URL="$BASE"
export TOKEN="$ACP_PROD_TOKEN"
export SERVER_PID="$PID"
ENV
echo "WORK_DIR=$WORK"
echo "BASE_URL=$BASE"
echo "TOKEN=$ACP_PROD_TOKEN"
echo "source $WORK/env.sh"
