"""Run the independent ACP Prod acceptance suite and persist an HTML report.

Usage:
    python3 acceptance/run.py                 # build + start a local server
    python3 acceptance/run.py --list          # list cases and FR mappings
    python3 acceptance/run.py --case ACC-02   # one case (repeatable)
    python3 acceptance/run.py --base-url URL  # black-box against an existing server
    python3 acceptance/run.py --strict-coverage

Every invocation writes:
    acceptance/reports/acceptance-<UTC>.html
    acceptance/reports/acceptance-<UTC>.json
    acceptance/reports/latest.html
    acceptance/reports/latest.json
"""

from __future__ import annotations

import argparse
import sys
import time
import traceback
from datetime import datetime, timezone
from pathlib import Path

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from acceptance.cases import CASES  # noqa: E402
from acceptance.harness import (  # noqa: E402
    HTTP,
    CaseContext,
    CaseResult,
    ServerFixture,
    TOKEN,
    run_case,
)
from acceptance.report import write_report  # noqa: E402
from acceptance.requirements import load_requirements, validate_case_requirements  # noqa: E402


def _utc() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _blocked(results: list[CaseResult], reason: str) -> None:
    for case in CASES:
        results.append(
            CaseResult(
                id=case.id,
                title=case.title,
                requirements=list(case.requirements),
                description=case.description,
                status="BLOCKED",
                duration_ms=0,
                evidence=[],
                error=reason,
            )
        )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="ACP Prod independent acceptance runner")
    parser.add_argument("--repo", default=str(Path(__file__).resolve().parent.parent), help="repository root")
    parser.add_argument("--base-url", default="", help="existing control-plane URL; omit to build/start a local one")
    parser.add_argument("--token", default=TOKEN, help="bearer token for an external target")
    parser.add_argument("--report-dir", default="", help="report directory (default: acceptance/reports)")
    parser.add_argument("--case", action="append", default=[], help="run only this case id (repeatable)")
    parser.add_argument("--list", action="store_true", help="list cases and exit")
    parser.add_argument("--strict-coverage", action="store_true", help="fail if any FR has no passing mapped case")
    parser.add_argument("--keep-work", action="store_true", help="keep the temporary server/data directory")
    args = parser.parse_args(argv)

    repo_root = Path(args.repo).resolve()
    report_dir = Path(args.report_dir).resolve() if args.report_dir else repo_root / "acceptance" / "reports"
    requirements_error = ""
    try:
        requirements = load_requirements(repo_root)
        validate_case_requirements(CASES, requirements)
    except Exception as exc:  # noqa: BLE001 - still write a report
        requirements = []
        requirements_error = f"requirements/registry error: {type(exc).__name__}: {exc}"
        print(requirements_error, file=sys.stderr)

    if args.list:
        for case in CASES:
            print(f"{case.id}\t{case.title}\t{','.join(case.requirements)}")
        return 2 if requirements_error else 0

    selected_ids = set(args.case)
    selected = [c for c in CASES if not selected_ids or c.id in selected_ids]
    if selected_ids:
        unknown = selected_ids - {c.id for c in CASES}
        if unknown:
            print(f"unknown case(s): {', '.join(sorted(unknown))}", file=sys.stderr)
            return 2

    started_at = _utc()
    started = time.monotonic()
    results: list[CaseResult] = []
    notes = [
        f"独立黑盒工程：不导入 internal/ 包；用例通过 HTTP/stdio/CLI 与真实二进制交互。",
        f"需求来源 docs/11-prd.md §5（{len(requirements)} 条 FR）；模块来源 architecture/traceability.md。",
        "GAP 表示本轮没有映射用例，不是通过；未覆盖项即验收缺口。",
    ]
    if requirements_error:
        notes.append(requirements_error)
    fixture: ServerFixture | None = None
    target = args.base_url or ""
    fixture_log = ""
    exit_code = 0
    ctx: CaseContext | None = None
    report_error = False
    if requirements_error:
        _blocked(results, requirements_error)
        exit_code = 2
    try:
        if args.base_url:
            http = HTTP(args.base_url, token=args.token)
            fixture = ServerFixture(repo_root)
            fixture.build()  # local MCP/CLI/fake-agent binaries are still needed
            fixture.base_url = args.base_url
            target = args.base_url
            ctx = CaseContext(repo_root, fixture, http)
            notes.append("目标为外部 --base-url；本夹具只构建本地客户端二进制，不启动服务端。")
        else:
            fixture = ServerFixture(repo_root)
            target = "local-binary"
            try:
                fixture.start()
            except Exception as exc:  # noqa: BLE001
                _blocked(results, f"server fixture failed: {type(exc).__name__}: {exc}")
                fixture_log = fixture.log_tail(120)
                notes.append("服务端未启动：全部用例标记 BLOCKED；不会伪造通过。")
                exit_code = 2
            else:
                ctx = CaseContext(repo_root, fixture, HTTP(fixture.base_url, token=TOKEN))
                target = fixture.base_url
                notes.append(f"本地真实服务端：{fixture.base_url}（临时 DB，fake-agent）")

        if not results and ctx is not None:
            for case in selected:
                result = run_case(case, ctx)
                results.append(result)
                print(f"{result.status:7} {result.id} {result.title} ({result.duration_ms} ms)")
                if result.status != "PASS":
                    exit_code = 1

        fixture_log = fixture.log_tail(120) if fixture else ""
    except KeyboardInterrupt:
        _blocked(results, "interrupted by user")
        exit_code = 130
    except Exception as exc:  # noqa: BLE001
        _blocked(results, f"runner error: {type(exc).__name__}: {exc}")
        exit_code = 2
        notes.append("runner 异常；报告仍会落盘。")
    finally:
        ended_at = _utc()
        elapsed = int((time.monotonic() - started) * 1000)
        try:
            paths = write_report(
                repo_root=repo_root,
                out_dir=report_dir,
                started_at=started_at,
                ended_at=ended_at,
                duration_ms=elapsed,
                target=target or "(unknown)",
                results=results,
                requirements=requirements,
                fixture_log=fixture_log,
                notes=notes,
                update_latest=not bool(args.case),
            )
        except Exception as exc:  # noqa: BLE001
            print(f"report generation failed: {type(exc).__name__}: {exc}", file=sys.stderr)
            traceback.print_exc()
            report_error = True
            if fixture and not args.keep_work:
                fixture.cleanup()
        print(f"REPORT {paths['html']}")
        if paths.get("latest"):
            print(f"LATEST {paths['latest']}")
        print(f"JSON   {paths['json']}")
        if fixture and not args.keep_work:
            fixture.cleanup()
        elif fixture:
            print(f"WORK   {fixture.work_root}")

    if report_error:
        return 3
    if args.strict_coverage:
        covered = {fr for r in results if r.status == "PASS" for fr in r.requirements}
        gaps = [r.id for r in requirements if r.id not in covered]
        if gaps:
            print(f"STRICT COVERAGE: {len(gaps)} uncovered FR(s): {', '.join(gaps[:20])}", file=sys.stderr)
            return 1
    return exit_code


if __name__ == "__main__":
    raise SystemExit(main())
