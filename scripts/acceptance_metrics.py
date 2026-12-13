#!/usr/bin/env python3
"""Compute the layer-2 acceptance metrics (north star) from a live/persisted database.

HONESTY RULES
  * Zero turns in the window means UNMEASURED, never 0% and never 100%.
  * Every metric below is labelled `measured` or `proxy`. A proxy is documented as such.

    python3 scripts/acceptance_metrics.py --db <data>/acp.db [--since 7d] [--json]
    python3 scripts/acceptance_metrics.py --db <data>/acp.db --check   # thresholds from BRD

Metrics (definitions per GLOSSARY.md / docs/00-product-brief.md §7):
  turns_total        turns queued in the window
  success_rate       succeeded / (succeeded + failed)          [cancelled excluded: "非用户取消"]
  unattended_rate    1 - human_touched / turns_total           [measured from turn.source]
  approval_rate      turns with >=1 approval / total
  human_touched      turns whose source is human-originated (api / channel / email / supervision_reply)
                     OR that carry an approval decided by "human"
  unattributed       approvals decided by "human" whose turn_id is NULL (cannot be attributed)
  Residual risk       source=api also covers automation driven by a static API key, so a bot posting
                     turns without an actor is counted as human. There is no actor column to fix that;
                     the real fix is a person-bound identity (migration 0010) — out of scope here.
  parked_ask_user    sessions currently waiting with wait_reason=ask_user
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import sqlite3
import sys
from pathlib import Path

MIN_TURNS = 50
THRESHOLDS = {"unattended_rate": 0.80, "approval_rate_max": 0.05, "success_rate": 0.95}


def since_expr(raw: str) -> str:
    if not raw:
        return ""
    now = dt.datetime.now(dt.timezone.utc)
    m = {"h": "hours", "d": "days", "w": "weeks"}.get(raw[-1])
    if not m:
        raise SystemExit("--since expects e.g. 24h, 7d, 2w")
    return (now - dt.timedelta(**{m: int(raw[:-1])})).strftime("%Y-%m-%dT%H:%M:%SZ")


def metric(db: Path, since: str) -> dict:
    con = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
    con.row_factory = sqlite3.Row
    where = "WHERE queued_at >= ?" if since else ""
    args = (since,) if since else ()

    rows = con.execute(f"SELECT status, id, source FROM turn {where}", args).fetchall()
    total = len(rows)
    by_status: dict[str, int] = {}
    human_sources = {"api", "channel", "email", "supervision_reply"}
    human_turns = {r["id"] for r in rows if r["source"] in human_sources}
    for r in rows:
        by_status[r["status"]] = by_status.get(r["status"], 0) + 1
    succeeded = by_status.get("succeeded", 0)
    failed = by_status.get("failed", 0)
    denom = succeeded + failed

    human_touched, approval_touched, unattributed = 0, 0, 0
    try:
        awhere = "AND queued_at >= ?" if since else ""
        decided_human = con.execute(
            "SELECT DISTINCT a.turn_id FROM approval a JOIN turn t ON t.id = a.turn_id "
            "WHERE a.decided_at IS NOT NULL AND a.decided_by = 'human' AND a.turn_id IS NOT NULL " + awhere,
            args,
        ).fetchall()
        human_turns |= {r[0] for r in decided_human if r[0]}
        human_touched = len(human_turns)
        approval_touched = con.execute(
            "SELECT COUNT(DISTINCT a.turn_id) FROM approval a JOIN turn t ON t.id = a.turn_id "
            "WHERE a.turn_id IS NOT NULL " + awhere, args
        ).fetchone()[0] or 0
        unattributed = con.execute(
            "SELECT COUNT(*) FROM approval WHERE decided_by = 'human' AND decided_at IS NOT NULL "
            "AND (turn_id IS NULL OR turn_id = '')"
        ).fetchone()[0] or 0
    except sqlite3.Error:
        human_touched = approval_touched = -1

    parked = con.execute("SELECT COUNT(*) FROM agent_session WHERE status='waiting' AND wait_reason='ask_user'").fetchone()[0]
    con.close()

    out = {
        "window_since": since or "all",
        "turns_total": total,
        "by_status": by_status,
        "success_rate": (succeeded / denom) if denom else None,
        "unattended_rate": (1 - human_touched / total) if total and human_touched >= 0 else None,
        "approval_rate": (approval_touched / total) if total and approval_touched >= 0 else None,
        "human_touched_turns": human_touched,
        "unattributed_human_decisions": unattributed,
        "human_sources": sorted(human_sources),
        "parked_ask_user": parked,
        "measured": total >= MIN_TURNS,
        "min_turns": MIN_TURNS,
    }
    return out


def verdict(m: dict) -> list[str]:
    if not m["measured"]:
        return [f"UNMEASURED: {m['turns_total']} turns < {m['min_turns']} required; thresholds are not judged"]
    bad = []
    sr, ur, ar = m["success_rate"], m["unattended_rate"], m["approval_rate"]
    if sr is None or sr < THRESHOLDS["success_rate"]:
        bad.append(f"success_rate {sr} < {THRESHOLDS['success_rate']}")
    if ur is None or ur < THRESHOLDS["unattended_rate"]:
        bad.append(f"unattended_rate {ur} < {THRESHOLDS['unattended_rate']}")
    if ar is None or ar > THRESHOLDS["approval_rate_max"]:
        bad.append(f"approval_rate {ar} > {THRESHOLDS['approval_rate_max']}")
    return bad or ["all thresholds met"]


def fmt(v) -> str:
    return "—" if v is None else (f"{v:.1%}" if isinstance(v, float) else str(v))


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--db", required=True)
    p.add_argument("--since", default="7d")
    p.add_argument("--json", action="store_true")
    p.add_argument("--check", action="store_true", help="exit 1 when measured and below threshold")
    a = p.parse_args()
    db = Path(a.db)
    if not db.exists():
        print(f"UNMEASURED: no database at {db}", file=sys.stderr)
        return 2
    m = metric(db, since_expr(a.since))
    notes = verdict(m)
    if a.json:
        print(json.dumps({**m, "verdict": notes}, indent=2, ensure_ascii=False))
    else:
        print(f"# 第 2 层指标（窗口 {m['window_since']}，来源 {db}）\n")
        print("| 指标 | 值 | 口径 |\n|---|---|---|")
        print(f"| 回合总数 | {m['turns_total']} | measured |")
        print(f"| 回合成功率 | {fmt(m['success_rate'])} | measured：succeeded/(succeeded+failed) |")
        print(f"| 无人率 | {fmt(m['unattended_rate'])} | measured：1−人工来源回合/总回合（来源：{'/'.join(m['human_sources'])}） |")
        print(f"| 审批介入率 | {fmt(m['approval_rate'])} | measured：含审批的回合/总回合 |")
        print(f"| 无法归属的人工决定 | {m['unattributed_human_decisions']} | 已由 human 决定但没有 turn_id 的审批 |")
        print(f"| 当前 park 等人工 | {m['parked_ask_user']} | measured |")
        print(f"\n状态：{'MEASURED' if m['measured'] else 'UNMEASURED'}（门槛 {m['min_turns']} 回合）")
        print("判定：" + "；".join(notes))
    if a.check and m["measured"] and notes[0] != "all thresholds met":
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
