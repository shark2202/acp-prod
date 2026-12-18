#!/usr/bin/env python3
"""Build the ACP Prod requirements ontology.

Sources (hand-edited, schema-validated):
  modeling/ontology/static/classes.yaml
  modeling/ontology/static/relations.yaml
  modeling/ontology/static/invariants.yaml
  modeling/ontology/static/surfaces.yaml
  modeling/ontology/process/processes.yaml
  modeling/ontology/process/state-machines.yaml

Outputs (generated, deterministic):
  modeling/dist/ontology.json              agent-facing normalized export
  modeling/dist/ontology.export.schema.json  export JSON Schema
  modeling/dist/ontology.schema.json       source YAML JSON Schema
  modeling/dist/index.html                 human-facing visualization

Usage:
  python3 modeling/build.py --write
  python3 modeling/build.py --check     # non-zero if dist/ is stale or model invalid
"""

from __future__ import annotations

import argparse
import hashlib
import html
import json
import re
import sys
from collections import deque
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
MODEL_DIR = ROOT / "modeling"
ONTO_DIR = MODEL_DIR / "ontology"
DIST_DIR = MODEL_DIR / "dist"
META_SCHEMA = ONTO_DIR / "meta.schema.json"

DOC_FILES = {
    "classes": ONTO_DIR / "static" / "classes.yaml",
    "relations": ONTO_DIR / "static" / "relations.yaml",
    "invariants": ONTO_DIR / "static" / "invariants.yaml",
    "surfaces": ONTO_DIR / "static" / "surfaces.yaml",
    "processes": ONTO_DIR / "process" / "processes.yaml",
    "machines": ONTO_DIR / "process" / "state-machines.yaml",
}

PRODUCT = {
    "name": "ACP Prod",
    "statement": "Headless 的常驻 ACP 运行时 —— harness as a service：不实现 agent，只让外部 ACP agent 常驻、被事件唤醒、被 Sentinel 监督，并通过 HTTP API + JSON 配置被管理、观察和审计。",
    "north_star": "每周成功完成的无人值守回合数（Unattended Successful Turns / week）。",
}

LAYER_ORDER = [
    "tenancy", "identity", "agent", "session", "automation",
    "delivery", "channel", "supervision", "events", "ops",
]
LAYER_LABEL = {
    "tenancy": "租户与环境",
    "identity": "身份与凭据",
    "agent": "Agent 注册",
    "session": "会话与回合",
    "automation": "触发器与 Webhook",
    "delivery": "出站投递",
    "channel": "通道",
    "supervision": "监督与审批",
    "events": "事件",
    "ops": "运维与配置",
}
LAYER_COLOR = {
    "tenancy": "#60a5fa",
    "identity": "#a78bfa",
    "agent": "#22d3ee",
    "session": "#34d399",
    "automation": "#fbbf24",
    "delivery": "#fb923c",
    "channel": "#f472b6",
    "supervision": "#f87171",
    "events": "#818cf8",
    "ops": "#94a3b8",
}
CATEGORY_LABEL = {
    "core": "核心",
    "mechanism": "机制",
    "control": "控制面",
    "ops": "运维",
}


class ModelError(Exception):
    pass


def fail(msg: str) -> None:
    raise ModelError(msg)


def read_text(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def load_yaml(path: Path) -> dict:
    try:
        data = yaml.safe_load(read_text(path))
    except yaml.YAMLError as exc:
        fail(f"{path.relative_to(ROOT)}: YAML 解析失败: {exc}")
    if not isinstance(data, dict):
        fail(f"{path.relative_to(ROOT)}: 顶层必须是 mapping")
    return data


def sha256_bytes(parts: list[bytes]) -> str:
    h = hashlib.sha256()
    for part in parts:
        h.update(part)
    return h.hexdigest()


# ── requirement registry ─────────────────────────────────────────────────────


def load_requirements():
    sys.path.insert(0, str(ROOT))
    try:
        from acceptance.requirements import load_requirements as _load
    except Exception as exc:  # pragma: no cover - repository guard
        fail(f"无法导入 acceptance/requirements.py: {exc}")
    try:
        return _load(ROOT)
    except Exception as exc:
        fail(f"需求注册表加载失败: {exc}")


def fr_sort_key(fr: str):
    m = re.match(r"FR-([A-Z]+)(\d+)$", fr)
    return (m.group(1), int(m.group(2))) if m else (fr, 0)


# ── event catalog ────────────────────────────────────────────────────────────


def parse_event_catalog() -> tuple[list[dict], set[str]]:
    path = ROOT / "contracts" / "event-catalog.md"
    if not path.exists():
        fail("contracts/event-catalog.md 不存在")
    events: list[dict] = []
    seen: set[str] = set()
    family = ""
    for line in read_text(path).splitlines():
        if line.startswith("### "):
            family = line[4:].strip()
        if not line.startswith("| `"):
            continue
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cells) < 2:
            continue
        ev = cells[0].strip("`").strip()
        if not re.fullmatch(r"[a-z][a-z0-9_.]+", ev) or "." not in ev:
            continue
        if ev in seen:
            continue
        seen.add(ev)
        events.append({
            "type": ev,
            "family": family,
            "when": cells[1] if len(cells) > 1 else "",
            "data": cells[2] if len(cells) > 2 else "",
        })
    if len(events) < 50:
        fail(f"事件目录解析疑似失败：只解析到 {len(events)} 个事件")
    return events, seen


# ── validation ───────────────────────────────────────────────────────────────


def validate_schema(docs: dict[str, dict]) -> None:
    try:
        import jsonschema
    except ImportError:
        fail("缺少 jsonschema 依赖：python3 -m pip install jsonschema")
    schema = json.loads(read_text(META_SCHEMA))
    validator = jsonschema.Draft202012Validator(schema)
    for key, doc in docs.items():
        errors = sorted(validator.iter_errors(doc), key=lambda e: list(e.path))
        if errors:
            lines = []
            for err in errors[:6]:
                where = "/".join(str(p) for p in err.path) or "<root>"
                lines.append(f"  - {where}: {err.message}")
            fail(f"{DOC_FILES[key].relative_to(ROOT)} 不符合 meta.schema.json:\n" + "\n".join(lines))


def validate_model(docs: dict[str, dict], events: set[str], reqs) -> dict:
    classes = docs["classes"]["classes"]
    relations = docs["relations"]["relations"]
    invariants = docs["invariants"]["invariants"]
    surfaces = docs["surfaces"]["surfaces"]
    processes = docs["processes"]["processes"]
    machines = docs["machines"]["machines"]

    versions = {doc.get("ontology_version") for doc in docs.values()}
    if len(versions) != 1:
        fail(f"各文档 ontology_version 不一致: {sorted(v for v in versions if v)}")

    class_ids = [c["id"] for c in classes]
    if len(class_ids) != len(set(class_ids)):
        fail("类 id 重复")
    class_by_id = {c["id"]: c for c in classes}

    seen_rel = set()
    for rel in relations:
        if rel["id"] in seen_rel:
            fail(f"关系 id 重复: {rel['id']}")
        seen_rel.add(rel["id"])
        if rel["from"] not in class_by_id:
            fail(f"{rel['id']}: from 类不存在: {rel['from']}")
        if rel["to"] not in class_by_id:
            fail(f"{rel['id']}: to 类不存在: {rel['to']}")

    related = set()
    for rel in relations:
        related.add(rel["from"])
        related.add(rel["to"])
    isolated = [cid for cid in class_ids if cid not in related]
    if isolated:
        fail(f"类未参与任何关系: {isolated}")

    for inv in invariants:
        for scoped in inv["scope"]:
            if scoped not in class_by_id:
                fail(f"{inv['id']}: scope 引用未知类 {scoped}")

    surface_ids = {s["id"] for s in surfaces}
    if len(surface_ids) != len(surfaces):
        fail("接入面 id 重复")

    machine_ids = [m["id"] for m in machines]
    if len(machine_ids) != len(set(machine_ids)):
        fail("状态机 id 重复")
    machine_by_id = {m["id"]: m for m in machines}

    for machine in machines:
        if machine["subject"] not in class_by_id:
            fail(f"{machine['id']}: subject 类不存在 {machine['subject']}")
        state_names = [s["name"] for s in machine["states"]]
        if len(state_names) != len(set(state_names)):
            fail(f"{machine['id']}: 状态名重复")
        if machine["initial"] not in state_names:
            fail(f"{machine['id']}: initial 不在 states 中")
        states = set(state_names)
        for tr in machine["transitions"]:
            if tr["from"] != "[*]" and tr["from"] not in states:
                fail(f"{machine['id']}: transition.from 未知状态 {tr['from']}")
            if tr["to"] != "[*]" and tr["to"] not in states:
                fail(f"{machine['id']}: transition.to 未知状态 {tr['to']}")
            for ev in tr.get("emits", []):
                if ev not in events:
                    fail(f"{machine['id']}: 引用未知事件 {ev}")
        # every declared state must be reachable from the entry set
        starts = {machine["initial"]} | {t["to"] for t in machine["transitions"] if t["from"] == "[*]"}
        adj: dict[str, set[str]] = {s: set() for s in state_names}
        for tr in machine["transitions"]:
            if tr["from"] in adj and tr["to"] in adj:
                adj[tr["from"]].add(tr["to"])
        reachable = set(starts)
        q = deque(starts)
        while q:
            cur = q.popleft()
            for nxt in adj.get(cur, ()):
                if nxt not in reachable:
                    reachable.add(nxt)
                    q.append(nxt)
        missing = [s for s in state_names if s not in reachable]
        if missing:
            fail(f"{machine['id']}: 状态不可达 {missing}")
        terminal = {s["name"] for s in machine["states"] if s.get("terminal")}
        for tr in machine["transitions"]:
            if tr["from"] in terminal:
                fail(f"{machine['id']}: 终态 {tr['from']} 存在出边 → {tr['to']}")

    process_ids = set()
    for proc in processes:
        if proc["id"] in process_ids:
            fail(f"过程 id 重复: {proc['id']}")
        process_ids.add(proc["id"])
        step_ids = [s["id"] for s in proc["steps"]]
        if len(step_ids) != len(set(step_ids)):
            fail(f"{proc['id']}: 步骤 id 重复")
        known_steps = set(step_ids)
        for step in proc["steps"]:
            for nxt in step.get("next", []):
                if nxt not in known_steps:
                    fail(f"{proc['id']}/{step['id']}: next 指向未知步骤 {nxt}")
            for ev in step.get("emits", []):
                if ev not in events:
                    fail(f"{proc['id']}/{step['id']}: 引用未知事件 {ev}")
            for bad in step.get("on_failure", []):
                for ev in bad.get("emits", []):
                    if ev not in events:
                        fail(f"{proc['id']}/{step['id']}: 失败分支引用未知事件 {ev}")
        for sm in proc["state_machines"]:
            if sm not in machine_by_id:
                fail(f"{proc['id']}: 引用未知状态机 {sm}")
        if len(proc["steps"]) < 3:
            fail(f"{proc['id']}: 步骤少于 3，过程建模过粗")

    for proc in processes:
        for called in proc.get("calls", []):
            if called == proc["id"]:
                fail(f"{proc['id']}: calls 不能指向自身")
            if called not in process_ids:
                fail(f"{proc['id']}: calls 引用未知过程 {called}")

    # document references must exist
    doc_files = set()
    for doc in docs.values():
        for value in json.dumps(doc, ensure_ascii=False).split('"'):
            for m in re.findall(r"docs/[A-Za-z0-9_./-]+\.md", value):
                doc_files.add(m)
    missing_docs = sorted(d for d in doc_files if not (ROOT / d).exists())
    if missing_docs:
        fail(f"文档引用不存在: {missing_docs}")

    # FR references + coverage
    known_fr = {r.id for r in reqs}
    refs: dict[str, list[str]] = {}

    def add_refs(owner: str, frs: list[str]) -> None:
        for fr in frs:
            if fr not in known_fr:
                fail(f"{owner}: 引用未知 FR {fr}")
            refs.setdefault(fr, []).append(owner)

    for c in classes:
        add_refs(c["id"], c["requirements"])
    for r in relations:
        add_refs(r["id"], r["requirements"])
    for inv in invariants:
        add_refs(inv["id"], inv["requirements"])
    for s in surfaces:
        add_refs(s["id"], s["requirements"])
    for p in processes:
        add_refs(p["id"], p["requirements"])
    for m in machines:
        add_refs(m["id"], m["requirements"])
        for tr in m["transitions"]:
            add_refs(f"{m['id']}:{tr['from']}→{tr['to']}", tr.get("requirements", []))

    uncovered = sorted(known_fr - set(refs), key=fr_sort_key)
    if uncovered:
        fail(f"以下 FR 没有被任何本体元素追溯: {uncovered}")

    return {
        "refs": refs,
        "class_by_id": class_by_id,
        "machine_by_id": machine_by_id,
        "surface_ids": surface_ids,
        "process_ids": process_ids,
    }


