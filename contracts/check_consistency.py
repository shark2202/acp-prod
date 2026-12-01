#!/usr/bin/env python3
"""Docs/contract consistency checks for ACP Prod.

Every check is a pass/fail assertion. Exit non-zero if any check fails.
Stdlib only; run from anywhere:

    uv run --no-project contracts/check_consistency.py
"""

from __future__ import annotations

import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DOCS = ROOT / "docs"


def read(path: pathlib.Path) -> str:
    return path.read_text(encoding="utf-8")


def schema_refs_resolve(schema: dict) -> list[str]:
    defs = set(schema["$defs"])
    refs: list[str] = []

    def walk(node: object) -> None:
        if isinstance(node, dict):
            for key, value in node.items():
                if key == "$ref":
                    refs.append(value)
                else:
                    walk(value)
        elif isinstance(node, list):
            for value in node:
                walk(value)

    walk(schema)
    unresolved = []
    for ref in refs:
        match = re.fullmatch(r"#/\$defs/(.+)", ref)
        if not match or match.group(1) not in defs:
            unresolved.append(ref)
    return unresolved


def table_errors(text: str) -> list[str]:
    """Return line numbers whose unescaped pipe count differs from the table header."""
    errors: list[str] = []
    block: list[tuple[int, str]] = []

    def flush() -> None:
        if len(block) < 2:
            block.clear()
            return
        expected = block[0][1].count("|")
        for line_no, line in block[1:]:
            if line.count("|") != expected:
                errors.append(f"line {line_no}: {line.count('|')} pipes, expected {expected}")
        block.clear()

    for line_no, line in enumerate(text.splitlines(), 1):
        if line.startswith("|"):
            block.append((line_no, line))
        else:
            flush()
    flush()
    return errors


