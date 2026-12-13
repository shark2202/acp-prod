#!/usr/bin/env python3
"""Render the human-readable ATDD matrix: acceptance case -> FR -> criteria -> assertions -> result.

Single source of truth stays where it already is:
  * criteria text  <- docs/11-prd.md (via acceptance.requirements.load_requirements)
  * case coverage  <- acceptance/cases.py (Case.requirements)
  * assertions     <- the case function body (require(...) / assert lines)
  * result         <- acceptance/reports/latest.json

    python3 scripts/gen_acceptance_criteria.py --write
    python3 scripts/gen_acceptance_criteria.py --check
"""

from __future__ import annotations

import argparse
import inspect
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

from acceptance.cases import CASES  # noqa: E402
from acceptance.requirements import load_requirements  # noqa: E402

OUT = ROOT / "docs" / "acceptance-criteria.md"
REPORT = ROOT / "acceptance" / "reports" / "latest.json"
ASSERT_RE = re.compile(r"^\s*(?:require\(|assert\s)", re.MULTILINE)


def clip(text: str, limit: int) -> str:
    text = " ".join(str(text).replace("|", "\\|").split())
    return text if len(text) <= limit else text[: limit - 1] + "…"


def assertions(fn) -> str:
    try:
        body = inspect.getsource(fn)
    except (OSError, TypeError):
        return "—"
    found = []
    for line in body.splitlines():
        if not ASSERT_RE.match(line):
            continue
        snippet = line.strip()
        snippet = re.sub(r"^require\(", "", snippet)
        snippet = re.sub(r"^(assert\s+)+", "", snippet)
        for sep in (', f"', ", '"):
            if sep in snippet:
                snippet = snippet.split(sep)[0]
                break
        snippet = snippet.rstrip(", ")
        if snippet and snippet not in found:
            found.append(snippet)
        if len(found) == 2:
            break
    return " · ".join(clip(item, 70) for item in found) if found else "—"


def status_map() -> tuple[dict[str, str], str, str]:
    if not REPORT.exists():
        return {}, "", ""
    data = json.loads(REPORT.read_text(encoding="utf-8"))
    statuses = {c.get("id"): c.get("status", "?") for c in data.get("cases", [])}
    return statuses, str(data.get("run_id", "")), str(data.get("prod_tree_hash", ""))


def build() -> str:
    reqs = {r.id: r for r in load_requirements(ROOT)}
    statuses, run_id, tree = status_map()
    lines = [
        "---",
        'type: Reference',
        'title: "验收判据矩阵（ATDD）"',
        'description: "每条验收用例覆盖哪些 FR、判据原文是什么、断言落成什么、最近一次结果——由脚本生成，禁止手改。"',
        "tags: [acceptance, atdd, traceability]",
        "status: stable",
        "---",
        "",
        "# 验收判据矩阵（ATDD）",
        "",
        f"生成物：`python3 scripts/gen_acceptance_criteria.py --write`。判据原文来自 `docs/11-prd.md`（第 5 列），"
        f"覆盖关系来自 `acceptance/cases.py`，结果来自 `acceptance/reports/latest.json`。",
        "",
        f"最近一次运行：`{run_id or '无'}` · 代码树指纹 `{tree or '无'}`（任何 `.go` 改动都会让该结果失效）。",
        "",
        "| 用例 | 标题 | 覆盖 FR | 判据原文（首个 FR） | 断言摘要 | 结果 |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for case in CASES:
        frs = list(getattr(case, "requirements", ()) or ())
        primary = reqs.get(frs[0]) if frs else None
        criteria = getattr(primary, "acceptance", "") if primary else ""
        lines.append(
            "| {id} | {title} | {frs} | {crit} | {ass} | {st} |".format(
                id=case.id,
                title=clip(case.title, 46),
                frs=f"{len(frs)}: {', '.join(frs[:3])}{'…' if len(frs) > 3 else ''}" if frs else "—",
                crit=clip(criteria, 60) or "—",
                ass=assertions(case.fn),
                st=statuses.get(case.id, "未测"),
            )
        )
    lines += [
        "",
        "## 怎么读",
        "",
        "- **判据原文** 是业务方可读的验收标准（PRD 第 5 列），**断言摘要** 是该用例实际断言的前两条——两者不对齐就是缺口。",
        "- 结果只有三种：`PASS` / `FAIL` / `未测`。`未测` 表示这次运行没有该用例，不得并入 PASS。",
        "- 本文件是**投影**，不是事实源；改判据改 PRD，改用例改 `acceptance/cases.py`，然后 `--write` 重新生成本文件。",
    ]
    return "\n".join(lines) + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--write", action="store_true")
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    content = build()
    if args.write:
        OUT.write_text(content, encoding="utf-8")
        print(f"wrote {OUT.relative_to(ROOT)} ({len(CASES)} cases)")
        return 0
    current = OUT.read_text(encoding="utf-8") if OUT.exists() else ""
    if current != content:
        print(f"STALE: {OUT.relative_to(ROOT)} — run gen_acceptance_criteria.py --write")
        return 1
    print(f"OK: {OUT.relative_to(ROOT)} ({len(CASES)} cases)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