# ── JSON export ──────────────────────────────────────────────────────────────


def build_export(docs: dict[str, dict], events: list[dict], reqs, ctx: dict, model_hash: str) -> dict:
    refs: dict[str, list[str]] = ctx["refs"]
    req_export = []
    for r in reqs:
        item = r.to_dict()
        item["model_refs"] = sorted(refs.get(r.id, []))
        req_export.append(item)

    all_elements = []
    for c in docs["classes"]["classes"]:
        all_elements.append({"id": c["id"], "kind": "class", "name": c["name"]})
    for r in docs["relations"]["relations"]:
        all_elements.append({"id": r["id"], "kind": "relation", "name": r["label"]})
    for i in docs["invariants"]["invariants"]:
        all_elements.append({"id": i["id"], "kind": "invariant", "name": i["statement"][:80]})
    for s in docs["surfaces"]["surfaces"]:
        all_elements.append({"id": s["id"], "kind": "surface", "name": s["name"]})
    for p in docs["processes"]["processes"]:
        all_elements.append({"id": p["id"], "kind": "process", "name": p["name"]})
    for m in docs["machines"]["machines"]:
        all_elements.append({"id": m["id"], "kind": "state_machine", "name": m["name"]})

    priority_counts: dict[str, int] = {}
    for r in reqs:
        priority_counts[r.priority] = priority_counts.get(r.priority, 0) + 1

    stats = {
        "classes": len(docs["classes"]["classes"]),
        "relations": len(docs["relations"]["relations"]),
        "invariants": len(docs["invariants"]["invariants"]),
        "surfaces": len(docs["surfaces"]["surfaces"]),
        "processes": len(docs["processes"]["processes"]),
        "process_steps": sum(len(p["steps"]) for p in docs["processes"]["processes"]),
        "process_calls": sum(len(p.get("calls", [])) for p in docs["processes"]["processes"]),
        "state_machines": len(docs["machines"]["machines"]),
        "states": sum(len(m["states"]) for m in docs["machines"]["machines"]),
        "transitions": sum(len(m["transitions"]) for m in docs["machines"]["machines"]),
        "events": len(events),
        "requirements": len(reqs),
        "requirements_mapped": len(set(refs)),
        "requirements_unmapped": len(set(r.id for r in reqs) - set(refs)),
        "priorities": dict(sorted(priority_counts.items())),
    }

    return {
        "schema": "acp-prod-ontology/v1",
        "ontology_version": docs["classes"]["ontology_version"],
        "product": PRODUCT,
        "source": {
            "documents": [str(p.relative_to(ROOT)) for p in DOC_FILES.values()],
            "model_sha256": model_hash,
            "meta_schema": "modeling/ontology/meta.schema.json",
        },
        "stats": stats,
        "layers": [
            {"id": layer, "name": LAYER_LABEL[layer], "color": LAYER_COLOR[layer]}
            for layer in LAYER_ORDER
        ],
        "classes": docs["classes"]["classes"],
        "relations": docs["relations"]["relations"],
        "invariants": docs["invariants"]["invariants"],
        "surfaces": docs["surfaces"]["surfaces"],
        "processes": docs["processes"]["processes"],
        "state_machines": docs["machines"]["machines"],
        "events": events,
        "requirements": req_export,
        "elements": sorted(all_elements, key=lambda e: e["id"]),
        "coverage": {
            "total": len(reqs),
            "mapped": len(refs),
            "unmapped": sorted(set(r.id for r in reqs) - set(refs), key=fr_sort_key),
        },
    }


# ── SVG layout ───────────────────────────────────────────────────────────────


def er_layout(classes: list[dict]) -> dict:
    by_layer: dict[str, list[dict]] = {layer: [] for layer in LAYER_ORDER}
    for c in classes:
        by_layer.setdefault(c["layer"], []).append(c)
    max_rows = max(len(v) for v in by_layer.values()) if by_layer else 1
    node_w, node_h = 176, 48
    col_w, row_h = 220, 60
    top = 56
    cols = 5
    grid_rows = (len(LAYER_ORDER) + cols - 1) // cols
    cell_h = top + max_rows * row_h + 30
    height = 26 + grid_rows * cell_h + 10
    width = 40 + cols * col_w
    positions = {}
    bands = []
    for idx, layer in enumerate(LAYER_ORDER):
        items = by_layer.get(layer, [])
        grid_r, grid_c = divmod(idx, cols)
        x = 40 + grid_c * col_w
        y0 = 26 + grid_r * cell_h
        bands.append({
            "layer": layer,
            "label": LAYER_LABEL[layer],
            "color": LAYER_COLOR[layer],
            "x": x - 18,
            "y": y0,
            "w": 212,
            "h": cell_h - 18,
        })
        for row, c in enumerate(items):
            positions[c["id"]] = {"x": x, "y": y0 + top + row * row_h, "w": node_w, "h": node_h}
    return {
        "width": width,
        "height": height,
        "node_w": node_w,
        "node_h": node_h,
        "positions": positions,
        "bands": bands,
    }


def render_er_svg(classes: list[dict], relations: list[dict], layout: dict) -> str:
    pos = layout["positions"]
    parts: list[str] = []
    parts.append(
        f'<svg id="erSvg" viewBox="0 0 {layout["width"]} {layout["height"]}" '
        f'width="100%" height="100%" preserveAspectRatio="xMidYMid meet" '
        f'xmlns="http://www.w3.org/2000/svg" role="img" aria-label="静态本体类关系图">'
    )
    parts.append(
        '<defs><marker id="er-arrow" viewBox="0 0 10 10" refX="9" refY="5" '
        'markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
        '<path d="M 0 0 L 10 5 L 0 10 z" fill="#6b8199"/></marker></defs>'
    )
    for band in layout["bands"]:
        parts.append(
            f'<rect class="band" x="{band["x"]}" y="{band["y"]}" width="{band["w"]}" '
            f'height="{band["h"]}" rx="16" fill="{band["color"]}" fill-opacity="0.035" '
            f'stroke="{band["color"]}" stroke-opacity="0.16"/>'
        )
        parts.append(
            f'<text class="band-label" x="{band["x"] + 12}" y="{band["y"] + 20}" '
            f'fill="{band["color"]}">{html.escape(band["label"])}</text>'
        )

    # edges first, nodes on top
    for rel in relations:
        a, b = rel["from"], rel["to"]
        if a not in pos or b not in pos:
            continue
        pa, pb = pos[a], pos[b]
        ax, ay = pa["x"], pa["y"]
        bx, by = pb["x"], pb["y"]
        if bx >= ax + pa["w"]:
            sx, sy = ax + pa["w"], ay + pa["h"] / 2
            tx, ty = bx, by + pb["h"] / 2
            c1x, c1y = sx + 64, sy
            c2x, c2y = tx - 64, ty
            d = f"M {sx:.1f} {sy:.1f} C {c1x:.1f} {c1y:.1f} {c2x:.1f} {c2y:.1f} {tx:.1f} {ty:.1f}"
        elif bx + pb["w"] <= ax:
            sx, sy = ax, ay + pa["h"] / 2
            tx, ty = bx + pb["w"], by + pb["h"] / 2
            c1x, c1y = sx - 80, sy + 70
            c2x, c2y = tx + 80, ty + 70
            d = f"M {sx:.1f} {sy:.1f} C {c1x:.1f} {c1y:.1f} {c2x:.1f} {c2y:.1f} {tx:.1f} {ty:.1f}"
        else:
            sx, sy = ax + pa["w"] / 2, ay + pa["h"]
            tx, ty = bx + pb["w"] / 2, by
            c1x, c1y = sx, sy + 55
            c2x, c2y = tx, ty - 55
            d = f"M {sx:.1f} {sy:.1f} C {c1x:.1f} {c1y:.1f} {c2x:.1f} {c2y:.1f} {tx:.1f} {ty:.1f}"
        title = f'{rel["id"]} · {a} {rel["cardinality"]} {b} · {rel["label"]}'
        parts.append(
            f'<path class="edge" data-from="{html.escape(a)}" data-to="{html.escape(b)}" '
            f'd="{d}" fill="none" stroke="#6b8199" stroke-opacity="0.38" stroke-width="1.2" '
            f'marker-end="url(#er-arrow)"><title>{html.escape(title)}</title></path>'
        )

    for c in classes:
        p = pos[c["id"]]
        color = LAYER_COLOR.get(c["layer"], "#94a3b8")
        kind_mark = "◇ " if c["kind"] == "value_object" else ("◷ " if c["kind"] == "runtime_record" else "")
        parts.append(
            f'<g class="node" data-id="{html.escape(c["id"])}" '
            f'transform="translate({p["x"]},{p["y"]})" tabindex="0">'
            f'<title>{html.escape(c["name"] + " · " + c["summary"])}</title>'
            f'<rect class="node-card" width="{p["w"]}" height="{p["h"]}" rx="10" '
            f'fill="#101a25" stroke="{color}" stroke-opacity="0.55"/>'
            f'<rect width="4" height="{p["h"]}" rx="2" fill="{color}"/>'
            f'<text class="node-name" x="14" y="21">{html.escape(kind_mark + c["name"])}</text>'
            f'<text class="node-id" x="14" y="38">{html.escape(c["id"])}</text>'
            '</g>'
        )
    parts.append("</svg>")
    return "".join(parts)


