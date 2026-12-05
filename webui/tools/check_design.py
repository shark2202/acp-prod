#!/usr/bin/env python3
"""Design-chain checks for the independent ACP Prod WebUI bundle.

Every check is pass/fail. Exit non-zero if any check fails.
Stdlib only; run from the repository root:

    uv run --no-project webui/tools/check_design.py

Checks (see webui/docs/08-acceptance.md §7):
  D1  frontmatter: every concept .md has YAML frontmatter with `type:`
  D2  relative markdown links resolve
  D3  FR/NFR/G/W/ADR/Q definitions are unique
  D4  every FR in docs/02 has an acceptance row in docs/08
  D5  every NFR in docs/02 has an acceptance row in docs/08
  D6  every screen in docs/06 appears in docs/08 and contracts/ui-api-map.md
  D7  every endpoint in ui-api-map.md is documented in the runtime contract
  D8  every event in contracts/event-actions.md is in the root event catalog
  D9  every G-* reference is registered; each gap has decision/owner/gate
  D10 every FR has a priority and a W1-W7 milestone defined in the roadmap
  D11 no TODO/TBD/FIXME placeholders
  D12 every concept is listed from README.md or index.md
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

BUNDLE = Path(__file__).resolve().parent.parent
ROOT = BUNDLE.parent

CONCEPT_DIRS = (BUNDLE / "docs", BUNDLE / "contracts", BUNDLE / "design")
RESERVED = {"index.md", "log.md", "README.md"}

RESULTS: list[tuple[str, bool, str]] = []


def read(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def check(name: str, ok: bool, detail: str = "") -> None:
    RESULTS.append((name, ok, detail))


def concept_files() -> list[Path]:
    out: list[Path] = []
    for d in CONCEPT_DIRS:
        out.extend(sorted(d.glob("*.md")))
    return out


def all_md_files() -> list[Path]:
    out = sorted(BUNDLE.glob("*.md"))
    for d in CONCEPT_DIRS:
        out.extend(sorted(d.glob("*.md")))
    return out


def strip_fences(text: str) -> str:
    return re.sub(r"```.*?```", "", text, flags=re.S)


FR_RE = re.compile(r"^\|\s*(FR-UI-[A-Z0-9]+[0-9]+)\s*\|", re.M)
NFR_RE = re.compile(r"^\|\s*(NFR-UI-[A-Z0-9]+[0-9]+)\s*\|", re.M)
GAP_DEF_RE = re.compile(r"^###\s+(G-[0-9]{2})\b", re.M)
GAP_REF_RE = re.compile(r"\bG-[0-9]{2}\b")
SCREEN_DEF_RE = re.compile(r"^###\s+(W-[0-9]{2})\b", re.M)
SCREEN_ROW_RE = re.compile(r"^\|\s*(W-[0-9]{2})\b", re.M)
ADR_DEF_RE = re.compile(r"^###\s+(ADR-UI-[0-9]{2})\b", re.M)
Q_ROW_RE = re.compile(r"^\|\s*(Q-UI-[0-9]{2})\s*\|", re.M)


def duplicates(items: list[str]) -> list[str]:
    seen: set[str] = set()
    dup: set[str] = set()
    for item in items:
        if item in seen:
            dup.add(item)
        seen.add(item)
    return sorted(dup)


def d1_frontmatter() -> None:
    bad: list[str] = []
    for p in concept_files():
        text = read(p)
        if not text.startswith("---\n"):
            bad.append(f"{p.relative_to(BUNDLE)}: missing frontmatter")
            continue
        end = text.find("\n---", 4)
        if end == -1:
            bad.append(f"{p.relative_to(BUNDLE)}: unterminated frontmatter")
            continue
        front = text[4:end]
        if not re.search(r"^type:\s*\S+", front, re.M):
            bad.append(f"{p.relative_to(BUNDLE)}: missing type")
    check("D1 frontmatter", not bad, "; ".join(bad))


def d2_links() -> None:
    broken: list[str] = []
    for p in all_md_files():
        text = strip_fences(read(p))
        for target in re.findall(r"\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)", text):
            if target.startswith(("http://", "https://", "mailto:", "#")):
                continue
            clean = target.split("#", 1)[0].split("?", 1)[0]
            if not clean:
                continue
            resolved = (p.parent / clean).resolve()
            if not resolved.exists():
                broken.append(f"{p.relative_to(BUNDLE)} -> {target}")
    check("D2 relative links", not broken, "; ".join(broken))


def d3_unique_ids() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    acc = read(BUNDLE / "docs" / "08-acceptance.md")
    ux = read(BUNDLE / "docs" / "06-ux-design.md")
    dec = read(BUNDLE / "docs" / "10-risks-decisions.md")
    gaps = read(BUNDLE / "contracts" / "capability-gaps.md")
    problems: list[str] = []

    for label, items in (
        ("FR", FR_RE.findall(req)),
        ("NFR", NFR_RE.findall(req)),
        ("G", GAP_DEF_RE.findall(gaps)),
        ("W", SCREEN_DEF_RE.findall(ux)),
        ("ADR", ADR_DEF_RE.findall(dec)),
        ("Q", Q_ROW_RE.findall(dec)),
    ):
        dup = duplicates(items)
        if dup:
            problems.append(f"{label} dup: {', '.join(dup)}")
        if not items:
            problems.append(f"{label} definitions missing")

    # Acceptance rows repeat FR/NFR by design; only definitions are checked above.
    check("D3 unique definitions", not problems, "; ".join(problems))


def d4_d5_requirements() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    acc = read(BUNDLE / "docs" / "08-acceptance.md")
    fr_def = set(FR_RE.findall(req))
    fr_acc = set(FR_RE.findall(acc))
    nfr_def = set(NFR_RE.findall(req))
    nfr_acc = set(NFR_RE.findall(acc))

    missing_fr = sorted(fr_def - fr_acc)
    extra_fr = sorted(fr_acc - fr_def)
    check("D4 FR acceptance coverage", not missing_fr and not extra_fr,
          f"missing={missing_fr} extra={extra_fr}")

    missing_nfr = sorted(nfr_def - nfr_acc)
    extra_nfr = sorted(nfr_acc - nfr_def)
    check("D5 NFR acceptance coverage", not missing_nfr and not extra_nfr,
          f"missing={missing_nfr} extra={extra_nfr}")


def d6_screens() -> None:
    ux = read(BUNDLE / "docs" / "06-ux-design.md")
    acc = read(BUNDLE / "docs" / "08-acceptance.md")
    api_map = read(BUNDLE / "contracts" / "ui-api-map.md")
    defined = set(SCREEN_DEF_RE.findall(ux))
    in_acc = set(SCREEN_ROW_RE.findall(acc))
    in_map = set(SCREEN_ROW_RE.findall(api_map))
    expected = {f"W-{i:02d}" for i in range(16)}
    ok = (
        defined == expected
        and in_acc == expected
        and in_map == expected
    )
    detail = ""
    if not ok:
        detail = (
            f"defined={sorted(defined)} acc={sorted(in_acc)} map={sorted(in_map)} "
            f"missing_acc={sorted(expected - in_acc)} missing_map={sorted(expected - in_map)}"
        )
    check("D6 screen coverage", ok, detail)


def norm_path(path: str) -> str:
    path = re.sub(r"\{[^}]+\}", "{}", path)
    return path.rstrip(".,;:)]")


def d7_endpoints() -> None:
    sources = [
        ROOT / "contracts" / "openapi.yaml",
        ROOT / "docs" / "04-api-contract.md",
        ROOT / "docs" / "09-config-and-mcp.md",
        ROOT / "docs" / "12-access-plane.md",
    ]
    known: set[str] = set()
    for p in sources:
        if not p.exists():
            continue
        for match in re.findall(r"(/(?:v1|hooks)/[A-Za-z0-9_{}/.-]+)", read(p)):
            known.add(norm_path(match))

    ui_map = read(BUNDLE / "contracts" / "ui-api-map.md")
    used = {norm_path(m) for m in re.findall(r"(/(?:v1|hooks)/[A-Za-z0-9_{}/.-]+)", ui_map)}
    missing = sorted(used - known)
    check("D7 endpoint closure", not missing and bool(used),
          f"missing={missing} used={len(used)}")


def d8_events() -> None:
    catalog = read(ROOT / "contracts" / "event-catalog.md")
    catalog_events = set(
        re.findall(r"`([a-z][a-z0-9]*(?:\.[a-z0-9_]+)+)`", catalog)
    )
    actions = read(BUNDLE / "contracts" / "event-actions.md")
    used = set(re.findall(r"^\|\s*`([a-z][a-z0-9]*(?:\.[a-z0-9_]+)+)`\s*\|", actions, re.M))
    missing = sorted(used - catalog_events)
    check("D8 event closure", not missing and bool(used), f"missing={missing} used={len(used)}")


def d9_gaps() -> None:
    gaps_text = read(BUNDLE / "contracts" / "capability-gaps.md")
    defined = set(GAP_DEF_RE.findall(gaps_text))
    referenced: set[str] = set()
    for p in all_md_files():
        referenced.update(GAP_REF_RE.findall(read(p)))
    missing = sorted(referenced - defined)

    decisions = len(re.findall(r"^-\s+\*\*决策\*\*：", gaps_text, re.M))
    owners = len(re.findall(r"^-\s+\*\*责任\*\*：", gaps_text, re.M))
    gates = len(re.findall(r"^-\s+\*\*关闭门\*\*：", gaps_text, re.M))
    complete = decisions == owners == gates == len(defined) and bool(defined)

    detail = ""
    if missing or not complete:
        detail = (
            f"missing_defs={missing} gaps={len(defined)} "
            f"decision={decisions} owner={owners} gate={gates}"
        )
    check("D9 gap closure", not missing and complete, detail)


def d10_fr_meta() -> None:
    req = read(BUNDLE / "docs" / "02-requirements.md")
    roadmap = read(BUNDLE / "docs" / "09-roadmap.md")
    milestones = set(re.findall(r"^###\s+(W[0-7])\b", roadmap, re.M))
    bad: list[str] = []
    seen: set[str] = set()

    for line in req.splitlines():
        if not line.startswith("| FR-UI-"):
            continue
        cols = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cols) < 5:
            bad.append(f"{cols[0] if cols else '?'}: columns={len(cols)}")
            continue
        fr, _text, priority, milestone, _acceptance = cols[:5]
        seen.add(fr)
        if priority not in {"P0", "P1", "P2"}:
            bad.append(f"{fr}: priority={priority}")
        if not re.fullmatch(r"W[1-7]", milestone) or milestone not in milestones:
            bad.append(f"{fr}: milestone={milestone}")

    if not seen:
        bad.append("no FR rows parsed")
    check("D10 FR priority/milestone", not bad, "; ".join(bad))


def d11_placeholders() -> None:
    hits: list[str] = []
    for p in all_md_files():
        for i, line in enumerate(read(p).splitlines(), 1):
            if re.search(r"\b(TODO|TBD|FIXME)\b", line):
                hits.append(f"{p.relative_to(BUNDLE)}:{i}")
    check("D11 no placeholders", not hits, "; ".join(hits))


def d12_navigation() -> None:
    nav = read(BUNDLE / "README.md") + "\n" + read(BUNDLE / "index.md")
    missing: list[str] = []
    for p in concept_files():
        rel = p.relative_to(BUNDLE).as_posix()
        if rel not in nav and p.name not in nav:
            missing.append(rel)
    check("D12 README/index navigation", not missing, "; ".join(missing))


def main() -> int:
    checks = (
        d1_frontmatter,
        d2_links,
        d3_unique_ids,
        d4_d5_requirements,
        d6_screens,
        d7_endpoints,
        d8_events,
        d9_gaps,
        d10_fr_meta,
        d11_placeholders,
        d12_navigation,
    )
    for fn in checks:
        try:
            fn()
        except Exception as exc:  # fail closed, never crash the gate silently
            check(fn.__name__, False, f"exception: {exc}")

    width = max(len(name) for name, _, _ in RESULTS)
    failed = 0
    for name, ok, detail in RESULTS:
        status = "PASS" if ok else "FAIL"
        if not ok:
            failed += 1
        line = f"{status}  {name.ljust(width)}"
        if detail:
            line += f"  {detail}"
        print(line)

    print(f"\n{len(RESULTS) - failed}/{len(RESULTS)} checks passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
