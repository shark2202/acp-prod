"""Requirement registry for the independent acceptance project.

The registry is intentionally derived from the repository's requirement and
acceptance sources rather than hand-copied:

* ``docs/11-prd.md``                  -> statement, priority, milestone, acceptance
* ``architecture/traceability.md``    -> module, port, table/contract

The parser fails closed if the source no longer yields the expected 116 unique
FR ids, so a documentation drift cannot silently shrink the acceptance scope.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, asdict
from pathlib import Path
from typing import Iterable

FR_ID = re.compile(r"^FR-([A-Z]+)(\d+)$")
EXPECTED_FR_COUNT = 116


@dataclass(frozen=True)
class Requirement:
    id: str
    group: str
    number: int
    statement: str
    priority: str
    milestone: str
    acceptance: str
    module: str
    port: str
    contract: str

    def to_dict(self) -> dict:
        return asdict(self)


def _cells(line: str) -> list[str]:
    """Split one markdown table row, honouring escaped pipes.

    Requirement statements legitimately contain ``\\|`` (for example
    ``json\\|table\\|yaml``). A bare ``split("|")`` shifts every later column,
    which once turned ``priority`` into ``table\\`` and silently hid P0 gaps
    from the release gate. Split only on unescaped pipes, then unescape the
    cell text.
    """
    s = line.strip()
    if s.startswith("|"):
        s = s[1:]
    if s.endswith("|") and not s.endswith("\\|"):
        s = s[:-1]
    parts = re.split(r"(?<!\\)\|", s)
    return [c.replace("\\|", "|").strip() for c in parts]


def _id_sort_key(fr_id: str) -> tuple:
    m = FR_ID.match(fr_id)
    if not m:
        return (fr_id, 0)
    return (m.group(1), int(m.group(2)))


def _read_prd(root: Path) -> dict[str, dict[str, str]]:
    path = root / "docs" / "11-prd.md"
    if not path.exists():
        raise FileNotFoundError(path)
    out: dict[str, dict[str, str]] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        if not line.startswith("| FR-"):
            continue
        cells = _cells(line)
        if len(cells) < 5 or not FR_ID.match(cells[0]):
            continue
        fr = cells[0]
        out[fr] = {
            "statement": cells[1],
            "priority": cells[2],
            "milestone": cells[3],
            "acceptance": "|".join(cells[4:]).strip(),
        }
    return out


def _read_traceability(root: Path) -> dict[str, dict[str, str]]:
    path = root / "architecture" / "traceability.md"
    if not path.exists():
        raise FileNotFoundError(path)
    out: dict[str, dict[str, str]] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        if not line.startswith("| FR-"):
            continue
        cells = _cells(line)
        if len(cells) < 4 or not FR_ID.match(cells[0]):
            continue
        out[cells[0]] = {
            "module": cells[1].strip("`"),
            "port": cells[2].strip("`"),
            "contract": cells[3].strip("`"),
        }
    return out


def load_requirements(root: Path) -> list[Requirement]:
    prd = _read_prd(root)
    trace = _read_traceability(root)
    ids = sorted(set(prd) | set(trace), key=_id_sort_key)
    if len(ids) != EXPECTED_FR_COUNT:
        raise ValueError(
            f"requirement drift: parsed {len(ids)} FR ids, expected {EXPECTED_FR_COUNT}; "
            "update docs/11-prd.md and architecture/traceability.md together"
        )
    missing_prd = sorted(set(ids) - set(prd))
    missing_trace = sorted(set(ids) - set(trace))
    if missing_prd or missing_trace:
        raise ValueError(
            "requirement sources disagree: "
            f"missing from PRD={missing_prd[:8]} missing from traceability={missing_trace[:8]}"
        )
    out: list[Requirement] = []
    bad_priority: dict[str, str] = {}
    for fr in ids:
        m = FR_ID.match(fr)
        assert m is not None
        p, t = prd[fr], trace[fr]
        if p["priority"] not in ("P0", "P1", "P2", "P3"):
            bad_priority[fr] = p["priority"]
        out.append(
            Requirement(
                id=fr,
                group=m.group(1),
                number=int(m.group(2)),
                statement=p["statement"],
                priority=p["priority"],
                milestone=p["milestone"],
                acceptance=p["acceptance"],
                module=t["module"],
                port=t["port"],
                contract=t["contract"],
            )
        )
    if bad_priority:
        # Unknown is not a pass: a malformed priority column previously let a
        # P0 requirement escape the release gate silently.
        raise ValueError(f"unparseable priority column(s): {bad_priority}")
    return out


def groups(requirements: Iterable[Requirement]) -> dict[str, list[Requirement]]:
    out: dict[str, list[Requirement]] = {}
    for r in requirements:
        out.setdefault(r.group, []).append(r)
    return dict(sorted(out.items()))


def validate_case_requirements(cases: Iterable[object], requirements: Iterable[Requirement]) -> None:
    known = {r.id for r in requirements}
    unknown: list[str] = []
    for case in cases:
        for fr in getattr(case, "requirements", ()):
            if fr not in known:
                unknown.append(f"{getattr(case, 'id', '?')}:{fr}")
    if unknown:
        raise ValueError(f"test cases reference unknown FR ids: {sorted(set(unknown))}")