def machine_layout(machine: dict) -> dict:
    states = [s["name"] for s in machine["states"]]
    adj: dict[str, set[str]] = {s: set() for s in states}
    for tr in machine["transitions"]:
        if tr["from"] in adj and tr["to"] in adj and tr["from"] != tr["to"]:
            adj[tr["from"]].add(tr["to"])
    starts = {machine["initial"]} | {t["to"] for t in machine["transitions"] if t["from"] == "[*]"}
    level = {s: None for s in states}
    q = deque()
    for s in starts:
        if s in level:
            level[s] = 0
            q.append(s)
    while q:
        cur = q.popleft()
        for nxt in adj.get(cur, ()):
            if level.get(nxt) is None:
                level[nxt] = (level[cur] or 0) + 1
                q.append(nxt)
    for s in states:
        if level[s] is None:
            level[s] = 0
    groups: dict[int, list[str]] = {}
    for s in states:
        groups.setdefault(level[s], []).append(s)
    node_w, node_h = 158, 40
    col_w, row_h = 208, 66
    positions = {}
    for lv, items in groups.items():
        for row, s in enumerate(items):
            positions[s] = {"x": 34 + lv * col_w, "y": 44 + row * row_h, "w": node_w, "h": node_h}
    max_rows = max(len(v) for v in groups.values())
    width = 34 + (max(groups) + 1) * col_w
    height = 44 + max_rows * row_h + 34
    return {
        "width": width,
        "height": height,
        "positions": positions,
        "level": level,
        "starts": starts,
    }


def render_machine_svg(machine: dict) -> str:
    layout = machine_layout(machine)
    pos = layout["positions"]
    mid = machine["id"].replace("SM-", "").lower()
    machine_states = {s["name"]: s for s in machine["states"]}
    parts: list[str] = [
        f'<svg class="machine-svg" viewBox="0 0 {layout["width"]} {layout["height"]}" '
        f'width="{layout["width"]}" height="{layout["height"]}" '
        f'xmlns="http://www.w3.org/2000/svg" role="img" '
        f'aria-label="{html.escape(machine["name"])} 状态机">',
        f'<defs><marker id="arrow-{mid}" viewBox="0 0 10 10" refX="9" refY="5" '
        f'markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
        f'<path d="M 0 0 L 10 5 L 0 10 z" fill="#7c93aa"/></marker></defs>',
    ]
    for tr in machine["transitions"]:
        frm, to = tr["from"], tr["to"]
        label = tr["on"]
        title = f'{frm} → {to}: {label}'
        if frm == "[*]":
            if to not in pos:
                continue
            p = pos[to]
            sx, sy = p["x"] - 18, p["y"] + p["h"] / 2
            tx, ty = p["x"], p["y"] + p["h"] / 2
            d = f"M {sx} {sy} L {tx} {ty}"
            lx, ly = sx - 4, sy - 8
        elif frm == to:
            p = pos[frm]
            sx, sy = p["x"] + p["w"] - 12, p["y"] + p["h"] / 2
            tx, ty = sx, sy
            d = (f"M {sx} {sy} C {sx + 66} {sy - 34} {sx + 66} {sy + 34} {tx} {ty}")
            lx, ly = sx + 44, sy - 22
        else:
            if frm not in pos or to not in pos:
                continue
            pf, pt = pos[frm], pos[to]
            if pt["x"] > pf["x"]:
                sx, sy = pf["x"] + pf["w"], pf["y"] + pf["h"] / 2
                tx, ty = pt["x"], pt["y"] + pt["h"] / 2
                c = 62
                d = f"M {sx} {sy} C {sx + c} {sy} {tx - c} {ty} {tx} {ty}"
            elif pt["x"] < pf["x"]:
                sx, sy = pf["x"], pf["y"] + pf["h"] / 2
                tx, ty = pt["x"] + pt["w"], pt["y"] + pt["h"] / 2
                d = (f"M {sx} {sy} C {sx - 70} {sy + 80} {tx + 70} {ty + 80} {tx} {ty}")
            else:
                sx, sy = pf["x"] + pf["w"] / 2, pf["y"] + pf["h"]
                tx, ty = pt["x"] + pt["w"] / 2, pt["y"]
                d = f"M {sx} {sy} C {sx + 40} {sy + 42} {tx + 40} {ty - 42} {tx} {ty}"
            lx, ly = (pf["x"] + pt["x"]) / 2 + 20, (pf["y"] + pt["y"]) / 2 + 5
        parts.append(
            f'<g class="edge"><title>{html.escape(title)}</title>'
            f'<path d="{d}" fill="none" stroke="#7c93aa" stroke-opacity="0.55" '
            f'stroke-width="1.3" marker-end="url(#arrow-{mid})"/>'
            f'<text x="{lx:.1f}" y="{ly:.1f}" class="edge-label">{html.escape(label)}</text></g>'
        )

    for name in [s["name"] for s in machine["states"]]:
        p = pos[name]
        st = machine_states[name]
        color = "#f87171" if st.get("terminal") else "#5eead4"
        dash = ' stroke-dasharray="5 3"' if st.get("terminal") else ""
        short_desc = st["description"][:18] + ("…" if len(st["description"]) > 18 else "")
        parts.append(
            f'<g class="state-node" data-state="{html.escape(name)}">'
            f'<title>{html.escape(st["description"])}</title>'
            f'<rect x="{p["x"]}" y="{p["y"]}" width="{p["w"]}" height="{p["h"]}" rx="9" '
            f'fill="#101a25" stroke="{color}" stroke-opacity="0.75"{dash}/>'
            f'<text x="{p["x"] + 10}" y="{p["y"] + 18}" class="state-name">{html.escape(name)}</text>'
            f'<text x="{p["x"] + 10}" y="{p["y"] + 32}" class="state-desc">'
            f'{html.escape(short_desc)}</text></g>'
        )
    parts.append("</svg>")
    return "".join(parts)


# ── HTML fragments ───────────────────────────────────────────────────────────


def esc(value: object) -> str:
    return html.escape(str(value), quote=True)


def chips(values: list[str], cls: str = "chip") -> str:
    return "".join(f'<span class="{cls}">{esc(v)}</span>' for v in values)


def fr_chips(frs: list[str], req_by_id: dict) -> str:
    out = []
    for fr in frs:
        req = req_by_id.get(fr)
        title = f"{fr} · {req.priority} · {req.statement}" if req else fr
        out.append(f'<span class="fr" title="{esc(title)}">{esc(fr)}</span>')
    return "".join(out)


def md_inline(text: str) -> str:
    """Escape text, then render `code` spans as inline code."""
    escaped = esc(text)
    return re.sub(r"`([^`]+)`", r"<code>\1</code>", escaped)


def stat_card(value: object, label: str, sub: str = "") -> str:
    return (
        f'<div class="stat"><div class="stat-value">{esc(value)}</div>'
        f'<div class="stat-label">{esc(label)}</div>'
        f'<div class="stat-sub">{esc(sub)}</div></div>'
    )


