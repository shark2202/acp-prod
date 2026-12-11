#!/usr/bin/env python3
"""Export modeling/ontology/*.yaml to an `onto` model (docs/ontology/acp.onto).

YAML stays the source of truth; the .onto file is generated and must not be edited by hand.

    python3 modeling/onto_export.py          # write docs/ontology/*.onto
    python3 modeling/onto_export.py --check  # fail when the generated model is stale
    onto validate docs/ontology/acp.onto
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
SRC = ROOT / "modeling" / "ontology"
OUT = ROOT / "docs" / "ontology" / "acp.onto"

PRIMITIVES = {
    "string": "string",
    "int": "int",
    "decimal": "decimal",
    "bool": "bool",
    "timestamp": "datetime",
    "datetime": "datetime",
    "duration": "duration",
    "object": "json",
    "array<object>": "json",
    "array<string>": "list<string>",
}
CARD = {
    "1:N": ("0..*", "1..1"),
    "1:0..1": ("0..*", "0..1"),
    "1:1": ("0..1", "0..1"),
    "N:1": ("0..1", "0..*"),
    "N:M": ("0..*", "0..*"),
}
IDENT = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")
# `onto` keywords cannot be field names: name, type, relation, entity, enum, constraint, list, json, ...
RESERVED = {
    "namespace", "import", "enum", "type", "relation", "constraint", "entity", "assert",
    "on", "require", "unique", "range", "regex", "acyclic", "disjoint", "cardinality",
    "no_overlap", "list", "json", "string", "int", "decimal", "bool", "date", "datetime", "duration",
}


def snake(text: str) -> str:
    text = re.sub(r"[^A-Za-z0-9]+", "_", text).strip("_")
    return re.sub(r"(?<!^)(?=[A-Z])", "_", text).lower() or "rel"


def enum_name(class_id: str, attr: str) -> str:
    return f"{class_id}{''.join(part.capitalize() for part in snake(attr).split('_'))}"


def enum_value(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9]+", "_", str(value)).strip("_").upper()
    return cleaned if cleaned and not cleaned[0].isdigit() else f"V_{cleaned}"


def load(name: str, key: str) -> list[dict]:
    return yaml.safe_load((SRC / name).read_text(encoding="utf-8"))[key]


def classes_block(only: set[str] | None = None, stubs: set[str] | None = None) -> tuple[list[str], list[str]]:
    stubs = stubs or set()
    enums: list[str] = []
    types: list[str] = []
    for cls in load("static/classes.yaml", "classes"):
        if cls["id"] in stubs:
            types.append(f"// 外部引用（完整定义在 acp.onto）\ntype {cls['id']} {{\n  id: string! @key\n}}")
            continue
        if only is not None and cls["id"] not in only:
            continue
        cid = cls["id"]
        assert IDENT.match(cid), cid
        lines = [f"// {cls.get('layer', '')} · {cls.get('doc', '')}"]
        lines.append(f"type {cid} {{")
        for attr in cls.get("attributes", []):
            name = attr["name"]
            if not IDENT.match(name):
                continue
            if name in RESERVED:
                name = f"{name}_"
            if attr["type"] == "enum":
                values = [enum_value(v) for v in attr.get("enum", [])]
                if not values:
                    continue
                etype = enum_name(cid, name)
                enums.append(f"enum {etype} {{ {', '.join(values)} }}")
                ftype = etype
            else:
                ftype = PRIMITIVES.get(attr["type"], "json")
            required = "!" if attr.get("required") else "?"
            key = " @key" if name == "id" else ""
            lines.append(f"  {name}: {ftype}{required}{key}")
        lines.append("}")
        types.append("\n".join(lines))
    return enums, types


def relations_block(only: set[str] | None = None) -> list[str]:
    out: list[str] = []
    for rel in load("static/relations.yaml", "relations"):
        if only is not None and not {rel["from"], rel["to"]} <= only:
            continue
        src, dst = CARD.get(rel.get("cardinality", "N:M"), ("0..*", "0..*"))
        name = snake(rel["label"]) if rel.get("label") else snake(rel["id"])
        out.append(
            f"// {rel['id']} {rel.get('kind', '')} · {rel.get('description', '')[:120]}\n"
            f"relation {name}: {rel['from']} -> {rel['to']} {{ src: {src}, dst: {dst} }}"
        )
    return out


def invariants_block() -> list[str]:
    out = [
        "type PInvariant {",
        "  id: string! @key",
        "  statement: string!",
        "  scope: list<string>?",
        "  requirements: list<string>?",
        "}",
        "",
    ]
    for inv in load("static/invariants.yaml", "invariants"):
        scope = ", ".join(f'"{s}"' for s in inv.get("scope", []))
        reqs = ", ".join(f'"{s}"' for s in inv.get("requirements", []))
        fields = [f'id = "{inv["id"]}"', f'statement = {yaml_scalar(inv["statement"])}']
        if scope:
            fields.append(f"scope = [{scope}]")
        if reqs:
            fields.append(f"requirements = [{reqs}]")
        out.append(f"entity {inv['id'].replace('-', '_')}: PInvariant {{ {' '.join(fields)} }}")
    return out


def yaml_scalar(text: str) -> str:
    escaped = str(text).replace("\\", "\\\\").replace('"', '\\"').replace("\n", " ")
    return f'"{escaped}"'


def processes_block() -> list[str]:
    out = [
        "type PProcess {",
        "  id: string! @key",
        "  name: string!",
        "  kind: string!",
        "  goal: string?",
        "  steps: list<PStep>?",
        "}",
        "type PStep {",
        "  id: string! @key",
        "  order: int!",
        "  actor: string!",
        "  effect: string?",
        "  next: list<PStep>?",
        "  events: list<PEvent>?",
        "}",
        "type PEvent {",
        "  id: string! @key",
        "  kind: string!",
        "}",
        "relation has_step: PProcess -> PStep { src: 0..*, dst: 0..1 }",
        "relation follows: PStep -> PStep { src: 0..*, dst: 0..* }",
        "relation emits: PStep -> PEvent { src: 0..*, dst: 0..* }",
        "constraint step_order on PStep { range order 1 40 }",
        "// 步骤图允许环：重试/退避分支（S6→S7→S8→S6、T5→T6→T5）是设计，不是错误",
        "",
    ]
    for proc in load("process/processes.yaml", "processes"):
        pid = proc["id"].replace("-", "_")
        step_ids = {}
        event_entities = []
        step_entities = []
        for order, step in enumerate(proc["steps"], 1):
            sid = f"{pid}__{step['id']}"
            step_ids[step["id"]] = sid
            fields = [
                f'id = "{sid}"',
                f"order = {order}",
                f'actor = {yaml_scalar(step.get("actor", ""))}',
            ]
            if step.get("action"):
                fields.append(f"effect = {yaml_scalar(step['action'])}")
            step_entities.append((sid, fields, step))
            for index, emit in enumerate(step.get("emits") or [], 1):
                ev_id = f"{sid}__evt{index}"
                kind = emit["event"] if isinstance(emit, dict) else str(emit)
                event_entities.append((ev_id, kind))
        for sid, fields, step in step_entities:
            nexts = [step_ids[n] for n in (step.get("next") or []) if n in step_ids]
            if nexts:
                fields.append("next = [" + ", ".join(nexts) + "]")
            emits = [f"{sid}__evt{i}" for i, _ in enumerate(step.get("emits") or [], 1)]
            if emits:
                fields.append("events = [" + ", ".join(emits) + "]")
            out.append(f"entity {sid}: PStep {{ {' '.join(fields)} }}")
        for ev_id, kind in event_entities:
            out.append(f'entity {ev_id}: PEvent {{ id = "{ev_id}" kind = {yaml_scalar(kind)} }}')
        out.append(
            f'entity {pid}: PProcess {{ id = "{proc["id"]}" name = {yaml_scalar(proc["name"])} '
            f'kind = {yaml_scalar(proc.get("category", "core"))} goal = {yaml_scalar(proc.get("goal", ""))} '
            f'steps = [{", ".join(step_ids.values())}] }}'
        )
    return out


def state_machines_block() -> list[str]:
    out = [
        "type PStateMachine {",
        "  id: string! @key",
        "  name: string!",
        "  field: string!",
        "  initial: string?",
        "  states: list<PState>?",
        "}",
        "type PState {",
        "  id: string! @key",
        "  name: string!",
        "}",
        "type PTransition {",
        "  id: string! @key",
        "  to: list<PState>?",
        "}",
        "relation has_state: PStateMachine -> PState { src: 0..*, dst: 0..1 }",
        "relation transition_to: PTransition -> PState { src: 0..*, dst: 0..* }",
        "",
    ]
    for machine in load("process/state-machines.yaml", "machines"):
        mid = machine["id"].replace("-", "_")
        state_ids = {}
        for state in machine.get("states", []):
            sid = f"{mid}__{state['name']}"
            state_ids[state["name"]] = sid
            desc = state.get("description", "")
            out.append(
                f'entity {sid}: PState {{ id = "{sid}" name = {yaml_scalar(state["name"])} }}'
                + (f"  // {desc}" if desc else "")
            )
        for trans in machine.get("transitions", []):
            src_state = trans.get("from")
            to_states = trans.get("to") or []
            if src_state not in state_ids:
                continue
            tid = f"{mid}__{src_state}__to_{'_'.join(str(s) for s in to_states) or 'none'}"
            tid = re.sub(r"[^A-Za-z0-9_]", "_", tid)
            targets = [state_ids[s] for s in to_states if s in state_ids]
            if targets:
                out.append(f'entity {tid}: PTransition {{ id = "{tid}" to = [{", ".join(targets)}] }}')
        initial = machine.get("initial")
        out.append(
            f'entity {mid}: PStateMachine {{ id = "{machine["id"]}" name = {yaml_scalar(machine["name"])} '
            f'field = {yaml_scalar(machine.get("field", "status"))} initial = {yaml_scalar(initial or "")} '
            f'states = [{", ".join(state_ids.values())}] }}'
        )
    return out


def assemble(
    classes: set[str] | None,
    with_invariants: bool,
    with_processes: bool,
    with_states: bool,
    stubs: set[str] | None = None,
) -> str:
    enums, types = classes_block(classes, stubs)
    endpoints = (classes or set()) | (stubs or set())
    parts = ["namespace acp", ""]
    if enums or types:
        parts += ["// ── 静态本体：资源类 ──", "\n".join(enums), "\n\n".join(types), ""]
        parts += ["// ── 静态本体：关系（from:to → src/dst） ──", "\n\n".join(relations_block(endpoints)), ""]
    if with_invariants:
        parts += ["// ── 不变量（statement 不可机器检查，保留为实体以便查询） ──", "\n".join(invariants_block()), ""]
    if with_processes:
        parts += ["// ── 过程本体：过程 → 步骤 → 事件 ──", "\n".join(processes_block()), ""]
    if with_states:
        parts += ["// ── 过程本体：状态机 ──", "\n".join(state_machines_block()), ""]
    return "\n".join(parts)


def write_index(out_dir: Path, check: bool = False) -> None:
    """One page that embeds every rendered SVG in a scrollable frame (the strips are wide)."""
    svgs = sorted(out_dir.rglob("*.svg"))
    rows = []
    for svg in svgs:
        text = svg.read_text(encoding="utf-8", errors="replace")[:400]
        width = re.search(r'width="(\d+)"', text)
        nodes = re.search(r"nodes=(\d+)", text)
        rel = svg.relative_to(out_dir).as_posix()
        rows.append(
            f'<section><h2>{rel}</h2>'
            f'<p class="meta">width {width.group(1) if width else "?"}px · '
            f'nodes {nodes.group(1) if nodes else "?"}</p>'
            f'<div class="frame"><img src="{rel}" alt="{rel}"></div></section>'
        )
    models = sorted(out_dir.rglob("*.onto"))
    listing = "\n".join(f"<li>{m.relative_to(out_dir).as_posix()}</li>" for m in models)
    html = f"""<!DOCTYPE html>
