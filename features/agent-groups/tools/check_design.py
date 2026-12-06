#!/usr/bin/env python3
"""Design-chain checks for the Agent Groups bundle.

    uv run --no-project features/agent-groups/tools/check_design.py

Checks:
  D1  frontmatter/type on every concept
  D2  relative markdown links resolve
  D3  FR/NFR/G/ADR/Q definitions unique
  D4  every FR has an acceptance row
  D5  every NFR has an acceptance row
  D6  every /v1/groups endpoint used is in contracts/api-additions.md
  D7  every acp_group_* tool used is in contracts/mcp-tools.md
  D8  every group.* event used is in contracts/event-additions.md
  D9  every G-GRP-* reference is registered; gap sections have decision/owner/gate
  D10 every FR has priority + M1-M3 milestone defined in the roadmap
  D11 no TODO/TBD/FIXME placeholders
  D12 every concept is linked from README.md or index.md
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

BUNDLE = Path(__file__).resolve().parent.parent
CONCEPT_DIRS = (BUNDLE / "docs", BUNDLE / "contracts", BUNDLE / "design")
RESERVED = {"index.md", "log.md", "README.md"}

RESULTS: list[tuple[str, bool, str]] = []
FR_RE = re.compile(r"^\|\s*(FR-[A-Z0-9-]+[0-9]+)\s*\|", re.M)
NFR_RE = re.compile(r"^\|\s*(NFR-[A-Z0-9-]+[0-9]+)\s*\|", re.M)
GAP_DEF_RE = re.compile(r"^###\s+(G-GRP-[0-9]{2})\b", re.M)
GAP_REF_RE = re.compile(r"\bG-GRP-[0-9]{2}\b")
ADR_DEF_RE = re.compile(r"^###\s+(ADR-GRP-[0-9]{2})\b", re.M)
Q_ROW_RE = re.compile(r"^\|\s*(Q-GRP-[0-9]{2})\s*\|", re.M)


def read(p: Path) -> str:
    return p.read_text(encoding="utf-8")


def check(name: str, ok: bool, detail: str = "") -> None:
    RESULTS.append((name, ok, detail))


def concept_files() -> list[Path]:
    out: list[Path] = []
    for d in CONCEPT_DIRS:
        out.extend(sorted(d.glob("*.md")))
    return out


def all_md() -> list[Path]:
    out = sorted(BUNDLE.glob("*.md"))
    for d in CONCEPT_DIRS:
        out.extend(sorted(d.glob("*.md")))
    return out


def strip_fences(text: str) -> str:
    return re.sub(r"```.*?```", "", text, flags=re.S)


def dup(items: list[str]) -> list[str]:
    seen: set[str] = set()
    out: set[str] = set()
    for item in items:
        if item in seen:
            out.add(item)
        seen.add(item)
    return sorted(out)


def d1() -> None:
    bad: list[str] = []
    for p in concept_files():
        text = read(p)
        if not text.startswith("---\n"):
            bad.append(f"{p.relative_to(BUNDLE)}: missing frontmatter")
            continue
        end = text.find("\n---", 4)
        if end == -1:
            bad.append(f"{p.relative_to(BUNDLE)}: unterminated frontmatter")
        elif not re.search(r"^type:\s*\S+", text[4:end], re.M):
            bad.append(f"{p.relative_to(BUNDLE)}: missing type")
    check("D1 frontmatter", not bad, "; ".join(bad))


def d2() -> None:
    broken: list[str] = []
    for p in all_md():
        text = strip_fences(read(p))
        for target in re.findall(r"\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)", text):
            if target.startswith(("http://", "https://", "mailto:", "#")):
                continue
            clean = target.split("#", 1)[0].split("?", 1)[0]
            if not clean:
                continue
            if not (p.parent / clean).resolve().exists():
                broken.append(f"{p.relative_to(BUNDLE)} -> {target}")
    check("D2 relative links", not broken, "; ".join(broken))


def d3() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    gaps = read(BUNDLE / "contracts" / "capability-gaps.md")
    dec = read(BUNDLE / "docs" / "09-risks-decisions.md")
    problems: list[str] = []
    for label, items in (
        ("FR", FR_RE.findall(req)),
        ("NFR", NFR_RE.findall(req)),
        ("G", GAP_DEF_RE.findall(gaps)),
        ("ADR", ADR_DEF_RE.findall(dec)),
        ("Q", Q_ROW_RE.findall(dec)),
    ):
        if not items:
            problems.append(f"{label}: none")
        d = dup(items)
        if d:
            problems.append(f"{label} dup: {', '.join(d)}")
    check("D3 unique definitions", not problems, "; ".join(problems))


def d4_d5() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    acc = read(BUNDLE / "docs" / "07-acceptance.md")
    fr_def, fr_acc = set(FR_RE.findall(req)), set(FR_RE.findall(acc))
    nfr_def, nfr_acc = set(NFR_RE.findall(req)), set(NFR_RE.findall(acc))
    check("D4 FR acceptance coverage", fr_def == fr_acc,
          f"missing={sorted(fr_def - fr_acc)} extra={sorted(fr_acc - fr_def)}")
    check("D5 NFR acceptance coverage", nfr_def == nfr_acc,
          f"missing={sorted(nfr_def - nfr_acc)} extra={sorted(nfr_acc - nfr_def)}")


def norm_path(path: str) -> str:
    return re.sub(r"\{[^}]+\}", "{}", path)


def d6() -> None:
    api = read(BUNDLE / "contracts" / "api-additions.md")
    known = {norm_path(p) for p in re.findall(r"/v1/groups[A-Za-z0-9_{}/.-]*", api)}
    used: set[str] = set()
    for p in concept_files():
        used |= {norm_path(x) for x in re.findall(r"/v1/groups[A-Za-z0-9_{}/.-]*", read(p))}
    missing = sorted(used - known)
    check("D6 endpoint closure", not missing and bool(used), f"missing={missing}")


def d7() -> None:
    tools = read(BUNDLE / "contracts" / "mcp-tools.md")
    known = set(re.findall(r"`(acp_group_[a-z_]+)`", tools))
    used: set[str] = set()
    for p in concept_files():
        used |= set(re.findall(r"`(acp_group_[a-z_]+)`", read(p)))
    missing = sorted(used - known)
    check("D7 MCP tool closure", not missing and bool(used), f"missing={missing}")


def d8() -> None:
    events = read(BUNDLE / "contracts" / "event-additions.md")
    known = set(re.findall(r"`(group\.[a-z_.]+)`", events))
    used: set[str] = set()
    for p in concept_files():
        used |= set(re.findall(r"`(group\.[a-z_.]+)`", read(p)))
    missing = sorted(used - known)
    check("D8 event closure", not missing and bool(used), f"missing={missing}")


def d9() -> None:
    gaps = read(BUNDLE / "contracts" / "capability-gaps.md")
    defined = set(GAP_DEF_RE.findall(gaps))
    referenced: set[str] = set()
    for p in all_md():
        referenced |= set(GAP_REF_RE.findall(read(p)))
    missing = sorted(referenced - defined)
    decisions = len(re.findall(r"^-\s+\*\*(?:决策|决定)\*\*：", gaps, re.M))
    owners = len(re.findall(r"^-\s+\*\*责任\*\*：", gaps, re.M))
    gates = len(re.findall(r"^-\s+\*\*关闭门\*\*：", gaps, re.M))
    complete = decisions == owners == gates == len(defined) and bool(defined)
    check("D9 gap closure", not missing and complete,
          f"missing_defs={missing} gaps={len(defined)} decision={decisions} owner={owners} gate={gates}")


def d10() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    roadmap = read(BUNDLE / "docs" / "08-roadmap.md")
    milestones = set(re.findall(r"^###\s+(M[0-3])\b", roadmap, re.M))
    bad: list[str] = []
    for line in req.splitlines():
        if not line.startswith("| FR-"):
            continue
        cols = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cols) < 5:
            bad.append(f"{cols[0] if cols else '?'}: columns={len(cols)}")
            continue
        fr, _text, priority, milestone, _acc = cols[:5]
        if priority not in {"P0", "P1", "P2"}:
            bad.append(f"{fr}: priority={priority}")
        if not re.fullmatch(r"M[1-3]", milestone) or milestone not in milestones:
            bad.append(f"{fr}: milestone={milestone}")
    check("D10 FR priority/milestone", not bad, "; ".join(bad))


def d11() -> None:
    hits: list[str] = []
    for p in all_md():
        for i, line in enumerate(read(p).splitlines(), 1):
            if re.search(r"\b(TODO|TBD|FIXME)\b", line):
                hits.append(f"{p.relative_to(BUNDLE)}:{i}")
    check("D11 no placeholders", not hits, "; ".join(hits))


def d12() -> None:
    nav = read(BUNDLE / "README.md") + "\n" + read(BUNDLE / "index.md")
    missing: list[str] = []
    for p in concept_files():
        rel = p.relative_to(BUNDLE).as_posix()
        if rel not in nav and p.name not in nav:
            missing.append(rel)
    check("D12 navigation", not missing, "; ".join(missing))


def main() -> int:
    for fn in (d1, d2, d3, d4_d5, d6, d7, d8, d9, d10, d11, d12):
        try:
            fn()
        except Exception as exc:
            check(fn.__name__, False, f"exception: {exc}")
    failed = 0
    width = max(len(n) for n, _, _ in RESULTS)
    for name, ok, detail in RESULTS:
        if not ok:
            failed += 1
        print(f"{'PASS' if ok else 'FAIL'}  {name.ljust(width)}  {detail}".rstrip())
    print(f"\n{len(RESULTS) - failed}/{len(RESULTS)} checks passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