def render_overview(data: dict, req_by_id: dict) -> str:
    stats = data["stats"]
    coverage_pct = round(100 * stats["requirements_mapped"] / stats["requirements"], 1)
    layers = "".join(
        f'<span class="legend"><i style="background:{esc(l["color"])}"></i>{esc(l["name"])}</span>'
        for l in data["layers"]
    )
    invariants = "".join(
        f'<li><span class="inv-id">{esc(i["id"])}</span>{esc(i["statement"])}</li>'
        for i in data["invariants"][:6]
    )
    return f"""
<section class="view" id="view-overview">
  <div class="hero">
    <div class="eyebrow">ACP PROD · REQUIREMENTS ONTOLOGY · v{esc(data['ontology_version'])}</div>
    <h1>静态结构 + 动态行为，<br>一份可计算的产品需求模型</h1>
    <p class="lede">{esc(PRODUCT['statement'])}</p>
    <p class="lede dim-text">北极星：{esc(PRODUCT['north_star'])}</p>
    <div class="hero-meta">
      <span>来源：docs/03 · docs/11 · docs/05 · docs/02 · contracts/event-catalog</span>
      <span>模型哈希 {esc(data['source']['model_sha256'][:12])}</span>
    </div>
  </div>

  <div class="stats">
    {stat_card(stats['classes'], '资源类', '静态本体')}
    {stat_card(stats['relations'], '关系', '含基数与不变量')}
    {stat_card(stats['processes'], '运行时过程', f"{stats['process_steps']} 个步骤")}
    {stat_card(stats['state_machines'], '状态机', f"{stats['states']} 状态 / {stats['transitions']} 转换")}
    {stat_card(stats['events'], '事件类型', '来自 event-catalog')}
    {stat_card(f"{stats['requirements_mapped']}/{stats['requirements']}", 'FR 追溯', f"{coverage_pct}% 已映射")}
  </div>

  <div class="grid3">
    <div class="panel">
      <div class="panel-kicker">01 / STATIC</div>
      <h2>静态结构：本体论</h2>
      <p>回答“产品里有哪些东西”。{stats['classes']} 个资源类按租户、身份、Agent、会话、自动化、投递、通道、监督、事件、运维分层；每条关系带基数，跨类约束收敛为 {stats['invariants']} 条不变量。</p>
      <p class="small">给 agent：<code>classes[]</code> / <code>relations[]</code> / <code>invariants[]</code></p>
    </div>
    <div class="panel">
      <div class="panel-kicker">02 / DYNAMIC</div>
      <h2>动态行为：过程本体</h2>
      <p>回答“事情怎么发生”。{stats['processes']} 条运行时过程覆盖会话、回合、恢复、调度、Webhook、投递、通道、监督、审批、配置、MCP、事件、环境提升与运维；每步声明参与者、事件与失败分支。</p>
      <p class="small">给 agent：<code>processes[].steps[]</code> / <code>state_machines[]</code></p>
    </div>
    <div class="panel">
      <div class="panel-kicker">03 / DUAL OUTPUT</div>
      <h2>双出口：JSON + HTML</h2>
      <p>同一份 YAML 源生成两个确定性产物：面向 agent 的规范化 JSON，与面向人类的单文件可视化。生成器同时做 schema、事件、FR 覆盖三道校验。</p>
      <p class="small"><code>python3 modeling/build.py --check</code> 防漂移</p>
    </div>
  </div>

  <div class="panel">
    <div class="panel-head"><h2>分层图例</h2><span class="small">点击顶部「静态结构」进入关系图</span></div>
    <div class="legend-row">{layers}</div>
  </div>

  <div class="panel">
    <div class="panel-head"><h2>不可违反的约束</h2><span class="small">完整 {stats['invariants']} 条见静态视图</span></div>
    <ul class="invariant-list">{invariants}</ul>
  </div>

  <div class="panel machine-entry">
    <div class="panel-head"><h2>机器入口</h2><span class="small">agent 优先读 JSON；人类直接看本页</span></div>
    <pre><code>modeling/dist/ontology.json        # 规范化导出（schema: acp-prod-ontology/v1）
modeling/dist/ontology.schema.json # 源文件结构契约
python3 modeling/build.py --check  # 校验模型 + 生成物是否漂移</code></pre>
  </div>
</section>
"""


def render_static_view(data: dict, svg: str, req_by_id: dict) -> str:
    first = data["classes"][0]
    detail = render_class_detail(first, data, req_by_id)
    return f"""
<section class="view" id="view-static" hidden>
  <div class="toolbar">
    <input id="classSearch" type="search" placeholder="搜索类 / 字段 / FR，例如 Sender、idempotency、FR-W3…" autocomplete="off">
    <span class="hint" id="classSearchStatus">高亮为直接关系 · 滚轮缩放 · 拖拽平移</span>
    <div class="zoom">
      <button type="button" data-zoom="out" title="缩小">−</button>
      <button type="button" data-zoom="one" title="按可读比例（1:1）">1:1</button>
      <button type="button" data-zoom="reset" title="适应画布">适应</button>
      <button type="button" data-zoom="in" title="放大">+</button>
    </div>
    <button type="button" id="toggleDetail" class="ghostbtn">收起详情</button>
  </div>
  <div class="split static-split">
    <div class="graph-wrap">{svg}</div>
    <aside class="detail" id="classDetail">{detail}</aside>
  </div>
</section>
"""


def req_mark(attr: dict) -> str:
    return ' <span class="req">*</span>' if attr.get("required") else ""


def render_class_detail(c: dict, data: dict, req_by_id: dict, rels: list[dict] | None = None, machines: list[dict] | None = None) -> str:
    if rels is None:
        rels = [r for r in data["relations"] if r["from"] == c["id"] or r["to"] == c["id"]]
    if machines is None:
        machines = [m for m in data["state_machines"] if m["subject"] == c["id"]]
    color = LAYER_COLOR.get(c["layer"], "#94a3b8")
    attrs = "".join(
        f'<tr><td><code>{esc(a["name"])}</code>{req_mark(a)}</td>'
        f'<td class="atype">{esc(a["type"])}</td>'
        f'<td>{esc(a["description"])}'
        + (f'<div class="enum">{esc(" / ".join(a["enum"]))}</div>' if a.get("enum") else "")
        + ('<div class="sensitive">sensitive</div>' if a.get("sensitive") else "")
        + "</td></tr>"
        for a in c["attributes"]
    )
    rel_rows = "".join(
        f'<li><code>{esc(r["id"])}</code> <span class="rel-dir">{esc(r["from"])} <b>{esc(r["cardinality"])}</b> {esc(r["to"])}</span>'
        f'<div class="small">{esc(r["description"])}</div></li>'
        for r in rels
    )
    constraints = "".join(f"<li>{esc(x)}</li>" for x in c.get("constraints", [])) or "<li class='small'>无额外约束</li>"
    machine_links = "".join(
        f'<button class="linkish" data-machine="{esc(m["id"])}">{esc(m["name"])} →</button>'
        for m in machines
    )
    return f"""
<div class="detail-head" style="border-color:{color}">
  <div class="detail-title">{esc(c['name'])}</div>
  <div class="detail-sub"><code>{esc(c['id'])}</code> · {esc(LAYER_LABEL.get(c['layer'], c['layer']))} · {esc(c['kind'])}</div>
</div>
<p class="detail-summary">{esc(c['summary'])}</p>
<div class="detail-section"><h3>字段</h3><table class="attr-table"><tbody>{attrs}</tbody></table></div>
<div class="detail-section"><h3>约束</h3><ul class="tight">{constraints}</ul></div>
<div class="detail-section"><h3>关系 <span class="small">({len(rels)})</span></h3><ul class="rel-list">{rel_rows or "<li class='small'>无</li>"}</ul></div>
{f'<div class="detail-section"><h3>状态机</h3>{machine_links}</div>' if machine_links else ''}
<div class="detail-section"><h3>需求追溯</h3><div class="chips">{fr_chips(c['requirements'], req_by_id)}</div></div>
<div class="detail-section"><h3>出处</h3><p class="small">{esc(c['doc'])}</p></div>
"""


def render_process_view(data: dict, req_by_id: dict) -> str:
    groups: dict[str, list[dict]] = {}
    for p in data["processes"]:
        groups.setdefault(p["category"], []).append(p)
    nav = []
    for cat in ["core", "mechanism", "control", "ops"]:
        if cat not in groups:
            continue
        nav.append(f'<div class="list-label">{esc(CATEGORY_LABEL[cat])}</div>')
        for p in groups[cat]:
            nav.append(
                f'<button class="list-item process-item" type="button" data-process="{esc(p["id"])}">'
                f'<span class="li-name">{esc(p["name"])}</span>'
                f'<span class="li-meta">{esc(p["id"])} · {len(p["steps"])} 步</span></button>'
            )
    details = []
    for idx, p in enumerate(data["processes"]):
        steps = []
        for s in p["steps"]:
            events = "".join(f'<span class="event">{esc(e)}</span>' for e in s.get("emits", []))
            events_html = f'<div class="events">{events}</div>' if events else ""
            failures = ""
            for f in s.get("on_failure", []):
                fe = "".join(f'<span class="event">{esc(e)}</span>' for e in f.get("emits", []))
                failures += (
                    f'<div class="failure"><span class="fail-when">{esc(f["when"])}</span>'
                    f'<span class="fail-arrow">→</span><span>{esc(f["action"])}</span>{fe}</div>'
                )
            nxt = " ".join(f"→ {esc(n)}" for n in s.get("next", []))
            steps.append(
                f'<li class="step"><div class="step-line"></div><div class="step-dot"></div>'
                f'<div class="step-body"><div class="step-head"><span class="step-id">{esc(s["id"])}</span>'
                f'<span class="actor">{esc(s["actor"])}</span><span class="step-next">{nxt}</span></div>'
                f'<p>{esc(s["action"])}</p>{events_html}'
                f'{failures}</div></li>'
            )
        sms = "".join(
            f'<button class="linkish" data-machine="{esc(sm)}">{esc(sm)} →</button>'
            for sm in p["state_machines"]
        )
        called = "".join(
            f'<button class="linkish" data-process-link="{esc(cid)}">{esc(cid)} →</button>'
            for cid in p.get("calls", [])
        )
        details.append(f"""
<article class="process-detail" data-process="{esc(p['id'])}" {'hidden' if idx else ''}>
  <div class="detail-head"><div class="detail-title">{esc(p['name'])}</div>
  <div class="detail-sub"><code>{esc(p['id'])}</code> · {esc(CATEGORY_LABEL.get(p['category'], p['category']))} · {len(p['steps'])} 步 · {len(p['requirements'])} FR</div></div>
  <p class="detail-summary">{esc(p['goal'])}</p>
  <div class="meta-grid">
    <div><div class="meta-k">触发</div><div>{esc(p['trigger']['description'])}</div></div>
    <div><div class="meta-k">参与者</div><div class="chips">{chips(p['actors'], 'chip sm')}</div></div>
  </div>
  {f"<div class='detail-section'><h3>前置条件</h3><ul class='tight'>{''.join(f'<li>{esc(x)}</li>' for x in p['preconditions'])}</ul></div>" if p.get('preconditions') else ''}
  <div class="detail-section"><h3>步骤</h3><ol class="steps">{''.join(steps)}</ol></div>
  <div class="two-col">
    <div class="detail-section"><h3>成功结果</h3><ul class="tight good">{''.join(f'<li>{esc(x)}</li>' for x in p['outcomes']['success'])}</ul></div>
    <div class="detail-section"><h3>失败/边界</h3><ul class="tight bad">{''.join(f'<li>{esc(x)}</li>' for x in p['outcomes']['failure'])}</ul></div>
  </div>
  {f"<div class='detail-section'><h3>调用过程</h3>{called}</div>" if called else ''}
  {f"<div class='detail-section'><h3>状态机</h3>{sms}</div>" if sms else ''}
  <div class="detail-section"><h3>需求追溯</h3><div class="chips">{fr_chips(p['requirements'], req_by_id)}</div></div>
</article>""")
    return f"""
<section class="view" id="view-process" hidden>
  <div class="split">
    <aside class="list-pane" id="processList">{''.join(nav)}</aside>
    <div class="detail-pane">{''.join(details)}</div>
  </div>
</section>
"""


