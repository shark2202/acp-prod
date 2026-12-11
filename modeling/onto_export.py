#!/usr/bin/env python3
"""Export modeling/ontology/*.yaml to an `onto` model in Chinese (docs/ontology/*.onto).

YAML stays the source of truth; the .onto file is generated and must not be edited by hand.

命名边界：类型、关系、枚举、实体、过程、状态全部用中文；类属性名沿用 API 契约字段名
（workspace_id 之类），因为它们是契约的一部分，翻译后就无法和接口对账。

    python3 modeling/onto_export.py          # write docs/ontology/*.onto + index.html
    python3 modeling/onto_export.py --check  # fail when the generated model is stale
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
# onto 关键字不能做字段名（中文名不受影响，这里只为契约字段兜底）
RESERVED = {
    "namespace", "import", "enum", "type", "relation", "constraint", "entity", "assert",
    "on", "require", "unique", "range", "regex", "acyclic", "disjoint", "cardinality",
    "no_overlap", "list", "json", "string", "int", "decimal", "bool", "date", "datetime", "duration",
}
# 关系动词：YAML 的 label（英文动词）→ 中文。重名靠语义区分（has 拥有 / owns 归属）。
REL_ZH = {
    "aggregates": "聚合",
    "allocates": "分配",
    "authenticates": "认证为",
    "binds": "绑定到",
    "checks": "检查",
    "commits": "提交为",
    "configures": "配置",
    "contains": "包含",
    "creates": "创建",
    "detects": "检测出",
    "dispatches": "分发到",
    "emits": "发出",
    "executes": "执行",
    "fans_out": "扇出到",
    "has": "拥有",
    "injects": "注入到",
    "instantiates": "实例化",
    "isolates": "隔离",
    "issues": "签发",
    "joins": "加入",
    "limits": "限额于",
    "matches": "匹配",
    "members": "成员属于",
    "namespaces": "归属命名空间",
    "notifies": "通知",
    "opens": "打开",
    "owns": "归属",
    "publishes": "发布",
    "receives": "接收",
    "records": "记录为",
    "registers": "注册",
    "requests": "请求",
    "routes_reply": "回复路由到",
    "runs": "运行",
    "schedules": "调度",
    "scopes": "限定范围",
    "selects": "选择",
    "selects_notifier": "选择通知器",
    "serves": "服务于",
    "signs": "签名",
    "streams": "流式传输",
    "supervises": "监督",
    "targets": "指向",
    "tracks": "跟踪",
    "uses": "使用",
    "verifies": "校验",
}
# 枚举属性名 → 中文名词（用于拼枚举类型名：工作区+计费计划）
FIELD_ZH = {
    "access_mode": "访问模式", "action": "动作", "completed_by": "完成方", "direction": "方向",
    "integration": "集成", "kind": "种类", "misfire_policy": "错过策略", "mode": "模式",
    "payload_mode": "载荷模式", "permission_policy": "权限策略", "plan": "计费计划", "policy": "策略",
    "preset": "预设", "protocol": "协议", "provider": "提供方", "reason": "原因",
    "resolution": "处理结论", "result": "结果", "role": "角色", "runtime": "运行时",
    "scheme": "方案", "source": "来源", "status": "状态", "surface": "对外面",
    "target_policy": "目标策略", "type": "类型", "wait_reason": "等待原因",
}
BAD_CHARS = re.compile(r"[^\w\u4e00-\u9fff]")


def snake(text: str) -> str:
    text = re.sub(r"[^A-Za-z0-9]+", "_", text).strip("_")
    return re.sub(r"(?<!^)(?=[A-Z])", "_", text).lower() or "rel"


def identifier(text: str) -> str:
    """onto identifier: drop spaces and punctuation, keep CJK and word chars."""
    cleaned = BAD_CHARS.sub("", text)
    if not cleaned or cleaned[0].isdigit():
        cleaned = f"项{cleaned}"
    return cleaned


def class_names() -> dict[str, str]:
    """YAML class id → Chinese identifier (from the class's own 中文名)."""
    names: dict[str, str] = {}
    for cls in load("static/classes.yaml", "classes"):
        names[cls["id"]] = identifier(cls["name"])
    assert len(set(names.values())) == len(names), "中文类名冲突"
    return names


def taken_names() -> set[str]:
    """中文类名与枚举名已占用的标识，过程侧类型不得重名。"""
    used = set(class_names().values())
    for cls in load("static/classes.yaml", "classes"):
        for attr in cls.get("attributes", []):
            if attr.get("type") == "enum":
                used.add(identifier(f"{class_names()[cls['id']]}{FIELD_ZH.get(attr['name'], attr['name'].capitalize())}"))
    return used


_USED: set[str] | None = None


def safe_type(name: str) -> str:
    """与产品类重名的过程侧类型加「定义」后缀（例如 `事件` → `事件定义`）。"""
    global _USED
    if _USED is None:
        _USED = taken_names()
    return f"{name}定义" if name in _USED else name


def enum_value(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9]+", "_", str(value)).strip("_").upper()
    return cleaned if cleaned and not cleaned[0].isdigit() else f"V_{cleaned}"


def load(name: str, key: str) -> list[dict]:
    return yaml.safe_load((SRC / name).read_text(encoding="utf-8"))[key]


def classes_block(only: set[str] | None = None, stubs: set[str] | None = None) -> tuple[list[str], list[str]]:
    names = class_names()
    stubs = stubs or set()
    enums: list[str] = []
    types: list[str] = []
    for cls in load("static/classes.yaml", "classes"):
        cid = cls["id"]
        if cid in stubs:
            types.append(f"// 外部引用（完整定义在 acp.onto）：{cid}\ntype {names[cid]} {{\n  编号: string! @key\n}}")
            continue
        if only is not None and cid not in only:
            continue
        lines = [f"// {cls.get('layer', '')} · {cid} · {cls.get('doc', '')}"]
        lines.append(f"type {names[cid]} {{")
        for attr in cls.get("attributes", []):
            name = attr["name"]
            if not re.match(r"^[A-Za-z_][A-Za-z0-9_]*$", name):
                continue
            if name in RESERVED:
                name = f"{name}_"
            if attr["type"] == "enum":
                values = [enum_value(v) for v in attr.get("enum", [])]
                if not values:
                    continue
                etype = f"{names[cid]}{FIELD_ZH.get(attr['name'], attr['name'].capitalize())}"
                enums.append(f"enum {identifier(etype)} {{ {', '.join(values)} }}")
                ftype = identifier(etype)
            else:
                ftype = PRIMITIVES.get(attr["type"], "json")
            required = "!" if attr.get("required") else "?"
            key = " @key" if name == "id" else ""
            lines.append(f"  {name}: {ftype}{required}{key}")
        lines.append("}")
        types.append("\n".join(lines))
    return enums, types


def relations_block(only: set[str] | None = None) -> list[str]:
    names = class_names()
    out: list[str] = []
    for rel in load("static/relations.yaml", "relations"):
        if only is not None and not {rel["from"], rel["to"]} <= only:
            continue
        src, dst = CARD.get(rel.get("cardinality", "N:M"), ("0..*", "0..*"))
        zh = REL_ZH.get(rel.get("label", ""), rel.get("label", "") or rel["id"])
        out.append(
            f"// {rel['id']} {rel.get('kind', '')} · {rel.get('description', '')[:120]}\n"
            f"relation {identifier(zh)}: {names[rel['from']]} -> {names[rel['to']]} {{ src: {src}, dst: {dst} }}"
        )
    return out


def invariants_block() -> list[str]:
    out = [
        f"type {safe_type('不变量')} {{",
        "  编号: string! @key",
        "  陈述: string!",
        "  适用范围: list<string>?",
        "  关联需求: list<string>?",
        "}",
        "",
    ]
    for inv in load("static/invariants.yaml", "invariants"):
        scope = ", ".join(f'"{s}"' for s in inv.get("scope", []))
        reqs = ", ".join(f'"{s}"' for s in inv.get("requirements", []))
        fields = [f'编号 = "{inv["id"]}"', f"陈述 = {scalar(inv['statement'])}"]
        if scope:
            fields.append(f"适用范围 = [{scope}]")
        if reqs:
            fields.append(f"关联需求 = [{reqs}]")
        out.append(f"entity 不变量{identifier(inv['id'])}: {safe_type('不变量')} {{ {' '.join(fields)} }}")
    return out


def scalar(text: str) -> str:
    escaped = str(text).replace("\\", "\\\\").replace('"', '\\"').replace("\n", " ")
    return f'"{escaped}"'


def processes_block() -> list[str]:
    out = [
        f"type {safe_type('过程')} {{",
        "  编号: string! @key",
        "  名称: string!",
        "  类别: string!",
        "  目标: string?",
        f"  步骤: list<{safe_type('步骤')}>?",
        "}",
        f"type {safe_type('步骤')} {{",
        "  编号: string! @key",
        "  顺序: int!",
        "  角色: string!",
        "  动作: string?",
        f"  后续: list<{safe_type('步骤')}>?",
        f"  事件: list<{safe_type('事件')}>?",
        "}",
        f"type {safe_type('事件')} {{",
        "  编号: string! @key",
        "  种类: string!",
        "}",
        f"relation 包含步骤: {safe_type('过程')} -> {safe_type('步骤')} {{ src: 0..*, dst: 0..1 }}",
        f"relation 后续: {safe_type('步骤')} -> {safe_type('步骤')} {{ src: 0..*, dst: 0..* }}",
        f"relation 发出事件: {safe_type('步骤')} -> {safe_type('事件')} {{ src: 0..*, dst: 0..* }}",
        f"constraint 步骤顺序 on {safe_type('步骤')} {{ range 顺序 1 40 }}",
        "// 步骤图允许环：重试/退避分支（S6→S7→S8→S6、T5→T6→T5）是设计，不是错误",
        "",
    ]
    for proc in load("process/processes.yaml", "processes"):
        pid = identifier(proc["id"])
        step_ids = {}
        step_entities = []
        event_entities = []
        for order, step in enumerate(proc["steps"], 1):
            sid = f"步骤{pid}{identifier(step['id'])}"
            step_ids[step["id"]] = sid
            fields = [f'编号 = "{sid}"', f"顺序 = {order}", f"角色 = {scalar(step.get('actor', ''))}"]
            if step.get("action"):
                fields.append(f"动作 = {scalar(step['action'])}")
            step_entities.append((sid, fields, step))
            for index, emit in enumerate(step.get("emits") or [], 1):
                ev_id = f"事件{pid}{identifier(step['id'])}{index}"
                kind = emit["event"] if isinstance(emit, dict) else str(emit)
                event_entities.append((ev_id, kind))
        for sid, fields, step in step_entities:
            nexts = [step_ids[n] for n in (step.get("next") or []) if n in step_ids]
            if nexts:
                fields.append("后续 = [" + ", ".join(nexts) + "]")
            emits = [f"事件{pid}{identifier(step['id'])}{i}" for i, _ in enumerate(step.get("emits") or [], 1)]
            if emits:
                fields.append("事件 = [" + ", ".join(emits) + "]")
            out.append(f"entity {sid}: {safe_type('步骤')} {{ {' '.join(fields)} }}")
        for ev_id, kind in event_entities:
            out.append(f'entity {ev_id}: {safe_type("事件")} {{ 编号 = "{ev_id}" 种类 = {scalar(kind)} }}')
        out.append(
            f'entity 过程{pid}: {safe_type("过程")} {{ 编号 = "{proc["id"]}" 名称 = {scalar(proc["name"])} '
            f'类别 = {scalar(proc.get("category", "core"))} 目标 = {scalar(proc.get("goal", ""))} '
            f'步骤 = [{", ".join(step_ids.values())}] }}'
        )
    return out


def state_machines_block() -> list[str]:
    out = [
        f"type {safe_type('状态机')} {{",
        "  编号: string! @key",
        "  名称: string!",
        "  字段: string!",
        "  初始状态: string?",
        f"  状态列表: list<{safe_type('状态')}>?",
        "}",
        f"type {safe_type('状态')} {{",
        "  编号: string! @key",
        "  名称: string!",
        "}",
        f"type {safe_type('迁移')} {{",
        "  编号: string! @key",
        f"  目标: list<{safe_type('状态')}>?",
        "}",
        f"relation 含状态: {safe_type('状态机')} -> {safe_type('状态')} {{ src: 0..*, dst: 0..1 }}",
        f"relation 迁移到: {safe_type('迁移')} -> {safe_type('状态')} {{ src: 0..*, dst: 0..* }}",
        "",
    ]
    for machine in load("process/state-machines.yaml", "machines"):
        mid = identifier(machine["id"])
        state_ids = {}
        for state in machine.get("states", []):
            sid = f"状态{mid}{identifier(state['name'])}"
            state_ids[state["name"]] = sid
            out.append(f'entity {sid}: {safe_type("状态")} {{ 编号 = "{sid}" 名称 = {scalar(state["name"])} }}')
        for trans in machine.get("transitions", []):
            src_state = trans.get("from")
            to_states = trans.get("to") or []
            if src_state not in state_ids:
                continue
            targets = [state_ids[s] for s in to_states if s in state_ids]
            if not targets:
                continue
            tid = identifier(f"迁移{mid}{src_state}到{''.join(str(s) for s in to_states)}")
            out.append(f'entity {tid}: {safe_type("迁移")} {{ 编号 = "{tid}" 目标 = [{", ".join(targets)}] }}')
        out.append(
            f'entity 状态机{mid}: {safe_type("状态机")} {{ 编号 = "{machine["id"]}" 名称 = {scalar(machine["name"])} '
            f'字段 = {scalar(machine.get("field", "status"))} 初始状态 = {scalar(machine.get("initial") or "")} '
            f'状态列表 = [{", ".join(state_ids.values())}] }}'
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
    endpoints = (classes or set()) | (stubs or set()) if classes else None
    parts = ["namespace acp", ""]
    if enums or types:
        parts += ["// ── 静态本体：资源类 ──", "\n".join(enums), "\n\n".join(types), ""]
        parts += ["// ── 静态本体：关系（from:to → src/dst） ──", "\n\n".join(relations_block(endpoints)), ""]
    if with_invariants:
        parts += ["// ── 不变量（陈述不可机器检查，保留为实体便于查询） ──", "\n".join(invariants_block()), ""]
    if with_processes:
        parts += ["// ── 过程本体：过程 → 步骤 → 事件 ──", "\n".join(processes_block()), ""]
    if with_states:
        parts += ["// ── 过程本体：状态机 ──", "\n".join(state_machines_block()), ""]
    return "\n".join(parts)


def write_index(out_dir: Path, check: bool = False) -> bool:
    """One page that embeds every rendered SVG in a scrollable frame (the strips are wide)."""
    svgs = sorted(out_dir.rglob("*.svg"))
    rows = []
    for svg in svgs:
        head = svg.read_text(encoding="utf-8", errors="replace")[:400]
        width = re.search(r'width="(\d+)"', head)
        nodes = re.search(r"nodes=(\d+)", head)
        rel = svg.relative_to(out_dir).as_posix()
        rows.append(
            f'<section><h2>{rel}</h2>'
            f'<p class="meta">宽度 {width.group(1) if width else "?"}px · '
            f'节点 {nodes.group(1) if nodes else "?"}</p>'
            f'<div class="frame"><img src="{rel}" alt="{rel}"></div></section>'
        )
    models = sorted(out_dir.rglob("*.onto"))
    listing = "\n".join(f"<li>{m.relative_to(out_dir).as_posix()}</li>" for m in models)
    html = f"""<!DOCTYPE html>
<html lang="zh"><head><meta charset="utf-8"><title>ACP Prod 产品本体</title>
<style>
body {{ font-family: -apple-system, "SF Pro Text", "PingFang SC", sans-serif; margin: 0; padding: 24px 32px; background: #0f172a; color: #e2e8f0; }}
h1 {{ font-size: 22px; margin: 0 0 6px; }}
h2 {{ font-size: 14px; margin: 0 0 4px; color: #93c5fd; }}
p.meta, li {{ color: #94a3b8; font-size: 12px; margin: 0 0 8px; }}
section {{ margin: 28px 0 8px; }}
.frame {{ overflow: auto; border: 1px solid #334155; border-radius: 6px; background: #f8fafc; max-height: 560px; }}
img {{ display: block; }}
ul {{ margin: 6px 0 0 18px; }}
</style></head><body>
<h1>ACP Prod 产品本体 · onto 渲染</h1>
<p class="meta">生成物：<code>python3 modeling/onto_export.py</code>；YAML 是唯一事实源。长条图请横向滚动或缩放。<br>
ER 图与 BPMN 流程图：<a href="diagrams.html">diagrams.html</a></p>
<ul>{listing}</ul>
{"".join(rows)}
</body></html>
"""
    index = out_dir / "index.html"
    if check:
        return not index.exists() or index.read_text(encoding="utf-8") != html
    index.write_text(html, encoding="utf-8")
    return True


def main() -> int:
    check = "--check" in sys.argv
    header = (
        "// 生成文件，勿手改：python3 modeling/onto_export.py\n"
        "// 源：modeling/ontology/{static,process}/*.yaml（YAML 是唯一事实源）\n"
        "// 命名：类型/关系/枚举/实体/过程/状态用中文；类属性名保留 API 契约字段名\n"
        "// 校验：make ontology-check；渲染：make ontology\n"
    )
    written: list[Path] = []
    stale: list[Path] = []
    OUT.parent.mkdir(parents=True, exist_ok=True)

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
    if write_index(OUT.parent, check=check) and check:
        stale.append(OUT.parent / "index.html")

    if check:
        for path in stale:
            print(f"STALE: {path.relative_to(ROOT)}")
        return 1 if stale else 0
    for path in written:
        print(f"wrote {path.relative_to(ROOT)} ({path.stat().st_size} bytes)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
