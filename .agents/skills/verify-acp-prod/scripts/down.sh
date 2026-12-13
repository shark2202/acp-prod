#!/usr/bin/env bash
# Stop only the instance this run started.
set -uo pipefail
: "${WORK_DIR:?source \$WORK_DIR/env.sh first}"
PID="$(cat "$WORK_DIR/pid" 2>/dev/null || true)"
if [ -n "${PID:-}" ] && kill -0 "$PID" 2>/dev/null; then
  kill -TERM "$PID" 2>/dev/null || true
  for _ in $(seq 1 80); do kill -0 "$PID" 2>/dev/null || break; sleep 0.1; done
  kill -0 "$PID" 2>/dev/null && kill -KILL "$PID" 2>/dev/null || true
  echo "stopped pid $PID"
else
  echo "pid ${PID:-none} not running; nothing to stop"
fi
if [ "${KEEP_WORK:-0}" = 1 ]; then echo "kept $WORK_DIR (KEEP_WORK=1)"; else rm -rf "$WORK_DIR" && echo "removed $WORK_DIR"; fi
echo "evidence stays under .verify/acp-prod/"