def render_machine_view(data: dict, req_by_id: dict) -> str:
    nav = "".join(
        f'<button class="list-item machine-item" type="button" data-machine="{esc(m["id"])}">'
        f'<span class="li-name">{esc(m["name"])}</span>'
        f'<span class="li-meta">{esc(m["id"])} · {len(m["states"])} 状态</span></button>'
        for m in data["state_machines"]
    )
    details = []
    for idx, m in enumerate(data["state_machines"]):
        row_parts = []
        for t in m["transitions"]:
            events_cell = "".join(f'<span class="event">{esc(e)}</span>' for e in t.get("emits", []))
            row_parts.append(
                f'<tr><td><code>{esc(t["from"])}</code> → <code>{esc(t["to"])}</code></td>'
                f'<td>{esc(t["on"])}</td><td>{events_cell}</td></tr>'
            )
        rows = "".join(row_parts)
        details.append(f"""
<article class="machine-detail" data-machine="{esc(m['id'])}" {'hidden' if idx else ''}>
  <div class="detail-head"><div class="detail-title">{esc(m['name'])}</div>
  <div class="detail-sub"><code>{esc(m['id'])}</code> · subject <code>{esc(m['subject'])}</code> · field <code>{esc(m['field'])}</code></div></div>
  <p class="detail-summary">{esc(m['doc'])}</p>
  <div class="machine-wrap">{render_machine_svg(m)}</div>
  <div class="detail-section"><h3>转换表</h3><table class="data-table"><thead><tr><th>转换</th><th>条件 / 触发</th><th>事件</th></tr></thead><tbody>{rows}</tbody></table></div>
  <div class="detail-section"><h3>需求追溯</h3><div class="chips">{fr_chips(m['requirements'], req_by_id)}</div></div>
</article>""")
    return f"""
<section class="view" id="view-machines" hidden>
  <div class="split">
    <aside class="list-pane" id="machineList">{nav}</aside>
    <div class="detail-pane">{''.join(details)}</div>
  </div>
</section>
"""


def render_events_view(data: dict) -> str:
    rows = "".join(
        f'<tr data-family="{esc(e["family"])}"><td><code>{esc(e["type"])}</code></td>'
        f'<td class="dim-text">{esc(e["family"])}</td><td>{esc(e["when"])}</td>'
        f'<td class="small">{esc(e["data"])}</td></tr>'
        for e in data["events"]
    )
    return f"""
<section class="view" id="view-events" hidden>
  <div class="toolbar">
    <input id="eventSearch" type="search" placeholder="按事件名 / 语义 / 字段过滤，例如 escalation、turn.completed…" autocomplete="off">
    <span class="hint">{len(data['events'])} 个事件类型 · 目录源 contracts/event-catalog.md</span>
  </div>
  <div class="table-wrap">
    <table class="data-table" id="eventTable">
      <thead><tr><th>事件</th><th>族</th><th>何时</th><th>data</th></tr></thead>
      <tbody>{rows}</tbody>
    </table>
  </div>
</section>
"""


def render_coverage_view(data: dict, reqs) -> str:
    req_by_id = {r.id: r for r in reqs}
    groups: dict[str, list] = {}
    for r in reqs:
        groups.setdefault(r.group, []).append(r)
    summary = "".join(
        f'<div class="group-card"><div class="group-name">FR-{esc(g)}</div>'
        f'<div class="group-count">{len(items)}</div>'
        f'<div class="small">全部映射</div></div>'
        for g, items in sorted(groups.items())
    )
    rows = []
    for r in reqs:
        refs = data["requirements"][[x["id"] for x in data["requirements"]].index(r.id)]["model_refs"]
        ref_html = "".join(f'<span class="ref" title="{esc(x)}">{esc(x)}</span>' for x in refs)
        rows.append(
            f'<tr data-group="{esc(r.group)}" data-fr="{esc(r.id)}">'
            f'<td><code>{esc(r.id)}</code></td><td>{esc(r.priority)}</td>'
            f'<td class="dim-text">{esc(r.milestone)}</td>'
            f'<td>{md_inline(r.statement)}</td>'
            f'<td class="refs">{ref_html}</td></tr>'
        )
    return f"""
<section class="view" id="view-coverage" hidden>
  <div class="toolbar">
    <input id="frSearch" type="search" placeholder="按 FR / 需求文本 / 模块过滤…" autocomplete="off">
    <span class="hint">{data['coverage']['mapped']}/{data['coverage']['total']} 条 FR 有本体追溯 · 0 条悬空</span>
  </div>
  <div class="group-grid">{summary}</div>
  <div class="table-wrap">
    <table class="data-table" id="frTable">
      <thead><tr><th>FR</th><th>优先级</th><th>里程碑</th><th>需求</th><th>本体映射</th></tr></thead>
      <tbody>{''.join(rows)}</tbody>
    </table>
  </div>
</section>
"""


# ── static assets ────────────────────────────────────────────────────────────

