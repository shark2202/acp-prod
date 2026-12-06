"""Self-contained HTML/JSON report writer for acceptance runs."""

from __future__ import annotations

import hashlib
import html
import json
import platform
import shutil
import socket
import subprocess
from dataclasses import asdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterable

from .harness import CaseResult
from .requirements import Requirement, groups

STATUS_LABEL = {"PASS": "通过", "FAIL": "失败", "BLOCKED": "阻塞", "GAP": "未覆盖"}


def _esc(value: Any) -> str:
    return html.escape(str(value), quote=True)


def _now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _git_head(repo_root: Path) -> str:
    try:
        p = subprocess.run(
            ["git", "rev-parse", "--short", "HEAD"],
            cwd=repo_root,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=5,
        )
        return p.stdout.strip() or "unknown"
    except Exception:  # noqa: BLE001
        return "unknown"


def prod_tree_hash(repo_root: Path) -> str:
    """Hash the tracked production Go tree at HEAD.

    A commit hash changes for docs-only edits, which wrongly invalidates an
    otherwise current acceptance report. The production tree hash changes only
    when code changes, which is the actual question the release gate asks.
    """
    try:
        # git ls-tree does not expand a bare '*.go' pathspec; list the tree and
        # filter in Python. An empty file list would hash to the SHA-256 of ""
        # and silently make every report look current, so require non-empty.
        tree = subprocess.check_output(
            ["git", "ls-tree", "-r", "--name-only", "HEAD"],
            cwd=repo_root,
            text=True,
            timeout=10,
        ).splitlines()
        files = [name for name in tree if name.endswith(".go")]
        if not files:
            return "unknown"
        h = hashlib.sha256()
        for name in sorted(files):
            blob = subprocess.check_output(
                ["git", "rev-parse", f"HEAD:{name}"],
                cwd=repo_root,
                text=True,
                timeout=10,
            ).strip()
            h.update(blob.encode("ascii"))
        return h.hexdigest()[:16]
    except Exception:  # noqa: BLE001
        return "unknown"


def _coverage(
    requirements: Iterable[Requirement], results: Iterable[CaseResult]
) -> tuple[dict[str, dict[str, Any]], dict[str, int]]:
    results_by_req: dict[str, list[CaseResult]] = {}
    for result in results:
        for fr in result.requirements:
            results_by_req.setdefault(fr, []).append(result)
    matrix: dict[str, dict[str, Any]] = {}
    counts = {"pass": 0, "fail": 0, "gap": 0}
    for req in requirements:
        cases = results_by_req.get(req.id, [])
        if not cases:
            status = "GAP"
            counts["gap"] += 1
        elif any(c.status != "PASS" for c in cases):
            status = "FAIL"
            counts["fail"] += 1
        else:
            status = "PASS"
            counts["pass"] += 1
        matrix[req.id] = {"requirement": req, "cases": cases, "status": status}
    return matrix, counts


def _badge(status: str) -> str:
    return f'<span class="badge {status.lower()}">{_esc(STATUS_LABEL.get(status, status))}</span>'


def _case_rows(results: Iterable[CaseResult]) -> str:
    rows = []
    for r in results:
        evidence = "<br>".join(f"<code>{_esc(x)}</code>" for x in r.evidence) or "—"
        error = f'<div class="error">{_esc(r.error)}</div>' if r.error else ""
        rows.append(
            "<tr>"
            f"<td>{_esc(r.id)}</td><td>{_esc(r.title)}</td>"
            f"<td>{_badge(r.status)}</td><td>{r.duration_ms} ms</td>"
            f"<td>{_esc(', '.join(r.requirements))}</td>"
            f"<td>{evidence}{error}</td>"
            "</tr>"
        )
    return "\n".join(rows)


def _requirement_rows(requirements: Iterable[Requirement], matrix: dict[str, dict[str, Any]]) -> str:
    rows = []
    for req in requirements:
        item = matrix[req.id]
        case_ids = ", ".join(c.id for c in item["cases"]) or "—"
        rows.append(
            "<tr>"
            f"<td><code>{_esc(req.id)}</code></td>"
            f"<td>{_esc(req.statement)}</td>"
            f"<td>{_esc(req.priority)}</td>"
            f"<td><code>{_esc(req.module)}</code></td>"
            f"<td>{_badge(item['status'])}</td>"
            f"<td>{_esc(case_ids)}</td>"
            "</tr>"
        )
    return "\n".join(rows)


def _group_sections(requirements: list[Requirement], matrix: dict[str, dict[str, Any]]) -> str:
    sections = []
    for name, reqs in groups(requirements).items():
        rows = []
        for req in reqs:
            item = matrix[req.id]
            case_ids = ", ".join(c.id for c in item["cases"]) or "—"
            rows.append(
                "<tr>"
                f"<td><code>{_esc(req.id)}</code></td>"
                f"<td>{_esc(req.statement)}</td>"
                f"<td>{_esc(req.module)}</td>"
                f"<td>{_badge(item['status'])}</td>"
                f"<td>{_esc(case_ids)}</td>"
                "</tr>"
            )
        sections.append(
            f"<h3>FR-{_esc(name)}</h3>"
            "<table><thead><tr><th>FR</th><th>需求</th><th>模块</th><th>覆盖</th><th>用例</th></tr></thead>"
            f"<tbody>{''.join(rows)}</tbody></table>"
        )
    return "\n".join(sections)


