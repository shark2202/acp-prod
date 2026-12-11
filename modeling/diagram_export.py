#!/usr/bin/env python3
"""Generate an ER diagram and BPMN flows from the product ontology YAML.

Outputs (all generated, do not hand-edit):

    docs/ontology/er/er.svg          实体关系图（自绘 SVG，主键/外键/基数全显示）
    docs/ontology/er/er.mmd          Mermaid erDiagram（GitHub 可直接渲染）
    docs/ontology/bpmn/<id>.bpmn     BPMN 2.0 XML（bpmn.io / Camunda 可导入）
    docs/ontology/bpmn/<id>.svg      同一流程的自绘 SVG（泳道 + 任务 + 网关 + 失败分支）
    docs/ontology/bpmn/index.md      Mermaid flowchart 索引（快速浏览）
    docs/ontology/diagrams.html       把两套图放进一页

    python3 modeling/diagram_export.py [--check]
"""

from __future__ import annotations

import re
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
SRC = ROOT / "modeling" / "ontology"
OUT = ROOT / "docs" / "ontology"
FONT = "PingFang SC, Hiragino Sans GB, Microsoft YaHei, Menlo, monospace"

CARD_ER = {"1:N": ("1", "N"), "1:0..1": ("1", "0..1"), "1:1": ("1", "1"), "N:1": ("N", "1"), "N:M": ("N", "M")}
BPMN_NS = "http://www.omg.org/spec/BPMN/20100524/MODEL"


def load(name: str, key: str) -> list[dict]:
    return yaml.safe_load((SRC / name).read_text(encoding="utf-8"))[key]


def esc(text: object) -> str:
    return (
        str(text)
        .replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
    )


def slug(text: str) -> str:
    return re.sub(r"[^A-Za-z0-9_-]+", "_", str(text)).strip("_") or "x"


# ────────────────────────────── ER：实体关系图 ──────────────────────────────

def er_mermaid() -> str:
    lines = ["erDiagram"]
    for cls in load("static/classes.yaml", "classes"):
        lines.append(f"  %% {cls['name']}（{cls['id']}）")
        lines.append(f"  {slug(cls['id'])} {{")
        for attr in cls.get("attributes", []):
            kind = "string"
            if attr["type"] == "enum":
                kind = "string"
            elif attr["type"] in {"int", "decimal"}:
                kind = "number"
            elif attr["type"] == "bool":
                kind = "bool"
            elif attr["type"].startswith("timestamp"):
                kind = "datetime"
            tag = " PK" if attr["name"] == "id" else ""
            note = (attr.get("format") or "").replace('"', "'")
            comment = f' "{note}"' if note else ""
            lines.append(f"    {kind} {attr['name']}{tag}{comment}")
        lines.append("  }")
    for rel in load("static/relations.yaml", "relations"):
        left, right = CARD_ER.get(rel.get("cardinality", "N:M"), ("N", "M"))
        label = rel.get("label") or rel["id"]
        lines.append(f'  {slug(rel["from"])} ||--o{{ {slug(rel["to"])} : "{left}:{right} {label}"')
    return "\n".join(lines) + "\n"