CSS = """
:root{
  --bg:#080c11; --panel:#0f1721; --panel2:#0c131c; --line:#1d2b3b;
  --text:#d9e3ee; --muted:#8296ab; --dim:#5e7186;
  --accent:#5eead4; --blue:#60a5fa; --amber:#fbbf24; --red:#f87171;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0}
body{
  background:
    radial-gradient(1200px 600px at 18% -12%, rgba(45,212,191,.10), transparent 60%),
    radial-gradient(900px 500px at 92% 0%, rgba(96,165,250,.08), transparent 55%),
    var(--bg);
  color:var(--text);
  font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif;
  min-height:100vh;
}
code{font-family:"SF Mono",ui-monospace,Menlo,Consolas,monospace;font-size:12px;color:#a7c4dd;background:rgba(148,163,184,.10);padding:1px 5px;border-radius:4px}
a{color:var(--accent)}
header.top{position:sticky;top:0;z-index:20;display:flex;align-items:center;gap:22px;padding:14px 26px;background:rgba(8,12,17,.92);backdrop-filter:blur(12px);border-bottom:1px solid var(--line)}
.brand{display:flex;align-items:baseline;gap:10px;white-space:nowrap}
.brand b{font-size:16px;letter-spacing:.02em}
.brand span{font-size:12px;color:var(--muted)}
.top-meta{font-size:12px;color:var(--dim);white-space:nowrap}
.tabs{display:flex;gap:4px;margin-left:auto;overflow-x:auto}
.tab{border:1px solid transparent;background:transparent;color:var(--muted);padding:7px 12px;border-radius:8px;font-size:13px;cursor:pointer;white-space:nowrap}
.tab:hover{color:var(--text);background:rgba(148,163,184,.08)}
.tab.active{color:#08110f;background:var(--accent);font-weight:600}
main{padding:26px;max-width:1680px;margin:0 auto}
.view{animation:fade .18s ease}
@keyframes fade{from{opacity:.4}to{opacity:1}}
.hero{padding:14px 4px 26px;max-width:1080px}
.eyebrow{font-size:11px;letter-spacing:.18em;color:var(--accent);text-transform:uppercase;margin-bottom:12px}
h1{font-size:clamp(28px,3.4vw,46px);line-height:1.15;margin:0 0 16px;letter-spacing:-.02em;font-weight:650}
.lede{font-size:15px;color:#b7c7d8;max-width:960px;margin:0 0 8px}
.dim-text{color:var(--muted)!important}
.hero-meta{display:flex;gap:20px;flex-wrap:wrap;margin-top:18px;font-size:12px;color:var(--dim)}
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:10px 0 20px}
.stat{background:linear-gradient(180deg,rgba(148,163,184,.06),rgba(148,163,184,.02));border:1px solid var(--line);border-radius:12px;padding:160x 16px 14px;padding:16px}
.stat-value{font-size:26px;font-weight:650;letter-spacing:-.02em;color:#f1f7fc}
.stat-label{font-size:12px;color:#a9bccf;margin-top:2px}
.stat-sub{font-size:11px;color:var(--dim);margin-top:4px}
.grid3{display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:14px;margin:16px 0}
.panel{background:linear-gradient(180deg,rgba(15,23,33,.92),rgba(12,19,28,.92));border:1px solid var(--line);border-radius:14px;padding:20px;margin:14px 0}
.panel-kicker{font-size:10px;letter-spacing:.16em;color:var(--dim);margin-bottom:8px}
.panel h2{font-size:17px;margin:0 0 8px}
.panel p{color:#aebfd0;margin:0 0 10px;font-size:13.5px}
.panel-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;margin-bottom:10px}
.legend-row{display:flex;gap:14px;flex-wrap:wrap}
.legend{display:inline-flex;align-items:center;gap:6px;font-size:12px;color:#a9bccf}
.legend i{width:10px;height:10px;border-radius:3px;display:inline-block}
.invariant-list{margin:0;padding-left:0;list-style:none;columns:2;column-gap:32px}
.invariant-list li{break-inside:avoid;margin:0 0 10px;padding-left:0;font-size:12.5px;color:#b7c7d8}
.inv-id{display:inline-block;min-width:34px;color:var(--accent);font-family:"SF Mono",monospace;font-size:11px}
.machine-entry pre{margin:0;padding:14px;background:#080e14;border:1px solid var(--line);border-radius:10px;overflow:auto}
.machine-entry code{background:none;color:#9fd8ca;font-size:12px;line-height:1.7}
.toolbar{display:flex;align-items:center;gap:12px;margin-bottom:12px;flex-wrap:wrap}
.toolbar input{flex:1;min-width:260px;background:#0b131c;border:1px solid var(--line);color:var(--text);border-radius:9px;padding:10px 12px;font-size:13px;outline:none}
.toolbar input:focus{border-color:rgba(94,234,212,.55);box-shadow:0 0 0 3px rgba(94,234,212,.08)}
.hint{font-size:12px;color:var(--dim)}
.zoom{display:flex;gap:4px}
.zoom button{background:#0f1721;border:1px solid var(--line);color:#b7c7d8;border-radius:7px;width:34px;height:34px;cursor:pointer;font-size:15px}
.zoom button:hover{border-color:rgba(94,234,212,.5)}
.zoom button[data-zoom="reset"]{width:auto;padding:0 10px;font-size:12px}
.zoom button[data-zoom="one"]{width:auto;padding:0 8px;font-size:11px;font-family:"SF Mono",monospace}
.ghostbtn{background:#0f1721;border:1px solid var(--line);color:#9fb3c8;border-radius:7px;height:34px;padding:0 12px;font-size:12px;cursor:pointer}
.ghostbtn:hover{border-color:rgba(94,234,212,.5);color:var(--text)}
.split{display:grid;grid-template-columns:280px minmax(0,1fr);gap:14px;align-items:start}
.split.static-split{grid-template-columns:minmax(0,1fr) 420px}
.split.static-split.detail-collapsed{grid-template-columns:minmax(0,1fr)}
.split.static-split.detail-collapsed .detail{display:none}
.graph-wrap{background:#0a1018;border:1px solid var(--line);border-radius:14px;height:calc(100vh - 170px);min-height:520px;overflow:hidden;position:relative;cursor:grab}
.graph-wrap:active{cursor:grabbing}
#erSvg{display:block;user-select:none}
.band-label{font-size:11px;letter-spacing:.08em;font-weight:600}
.node{cursor:pointer;transition:opacity .15s}
.node-card{transition:stroke-opacity .15s,filter .15s}
.node:hover .node-card{stroke-opacity:1;filter:brightness(1.13)}
.node.dim{opacity:.3}
.node.sel .node-card{stroke-opacity:1;stroke-width:2;filter:drop-shadow(0 0 7px rgba(94,234,212,.45))}
.node-name{fill:#e6eef7;font-size:13.5px;font-weight:600}
.node-id{fill:#7f95aa;font-size:11px;font-family:"SF Mono",monospace}
.edge{transition:opacity .15s,stroke-opacity .15s}
.edge.hl{stroke-opacity:.95!important;stroke-width:2}
.edge.dim{opacity:.05}
.detail{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:18px;max-height:calc(100vh - 170px);overflow:auto;position:sticky;top:80px}
.detail-head{border-left:3px solid var(--accent);padding-left:12px;margin-bottom:12px}
.detail-title{font-size:19px;font-weight:650;letter-spacing:-.01em}
.detail-sub{font-size:11.5px;color:var(--muted);margin-top:3px}
.detail-summary{color:#b7c7d8;font-size:13px;margin:0 0 14px}
.detail-section{margin-top:16px}
.detail-section h3{font-size:12px;text-transform:uppercase;letter-spacing:.1em;color:var(--muted);margin:0 0 8px}
.attr-table{width:100%;border-collapse:collapse;font-size:12px}
.attr-table td{padding:6px 4px;border-bottom:1px solid rgba(29,43,59,.7);vertical-align:top}
.attr-table td:first-child{white-space:nowrap;width:34%}
.attr-table .atype{color:#89a7c2;font-family:"SF Mono",monospace;font-size:10.5px;white-space:nowrap}
.req{color:var(--amber)}
.enum{color:#8fa6bc;font-size:10.5px;margin-top:2px}
.sensitive{display:inline-block;margin-top:2px;font-size:9.5px;color:#fca5a5;border:1px solid rgba(248,113,113,.35);border-radius:4px;padding:0 4px}
.tight{margin:0;padding-left:18px}
.tight li{margin:0 0 5px;font-size:12.5px;color:#b7c7d8}
.tight.good li::marker{color:#34d399}
.tight.bad li::marker{color:#f87171}
.rel-list{list-style:none;margin:0;padding:0}
.rel-list li{padding:7px 0;border-bottom:1px solid rgba(29,43,59,.7);font-size:12px}
.rel-dir{color:#8fa6bc;margin-left:6px;font-size:11px}
.rel-dir b{color:var(--accent);font-weight:600}
.chips{display:flex;flex-wrap:wrap;gap:5px}
.chip{font-size:10.5px;color:#9fb3c8;background:rgba(148,163,184,.08);border:1px solid rgba(148,163,184,.16);border-radius:5px;padding:2px 6px}
.chip.sm{font-size:10px}
.fr{font-size:10px;color:#8de8d8;background:rgba(94,234,212,.07);border:1px solid rgba(94,234,212,.22);border-radius:4px;padding:1px 5px;font-family:"SF Mono",monospace;cursor:default}
.fr:hover{background:rgba(94,234,212,.16)}
.small{font-size:11.5px;color:var(--muted)}
.linkish{background:none;border:none;color:var(--accent);cursor:pointer;padding:0;font-size:12.5px;margin-right:12px}
.linkish:hover{text-decoration:underline}
.list-pane{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:10px;max-height:calc(100vh - 170px);overflow:auto;position:sticky;top:80px}
.list-label{font-size:10px;letter-spacing:.14em;color:var(--dim);text-transform:uppercase;padding:12px 10px 6px}
.list-item{display:flex;flex-direction:column;gap:2px;width:100%;text-align:left;background:transparent;border:1px solid transparent;border-radius:9px;padding:9px 10px;cursor:pointer;color:var(--text)}
.list-item:hover{background:rgba(148,163,184,.07)}
.list-item.active{background:rgba(94,234,212,.09);border-color:rgba(94,234,212,.28)}
.li-name{font-size:12.5px;font-weight:600}
.li-meta{font-size:10.5px;color:var(--dim);font-family:"SF Mono",monospace}
.detail-pane{min-width:0}
.process-detail,.machine-detail{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:20px}
.meta-grid{display:grid;grid-template-columns:1fr 1fr;gap:14px;margin:14px 0;padding:12px;background:var(--panel2);border:1px solid var(--line);border-radius:10px}
.meta-k{font-size:10px;text-transform:uppercase;letter-spacing:.1em;color:var(--dim);margin-bottom:4px}
.steps{list-style:none;margin:0;padding:0}
.step{position:relative;padding:0 0 16px 34px}
.step-line{position:absolute;left:11px;top:18px;bottom:0;width:1px;background:linear-gradient(var(--line),transparent)}
.step:last-child .step-line{display:none}
.step-dot{position:absolute;left:5px;top:6px;width:13px;height:13px;border-radius:50%;background:#0b131c;border:2px solid var(--accent)}
.step-head{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.step-id{font-family:"SF Mono",monospace;font-size:11px;color:var(--accent);background:rgba(94,234,212,.08);border-radius:4px;padding:1px 5px}
.actor{font-size:11px;color:#c4b5fd;background:rgba(167,139,250,.09);border:1px solid rgba(167,139,250,.2);border-radius:4px;padding:1px 6px}
.step-next{font-size:10.5px;color:var(--dim);font-family:"SF Mono",monospace;margin-left:auto}
.step-body p{margin:6px 0;color:#c3d2e1;font-size:13px}
.events{display:flex;flex-wrap:wrap;gap:4px;margin-top:4px}
.event{font-size:9.8px;color:#f7d58b;background:rgba(251,191,36,.07);border:1px solid rgba(251,191,36,.2);border-radius:4px;padding:1px 5px;font-family:"SF Mono",monospace}
.failure{margin-top:6px;padding:6px 8px;border-left:2px solid rgba(248,113,113,.45);background:rgba(248,113,113,.04);font-size:11.5px;color:#d8b4b4;display:flex;gap:6px;flex-wrap:wrap;align-items:baseline}
.fail-when{color:#fca5a5}
.fail-arrow{color:var(--dim)}
.two-col{display:grid;grid-template-columns:1fr 1fr;gap:14px}
.machine-wrap{background:#0a1018;border:1px solid var(--line);border-radius:12px;padding:10px;overflow:auto;margin:12px 0}
.machine-svg{display:block;width:auto;height:auto;max-width:none}
.state-name{fill:#e6eef7;font-size:12px;font-family:"SF Mono",monospace;font-weight:600}
.state-desc{fill:#7d93a8;font-size:9.5px}
.edge-label{fill:#9fb3c8;font-size:9.5px;opacity:0;transition:opacity .12s;paint-order:stroke;stroke:#0a1018;stroke-width:3px}
.edge:hover .edge-label{opacity:1}
.table-wrap{background:var(--panel);border:1px solid var(--line);border-radius:14px;overflow:auto;max-height:calc(100vh - 190px)}
.data-table{width:100%;border-collapse:collapse;font-size:12.5px}
.data-table th{position:sticky;top:0;background:#0d151f;text-align:left;color:var(--muted);font-size:10.5px;letter-spacing:.08em;text-transform:uppercase;padding:10px 12px;border-bottom:1px solid var(--line);z-index:1}
.data-table th:nth-child(1),.data-table th:nth-child(2),.data-table th:nth-child(3){white-space:nowrap}
.data-table td{padding:9px 12px;border-bottom:1px solid rgba(29,43,59,.65);vertical-align:top;color:#c3d2e1}
.data-table td:nth-child(1),.data-table td:nth-child(2),.data-table td:nth-child(3){white-space:nowrap}
.data-table td code{font-size:11px;background:rgba(148,163,184,.13);color:#b9d5ea}
.data-table tbody tr:hover{background:rgba(148,163,184,.045)}
.refs{display:flex;flex-wrap:wrap;gap:3px;max-width:340px}
.ref{font-size:10px;color:#b8cee3;background:rgba(148,163,184,.13);border:1px solid rgba(148,163,184,.22);border-radius:4px;padding:1px 5px;font-family:"SF Mono",monospace;white-space:nowrap}
.group-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(130px,1fr));gap:10px;margin-bottom:12px}
.group-card{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:12px}
.group-name{font-size:11px;color:var(--accent);font-family:"SF Mono",monospace}
.group-count{font-size:22px;font-weight:650;margin-top:2px}
@media (max-width:1100px){
  .split,.split.static-split{grid-template-columns:1fr}
  .detail,.list-pane{position:static;max-height:none}
  .graph-wrap{height:70vh}
  .invariant-list{columns:1}
  .two-col{grid-template-columns:1fr}
}
"""