def _failure_details(results: Iterable[CaseResult]) -> str:
    blocks = []
    for r in results:
        if r.status == "PASS":
            continue
        eb = "\n".join(r.evidence)
        tb = r.traceback.strip()
        blocks.append(
            f"<details open><summary>{_esc(r.id)} {_esc(r.title)} — {_esc(r.error or r.status)}</summary>"
            f"<pre>{_esc(eb or '(no evidence)')}\n\n{_esc(tb)}</pre></details>"
        )
    return "\n".join(blocks) or "<p class=\"muted\">本轮无失败用例。</p>"


def write_report(
    repo_root: Path,
    out_dir: Path,
    started_at: str,
    ended_at: str,
    duration_ms: int,
    target: str,
    results: list[CaseResult],
    requirements: list[Requirement],
    fixture_log: str = "",
    notes: list[str] | None = None,
    update_latest: bool = True,
) -> dict[str, str]:
    out_dir.mkdir(parents=True, exist_ok=True)
    matrix, counts = _coverage(requirements, results)
    total = len(results)
    passed = sum(1 for r in results if r.status == "PASS")
    failed = sum(1 for r in results if r.status == "FAIL")
    blocked = sum(1 for r in results if r.status == "BLOCKED")
    covered = counts["pass"] + counts["fail"]
    coverage_pct = (100.0 * covered / len(requirements)) if requirements else 0.0
    run_id = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    case_rows = _case_rows(results)
    failures = _failure_details(results)
    req_rows = _requirement_rows(requirements, matrix)
    sections = _group_sections(requirements, matrix)
    notes_html = "".join(f"<li>{_esc(n)}</li>" for n in (notes or []))
    latest_note = "（本次全量已更新）" if update_latest else "（本次 --case 未更新）"
    fixture_html = f"<details><summary>服务端日志尾部</summary><pre>{_esc(fixture_log[-12000:])}</pre></details>" if fixture_log else ""

    doc = f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ACP Prod 独立验收报告 · {_esc(run_id)}</title>
