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
#  10. acceptance coverage: report bound to this working tree, zero open P0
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
require git

step "1/10 CGO_ENABLED=0 cross-platform build (darwin/arm64, linux/amd64)"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...

step "2/10 go vet"
go vet ./...

step "3/10 go test -count=1 ./..."
go test -count=1 ./...

step "4/10 core -race"
go test -count=1 -race ./internal/scheduler/ ./internal/webhook-matcher/ ./internal/api/ ./internal/app/

step "5/10 dependency direction"
bash scripts/check_deps.sh

step "6/10 contract closure"
python3 contracts/check_closure.py

step "7/10 contract consistency"
python3 contracts/check_consistency.py

step "8/10 migration up -> down -> up roundtrip"
# One sqlite3 process = one in-memory DB, so up/down/up run against the same
# schema state. A clean roundtrip proves down.sql fully reverses up.sql.
{ cat internal/platform/migrate/sql/0001_init.up.sql
  cat internal/platform/migrate/sql/0001_init.down.sql
  cat internal/platform/migrate/sql/0001_init.up.sql
} | sqlite3 :memory: >/dev/null

step "9/10 OpenAPI + alerts parse"
python3 - <<'PY'
import sys, yaml
for path in ("contracts/openapi.yaml", "alerts.yml"):
    try:
        yaml.safe_load(open(path))
    except Exception as e:  # noqa: BLE001
        sys.exit(f"parse failed for {path}: {e}")
print("openapi.yaml + alerts.yml parse OK")
PY

step "10/10 acceptance coverage + report fingerprint (blocking P0 = 0)"
# Deliberately not a command substitution: with set -E the ERR trap is inherited
# by the substitution subshell and fires before the message can be captured.
_accept_out=$(mktemp)
if python3 - >"$_accept_out" 2>&1 <<'STEPS'
import json, os, subprocess, sys, hashlib, datetime

REPORT = "acceptance/reports/latest.json"
KNOWN = {"P0", "P1", "P2", "P3"}

def die(msg):
    print(f"REASON: {msg}")
    sys.exit(1)

def detail(msg):
    print(f"  {msg}")

WAIVER_DIR = "acceptance/waivers"

def load_waivers():
    waivers = {}
    if not os.path.isdir(WAIVER_DIR):
        return waivers
    for name in sorted(os.listdir(WAIVER_DIR)):
        if not name.endswith(".json"):
            continue
        path = os.path.join(WAIVER_DIR, name)
        try:
            w = json.load(open(path, encoding="utf-8"))
        except Exception as e:
            die(f"waiver {path} is not valid JSON: {e}")
        rid = str(w.get("requirement") or "").strip()
        if not rid:
            die(f"waiver {path} has no requirement")
        if rid in waivers:
            die(f"duplicate waiver for {rid}")
        if w.get("status") != "accepted":
            die(f"waiver {path} status must be accepted")
        for field in ("approved_by", "approved_at", "rationale", "review_by"):
            if not str(w.get(field) or "").strip():
                die(f"waiver {path} missing {field}")
        try:
            review = datetime.date.fromisoformat(str(w["review_by"]))
        except Exception:
            die(f"waiver {path} review_by is not YYYY-MM-DD")
        if review < datetime.date.today():
            die(f"waiver {path} expired on {review}")
        waivers[rid] = w
    return waivers

def prod_tree_hash():
    # Hash working-tree Go content, not the HEAD tree: uncommitted production
    # edits must invalidate a report. Docs-only edits do not move this hash.
    root = os.getcwd()
    files = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = [d for d in dirnames if d not in (".git", "vendor")]
        for name in filenames:
            if name.endswith(".go"):
                files.append(os.path.relpath(os.path.join(dirpath, name), root))
    if not files:
        die("production tree hash: no Go files found; refusing to judge a report against an empty tree")
    h = hashlib.sha256()
    for name in sorted(files):
        h.update(name.encode("utf-8"))
        h.update(b"\0")
        with open(name, "rb") as fh:
            h.update(fh.read())
        h.update(b"\0")
    return h.hexdigest()[:16]