JS = """
const DATA = JSON.parse(document.getElementById('ontology-data').textContent);
const $ = (sel, root=document) => root.querySelector(sel);
const $$ = (sel, root=document) => Array.from(root.querySelectorAll(sel));
const reqById = Object.fromEntries(DATA.requirements.map(r => [r.id, r]));
const classById = Object.fromEntries(DATA.classes.map(c => [c.id, c]));

function esc(v){
  return String(v).replace(/[&<>"']/g, ch => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch]));
}
function switchView(name, push=true){
  $$('.view').forEach(v => v.hidden = (v.id !== 'view-' + name));
  $$('.tab').forEach(t => t.classList.toggle('active', t.dataset.view === name));
  if (push) history.replaceState(null, '', '#' + name);
}
$$('.tab').forEach(t => t.addEventListener('click', () => switchView(t.dataset.view)));

$('#toggleDetail')?.addEventListener('click', e => {
  const split = document.querySelector('.static-split');
  if (!split) return;
  split.classList.toggle('detail-collapsed');
  e.target.textContent = split.classList.contains('detail-collapsed') ? '展开详情' : '收起详情';
});

// process / machine selection
function selectProcess(id){
  $$('.process-item').forEach(b => b.classList.toggle('active', b.dataset.process === id));
  $$('.process-detail').forEach(p => p.hidden = (p.dataset.process !== id));
}
$$('.process-item').forEach(b => b.addEventListener('click', () => selectProcess(b.dataset.process)));

function selectMachine(id){
  $$('.machine-item').forEach(b => b.classList.toggle('active', b.dataset.machine === id));
  $$('.machine-detail').forEach(p => p.hidden = (p.dataset.machine !== id));
}
$$('.machine-item').forEach(b => b.addEventListener('click', () => selectMachine(b.dataset.machine)));

document.addEventListener('click', e => {
  const ml = e.target.closest('[data-machine]');
  if (ml && !ml.classList.contains('machine-item')) {
    switchView('machines');
    selectMachine(ml.dataset.machine);
    $('#machineList')?.scrollIntoView({block:'nearest'});
  }
  const pl = e.target.closest('[data-process-link]');
  if (pl) {
    switchView('process');
    selectProcess(pl.dataset.processLink);
  }
  const fl = e.target.closest('[data-fr]');
  if (fl) { switchView('coverage'); const inp=$('#frSearch'); if(inp){inp.value=fl.dataset.fr; inp.dispatchEvent(new Event('input'));} }
});

// static graph
const svg = $('#erSvg');
let vb = null;
const initialVB = svg ? svg.getAttribute('viewBox').split(/\\s+/).map(Number) : null;
function setVB(x,y,w,h){ vb={x,y,w,h}; svg.setAttribute('viewBox', `${x} ${y} ${w} ${h}`); }
function resetVB(){ if(svg){ setVB(...initialVB); } }
function readableVB(){
  if(!svg) return;
  const w = Math.min(initialVB[2], 900);
  const h = w * initialVB[3] / initialVB[2];
  setVB(0, 0, w, h);
}
if(svg){
  vb = {x:initialVB[0], y:initialVB[1], w:initialVB[2], h:initialVB[3]};
  const wrap = svg.closest('.graph-wrap');
  wrap.addEventListener('wheel', e => {
    e.preventDefault();
    const r = svg.getBoundingClientRect();
    const k = e.deltaY > 0 ? 1.13 : 0.885;
    const mx = vb.x + (e.clientX - r.left) / r.width * vb.w;
    const my = vb.y + (e.clientY - r.top) / r.height * vb.h;
    const nw = Math.min(initialVB[2] * 3.2, Math.max(initialVB[2] * 0.25, vb.w * k));
    const nh = nw * (initialVB[3] / initialVB[2]);
    setVB(mx - (mx - vb.x) * (nw / vb.w), my - (my - vb.y) * (nh / vb.h), nw, nh);
  }, {passive:false});
  let drag = null;
  wrap.addEventListener('pointerdown', e => {
    if (e.target.closest('.node')) return;
    drag = {x:e.clientX, y:e.clientY, vx:vb.x, vy:vb.y};
    wrap.setPointerCapture(e.pointerId);
  });
  wrap.addEventListener('pointermove', e => {
    if (!drag) return;
    const r = svg.getBoundingClientRect();
    setVB(drag.vx - (e.clientX - drag.x) / r.width * vb.w,
          drag.vy - (e.clientY - drag.y) / r.height * vb.h, vb.w, vb.h);
  });
  wrap.addEventListener('pointerup', e => { drag = null; try{wrap.releasePointerCapture(e.pointerId)}catch(_){} });
  $$('.zoom button').forEach(b => b.addEventListener('click', () => {
    const z = b.dataset.zoom;
    if (z === 'one') return readableVB();
    if (z === 'reset') return resetVB();
    const k = z === 'in' ? 0.82 : 1.22;
    const cx = vb.x + vb.w/2, cy = vb.y + vb.h/2;
    const nw = vb.w * k, nh = vb.h * k;
    setVB(cx - nw/2, cy - nh/2, nw, nh);
  }));
}

const nodes = $$('.node');
const edges = $$('.edge');
function focusNode(id){
  const related = new Set([id]);
  edges.forEach(e => {
    const hit = e.dataset.from === id || e.dataset.to === id;
    e.classList.toggle('hl', hit);
    e.classList.toggle('dim', !hit);
    if (hit) { related.add(e.dataset.from); related.add(e.dataset.to); }
  });
  nodes.forEach(n => {
    n.classList.toggle('dim', !related.has(n.dataset.id));
    n.classList.toggle('sel', n.dataset.id === id);
  });
}
function clearFocus(){
  edges.forEach(e => e.classList.remove('hl','dim'));
  nodes.forEach(n => n.classList.remove('dim','sel'));
}
function frChip(id){
  const r = reqById[id];
  const title = r ? `${id} · ${r.priority} · ${r.statement}` : id;
  return `<span class="fr" title="${esc(title)}">${esc(id)}</span>`;
}
function showClass(id, focus=true){
  const c = classById[id];
  if (!c) return;
  if (focus) focusNode(id);
  else { clearFocus(); nodes.forEach(n => n.classList.toggle('sel', n.dataset.id === id)); }
  const rels = DATA.relations.filter(r => r.from === id || r.to === id);
  const machines = DATA.state_machines.filter(m => m.subject === id);
  const attrs = c.attributes.map(a => `
    <tr><td><code>${esc(a.name)}</code>${a.required ? ' <span class="req">*</span>' : ''}</td>
    <td class="atype">${esc(a.type)}</td>
    <td>${esc(a.description)}${a.enum ? `<div class="enum">${esc(a.enum.join(' / '))}</div>` : ''}${a.sensitive ? '<div class="sensitive">sensitive</div>' : ''}</td></tr>`).join('');
  const relHtml = rels.map(r => `<li><code>${esc(r.id)}</code> <span class="rel-dir">${esc(r.from)} <b>${esc(r.cardinality)}</b> ${esc(r.to)}</span><div class="small">${esc(r.description)}</div></li>`).join('') || '<li class="small">无</li>';
  const cons = (c.constraints || []).map(x => `<li>${esc(x)}</li>`).join('') || '<li class="small">无额外约束</li>';
  $('#classDetail').innerHTML = `
    <div class="detail-head" style="border-color:${DATA.layers.find(l=>l.id===c.layer)?.color || '#5eead4'}">
      <div class="detail-title">${esc(c.name)}</div>
      <div class="detail-sub"><code>${esc(c.id)}</code> · ${esc(c.layer)} · ${esc(c.kind)}</div>
    </div>
    <p class="detail-summary">${esc(c.summary)}</p>
    <div class="detail-section"><h3>字段</h3><table class="attr-table"><tbody>${attrs}</tbody></table></div>
    <div class="detail-section"><h3>约束</h3><ul class="tight">${cons}</ul></div>
    <div class="detail-section"><h3>关系 (${rels.length})</h3><ul class="rel-list">${relHtml}</ul></div>
    ${machines.length ? `<div class="detail-section"><h3>状态机</h3>${machines.map(m=>`<button class="linkish" data-machine="${esc(m.id)}">${esc(m.name)} →</button>`).join('')}</div>` : ''}
    <div class="detail-section"><h3>需求追溯</h3><div class="chips">${c.requirements.map(frChip).join('')}</div></div>
    <div class="detail-section"><h3>出处</h3><p class="small">${esc(c.doc)}</p></div>`;
}
nodes.forEach(n => {
  n.addEventListener('mouseenter', () => focusNode(n.dataset.id));
  n.addEventListener('mouseleave', () => { clearFocus(); const sel = $('.node.sel'); if (sel) focusNode(sel.dataset.id); });
  n.addEventListener('click', () => showClass(n.dataset.id));
  n.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); showClass(n.dataset.id); } });
});
if (nodes.length) showClass(nodes[0].dataset.id, false);

// search
$('#classSearch')?.addEventListener('input', e => {
  const q = e.target.value.trim().toLowerCase();
  const status = $('#classSearchStatus');
  const defaultHint = '高亮为直接关系 · 滚轮缩放 · 拖拽平移';
  if (!q) { if (status) status.textContent = defaultHint; clearFocus(); const sel=$('.node.sel'); if(sel) focusNode(sel.dataset.id); return; }
  const hits = [];
  nodes.forEach(n => {
    const c = classById[n.dataset.id];
    const hay = [c.id, c.name, c.summary, ...(c.attributes||[]).map(a=>a.name+' '+a.description), ...(c.requirements||[])].join(' ').toLowerCase();
    const hit = hay.includes(q);
    n.classList.toggle('dim', !hit);
    if (hit) hits.push(c.id);
  });
  if (status) status.textContent = `${hits.length} / ${nodes.length} 个类匹配`;
  if (hits.length === 1) showClass(hits[0]);
});
$('#eventSearch')?.addEventListener('input', e => {
  const q = e.target.value.trim().toLowerCase();
  $$('#eventTable tbody tr').forEach(tr => { tr.hidden = !!q && !tr.textContent.toLowerCase().includes(q); });
});
$('#frSearch')?.addEventListener('input', e => {
  const q = e.target.value.trim().toLowerCase();
  $$('#frTable tbody tr').forEach(tr => { tr.hidden = !!q && !tr.textContent.toLowerCase().includes(q); });
});

// initial view from hash
const initial = (location.hash || '#overview').replace('#','');
switchView(['overview','static','process','machines','events','coverage'].includes(initial) ? initial : 'overview', false);
if (location.hash === '#process') selectProcess(DATA.processes[0].id);
if (location.hash === '#machines') selectMachine(DATA.state_machines[0].id);
selectProcess(DATA.processes[0].id);
selectMachine(DATA.state_machines[0].id);
readableVB();
"""