<style>
:root{{--bg:#0f172a;--panel:#172033;--line:#2b3a55;--text:#e6edf7;--muted:#93a4bd;--ok:#2ea043;--bad:#da3633;--warn:#d29922;--accent:#58a6ff}}
*{{box-sizing:border-box}}body{{margin:0;background:var(--bg);color:var(--text);font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}}
main{{max-width:1380px;margin:0 auto;padding:32px 24px 64px}}h1{{font-size:26px;margin:0 0 6px}}h2{{font-size:18px;margin:32px 0 10px;border-bottom:1px solid var(--line);padding-bottom:8px}}h3{{font-size:14px;margin:22px 0 8px;color:var(--accent)}}
.sub{{color:var(--muted);margin:0 0 20px}}code{{background:#0b1220;border:1px solid var(--line);border-radius:4px;padding:1px 5px;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;word-break:break-all}}
.cards{{display:grid;grid-template-columns:repeat(auto-fit,minmax(155px,1fr));gap:12px;margin:18px 0}}.card{{background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:14px}}.num{{font-size:26px;font-weight:700}}.label{{color:var(--muted);font-size:12px}}
table{{width:100%;border-collapse:collapse;background:var(--panel);border:1px solid var(--line);margin:8px 0 18px}}th,td{{text-align:left;vertical-align:top;padding:8px 9px;border-bottom:1px solid var(--line)}}th{{background:#111a2b;color:var(--muted);font-weight:600;font-size:12px;position:sticky;top:0}}tr:hover td{{background:#1a2740}}
.badge{{display:inline-block;border-radius:999px;padding:2px 9px;font-size:12px;font-weight:600;white-space:nowrap}}.badge.pass{{background:#12351d;color:#7ee787;border:1px solid #2ea043}}.badge.fail{{background:#3d1417;color:#ffb3ae;border:1px solid #da3633}}.badge.gap{{background:#3a2a0e;color:#e3b341;border:1px solid #9e6a03}}.badge.blocked{{background:#2a2338;color:#d2a8ff;border:1px solid #8957e5}}
.error{{color:#ffb3ae;margin-top:5px}}.muted{{color:var(--muted)}}pre{{white-space:pre-wrap;word-break:break-word;background:#0b1220;border:1px solid var(--line);border-radius:6px;padding:12px;overflow:auto;color:#c9d1d9;font-size:12px}}
details{{margin:10px 0}}summary{{cursor:pointer;color:var(--accent)}}.note{{background:#1b2335;border-left:3px solid var(--accent);padding:10px 12px;margin:12px 0;color:#c9d1d9}}
.grid{{display:grid;grid-template-columns:1fr 1fr;gap:16px}}@media(max-width:900px){{.grid{{grid-template-columns:1fr}}}}
footer{{color:var(--muted);font-size:12px;margin-top:40px;border-top:1px solid var(--line);padding-top:12px}}
</style></head><body><main>
<h1>ACP Prod 独立验收报告</h1>
<p class="sub">需求 → 测试用例 → 实测报告 · run <code>{_esc(run_id)}</code> · HEAD <code>{_esc(_git_head(repo_root))}</code></p>
<div class="note">判定口径：只有在本轮真实目标上<strong>执行并通过</strong>的用例才计为「通过」。未映射用例的 FR 计为「未覆盖」，不会因为仓库内其他单测存在而算通过。D 的正式关闭仍需实现方之外的外部 VERDICT；本报告是工程证据，不替代该签名。</div>
<div class="cards">
<div class="card"><div class="num">{passed}/{total}</div><div class="label">用例通过</div></div>
<div class="card"><div class="num">{failed}</div><div class="label">失败</div></div>
<div class="card"><div class="num">{blocked}</div><div class="label">阻塞</div></div>
<div class="card"><div class="num">{covered}/{len(requirements)}</div><div class="label">FR 覆盖（含失败，{coverage_pct:.1f}%）</div></div>
<div class="card"><div class="num">{counts['gap']}</div><div class="label">未覆盖 FR</div></div>
<div class="card"><div class="num">{duration_ms/1000:.1f}s</div><div class="label">本轮耗时</div></div>
</div>
<div class="grid">
<div><h2>运行信息</h2><table><tbody>
<tr><th>开始</th><td>{_esc(started_at)}</td></tr>
<tr><th>结束</th><td>{_esc(ended_at)}</td></tr>
<tr><th>目标</th><td><code>{_esc(target)}</code></td></tr>
<tr><th>主机</th><td>{_esc(platform.platform())} · {_esc(socket.gethostname())}</td></tr>
<tr><th>Python</th><td>{_esc(platform.python_version())}</td></tr>
<tr><th>用例数</th><td>{total}（PASS {passed} / FAIL {failed} / BLOCKED {blocked}）</td></tr>
</tbody></table></div>
<div><h2>报告文件</h2><table><tbody>
<tr><th>HTML（本文件）</th><td><code>acceptance/reports/acceptance-{_esc(run_id)}.html</code></td></tr>
<tr><th>最新 HTML {_esc(latest_note)}</th><td><code>acceptance/reports/latest.html</code></td></tr>
<tr><th>机器可读 JSON</th><td><code>acceptance/reports/acceptance-{_esc(run_id)}.json</code></td></tr>
<tr><th>最新 JSON {_esc(latest_note)}</th><td><code>acceptance/reports/latest.json</code></td></tr>
</tbody></table></div>
</div>
{f'<h2>运行说明</h2><ul>{notes_html}</ul>' if notes_html else ''}
<h2>用例结果</h2>
<table><thead><tr><th>ID</th><th>用例</th><th>结果</th><th>耗时</th><th>FR</th><th>证据</th></tr></thead><tbody>{case_rows}</tbody></table>
<h2>失败详情</h2>{failures}
<h2>需求覆盖矩阵</h2>
<p class="muted">覆盖状态：PASS=映射用例全部通过；FAIL=至少一个失败；GAP=尚无本轮用例。需求来源：docs/11-prd.md §5；模块来源：architecture/traceability.md。</p>
<table><thead><tr><th>FR</th><th>需求</th><th>优先级</th><th>模块</th><th>覆盖</th><th>用例</th></tr></thead><tbody>{req_rows}</tbody></table>
<h2>按功能域</h2>{sections}
{fixture_html}
<h2>复跑</h2><pre>python3 acceptance/run.py --repo .</pre>
<footer>ACP Prod 独立验收工程 · 每次运行写入时间戳 HTML + JSON；全量运行更新 latest。报告不包含 token/secret。D 正式关闭仍需外部独立 VERDICT。</footer>
</main></body></html>
"""
    timestamped = out_dir / f"acceptance-{run_id}.html"
    latest = out_dir / "latest.html"
    timestamped.write_text(doc, encoding="utf-8")
    if update_latest:
        shutil.copyfile(timestamped, latest)
    payload = {
        "run_id": run_id,
        "started_at": started_at,
        "ended_at": ended_at,
        "duration_ms": duration_ms,
        "target": target,
        "git_head": _git_head(repo_root),
        "prod_tree_hash": prod_tree_hash(repo_root),
        "total": total,
        "passed": passed,
        "failed": failed,
        "blocked": blocked,
        "coverage": {"requirements": len(requirements), "covered": covered, **counts},
        "notes": notes or [],
        "cases": [asdict(r) for r in results],
        "requirements": [
            {
                **asdict(req),
                "coverage": matrix[req.id]["status"],
                "cases": [c.id for c in matrix[req.id]["cases"]],
            }
            for req in requirements
        ],
    }
    json_path = out_dir / f"acceptance-{run_id}.json"
    json_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    if update_latest:
        shutil.copyfile(json_path, out_dir / "latest.json")
    return {
        "html": str(timestamped),
        "latest": str(latest) if update_latest else "",
        "json": str(json_path),
        "run_id": run_id,
    }
