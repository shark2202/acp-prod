#!/usr/bin/env bash
# Run the gate-level acceptance baseline (layer 1 of baseline.md) and record it.
set -uo pipefail
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../.." && pwd)"; cd "$REPO"
TS="$(date -u +%Y%m%dT%H%M%SZ)"; EV=".verify/acp-prod/$TS"; mkdir -p "$EV"
OUT="$EV/baseline.txt"; : > "$OUT"
fail=0

run() { # run <id> <label> <command...>
  local id="$1" label="$2"; shift 2
  if "$@" >"$EV/$id.log" 2>&1; then
    printf '%-4s %-42s PASS\n' "$id" "$label" | tee -a "$OUT"
  else
    printf '%-4s %-42s FAIL  (see %s)\n' "$id" "$label" "$EV/$id.log" | tee -a "$OUT"
    fail=1
  fi
}
skip() { printf '%-4s %-42s SKIP  %s\n' "$1" "$2" "$3" | tee -a "$OUT"; }

printf 'baseline %s\nrepo %s\nhead %s\n\n' "$TS" "$REPO" "$(git rev-parse --short HEAD 2>/dev/null || echo n/a)" | tee -a "$OUT"

if [ "${BASELINE_A0:-0}" = 1 ]; then
  run G1 "make a0 (slow, flaky today)" make a0
else
  skip G1 "make a0" "set BASELINE_A0=1 (fixed 2026-12-13; run to confirm)"
fi
run G2 "contracts/check_closure.py"        python3 contracts/check_closure.py
run G3 "contracts/check_consistency.py"    python3 contracts/check_consistency.py
run G4 "modeling/build.py --check"         python3 modeling/build.py --check
run G5 "modeling/closure_check.py"         python3 modeling/closure_check.py
if command -v onto >/dev/null; then
  run G7 "make ontology-check"             make ontology-check
else
  skip G7 "make ontology-check" "onto binary not installed"
fi
run G8 "ATDD 判据矩阵 is fresh"            python3 scripts/gen_acceptance_criteria.py --check
if [ -n "${BASELINE_DB:-}" ]; then
  run G9 "layer-2 产品指标 (${BASELINE_DB})" python3 scripts/acceptance_metrics.py --db "$BASELINE_DB" --since "${BASELINE_SINCE:-7d}" --check
else
  skip G9 "layer-2 产品指标" "set BASELINE_DB=<data>/acp.db after driving traffic (UNMEASURED without it)"
fi
ff=0
if [ "${BASELINE_ACCEPTANCE:-0}" = 1 ]; then
  run G6 "make acceptance (slow)" make acceptance
else
  skip G6 "make acceptance" "set BASELINE_ACCEPTANCE=1 (~6 min); latest report is reused otherwise"
  python3 - "$EV/g6-latest.txt" <<'PYEOF' | tee -a "$OUT"
import hashlib, json, pathlib, sys
p = pathlib.Path("acceptance/reports/latest.json")
if not p.exists():
    print("G6   latest acceptance report          SKIP  (no acceptance/reports/latest.json)"); sys.exit(0)
d = json.loads(p.read_text()); c = d.get("coverage", {})
h = hashlib.sha256()
files = sorted(str(q) for q in pathlib.Path(".").rglob("*.go")
               if ".git" not in q.parts and "vendor" not in q.parts)
for name in files:
    h.update(name.encode()); h.update(b"\0")
    h.update(pathlib.Path(name).read_bytes()); h.update(b"\0")
current = h.hexdigest()[:16]
same = current == d.get("prod_tree_hash")
ok = d.get("failed", 1) == 0 and same
why = "" if same else " — STALE: report tree " + str(d.get("prod_tree_hash")) + " != current " + current + "; rerun make acceptance"
tag = "PASS" if ok else "FAIL"
print("G6   latest acceptance report           " + tag + "  " + str(d.get("passed")) + "/" + str(d.get("total")) + " cases, FR " + str(c.get("covered")) + "/" + str(c.get("requirements")) + ", gap " + str(c.get("gap")) + ", head " + str(d.get("git_head")) + why)
PYEOF
fi

printf '\nlayer 2 (product metrics): NOT MEASURED — see baseline.md §第 2 层\n' | tee -a "$OUT"
printf 'exit %s\n' "$fail" | tee -a "$OUT"
[ "$fail" = 0 ] || { echo "BASELINE: FAIL"; exit 1; }
echo "BASELINE: PASS (with SKIPs above; SKIP is not a pass)"
