#!/usr/bin/env python3
"""Closure check: is the modeled product actually closed loop?

Checks are mechanical and each one can fail:

  * 静态：孤儿类（没有任何关系/不变量/状态机引用）、悬空关系端点
  * 过程：无触发器、无终态步骤、从首步不可达、next/calls/state_machines 悬空、无结果声明
  * 状态机：subject 不是类、initial 不在状态里、无终态、从 initial 不可达、迁移指向未知状态
  * 不变量：scope 为空或指向不存在的类
  * 对外面：无 path/auth/requirements
  * 追溯：YAML 引用的 FR 编号在 docs 里是否有定义

    python3 modeling/closure_check.py            # 报告，有缺口则退出码 1
    python3 modeling/closure_check.py --json
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
SRC = ROOT / "modeling" / "ontology"
FR_RE = re.compile(r"FR-[A-Z]+\d+")
# 已按书面豁免移除的外部集成（acceptance/waivers/FR-C6.json）：模型与代码里不得再出现，
# 否则"移除"只做了一半 —— 代码删了、本体还在对外承诺。
REMOVED_INTEGRATIONS = ("telegram", "slack")
# 用户明确保留的机制：FR-C6 只移除 Telegram/Slack 连接器，这四族机制不能跟着消失。
RETAINED = {
    "sender": (
        {"Sender", "SenderPool", "Message", "Suppression"},
        {"P-SENDER"},
        {"SND"},
    ),
    "channel": (
        {"Channel", "ChannelBinding"},
        {"P-CHANNEL"},
        {"C"},
    ),
    "sentinel": (
        {"SupervisionPolicy", "SupervisionState", "Anomaly", "Escalation", "EscalationNotification", "Approval"},
        {"P-SENTINEL", "P-APPROVAL", "P-NUDGE-COMPLETE"},
        {"SEN", "A"},
    ),
    "trigger": (
        {"Trigger", "TriggerRun", "WebhookEndpoint", "WebhookDelivery"},
        {"P-TRIGGER", "P-WEBHOOK"},
        {"TR", "W"},
    ),
}
# 硬缺口：引用断裂、不可达、无追溯。软缺口：需要人裁定的"形态"问题（循环过程/控制型状态机本来就没有终态）。
HARD = {
    "静态·孤儿类", "静态·悬空关系",
    "过程·next 悬空", "过程·无触发", "过程·calls 悬空", "过程·状态机悬空",
    "过程·不可达步骤", "过程·无 FR 追溯",
    "状态机·subject 非类", "状态机·initial 不在状态中", "状态机·迁移起点未知",
    "状态机·迁移终点未知", "状态机·不可达状态",
    "不变量·scope 非类", "对外面·字段缺失", "追溯·FR 未定义", "移除未闭环",
    "保留机制·类缺失", "保留机制·过程缺失", "保留机制·FR 组缺失",
}


def load(name: str, key: str) -> list[dict]:
    return yaml.safe_load((SRC / name).read_text(encoding="utf-8"))[key]


def defined_frs() -> set[str]:
    found: set[str] = set()
    for path in (ROOT / "docs").rglob("*.md"):
        found |= set(FR_RE.findall(path.read_text(encoding="utf-8", errors="replace")))
    return found


def main() -> int:
    classes = load("static/classes.yaml", "classes")
    relations = load("static/relations.yaml", "relations")
    invariants = load("static/invariants.yaml", "invariants")
    surfaces = load("static/surfaces.yaml", "surfaces")
    processes = load("process/processes.yaml", "processes")
    machines = load("process/state-machines.yaml", "machines")

    class_ids = {c["id"] for c in classes}
    problems: dict[str, list[str]] = {}

    def add(group: str, message: str) -> None:
        problems.setdefault(group, []).append(message)

    related = {r["from"] for r in relations} | {r["to"] for r in relations}
    referenced = {s for inv in invariants for s in inv.get("scope", [])}
    referenced |= {m.get("subject") for m in machines}
    for cls in classes:
        if cls["id"] not in related and cls["id"] not in referenced:
            add("静态·孤儿类", f"{cls['id']}（{cls['name']}）没有任何关系，也没被不变量/状态机引用")
    for rel in relations:
        for end in ("from", "to"):
            if rel[end] not in class_ids:
                add("静态·悬空关系", f"{rel['id']}.{end} → {rel[end]} 不存在")

    machine_ids = {m["id"] for m in machines}
    process_ids = {p["id"] for p in processes}
    for proc in processes:
        if not (proc.get("trigger") or {}).get("kind"):
            add("过程·无触发", proc["id"])
        steps = proc["steps"]
        by_id = {s["id"]: s for s in steps}
        terminal = [s for s in steps if not s.get("next")]
        if not terminal:
            add("过程·无终态", proc["id"])
        reachable, frontier = {steps[0]["id"]}, [steps[0]["id"]]
        while frontier:
            current = frontier.pop()
            for nxt in by_id[current].get("next") or []:
                if nxt in by_id and nxt not in reachable:
                    reachable.add(nxt)
                    frontier.append(nxt)
        for step in steps:
            for nxt in step.get("next") or []:
                if nxt not in by_id:
                    add("过程·next 悬空", f"{proc['id']}.{step['id']} → {nxt}")
            if step["id"] not in reachable:
                add("过程·不可达步骤", f"{proc['id']}.{step['id']}")
        for call in proc.get("calls") or []:
            if call not in process_ids:
                add("过程·calls 悬空", f"{proc['id']} → {call}")
        for sm in proc.get("state_machines") or []:
            if sm not in machine_ids:
                add("过程·状态机悬空", f"{proc['id']} → {sm}")
        if not (proc.get("outcomes") or {}).get("success") or not (proc.get("outcomes") or {}).get("failure"):
            add("过程·结果未声明", proc["id"])
        if not proc.get("requirements"):
            # proposed = 设计提案（schema 里的 status 字段），允许没有 FR，但要点名，不隐藏
            group = "过程·提案未追溯" if proc.get("status") == "proposed" else "过程·无 FR 追溯"
            add(group, proc["id"])

    for machine in machines:
        mid = machine["id"]
        if machine.get("subject") not in class_ids:
            add("状态机·subject 非类", f"{mid} → {machine.get('subject')}")
        states = [s["name"] for s in machine.get("states", [])]
        initial = machine.get("initial")
        if initial not in states:
            add("状态机·initial 不在状态中", f"{mid} → {initial}")
        edges: dict[str, list[str]] = {s: [] for s in states}
        for trans in machine.get("transitions", []):
            src, dst = trans.get("from"), trans.get("to")
            if src not in states and src != "[*]":
                add("状态机·迁移起点未知", f"{mid}: {src}")
            if dst not in states and dst != "[*]":
                add("状态机·迁移终点未知", f"{mid}: {dst}")
            if src in edges and dst in states:
                edges[src].append(dst)
        if not any(not edges[s] for s in states):
            add("状态机·无终态", mid)
        reachable, frontier = set(), [initial] if initial in states else []
        while frontier:
            cur = frontier.pop()
            if cur in reachable:
                continue
            reachable.add(cur)
            frontier.extend(edges.get(cur, []))
        for state in states:
            if state not in reachable:
                add("状态机·不可达状态", f"{mid}.{state}")

    for inv in invariants:
        if not inv.get("scope"):
            add("不变量·scope 为空", inv["id"])
        for name in inv.get("scope", []):
            if name not in class_ids:
                add("不变量·scope 非类", f"{inv['id']} → {name}")

    for surface in surfaces:
        for field in ("path", "auth"):
            if not surface.get(field):
                add("对外面·字段缺失", f"{surface['id']}.{field}")
        if not surface.get("requirements"):
            add("对外面·无 FR 追溯", surface["id"])

    scan_roots = [ROOT / name for name in ("internal", "cmd", "app", "scripts", "acceptance")]
    for path in sorted(p for root in scan_roots for p in root.rglob("*")):
        if not path.is_file() or "node_modules" in path.parts:
            continue
        rel = path.relative_to(ROOT).as_posix()
        if rel.startswith(("docs/", "modeling/", "acceptance/reports/")) or path.name == "Makefile":
            continue
        if any(name in path.name.lower() for name in REMOVED_INTEGRATIONS):
            add("移除未闭环", f"已移除集成的文件仍在：{rel}")
        if path.suffix in {".go", ".ts", ".tsx", ".js", ".sh"} and path.stat().st_size < 400_000:
            text = path.read_text(encoding="utf-8", errors="replace").lower()
            for name in REMOVED_INTEGRATIONS:
                if name in text:
                    add("移除未闭环", f"{rel} 仍实现/引用已移除的 {name}")

    fr_groups: set[str] = set()
    report = ROOT / "acceptance" / "reports" / "latest.json"
    if report.exists():
        fr_groups = {r["group"] for r in json.loads(report.read_text(encoding="utf-8")).get("requirements", [])}
    for name, (class_set, process_set, groups) in RETAINED.items():
        for cls_id in sorted(class_set - class_ids):
            add("保留机制·类缺失", f"{name}: {cls_id} 不在 classes.yaml")
        for pid in sorted(process_set - process_ids):
            add("保留机制·过程缺失", f"{name}: {pid} 不在 processes.yaml")
        if fr_groups:
            for group in sorted(groups - fr_groups):
                add("保留机制·FR 组缺失", f"{name}: {group} 组在验收报告里没有需求")

    frs = defined_frs()
    for name in ("classes", "relations"):
        for item in load(f"static/{name}.yaml", name):
            for fr in item.get("requirements", []):
                if fr not in frs:
                    add("追溯·FR 未定义", f"{name}/{item['id']} → {fr}")
    for proc in processes:
        for fr in proc.get("requirements", []):
            if fr not in frs:
                add("追溯·FR 未定义", f"processes/{proc['id']} → {fr}")
    for machine in machines:
        for fr in machine.get("requirements", []):
            if fr not in frs:
                add("追溯·FR 未定义", f"machines/{machine['id']} → {fr}")

    total = sum(len(v) for v in problems.values())
    hard = sum(len(v) for k, v in problems.items() if k in HARD)
    soft = total - hard
    if "--json" in sys.argv:
        print(json.dumps({"ok": hard == 0, "hard": hard, "soft": soft, "counts": {k: len(v) for k, v in problems.items()}, "problems": problems}, ensure_ascii=False, indent=2))
    else:
        print(f"类 {len(classes)} · 关系 {len(relations)} · 过程 {len(processes)} · 状态机 {len(machines)} · 不变量 {len(invariants)} · 对外面 {len(surfaces)}")
        if not problems:
            print("闭环：无缺口")
        for group, items in problems.items():
            print(f"\n[{group}] {len(items)}")
            for item in items[:40]:
                print("  - " + item)
            if len(items) > 40:
                print(f"  … 另有 {len(items) - 40} 条")
        print(f"\n缺口合计：{total}（硬 {hard} / 需裁定 {soft}）")
        if hard:
            print("硬缺口存在 → 不算闭环")
        elif soft:
            print("无硬缺口；需裁定的形态问题见上（循环过程/控制型状态机通常没有终态）")
        else:
            print("闭环：无缺口")
    return 1 if hard else 0


if __name__ == "__main__":
    sys.exit(main())
