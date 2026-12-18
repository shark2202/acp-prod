#!/usr/bin/env python3
"""Machine-checked requirement traceability for GenUI (TU01-TU08, G01-G10).

Four checks (all stdlib):
  a) every TU/G requirement defined in features/genui is referenced in docs/
     (requirement provenance) and no unknown TU/G id is cited;
  b) every design document referenced by the implementation declares both a
     "状态" and a "权威需求来源" line in its header;
  c) every test function cited in docs/18-acceptance-checklist.md exists;
  d) any report claiming "已验收" carries an existing evidence path.

Usage:
  python3 scripts/check_traceability.py             # gate the repository
  python3 scripts/check_traceability.py --self-test # prove each check can go red
"""

from __future__ import annotations

import argparse
import re
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

DESIGN_FILES = [
    "features/genui/README.md",
    "features/genui/design.md",
    "features/genui/terminal.md",
    "features/genui/proof.md",
    "features/genui/terminal-proof.md",
]
ID_RE = re.compile(r"\b(?:TU\d{2}|G\d{2})\b")
PATH_RE = re.compile(r"[`'\"]?([A-Za-z0-9_./-]+\.(?:md|json|html|txt|py|mjs|ts|tsx|go))")


def read(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def defined_ids(root: Path) -> tuple[list[str], list[str]]:
    term = read(root / "features/genui/terminal.md")
    readme = read(root / "features/genui/README.md")
    tus = sorted(set(re.findall(r"^\|\s*(TU\d\d)\b", term, re.M)))
    gs = sorted(set(re.findall(r"^\|\s*(G\d\d)\b", readme, re.M)))
    return tus, gs


def check_requirement_provenance(root: Path) -> list[str]:
    errs: list[str] = []
    tus, gs = defined_ids(root)
    if not tus:
        errs.append("features/genui/terminal.md defines no TU requirement rows")
    if not gs:
        errs.append("features/genui/README.md defines no G requirement rows")
    docs_files = sorted((root / "docs").glob("*.md")) if (root / "docs").is_dir() else []
    docs_text = "\n".join(read(p) for p in docs_files)
    for rid in tus + gs:
        if not re.search(r"\b" + re.escape(rid) + r"\b", docs_text):
            errs.append(f"{rid}: no requirement provenance in docs/ (cite it in docs/11-prd.md)")
    known = set(tus) | set(gs)
    cited = set(ID_RE.findall(docs_text))
    for rid in sorted(cited - known):
        errs.append(f"{rid}: cited in docs/ but not defined in features/genui (orphan id)")
    return errs


def check_design_headers(root: Path) -> list[str]:
    errs: list[str] = []
    for rel in DESIGN_FILES:
        path = root / rel
        if not path.is_file():
            errs.append(f"{rel}: design file referenced by implementation is missing")
            continue
        header = "\n".join(read(path).splitlines()[:25])
        if "状态" not in header:
            errs.append(f"{rel}: header lacks 状态")
        if "权威需求来源" not in header:
            errs.append(f"{rel}: header lacks 权威需求来源")
    return errs


def check_checklist_tests(root: Path) -> list[str]:
    checklist = root / "docs/18-acceptance-checklist.md"
    if not checklist.is_file():
        return ["docs/18-acceptance-checklist.md is missing"]
    cited = set(re.findall(r"`(Test[A-Za-z0-9_]+)`", read(checklist)))
    src = ""
    for base in ("internal", "cmd"):
        d = root / base
        if d.is_dir():
            for f in d.rglob("*_test.go"):
                src += read(f) + "\n"
    missing = sorted(t for t in cited if not re.search(r"^func " + re.escape(t) + r"\b", src, re.M))
    if not cited:
        return ["docs/18-acceptance-checklist.md cites no test function"]
    return [f"{t}: cited in acceptance checklist but test function does not exist" for t in missing]


def report_files(root: Path) -> list[Path]:
    out: list[Path] = []
    for path in sorted(root.glob("features/genui/*.md")):
        out.append(path)
    for pattern in ("docs/reports/*.md", "docs/*.md"):
        for path in sorted(root.glob(pattern)):
            if re.search(r"GenUI|MCP Apps|\b(?:TU\d{2}|G\d{2})\b", read(path)):
                out.append(path)
    return out


NEGATION_BEFORE = re.compile(r"(不得|不可|不能|禁止|不是|并非|勿|不要|严禁|无权|未|非)[^。；;\n]{0,16}$")
CLAUSE_SEP = re.compile(r"[，。；,;！？!?\n]")


def is_negated_claim(line: str, idx: int) -> bool:
    """A negation in the SAME clause right before the occurrence (e.g.
    不得自判已验收) is a prohibition, not a claim, and needs no evidence path.
    The window is cut at clause separators so an earlier negation cannot swallow
    a later positive claim in the same line."""
    prefix = line[max(0, idx - 24):idx]
    tail = CLAUSE_SEP.split(prefix)[-1]
    return bool(NEGATION_BEFORE.search(tail))


def check_acceptance_claims(root: Path) -> list[str]:
    errs: list[str] = []
    for path in report_files(root):
        for lineno, line in enumerate(read(path).splitlines(), 1):
            if "已验收" not in line:
                continue
            start = 0
            while True:
                idx = line.find("已验收", start)
                if idx < 0:
                    break
                start = idx + len("已验收")
                if is_negated_claim(line, idx):
                    continue
                ok = False
                for match in PATH_RE.finditer(line):
                    rel = match.group(1).lstrip("./")
                    if (root / rel).exists() or (root / "features/genui" / rel).exists():
                        ok = True
                        break
                if not ok:
                    errs.append(f"{path.relative_to(root)}:{lineno}: claims 已验收 without an existing evidence path")
                    break
    return errs


def run_checks(root: Path) -> dict[str, list[str]]:
    return {
        "requirement provenance": check_requirement_provenance(root),
        "design headers": check_design_headers(root),
        "checklist tests": check_checklist_tests(root),
        "acceptance claims": check_acceptance_claims(root),
    }


def _fixture(base: Path, *, orphan_id: bool = False, missing_header: bool = False,
             missing_test: bool = False, claim_no_evidence: bool = False,
             negated_claim: bool = False, claim_after_negation: bool = False) -> Path:
    for d in ("features/genui", "docs", "internal/tui"):
        (base / d).mkdir(parents=True, exist_ok=True)
    tus = ["TU01"] + (["TU99"] if orphan_id else [])
    term_rows = "\n".join(f"| {t} P0 | goal |" for t in tus)
    (base / "features/genui/terminal.md").write_text(
        "# Terminal\n\n状态：fixture。权威需求来源：docs/11-prd.md。\n\n| 编号 | 目标 |\n| --- | --- |\n" + term_rows + "\n",
        encoding="utf-8")
    (base / "features/genui/README.md").write_text(
        "# App\n\n状态：fixture。权威需求来源：docs/11-prd.md。\n\n| 需求 | 验收 |\n| --- | --- |\n| G01 整个应用可生成 | T01 |\n",
        encoding="utf-8")
    for name in ("design.md", "proof.md", "terminal-proof.md"):
        header = "# doc\n\n" + ("" if missing_header else "状态：随需求。权威需求来源：docs/11-prd.md。\n")
        (base / "features/genui" / name).write_text(header, encoding="utf-8")
    if claim_no_evidence:
        ev_line = "已完成 已验收。\n"
    elif claim_after_negation:
        ev_line = "虽然不得自判已验收，但本项已验收。\n不得自判通过，本项已验收。\n"
    elif negated_claim:
        ev_line = "实施方不得用该报告自判已验收；验收由独立验收方判定。\n"
    else:
        ev_line = "已完成，证据见 features/genui/terminal-acceptance.md。\n"
    (base / "features/genui/terminal-acceptance.md").write_text("# evidence\n\n" + ev_line, encoding="utf-8")
    cited = "`TestExists`" + (" `TestMissing`" if missing_test else "")
    (base / "docs/18-acceptance-checklist.md").write_text(
        f"# checklist\n\n| {cited} |\n", encoding="utf-8")
    (base / "internal/tui/tui_test.go").write_text(
        "package tui\n\nfunc TestExists(t *testing.T) {}\n", encoding="utf-8")
    docs_ids = "TU01" if orphan_id else "TU01 G01"
    (base / "docs/11-prd.md").write_text(
        f"# PRD\n\nGenUI 追踪。\n\n| 编号 | 出处 |\n| --- | --- |\n" +
        "\n".join(f"| {i} | features/genui |" for i in docs_ids.split()) + "\n",
        encoding="utf-8")
    return base


def self_test() -> int:
    failures: list[str] = []
    with tempfile.TemporaryDirectory() as td:
        base = _fixture(Path(td) / "ok")
        res = run_checks(base)
        for name, errs in res.items():
            if errs:
                failures.append(f"positive fixture failed {name}: {errs}")
        cases = [
            ("positive claim after a negated clause (same line)", {"claim_after_negation": True}, "acceptance claims"),
            ("orphan requirement id", {"orphan_id": True}, "requirement provenance"),
            ("design header missing 权威需求来源", {"missing_header": True}, "design headers"),
            ("checklist cites missing test", {"missing_test": True}, "checklist tests"),
            ("已验收 without evidence path", {"claim_no_evidence": True}, "acceptance claims"),
        ]
        # Negated mention (不得…已验收) is a prohibition, not a claim: must stay green.
        ok_neg = _fixture(Path(td) / "negated", negated_claim=True)
        res_neg = run_checks(ok_neg)
        if res_neg["acceptance claims"]:
            failures.append(f"negated claim fixture wrongly flagged: {res_neg['acceptance claims']}")
        for i, (label, kwargs, expected_check) in enumerate(cases):
            bad = _fixture(Path(td) / f"bad{i}", **kwargs)
            res = run_checks(bad)
            if not res[expected_check]:
                failures.append(f"negative fixture not caught: {label} ({expected_check})")
    if failures:
        for f in failures:
            print("FAIL:", f)
        return 1
    print("PASS: traceability self-test (5 negative fixtures all go red, positive + negated-claim fixtures green)")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    if args.self_test:
        return self_test()
    res = run_checks(ROOT)
    total = sum(len(v) for v in res.values())
    for name, errs in res.items():
        if errs:
            print(f"FAIL - traceability/{name}")
            for e in errs:
                print("  -", e)
        else:
            print(f"PASS - traceability/{name}")
    print(f"{'FAIL' if total else 'PASS'}: traceability ({total} problem(s))")
    return 1 if total else 0


if __name__ == "__main__":
    sys.exit(main())
