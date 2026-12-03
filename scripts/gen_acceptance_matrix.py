#!/usr/bin/env python3
"""Generate or check docs/18-acceptance-checklist.md (acceptance matrices).

The numeric block between BEGIN:auto / END:auto is derived from the repo:
PRD FRs, internal/api routes, contracts/openapi.yaml, test functions, CLI case
labels and the docs set. The three matrices' status/gap text stays hand-maintained; --check
also verifies each FR domain row carries the correct FR range/count.

Stdlib only:
    python3 scripts/gen_acceptance_matrix.py --write
    python3 scripts/gen_acceptance_matrix.py --check
"""

from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DOC = ROOT / "docs" / "18-acceptance-checklist.md"
BEGIN = "<!-- BEGIN:auto -->"
END = "<!-- END:auto -->"
METHODS = {"get", "post", "put", "patch", "delete", "head", "options"}


def read(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def fr_facts() -> tuple[int, dict[str, tuple[int, int, int]]]:
    text = read(ROOT / "docs" / "11-prd.md")
    ids = re.findall(r"^\|\s*(FR-[A-Z0-9]+)\s*\|", text, re.M)
    groups: dict[str, list[int]] = {}
    for fr in ids:
        m = re.match(r"FR-([A-Z]+)", fr)
        num = re.search(r"(\d+)$", fr)
        if not m or not num:
            continue
        groups.setdefault(m.group(1), []).append(int(num.group(1)))
    facts = {p: (len(v), min(v), max(v)) for p, v in groups.items()}
    return len(ids), facts


def api_routes() -> set[tuple[str, str]]:
    out: set[tuple[str, str]] = set()
    for f in sorted((ROOT / "internal" / "api").glob("*.go")):
        if f.name.endswith("_test.go"):
            continue
        for method, path in re.findall(r'HandleFunc\("([A-Z]+) ([^"]+)"', read(f)):
            out.add((method, re.sub(r"\{[^}]+\}", "{x}", path)))
    return out


def openapi_facts(routes: set[tuple[str, str]]):
    paths: set[str] = set()
    ops: list[dict[str, str]] = []
    cur_path = ""
    for line in read(ROOT / "contracts" / "openapi.yaml").splitlines():
        t = line.strip()
        indent = len(line) - len(line.lstrip(" "))
        if indent == 2 and t.startswith("/") and t.endswith(":"):
            cur_path = t[:-1]
            paths.add(cur_path)
        elif indent == 4 and t.endswith(":") and t[:-1] in METHODS:
            ops.append({"method": t[:-1].upper(), "path": cur_path, "op": "", "tool": ""})
        elif ops and t.startswith("operationId:"):
            ops[-1]["op"] = t.split(":", 1)[1].strip().strip("'\"")
        elif ops and t.startswith("x-acp-tool:"):
            ops[-1]["tool"] = t.split(":", 1)[1].strip().strip("'\"")
    missing = [o for o in ops if (o["method"], re.sub(r"\{[^}]+\}", "{x}", o["path"])) not in routes]
    tools = [o for o in ops if o["tool"]]
    tools_routed = [o for o in tools if (o["method"], re.sub(r"\{[^}]+\}", "{x}", o["path"])) in routes]
    return len(paths), len(ops), missing, len(tools), len(tools_routed)


def test_funcs() -> tuple[int, int]:
    per_root: dict[str, int] = {}
    for root in ("internal", "cmd"):
        total = 0
        for f in (ROOT / root).rglob("*_test.go"):
            total += sum(1 for line in read(f).splitlines() if line.startswith("func Test"))
        per_root[root] = total
    return per_root["internal"], per_root["internal"] + per_root["cmd"]


def docs_count() -> int:
    return len(sorted((ROOT / "docs").glob("[0-9][0-9]-*.md")))


def cli_case_count() -> int:
    """Count CLI case labels (including nested verbs) from the source of truth."""
    return len(re.findall(r'case "([^"]+)"', read(ROOT / "internal" / "cli" / "cli.go")))


def render_block(total_fr: int, frs: dict[str, tuple[int, int, int]], v1_routes: int,
                 paths: int, ops: int, missing: list[dict[str, str]], tools: int, tools_routed: int,
                 tests_internal: int, tests_all: int, docs: int, cli_cases: int) -> str:
    lines = [
        "| 指标 | 实测 |",
        "|---|---|",
        f"| FR 总数 | {total_fr} |",
        f"| `/v1` 路由 | {v1_routes} |",
        f"| OpenAPI path / op | {paths} / {ops} |",
        f"| OpenAPI 已路由 | {ops - len(missing)} / {ops}（缺 {len(missing)}） |",
        f"| MCP 工具已路由 | {tools_routed} / {tools} |",
        f"| 测试函数 | {tests_internal}（internal）/ {tests_all}（internal+cmd） |",
        f"| CLI case 标签（含嵌套） | {cli_cases} |",
        f"| docs（00–{docs - 1:02d}） | {docs} |",
        "",
        "缺口（OpenAPI op 无实现路由）：",
    ]
    if missing:
        lines += [f"- `{o['method']} {o['path']}`（{o['op']}）" for o in missing]
    else:
        lines.append("- 无")
    lines += ["", "FR 域计数（供 §1 行校验）："]
    for p in sorted(frs):
        n, lo, hi = frs[p]
        lines.append(f"- `FR-{p}{lo}–{p}{hi}（{n}）`")
    return "\n".join(lines)


def compute():
    total_fr, frs = fr_facts()
    routes = api_routes()
    paths, ops, missing, tools, tools_routed = openapi_facts(routes)
    v1_routes = sum(1 for m, p in routes if p.startswith("/v1/"))
    return render_block(total_fr, frs, v1_routes, paths, ops, missing, tools, tools_routed,
                        *test_funcs(), docs_count(), cli_case_count()), frs


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--write", action="store_true", help="rewrite the auto block")
    ap.add_argument("--check", action="store_true", help="fail if the auto block is stale")
    args = ap.parse_args()
    if not args.write and not args.check:
        ap.error("pass --write or --check")

    text = read(DOC)
    if BEGIN not in text or END not in text:
        print(f"FAIL: {DOC.relative_to(ROOT)} is missing {BEGIN} / {END}")
        return 1
    i = text.index(BEGIN) + len(BEGIN)
    j = text.index(END)
    block, frs = compute()

    if args.write:
        text = text[:i] + "\n" + block + "\n" + text[j:]
        DOC.write_text(text, encoding="utf-8")
        print(f"wrote {DOC.relative_to(ROOT)}")
        return 0

    problems = []
    if text[i:j].strip() != block.strip():
        problems.append("auto block is stale (run --write)")
    matrix = ""
    if "### 1.1 功能域汇总" in text:
        matrix = text.split("### 1.1 功能域汇总", 1)[1].split("## 2.", 1)[0]
    for p, (n, lo, hi) in sorted(frs.items()):
        expected = f"FR-{p}{lo}–{p}{hi}（{n}）"
        if expected not in matrix:
            problems.append(f"matrix row missing {expected}")
    if problems:
        print("FAIL: " + "; ".join(problems))
        return 1
    print("PASS: acceptance matrices match implementation")
    return 0


if __name__ == "__main__":
    sys.exit(main())