<html lang="zh"><head><meta charset="utf-8"><title>ACP Prod 产品本体</title>
<style>
body {{ font-family: -apple-system, "SF Pro Text", sans-serif; margin: 0; padding: 24px 32px; background: #0f172a; color: #e2e8f0; }}
h1 {{ font-size: 22px; margin: 0 0 6px; }}
h2 {{ font-size: 14px; margin: 0 0 4px; color: #93c5fd; }}
p.meta, li {{ color: #94a3b8; font-size: 12px; margin: 0 0 8px; }}
section {{ margin: 28px 0 8px; }}
.frame {{ overflow: auto; border: 1px solid #334155; border-radius: 6px; background: #f8fafc; max-height: 560px; }}
img {{ display: block; }}
ul {{ margin: 6px 0 0 18px; }}
</style></head><body>
<h1>ACP Prod 产品本体 · onto 渲染</h1>
<p class="meta">生成物：<code>python3 modeling/onto_export.py</code>；YAML 是唯一事实源。长条图请横向滚动或缩放。</p>
<ul>{listing}</ul>
{"".join(rows)}
</body></html>
"""
    index = out_dir / "index.html"
    if check:
        if not index.exists() or index.read_text(encoding="utf-8") != html:
            print(f"STALE: {index.relative_to(ROOT)}")
        return
    index.write_text(html, encoding="utf-8")


def main() -> int:
    check = "--check" in sys.argv
    header = (
        "// 生成文件，勿手改：uv run python modeling/onto_export.py\n"
        "// 源：modeling/ontology/{static,process}/*.yaml（YAML 是唯一事实源）\n"
        "// 校验：onto validate docs/ontology/acp.onto；渲染：make ontology\n"
    )
    written: list[Path] = []
    OUT.parent.mkdir(parents=True, exist_ok=True)

    stale: list[Path] = []

    def write(path: Path, body: str) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        rendered = header + body
        if check:
            if not path.exists() or path.read_text(encoding="utf-8") != rendered:
                stale.append(path)
        else:
            path.write_text(rendered, encoding="utf-8")
        written.append(path)

    write(OUT, assemble(None, True, True, True))

    classes = load("static/classes.yaml", "classes")
    rels = load("static/relations.yaml", "relations")
    for layer in sorted({c.get("layer", "misc") for c in classes}):
        members = {c["id"] for c in classes if c.get("layer", "misc") == layer}
        stubs = {
            end
            for rel in rels
            if (rel["from"] in members) != (rel["to"] in members)
            for end in (rel["from"], rel["to"])
            if end not in members
        }
        write(OUT.parent / "layers" / f"{layer}.onto", assemble(members, False, False, False, stubs))

    write(OUT.parent / "process.onto", assemble(None, False, True, False))
    write(OUT.parent / "states.onto", assemble(None, False, False, True))

    write_index(OUT.parent, check=check)

    if check:
        for path in stale:
            print(f"STALE: {path.relative_to(ROOT)}")
        return 1 if stale else 0
    for path in written:
        print(f"wrote {path.relative_to(ROOT)} ({path.stat().st_size} bytes)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