SHELL = """<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ACP Prod · 需求本体论</title>
<style>__CSS__</style>
</head>
<body>
<header class="top">
  <div class="brand"><b>ACP Prod</b><span>需求本体论 · v__VERSION__</span></div>
  <div class="top-meta">静态结构 / 过程本体 · 面向 agent 的 JSON + 面向人类的 HTML</div>
  <nav class="tabs" aria-label="视图切换">
    <button class="tab" data-view="overview">概览</button>
    <button class="tab" data-view="static">静态结构</button>
    <button class="tab" data-view="process">过程本体</button>
    <button class="tab" data-view="machines">状态机</button>
    <button class="tab" data-view="events">事件</button>
    <button class="tab" data-view="coverage">需求覆盖</button>
  </nav>
</header>
<main>__BODY__</main>
<script id="ontology-data" type="application/json">__DATA__</script>
<script>__JS__</script>
</body>
</html>
"""


def export_schema() -> dict:
    """JSON Schema for the normalized agent-facing export (dist/ontology.json)."""
    fr = {"type": "string", "pattern": "^FR-[A-Z]+[0-9]+$"}
    return {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "$id": "https://acp-prod.local/schema/ontology-export/v1.json",
        "title": "ACP Prod Requirements Ontology Export",
        "description": "modeling/dist/ontology.json 的结构契约；agent 消费此文件。",
        "type": "object",
        "required": [
            "schema", "ontology_version", "product", "source", "stats", "layers",
            "classes", "relations", "invariants", "surfaces", "processes",
            "state_machines", "events", "requirements", "elements", "coverage",
        ],
        "properties": {
            "schema": {"const": "acp-prod-ontology/v1"},
            "ontology_version": {"type": "string", "pattern": "^[0-9]+\\.[0-9]+\\.[0-9]+$"},
            "product": {
                "type": "object",
                "required": ["name", "statement", "north_star"],
                "properties": {
                    "name": {"type": "string"},
                    "statement": {"type": "string"},
                    "north_star": {"type": "string"},
                },
            },
            "source": {
                "type": "object",
                "required": ["documents", "model_sha256", "meta_schema"],
                "properties": {
                    "documents": {"type": "array", "items": {"type": "string"}},
                    "model_sha256": {"type": "string", "pattern": "^[a-f0-9]{64}$"},
                    "meta_schema": {"type": "string"},
                },
            },
            "stats": {"type": "object"},
            "layers": {"type": "array", "items": {"type": "object"}},
            "classes": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "name", "layer", "kind", "summary", "attributes", "requirements"],
                    "properties": {
                        "id": {"type": "string", "pattern": "^[A-Z][A-Za-z0-9]+$"},
                        "name": {"type": "string"},
                        "layer": {"type": "string"},
                        "kind": {"type": "string"},
                        "summary": {"type": "string"},
                        "attributes": {"type": "array", "items": {"type": "object"}},
                        "requirements": {"type": "array", "items": fr},
                    },
                },
            },
            "relations": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "from", "to", "cardinality", "requirements"],
                    "properties": {
                        "id": {"type": "string"},
                        "from": {"type": "string"},
                        "to": {"type": "string"},
                        "cardinality": {"type": "string"},
                        "requirements": {"type": "array", "items": fr},
                    },
                },
            },
            "invariants": {"type": "array", "items": {"type": "object", "required": ["id", "statement"]}},
            "surfaces": {"type": "array", "items": {"type": "object", "required": ["id", "name"]}},
            "processes": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "name", "goal", "steps", "requirements"],
                    "properties": {
                        "id": {"type": "string"},
                        "name": {"type": "string"},
                        "goal": {"type": "string"},
                        "steps": {"type": "array", "items": {"type": "object", "required": ["id", "actor", "action"]}},
                        "requirements": {"type": "array", "items": fr},
                    },
                },
            },
            "state_machines": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "subject", "initial", "states", "transitions"],
                    "properties": {
                        "id": {"type": "string"},
                        "subject": {"type": "string"},
                        "initial": {"type": "string"},
                        "states": {"type": "array", "items": {"type": "object"}},
                        "transitions": {"type": "array", "items": {"type": "object"}},
                    },
                },
            },
            "events": {"type": "array", "items": {"type": "object", "required": ["type", "family"]}},
            "requirements": {
                "type": "array",
                "items": {
                    "type": "object",
                    "required": ["id", "statement", "priority", "model_refs"],
                    "properties": {
                        "id": fr,
                        "statement": {"type": "string"},
                        "priority": {"type": "string"},
                        "model_refs": {"type": "array", "items": {"type": "string"}},
                    },
                },
            },
            "elements": {"type": "array", "items": {"type": "object", "required": ["id", "kind"]}},
            "coverage": {
                "type": "object",
                "required": ["total", "mapped", "unmapped"],
                "properties": {
                    "total": {"type": "integer"},
                    "mapped": {"type": "integer"},
                    "unmapped": {"type": "array", "items": fr},
                },
            },
        },
        "additionalProperties": True,
    }


def render_html(data: dict, reqs) -> str:
    req_by_id = {r.id: r for r in reqs}
    layout = er_layout(data["classes"])
    svg = render_er_svg(data["classes"], data["relations"], layout)
    body = "".join([
        render_overview(data, req_by_id),
        render_static_view(data, svg, req_by_id),
        render_process_view(data, req_by_id),
        render_machine_view(data, req_by_id),
        render_events_view(data),
        render_coverage_view(data, reqs),
    ])
    data_json = json.dumps(data, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/")
    html_text = (
        SHELL.replace("__CSS__", CSS)
        .replace("__VERSION__", data["ontology_version"])
        .replace("__BODY__", body)
        .replace("__DATA__", data_json)
        .replace("__JS__", JS)
    )
    return html_text


# ── main ─────────────────────────────────────────────────────────────────────


def build() -> tuple[dict[str, str], dict]:
    docs = {key: load_yaml(path) for key, path in DOC_FILES.items()}
    validate_schema(docs)
    events, event_types = parse_event_catalog()
    reqs = load_requirements()
    ctx = validate_model(docs, event_types, reqs)

    source_bytes = []
    for key in DOC_FILES:
        source_bytes.append(DOC_FILES[key].read_bytes())
    model_hash = sha256_bytes(source_bytes)

    export = build_export(docs, events, reqs, ctx, model_hash)
    try:
        import jsonschema
        jsonschema.Draft202012Validator(export_schema()).validate(export)
    except ModelError:
        raise
    except Exception as exc:
        fail(f"导出 JSON 不符合 ontology.export.schema.json: {exc}")
    html_text = render_html(export, reqs)
    schema_text = json.dumps(export_schema(), ensure_ascii=False, indent=2) + "\n"
    meta_text = read_text(META_SCHEMA)
    outputs = {
        "ontology.json": json.dumps(export, ensure_ascii=False, indent=2) + "\n",
        "ontology.export.schema.json": schema_text,
        "ontology.schema.json": meta_text if meta_text.endswith("\n") else meta_text + "\n",
        "index.html": html_text,
    }
    return outputs, export


def main() -> int:
    parser = argparse.ArgumentParser(description="Build/check the ACP Prod requirements ontology.")
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--write", action="store_true", help="write modeling/dist/*")
    group.add_argument("--check", action="store_true", help="fail if modeling/dist/* is stale")
    args = parser.parse_args()

    try:
        outputs, export = build()
    except ModelError as exc:
        print(f"ONTOLOGY FAIL: {exc}", file=sys.stderr)
        return 1

    stats = export["stats"]
    summary = (
        f"{stats['classes']} classes, {stats['relations']} relations, "
        f"{stats['processes']} processes/{stats['process_steps']} steps, "
        f"{stats['state_machines']} machines/{stats['states']} states/{stats['transitions']} transitions, "
        f"{stats['events']} events, FR {stats['requirements_mapped']}/{stats['requirements']}"
    )

    if args.write:
        DIST_DIR.mkdir(parents=True, exist_ok=True)
        for name, content in outputs.items():
            (DIST_DIR / name).write_text(content, encoding="utf-8")
        print(f"ONTOLOGY OK: {summary}")
        print(f"wrote {DIST_DIR.relative_to(ROOT)}/ontology.json, ontology.export.schema.json, ontology.schema.json, index.html")
        return 0

    stale = []
    for name, content in outputs.items():
        path = DIST_DIR / name
        if not path.exists():
            stale.append(f"{path.relative_to(ROOT)}: missing")
        elif read_text(path) != content:
            stale.append(f"{path.relative_to(ROOT)}: stale (rebuild with --write)")
    if stale:
        print("ONTOLOGY CHECK FAIL:", file=sys.stderr)
        for item in stale:
            print(f"  - {item}", file=sys.stderr)
        return 1
    print(f"ONTOLOGY CHECK OK: {summary}; dist is up to date")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