def main() -> int:
    schema = json.loads(read(ROOT / "contracts/config-bundle.schema.json"))
    mcp_schema = json.loads(read(ROOT / "contracts/mcp-servers.schema.json"))
    d11 = read(DOCS / "11-prd.md")
    d14 = read(DOCS / "14-config-reference.md")
    d05 = read(DOCS / "05-mechanisms.md")
    d02 = read(DOCS / "02-architecture.md")
    d09 = read(DOCS / "09-config-and-mcp.md")
    d10 = read(DOCS / "10-acp-capabilities.md")
    contracts_readme = read(ROOT / "contracts/README.md")
    event_catalog = read(ROOT / "contracts/event-catalog.md")
    d17 = read(DOCS / "17-interface-catalog.md")
    root_readme = read(ROOT / "README.md")

    checks: list[tuple[str, bool, str]] = []

    def check(name: str, ok: bool, detail: str = "") -> None:
        checks.append((name, bool(ok), detail))

    check("schema refs resolve", not schema_refs_resolve(schema), str(schema_refs_resolve(schema)))
    check(
        "mcp schema refs resolve",
        not schema_refs_resolve(mcp_schema),
        str(schema_refs_resolve(mcp_schema)),
    )
    check("mcp schema is an array with stdio/http", mcp_schema.get("type") == "array"
          and {"StdioServer", "HttpServer"} <= set(mcp_schema.get("$defs", {})))

    for doc in ("09-config-and-mcp.md", "14-config-reference.md"):
        blocks = re.findall(r"```json\n(.*?)\n```", read(DOCS / doc), re.S)
        errors = []
        for index, block in enumerate(blocks):
            try:
                json.loads(block)
            except Exception as exc:  # noqa: BLE001 - report and continue
                errors.append(f"block {index}: {exc}")
        check(f"{doc} JSON examples parse", not errors, str(errors))

    check(
        "escalation all-failed stays open",
        "全部失败但记录仍 open" not in d05
        and "notifying --> open: 全部失败" in d05,
    )
    check(
        "session permission default approve-reads",
        "| `permission_policy` | `approve-all` \\| `approve-reads` \\| `deny-all` | `approve-reads` |"
        in d14,
    )
    check("schedule.timezone documented", "`schedule.timezone`" in d14)
    check("plugin min_runtime_version documented", "`min_runtime_version`" in d14)

    schedule_props = schema["$defs"]["TriggerSpec"]["properties"]["schedule"]["properties"]
    check("schema has schedule.timezone", "timezone" in schedule_props)
    check(
        "schema has PluginSpec.min_runtime_version",
        "min_runtime_version" in schema["$defs"]["PluginSpec"]["properties"],
    )

    check(
        "FR-SEN17 permission maps to permission",
        "`permission`→`permission`" in d11 and "ask_user/permission" not in d11,
    )
    check("FR-CFG11 file permissions precise", "普通定义 0644" in d11)
    check("FR-CFG3 db is not v1 scope", "不在 v1 验收" in d11)
    check("FR-ACC1 sqlite is not a write surface", "不是公共写面" in d11)
    check("rate-limit layer count not undefined", "五层限流" not in d11)
    check(
        "open questions include Q11-Q13",
        all(f"| {q} |" in d11 for q in ("Q11", "Q12", "Q13")),
    )
    check(
        "loop breaker has a definition",
        "loop breaker" not in d11 or "`response_duplicate`（loop breaker）" in d11,
    )
    check("MCP injection list is canonical", "#### 5.2.1 注入清单（canonical）" in d09)
    check(
        "MCP merge rules documented",
        "mcp_server_name_conflict" in d09
        and "mcp_server_name_conflict" in d02
        and "不可被同名覆盖" in d09,
    )
    check(
        "MCP third-party scope explicit",
        "managed / API **不支持**额外 MCP server" in d09
        and "v1 以 stdio 为基线" in d10,
    )
    check("MCP failure observability", "mcp.server.failed" in d09 and "`mcp.server.failed`" in event_catalog)
    check(
        "MCP schema linked",
        "mcp-servers.schema.json" in d09
        and "mcp-servers.schema.json" in contracts_readme,
    )
    check("MCP token server named", "`acp_prod` server" in d14)
    ids = re.findall(r"^\|\s*`([WPD]-[A-Z0-9-]+)`", d17, re.M)
    check("interface catalog enumerates interfaces", len(ids) >= 45, f"{len(ids)} ids")
    check("interface ids unique", len(ids) == len(set(ids)))
    check(
        "interface catalog covers cross-cutting ports",
        all(f"`{p}`" in d17 for p in ("P-AUTHN", "P-AUTHZ", "P-RATELIMIT", "P-SCHEMA", "P-OBS")),
    )
    check(
        "interface catalog linked",
        "17-interface-catalog.md" in root_readme and "17-interface-catalog.md" in d11,
    )
    missing = []
    for target in re.findall(r"\]\(([^)]+)\)", d17):
        if target.startswith(("http://", "https://", "#")):
            continue
        path = target.split("#", 1)[0]
        if path and not (DOCS / path).resolve().exists():
            missing.append(target)
    check("interface catalog links resolve", not missing, str(missing))
    check("interface catalog tables well-formed", not table_errors(d17), str(table_errors(d17)))

    # ---- 架构/详细设计下推回归（把下推过程中手工抓到的坑固化为检查）------------
    arch = ROOT / "architecture"
    dd = ROOT / "detailed-design"
    d_ports = read(arch / "port-contracts.md")
    d_schema = read(arch / "data-schema.md")

    # 端口方法以 context.Context 首参（禁止无 ctx 阻塞方法）
    port_names = re.findall(r"^type ([A-Z][A-Za-z]+) interface \{", d_ports, re.M)
    port_bodies = re.split(r"^type [A-Z][A-Za-z]+ interface \{", d_ports, flags=re.M)[1:]
    ctx_bad = []
    for name, body in zip(port_names, port_bodies):
        for line in body.split("\n}", 1)[0].splitlines():
            if "context.Context" in line and not re.search(r"\(\s*ctx\s+context\.Context", line):
                ctx_bad.append(f"{name}: {line.strip()}")
    check("端口方法以 context.Context 首参", not ctx_bad, "; ".join(ctx_bad[:5]))

    # DDL：运行态表必须带 environment_id（workspace/environment/user_account 除外）
    tables = re.findall(r"CREATE TABLE ([a-z][a-z0-9_]+) \((.*?)\n\);", d_schema, re.S)
    exempt = {"workspace", "environment", "user_account"}
    no_env = [
        name for name, body in tables
        if name not in exempt and not re.search(r"(?m)^\s*environment_id\s+\w+", body)
    ]
    check("运行态表含 environment_id 列", bool(tables) and not no_env, "; ".join(no_env))

    # 详设不得发明 port-contracts 之外的端口，且每个详设都要定义其端口 interface
    port_ifaces = set(port_names)
    dd_docs = [p for p in sorted(dd.glob("*.md")) if p.name != "index.md"]
    invented = [
        f"{p.name}: {name}"
        for p in dd_docs
        for name in re.findall(r"^type ([A-Z][A-Za-z]+) interface \{", read(p), re.M)
        if name not in port_ifaces
    ]
    check("详设引用的端口在 port-contracts 中存在", not invented, "; ".join(invented))
    no_iface = [
        p.name for p in dd_docs
        if not re.search(r"^type [A-Z][A-Za-z]+ interface \{", read(p), re.M)
    ]
    check("每个详设定义其端口 interface", not no_iface, ", ".join(no_iface))

    # 详设模块与 layering §3 反向闭合（防孤儿详设 / 漏列模块）
    d_layer = read(arch / "layering-and-modules.md")
    layer_sec = ""
    if "## 3. 模块清单" in d_layer:
        layer_sec = d_layer.split("## 3. 模块清单", 1)[1].split("\n## ", 1)[0]
    layer_slugs = set(re.findall(r"^\|\s*`([a-z][a-z0-9-]+)`\s*\|", layer_sec, re.M))
    dd_slugs = {p.stem for p in dd_docs}
    check("详设模块与 layering §3 一致", bool(dd_slugs) and dd_slugs == layer_slugs,
          f"dd={sorted(dd_slugs)} layering={sorted(layer_slugs)}")

    failed = [item for item in checks if not item[1]]
    for name, ok, detail in checks:
        print(f"{'PASS' if ok else 'FAIL'} - {name}{'' if ok else f' [{detail}]'}")
    print(f"\n{len(checks) - len(failed)}/{len(checks)} passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