def er_svg() -> tuple[str, int, int]:
    classes = load("static/classes.yaml", "classes")
    relations = load("static/relations.yaml", "relations")
    cols = 6
    box_w, header_h, row_h, gap_x, gap_y = 300, 34, 20, 70, 56
    positions: dict[str, tuple[int, int, int]] = {}
    for index, cls in enumerate(classes):
        col, row = index % cols, index // cols
        rows = len(cls.get("attributes", []))
        x = 60 + col * (box_w + gap_x)
        y = 70 + row * (header_h + row_h * 12 + gap_y)
        positions[cls["id"]] = (x, y, rows)
    width = 60 * 2 + cols * (box_w + gap_x)
    height = 70 + ((len(classes) + cols - 1) // cols) * (header_h + row_h * 12 + gap_y) + 40

    out = [
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="{height}" '
        f'viewBox="0 0 {width} {height}" font-family="{FONT}" font-size="12">',
        "<defs><marker id=\"many\" markerWidth=\"12\" markerHeight=\"12\" refX=\"10\" refY=\"6\" orient=\"auto\">"
        '<path d="M0,0 L12,6 L0,12" fill="none" stroke="#2563eb" stroke-width="1.4"/></marker>'
        '<marker id="one" markerWidth="10" markerHeight="10" refX="8" refY="5" orient="auto">'
        '<path d="M0,1 L0,9" stroke="#2563eb" stroke-width="1.6"/></marker></defs>',
        f'<rect width="{width}" height="{height}" fill="#ffffff"/>',
        f'<text x="60" y="36" font-size="20" font-weight="600" fill="#0f172a">ACP Prod 实体关系图（ER）· {len(classes)} 实体 / {len(relations)} 关系</text>',
    ]

    for cls in classes:
        x, y, rows = positions[cls["id"]]
        h = header_h + row_h * rows
        out.append(
            f'<g><rect x="{x}" y="{y}" width="{box_w}" height="{h}" rx="6" fill="#f8fafc" stroke="#1e293b" stroke-width="1.2"/>'
            f'<rect x="{x}" y="{y}" width="{box_w}" height="{header_h}" rx="6" fill="#1e3a8a"/>'
            f'<text x="{x + 10}" y="{y + 22}" fill="#ffffff" font-weight="600">{esc(cls["name"])}</text>'
            f'<text x="{x + box_w - 10}" y="{y + 22}" fill="#c7d2fe" text-anchor="end" font-size="10">{esc(cls["id"])}</text>'
        )
        for i, attr in enumerate(cls.get("attributes", [])):
            ty = y + header_h + row_h * (i + 1) - 6
            pk = attr["name"] == "id"
            colour = "#b45309" if pk else "#334155"
            weight = "700" if pk else "400"
            mark = "PK " if pk else ""
            out.append(
                f'<text x="{x + 10}" y="{ty}" fill="{colour}" font-weight="{weight}">{mark}{esc(attr["name"])}'
                f'<tspan fill="#64748b" font-weight="400"> : {esc(attr["type"])}</tspan></text>'
            )
        out.append("</g>")

    for rel in relations:
        if rel["from"] not in positions or rel["to"] not in positions:
            continue
        fx, fy, frows = positions[rel["from"]]
        tx, ty, _ = positions[rel["to"]]
        fh = header_h + row_h * frows
        x1, y1 = fx + box_w / 2, fy + fh
        x2, y2 = tx + box_w / 2, ty
        if abs(fx - tx) < 5:
            x1, x2 = fx + box_w, tx + box_w
            y1, y2 = fy + fh / 2, ty + header_h / 2
        mid_y = (y1 + y2) / 2
        left, right = CARD_ER.get(rel.get("cardinality", "N:M"), ("N", "M"))
        out.append(
            f'<path d="M{x1:.0f},{y1:.0f} C{x1:.0f},{mid_y:.0f} {x2:.0f},{mid_y:.0f} {x2:.0f},{y2:.0f}" '
            f'fill="none" stroke="#2563eb" stroke-width="1.1" opacity="0.55" marker-end="url(#many)"/>'
            f'<text x="{(x1 + x2) / 2:.0f}" y="{mid_y - 4:.0f}" fill="#1d4ed8" font-size="10" text-anchor="middle">'
            f'{left}:{right} {esc(rel.get("label", ""))}</text>'
        )

    out.append("</svg>")
    return "\n".join(out), width, height


# ────────────────────────────── BPMN：流程 ──────────────────────────────

def processes() -> list[dict]:
    return load("process/processes.yaml", "processes")


def bpmn_xml(proc: dict) -> str:
    pid = slug(proc["id"])
    elements: list[str] = []
    flows: list[str] = []
    lanes = proc.get("actors") or ["系统"]
    # 每个节点必须落到泳道里，否则 bpmn.io 导入后泳道是空的
    members: dict[str, list[str]] = {actor: [] for actor in lanes}
    for step in proc["steps"]:
        actor = step.get("actor") if step.get("actor") in members else lanes[0]
        members[actor].append(f'Task_{pid}_{step["id"]}')
        for index, _failure in enumerate(step.get("on_failure") or [], 1):
            members[actor].append(f'Gateway_{pid}_{step["id"]}_{index}')
            members[actor].append(f'Error_{pid}_{step["id"]}_{index}')
    members[lanes[0]].insert(0, f"Start_{pid}")
    members[lanes[0]].append(f"End_{pid}")
    elements.append(f'  <laneSet id="LaneSet_{pid}">')
    for i, actor in enumerate(lanes, 1):
        elements.append(f'    <lane id="Lane_{pid}_{i}" name="{esc(actor)}">')
        for node in members[actor]:
            elements.append(f"      <flowNodeRef>{node}</flowNodeRef>")
        elements.append("    </lane>")
    elements.append("  </laneSet>")
    elements.append(f'  <startEvent id="Start_{pid}" name="触发">')
    elements.append(f'    <outgoing>Flow_{pid}_start</outgoing>')
    elements.append("  </startEvent>")
    flows.append(f'  <sequenceFlow id="Flow_{pid}_start" sourceRef="Start_{pid}" targetRef="Task_{pid}_{proc["steps"][0]["id"]}"/>')

    step_ids = {step["id"] for step in proc["steps"]}
    for step in proc["steps"]:
        sid = f'Task_{pid}_{step["id"]}'
        elements.append(f'  <task id="{sid}" name="{esc(step["id"] + " " + step["action"][:60])}">')
        elements.append(f'    <incoming>Flow_{pid}_in_{step["id"]}</incoming>')
        for nxt in step.get("next") or []:
            elements.append(f'    <outgoing>Flow_{pid}_{step["id"]}_{nxt}</outgoing>')
        elements.append("  </task>")
        for nxt in step.get("next") or []:
            if nxt in step_ids:
                flows.append(
                    f'  <sequenceFlow id="Flow_{pid}_{step["id"]}_{nxt}" sourceRef="{sid}" targetRef="Task_{pid}_{nxt}"/>'
                )
        for index, failure in enumerate(step.get("on_failure") or [], 1):
            gid = f'Gateway_{pid}_{step["id"]}_{index}'
            eid = f'Error_{pid}_{step["id"]}_{index}'
            elements.append(f'  <exclusiveGateway id="{gid}" name="{esc(failure.get("when", "失败"))}"/>')
            elements.append(f'  <endEvent id="{eid}" name="{esc(failure.get("action", "失败退出")[:60])}"/>')
            flows.append(f'  <sequenceFlow id="Flow_{pid}_g{index}" sourceRef="{sid}" targetRef="{gid}"/>')
            flows.append(f'  <sequenceFlow id="Flow_{pid}_e{index}" sourceRef="{gid}" targetRef="{eid}"/>')
    elements.append(f'  <endEvent id="End_{pid}" name="完成"/>')

    header = (
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        f'<definitions xmlns="{BPMN_NS}" targetNamespace="https://acp.prod/ontology" id="Defs_{pid}">\n'
    )
    inner = "\n".join(elements + flows)
    return (
        header
        + f'  <process id="Process_{pid}" name="{esc(proc["name"])}" isExecutable="false">\n'
        + inner
        + "\n  </process>\n</definitions>\n"
    )


LANE_W, STEP_H, STEP_W, GAP = 220, 54, 190, 46


def bpmn_svg(proc: dict) -> tuple[str, int, int]:
    steps = proc["steps"]
    lanes = proc.get("actors") or ["系统"]
    lane_of = {actor: i for i, actor in enumerate(lanes)}
    pos: dict[str, tuple[float, float]] = {}
    for index, step in enumerate(steps):
        col = lane_of.get(step.get("actor"), 0)
        x = 40 + col * LANE_W
        y = 180 + index * (STEP_H + GAP)
        pos[step["id"]] = (x, y)
    failures = sum(len(step.get("on_failure") or []) for step in steps)
    # 画布按实际占用算：最后一个泳道 + 失败分支文字宽度
    width = max(
        60 + max(len(lanes), 3) * LANE_W,
        max(
            (x + STEP_W + (330 if step.get("on_failure") else 40) for step in steps for x, _y in [pos[step["id"]]]),
            default=0,
        ),
    ) + 40
    height = 230 + len(steps) * (STEP_H + GAP) + 40

    out = [
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="{height}" viewBox="0 0 {width} {height}" font-family="{FONT}" font-size="12">',
        '<defs><marker id="arrow" markerWidth="10" markerHeight="10" refX="9" refY="5" orient="auto">'
        '<path d="M0,0 L10,5 L0,10" fill="#0f172a"/></marker>'
        '<marker id="arrowFail" markerWidth="10" markerHeight="10" refX="9" refY="5" orient="auto">'
        '<path d="M0,0 L10,5 L0,10" fill="#b91c1c"/></marker></defs>',
        f'<rect width="{width}" height="{height}" fill="#ffffff"/>',
        f'<text x="40" y="34" font-size="18" font-weight="600" fill="#0f172a">{esc(proc["name"])}</text>',
        f'<text x="40" y="56" fill="#475569" font-size="11">{esc(proc["id"])} · {esc(proc.get("category", ""))} · 触发：{esc((proc.get("trigger") or {}).get("description", ""))[:90]}</text>',
    ]
    for i, actor in enumerate(lanes):
        x = 40 + i * LANE_W
        out.append(f'<rect x="{x}" y="72" width="{LANE_W - 10}" height="{height - 132}" fill="#f1f5f9" stroke="#cbd5e1"/>')
        out.append(f'<text x="{x + 10}" y="90" fill="#0f172a" font-weight="600" font-size="11">{esc(actor)}</text>')

    first_x, first_y = pos[steps[0]["id"]]
    start_x = 40 + LANE_W / 2 - 5
    out.append(f'<circle cx="{start_x}" cy="132" r="12" fill="#dcfce7" stroke="#15803d" stroke-width="2"/>')
    out.append(f'<text x="{start_x}" y="112" text-anchor="middle" font-size="10" fill="#15803d">Start</text>')
    out.append(
        f'<path d="M{start_x},144 L{start_x},{(144 + first_y) / 2:.0f} L{first_x + STEP_W / 2},{(144 + first_y) / 2:.0f} '
        f'L{first_x + STEP_W / 2},{first_y}" fill="none" stroke="#0f172a" stroke-width="1.4" marker-end="url(#arrow)"/>'
    )

    for step in steps:
        x, y = pos[step["id"]]
        out.append(
            f'<g><rect x="{x}" y="{y}" width="{STEP_W}" height="{STEP_H}" rx="8" fill="#eff6ff" stroke="#1d4ed8" stroke-width="1.4"/>'
            f'<text x="{x + 10}" y="{y + 20}" font-weight="600" fill="#1e3a8a">{esc(step["id"])} · {esc(step.get("actor", ""))}</text>'
            f'<text x="{x + 10}" y="{y + 38}" fill="#334155" font-size="11">{esc(step.get("action", ""))[:34]}</text></g>'
        )
    for step in steps:
        x, y = pos[step["id"]]
        for nxt in step.get("next") or []:
            if nxt not in pos:
                continue
            nx, ny = pos[nxt]
            if abs(nx - x) < 1:
                out.append(
                    f'<line x1="{x + STEP_W / 2}" y1="{y + STEP_H}" x2="{nx + STEP_W / 2}" y2="{ny}" '
                    f'stroke="#0f172a" stroke-width="1.4" marker-end="url(#arrow)"/>'
                )
            else:
                mid = y + STEP_H + GAP / 2
                out.append(
                    f'<path d="M{x + STEP_W / 2},{y + STEP_H} L{x + STEP_W / 2},{mid} L{nx + STEP_W / 2},{mid} '
                    f'L{nx + STEP_W / 2},{ny}" fill="none" stroke="#0f172a" stroke-width="1.4" marker-end="url(#arrow)"/>'
                )
        for index, failure in enumerate(step.get("on_failure") or [], 1):
            gx = x + STEP_W + 60
            gy = y + STEP_H / 2
            out.append(
                f'<path d="M{x + STEP_W},{y + STEP_H / 2} L{gx - 16},{gy}" stroke="#b91c1c" stroke-width="1.3" '
                f'stroke-dasharray="5 4" marker-end="url(#arrowFail)" fill="none"/>'
                f'<polygon points="{gx},{gy} {gx + 16},{gy - 14} {gx + 32},{gy} {gx + 16},{gy + 14}" '
                f'fill="#fef2f2" stroke="#b91c1c" stroke-width="1.2"/>'
                f'<text x="{gx + 40}" y="{gy - 4}" fill="#b91c1c" font-size="10">{esc(failure.get("when", ""))[:28]}</text>'
                f'<text x="{gx + 40}" y="{gy + 12}" fill="#7f1d1d" font-size="10">{esc(failure.get("action", ""))[:34]}</text>'
            )
    out.append("</svg>")
    return "\n".join(out), width, height


def bpmn_index() -> str:
    lines = [
        "# BPMN 流程图索引",
        "",
        "生成物：`python3 modeling/diagram_export.py`；源是 `modeling/ontology/process/*.yaml`。",
        "",
        "每个流程有两种形态：`bpmn/<id>.bpmn`（BPMN 2.0 XML，可导入 bpmn.io / Camunda）与",
        "`bpmn/<id>.svg`（泳道 + 任务 + 排他网关 + 失败分支，直接可看）。",
        "",
    ]
    for proc in processes():
        pid = slug(proc["id"])
        lines += [
            f"## {proc['name']}（{proc['id']}）",
            "",
            f"- 类别：{proc.get('category', '')}；触发：{(proc.get('trigger') or {}).get('description', '')}",
            f"- 参与者：{'、'.join(proc.get('actors') or [])}",
            f"- 图：[svg](bpmn/{pid}.svg) · [bpmn](bpmn/{pid}.bpmn)",
            "",
            "```mermaid",
            "flowchart TD",
        ]
        for step in proc["steps"]:
            label = f"{step['id']} {step.get('actor', '')}<br/>{step.get('action', '')[:40]}".replace('"', "'")
            lines.append(f'  {slug(step["id"])}["{label}"]')
        for step in proc["steps"]:
            for nxt in step.get("next") or []:
                lines.append(f"  {slug(step['id'])} --> {slug(nxt)}")
            for failure in step.get("on_failure") or []:
                key = slug(step["id"] + "_fail_" + failure.get("when", ""))
                label = f"{failure.get('when', '')}<br/>{failure.get('action', '')[:40]}".replace('"', "'")
                lines.append(f'  {slug(step["id"])} -.-> {key}["{label}"]')
                lines.append(f"  style {key} fill:#fef2f2,stroke:#b91c1c")
        lines += ["```", ""]
    return "\n".join(lines)


def diagrams_page(er_w: int, er_h: int) -> str:
    proc_links = "\n".join(
        f'<li><a href="bpmn/{slug(p["id"])}.svg">{esc(p["name"])}（{p["id"]}）</a></li>' for p in processes()
    )
    return f"""<!DOCTYPE html>
<html lang="zh"><head><meta charset="utf-8"><title>ACP Prod · ER 与 BPMN</title>
<style>
body {{ font-family: -apple-system, "PingFang SC", sans-serif; margin: 0; padding: 24px 32px; background: #0f172a; color: #e2e8f0; }}
h1 {{ font-size: 22px; margin: 0 0 4px; }} h2 {{ font-size: 15px; margin: 28px 0 8px; color: #93c5fd; }}
p.meta, li {{ color: #94a3b8; font-size: 12px; }}
a {{ color: #93c5fd; }}
.frame {{ overflow: auto; border: 1px solid #334155; border-radius: 6px; background: #fff; max-height: 620px; }}
img {{ display: block; }}
</style></head><body>
<h1>ACP Prod · 实体关系图与 BPMN 流程</h1>
<p class="meta">生成物：<code>python3 modeling/diagram_export.py</code>；源是 <code>modeling/ontology/*.yaml</code>。</p>
<h2>ER 图（{er_w}×{er_h}，可滚动）</h2>
<div class="frame"><img src="er/er.svg" alt="ER"></div>
<h2>BPMN 流程（{len(processes())} 个）</h2>
<ul>{proc_links}</ul>
<p class="meta">索引与 Mermaid 版本：<a href="bpmn/index.md">bpmn/index.md</a> · 本体总览：<a href="index.html">index.html</a></p>
</body></html>
"""


def main() -> int:
    check = "--check" in sys.argv
    stale: list[Path] = []

    def write(path: Path, content: str) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        if check:
            if not path.exists() or path.read_text(encoding="utf-8") != content:
                stale.append(path)
        else:
            path.write_text(content, encoding="utf-8")

    er_svg_text, er_w, er_h = er_svg()
    write(OUT / "er" / "er.svg", er_svg_text)
    write(OUT / "er" / "er.mmd", er_mermaid())

    for proc in processes():
        pid = slug(proc["id"])
        xml = bpmn_xml(proc)
        root = ET.fromstring(xml)  # 结构自检：良构 + 引用完整
        ids = {el.get("id") for el in root.iter() if el.get("id")}
        for flow in root.iter(f"{{{BPMN_NS}}}sequenceFlow"):
            for end in ("sourceRef", "targetRef"):
                assert flow.get(end) in ids, f"{proc['id']}: {flow.get('id')} 的 {end} 悬空"
        write(OUT / "bpmn" / f"{pid}.bpmn", xml)
        write(OUT / "bpmn" / f"{pid}.svg", bpmn_svg(proc)[0])
    write(OUT / "bpmn" / "index.md", bpmn_index())
    write(OUT / "diagrams.html", diagrams_page(er_w, er_h))

    if check:
        for path in stale:
            print(f"STALE: {path.relative_to(ROOT)}")
        return 1 if stale else 0
    print(f"ER {er_w}×{er_h}；BPMN {len(processes())} 个流程")
    return 0


if __name__ == "__main__":
    sys.exit(main())