try:
    head = subprocess.check_output(
        ["git", "rev-parse", "HEAD"], text=True, stderr=subprocess.DEVNULL
    ).strip()
except Exception:
    die("not a git work tree, or git is unavailable; the report cannot be bound to a commit")

if not os.path.exists(REPORT):
    die(f"{REPORT} missing; acceptance has never been recorded")

try:
    r = json.load(open(REPORT, encoding="utf-8"))
except Exception as e:
    die(f"{REPORT} is not valid JSON: {e}")

# Bind the report to the production Go tree, not to a commit hash: docs-only
# commits must not invalidate it, and any code change must. Older reports
# without prod_tree_hash fall back to the commit-ancestor check.
rep_hash = str(r.get("prod_tree_hash") or "").strip()
if rep_hash:
    cur_hash = prod_tree_hash()
    if rep_hash != cur_hash:
        die(f"report is stale: prod_tree_hash={rep_hash} working-tree={cur_hash}; regenerate {REPORT} on this code")
else:
    rep = str(r.get("git_head") or "").strip()
    if not rep:
        die(f"{REPORT} has no git_head or prod_tree_hash; it cannot be bound to a working tree")
    if not (head.startswith(rep) or rep.startswith(head)):
        die(f"report is stale: report={rep} HEAD={head}; regenerate {REPORT} on this commit")

reqs = r.get("requirements") or []
if not reqs:
    die(f"{REPORT} lists zero requirements; nothing was judged")

open_reqs, unjudgeable = [], []
for x in reqs:
    rid, cases = x.get("id"), (x.get("cases") or [])
    cov, pri = x.get("coverage"), x.get("priority")
    if cov == "PASS" and not cases:
        unjudgeable.append(f"{rid}: coverage=PASS but cases is empty")
    if cov not in ("PASS", "GAP"):
        unjudgeable.append(f"{rid}: coverage={cov!r} is not a known value")
    if pri not in KNOWN:
        unjudgeable.append(f"{rid}: priority={pri!r} is not P0/P1/P2")
    if cov != "PASS":
        open_reqs.append(x)

# Unknown is not a pass: if the report cannot be judged, go red on the report
# itself instead of on a number derived from it.
if unjudgeable:
    for line in unjudgeable:
        detail(f"UNJUDGEABLE {line}")
    detail(f"{len(unjudgeable)} record(s) unjudgeable in {REPORT}; fix the acceptance harness, not the threshold")
    die(f"{len(unjudgeable)} requirement record(s) unjudgeable in {REPORT}")

p0 = [x for x in open_reqs if x.get("priority") == "P0"]
waivers = load_waivers()
for rid in waivers:
    if not any(x.get("id") == rid for x in reqs):
        die(f"waiver target {rid} is not a known requirement")
blocking_p0 = [x for x in p0 if x.get("id") not in waivers]
print(f"FR coverage {len(reqs) - len(open_reqs)}/{len(reqs)}, uncovered {len(open_reqs)} (P0 {len(p0)}, waived {len(p0) - len(blocking_p0)})")
for x in open_reqs:
    suffix = ""
    if x.get("id") in waivers:
        suffix = f" (WAIVED by {waivers[x['id']]['approved_by']}, review {waivers[x['id']]['review_by']})"
    print(f"  GAP {x.get('id')} [{x.get('priority')}] {str(x.get('statement') or '')[:70]}{suffix}")
if blocking_p0:
    detail(f"{len(blocking_p0)} P0 requirement(s) have no mapped test case and no accepted waiver; the release is not qualified")
    die(f"open P0 = {len(blocking_p0)} (waived {len(p0) - len(blocking_p0)})")
print("acceptance coverage OK")
STEPS
then
  grep -v '^REASON: ' "$_accept_out" || true
  rm -f "$_accept_out"
else
  _accept_msg=$(sed -n 's/^REASON: //p' "$_accept_out" | tail -n 1)
  grep -v '^REASON: ' "$_accept_out" || true
  rm -f "$_accept_out"
  fail "${_accept_msg:-step 10 produced no reason; treat as unverified}"
fi

echo "RELEASE GATE: PASS"
