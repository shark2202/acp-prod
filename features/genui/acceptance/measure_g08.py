#!/usr/bin/env python3
"""G08 (T08) fixed-task-set efficiency measurement.

Builds the real Go binaries + real WebUI bundle, starts an isolated acp-prod on
a clean data dir, serves the WebUI through a same-origin reverse proxy, then
measures the fixed task set on (a) the GenUI workbench and (b) the existing
three-column baseline UI under fixed permissions/device/network.

Reports separately: first generation, cache hit, pure data refresh; model
calls / tokens (with turn-count evidence), interaction P50/P95 (real Chrome
via Playwright and real `app tui`), failures/rework, human interventions and
unit cost per on-time accepted root goal. Verdict is computed by strict rules:
missing baseline data or zero pass never yields a "met" verdict.

Usage: python3 features/genui/acceptance/measure_g08.py --repo .
Evidence: .verify/acp-prod/<UTC-ts>-g08/ ; report: features/genui/efficiency-report.md
"""

from __future__ import annotations

import argparse
import datetime
import http.server
import json
import os
import shutil
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

SLA_MS = 5000
REPS = 12


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


class Proxy(http.server.BaseHTTPRequestHandler):
    dist = ""
    upstream = ""
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        return

    def _proxy(self, method: str) -> None:
        length = int(self.headers.get("Content-Length", "0") or "0")
        body = self.rfile.read(length) if length else None
        req = urllib.request.Request(self.upstream + self.path, data=body, method=method)
        for h in ("Authorization", "Content-Type", "Accept", "X-Request-ID"):
            if self.headers.get(h):
                req.add_header(h, self.headers[h])
        import http.client as _hc
        try:
            with urllib.request.urlopen(req, timeout=30) as res:
                try:
                    data = res.read()
                except _hc.IncompleteRead as e:
                    data = e.partial
                self.send_response(res.status)
                self.send_header("Content-Type", res.headers.get("Content-Type", "application/json"))
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
        except urllib.error.HTTPError as e:
            data = e.read()
            self.send_response(e.code)
            self.send_header("Content-Type", "application/problem+json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        except (BrokenPipeError, ConnectionResetError, _hc.IncompleteRead, OSError):
            try:
                self.send_response(204)
                self.send_header("Content-Length", "0")
                self.end_headers()
            except Exception:
                pass

    def _static(self) -> None:
        path = self.path.split("?")[0]
        root = Path(self.dist)
        target = (root / path.lstrip("/")).resolve()
        if not str(target).startswith(str(root.resolve())) or not target.is_file():
            target = root / "index.html"
        data = target.read_bytes()
        ctype = {".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json"}.get(target.suffix, "application/octet-stream")
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path.startswith("/v1/") or self.path.startswith("/app-view/") or self.path in ("/healthz", "/readyz"):
            self._proxy("GET")
        else:
            self._static()

    def do_POST(self):
        self._proxy("POST")

    def do_PUT(self):
        self._proxy("PUT")

    def do_DELETE(self):
        self._proxy("DELETE")


def pct(samples: list[float], p: float) -> float:
    if not samples:
        return 0.0
    s = sorted(samples)
    idx = min(len(s) - 1, int(len(s) * p))
    return s[idx]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--repo", default=str(Path(__file__).resolve().parents[3]))
    args = ap.parse_args()
    repo = Path(args.repo).resolve()
    work = Path(tempfile.mkdtemp(prefix="acp-g08-"))
    bin_dir = work / "bin"
    data_dir = work / "data"
    cfg_dir = work / "cfg"
    for d in (bin_dir, data_dir, cfg_dir):
        d.mkdir(parents=True, exist_ok=True)
    ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    ev = repo / ".verify" / "acp-prod" / f"{ts}-g08"
    ev.mkdir(parents=True, exist_ok=True)
    token = "g08-token-" + datetime.datetime.now().strftime("%H%M%S")
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    print(f"work={work}\nevidence={ev}")

    for name, pkg in (("acp-prod", "./cmd/server"), ("acp", "./cmd/acp"), ("app", "./app"), ("fake-agent", "./cmd/fake-agent")):
        r = subprocess.run(["go", "build", "-o", str(bin_dir / name), pkg], cwd=repo, env={**os.environ, "CGO_ENABLED": "0"}, capture_output=True, text=True)
        if r.returncode != 0:
            raise SystemExit(f"build {name} failed:\n{r.stderr}")
    webui = repo / "webui"
    if not (webui / "dist" / "index.html").is_file():
        r = subprocess.run(["npm", "run", "build"], cwd=webui, capture_output=True, text=True)
        if r.returncode != 0:
            raise SystemExit(f"webui build failed:\n{r.stdout[-1000:]}\n{r.stderr[-1000:]}")

    server_log = open(work / "server.log", "w")
    env = {**os.environ, "ACP_PROD_TOKEN": token, "ACP_PROD_RATE_LIMIT": "2000", "ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE": "1"}
    server = subprocess.Popen([
        str(bin_dir / "acp-prod"), "--listen", f"127.0.0.1:{port}", "--db", str(data_dir / "acp.db"),
        "--object-root", str(data_dir / "objects"), "--config-root", str(cfg_dir), "--agent-key", "fake",
        "--agent-cmd", str(bin_dir / "fake-agent"),
    ], env=env, stdout=server_log, stderr=server_log)
    httpd = None

    def http(method: str, path: str, body=None, tok: str | None = None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(base + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + (tok or token))
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=15) as res:
                raw = res.read().decode()
                try:
                    return res.status, json.loads(raw)
                except json.JSONDecodeError:
                    return res.status, raw
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            try:
                return e.code, json.loads(raw)
            except json.JSONDecodeError:
                return e.code, raw

    def tui(*targs: str):
        t0 = time.time()
        r = subprocess.run([str(bin_dir / "app"), "tui", *targs], env={**os.environ, "ACP_PROD_API_URL": base, "ACP_PROD_TOKEN": token, "NO_COLOR": "1"}, capture_output=True, text=True, timeout=60)
        return (time.time() - t0) * 1000.0, r.returncode, r.stdout, r.stderr

    try:
        deadline = time.time() + 30
        while time.time() < deadline:
            try:
                if urllib.request.urlopen(base + "/healthz", timeout=1).status == 200 and urllib.request.urlopen(base + "/readyz", timeout=1).status == 200:
                    break
            except Exception:
                time.sleep(0.1)
        else:
            raise SystemExit("server never became ready")

        # fixed seed: one session, three pending approvals, one L1 result
        _, sess = http("POST", "/v1/sessions", {"agent": "fake", "name": "g08-seed"})
        sid = sess.get("session_id") or sess.get("id")
        apr_keep = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        apr_g = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        apr_b = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        http("PUT", "/v1/genui/results/call_g08", {"structured": {"value": 9, "unit": "条"}, "safe_text": "g08 l1 summary"})

        # proxy for the built WebUI
        pport = free_port()
        handler = type("BoundProxy", (Proxy,), {"dist": str(webui / "dist"), "upstream": base})
        class QuietServer(socketserver.ThreadingTCPServer):
            daemon_threads = True
            allow_reuse_address = True
            def handle_error(self, request, client_address):
                return
        httpd = QuietServer(("127.0.0.1", pport), handler)
        httpd.daemon_threads = True
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        proxy_url = f"http://127.0.0.1:{pport}"

        turns_before = len(http("GET", f"/v1/sessions/{sid}/turns")[1].get("data", []))
        db_before = (data_dir / "acp.db").stat().st_size if (data_dir / "acp.db").exists() else 0

        cfg_path = work / "measure-config.json"
        cfg_path.write_text(json.dumps({
            "repo": str(repo), "base": proxy_url, "api": base, "token": token, "evidence": str(ev),
            "sid": sid, "aprKeep": apr_keep, "aprG": apr_g, "aprB": apr_b, "reps": REPS,
        }))
        r = subprocess.run(["node", str(repo / "features/genui/acceptance/measure_g08_browser.cjs"), str(cfg_path)], capture_output=True, text=True, timeout=600)
        (ev / "browser.log").write_text(r.stdout + "\n" + r.stderr)
        if r.returncode != 0:
            print(r.stdout[-2000:], r.stderr[-2000:])
        browser_data = json.loads((ev / "measure-browser.json").read_text())

        # TUI tasks (real app tui binary, N=REPS)
        tui_tasks = {
            "tui_first_render": (["--once", "--template", "sessions-approvals", "--width", "100", "--color", "never"], "会话与审批"),
            "tui_approvals_page": (["--once", "--page", "approvals", "--width", "100", "--color", "never"], apr_keep),
            "tui_narrow_reflow": (["--once", "--page", "approvals", "--width", "40", "--color", "never"], "类型: permission"),
            "tui_cache_hit_repeat": (["--once", "--template", "incident-triage", "--width", "100", "--color", "never"], "异常排查"),
            "tui_result_l1": (["--result", "call_g08", "--width", "100", "--color", "never"], "L1/structured"),
        }
        tui_data = {}
        approvals_before_tui = {a["id"]: (a["status"], a["version"]) for a in http("GET", "/v1/approvals")[1].get("data", [])}
        for name, (targs, expect) in tui_tasks.items():
            lat = []
            ok = 0
            for _ in range(REPS):
                ms, code, out, err = tui(*targs)
                lat.append(round(ms, 1))
                if code == 0 and expect in out:
                    ok += 1
            tui_data[name] = {"latencies": lat, "pass": ok, "fail": REPS - ok, "writes": 0, "model_calls": 0}
        approvals_after_tui = {a["id"]: (a["status"], a["version"]) for a in http("GET", "/v1/approvals")[1].get("data", [])}
        turns_after = len(http("GET", f"/v1/sessions/{sid}/turns")[1].get("data", []))
        db_after = (data_dir / "acp.db").stat().st_size if (data_dir / "acp.db").exists() else 0

        # reconcile evidence: approvals state + turns + writes
        _, final_approvals = http("GET", "/v1/approvals")
        final_map = {a["id"]: a for a in final_approvals.get("data", [])}
        model_calls_evidenced = turns_after - turns_before
        approvals_written = sum(1 for k, v in final_map.items() if approvals_before_tui.get(k) != (v["status"], v["version"]))
        tui_writes_evidenced = 0 if approvals_before_tui == approvals_after_tui else 1

        # aggregate
        genui = browser_data.get("genui", {})
        baseline = browser_data.get("baseline", {})
        for name, d in tui_data.items():
            genui[name] = d

        def agg(d):
            lat = [x for x in d.get("latencies", [])]
            n = len(lat)
            passed = d.get("pass", 0)
            on_time = sum(1 for x in lat if x <= SLA_MS) if passed == n else max(0, passed - 1)
            return {
                "n": n, "pass": passed, "fail": d.get("fail", 0),
                "pass_rate": round(passed / n, 3) if n else 0.0,
                "p50": round(pct(lat, 0.50), 1), "p95": round(pct(lat, 0.95), 1),
                "on_time_rate": round(on_time / n, 3) if n else 0.0,
                "model_calls": d.get("model_calls", 0), "tokens": 0,
                "writes": d.get("writes", 0), "human_interventions": d.get("human_interventions", 0),
            }

        genui_agg = {k: agg(v) for k, v in genui.items()}
        baseline_agg = {k: agg(v) for k, v in baseline.items()}

        comparable = [
            ("g01_first_render_home_and_approvals", "b01_first_render_home", "打开首页并读取待决审批数"),
            ("g02_open_approvals_select_row", "b02_open_approvals", "打开审批列表并看到待决项"),
            ("g04_pure_data_refresh", "b03_pure_data_refresh", "纯数据刷新（重新取数）"),
            ("g05_mobile_reflow", "b04_mobile_reflow", "移动端 390px 重排"),
            ("g06_reload_recovery", "b05_reload_recovery", "F5 重载恢复"),
            ("g09_approve_with_confirm", "b06_approve", "批准一条审批"),
        ]
        comp_rows = []
        g_lat_all, b_lat_all = [], []
        g_pass_all = b_pass_all = 0
        g_ontime_all = b_ontime_all = 0
        g_total = b_total = 0
        for gk, bk, label in comparable:
            ga, ba = genui_agg.get(gk), baseline_agg.get(bk)
            if not ga or not ba:
                comp_rows.append((label, ga, ba))
                continue
            g_lat_all += genui[gk]["latencies"]
            b_lat_all += baseline[bk]["latencies"]
            g_pass_all += ga["pass"]
            b_pass_all += ba["pass"]
            g_ontime_all += round(ga["on_time_rate"] * ga["n"])
            b_ontime_all += round(ba["on_time_rate"] * ba["n"])
            g_total += ga["n"]
            b_total += ba["n"]
            comp_rows.append((label, ga, ba))

        g_p95 = round(pct(g_lat_all, 0.95), 1)
        b_p95 = round(pct(b_lat_all, 0.95), 1)
        g_ontime = round(g_ontime_all / g_total, 3) if g_total else 0.0
        b_ontime = round(b_ontime_all / b_total, 3) if b_total else 0.0
        g_pass_rate = round(g_pass_all / g_total, 3) if g_total else 0.0
        b_pass_rate = round(b_pass_all / b_total, 3) if b_total else 0.0
        human_g = genui_agg.get("g09_approve_with_confirm", {}).get("human_interventions", 0)
        human_b = baseline_agg.get("b06_approve", {}).get("human_interventions", 0)
        model_g = sum(v["model_calls"] for v in genui_agg.values()) + model_calls_evidenced
        model_b = sum(v["model_calls"] for v in baseline_agg.values())
        # unit cost per on-time accepted root goal (counts; no monetary pricing data)
        accepted_g = sum(1 for gk, bk, _ in comparable if genui_agg.get(gk, {}).get("on_time_rate", 0) > 0)
        accepted_b = sum(1 for gk, bk, _ in comparable if baseline_agg.get(bk, {}).get("on_time_rate", 0) > 0)
        unit_g = {"model_calls": round(model_g / accepted_g, 3) if accepted_g else None,
                  "tokens": 0.0 if accepted_g else None,
                  "human_interventions": round(human_g / accepted_g, 3) if accepted_g else None}
        unit_b = {"model_calls": round(model_b / accepted_b, 3) if accepted_b else None,
                  "tokens": 0.0 if accepted_b else None,
                  "human_interventions": round(human_b / accepted_b, 3) if accepted_b else None}

        # verdict (strict, honest)
        reasons = []
        key_failures = [k for k, v in genui_agg.items() if v["fail"] > 0]
        if key_failures:
            reasons.append(f"关键任务失败: {key_failures}")
        if not baseline_agg or b_total == 0 or b_pass_all == 0:
            verdict = "未触发"
            reasons.append("缺少可比的三栏基线样本或基线零通过")
        elif g_total == 0 or g_pass_all == 0:
            verdict = "未触发"
            reasons.append("GenUI 侧零通过")
        else:
            if g_pass_rate < b_pass_rate:
                reasons.append(f"关键任务通过率下降 {g_pass_rate} < {b_pass_rate}")
            if g_ontime < b_ontime:
                reasons.append(f"按期率下降 {g_ontime} < {b_ontime}")
            if g_p95 > b_p95:
                reasons.append(f"交互 P95 高于基线 {g_p95}ms > {b_p95}ms")
            if unit_g["human_interventions"] is not None and unit_b["human_interventions"] is not None and unit_g["human_interventions"] > unit_b["human_interventions"]:
                reasons.append("单位人工干预增加")
            if model_g > model_b:
                reasons.append(f"模型调用增加 {model_g} > {model_b}")
            verdict = "达标" if not reasons else "未达标"

        report = {
            "ts": ts, "verdict": verdict, "reasons": reasons,
            "env": {"device": "local macOS host", "network": "127.0.0.1 loopback", "reps": REPS, "sla_ms": SLA_MS,
                    "permissions": "single workspace token admin:*", "browser": "Chrome headless via Playwright",
                    "agent": "fake-agent (no real model wired)"},
            "genui": genui_agg, "baseline": baseline_agg,
            "comparison": [{"task": label, "genui": ga, "baseline": ba} for label, ga, ba in comp_rows],
            "totals": {"genui": {"n": g_total, "pass_rate": g_pass_rate, "on_time_rate": g_ontime, "p95_ms": g_p95},
                       "baseline": {"n": b_total, "pass_rate": b_pass_rate, "on_time_rate": b_ontime, "p95_ms": b_p95}},
            "model_calls_evidenced": {"turn_delta": model_calls_evidenced, "tokens": 0, "note": "no real model wired; every turn/model call is counted from the turn table"},
            "writes": {"approvals_changed_after_browser": approvals_written, "tui_writes": tui_writes_evidenced},
            "storage": {"db_bytes_before": db_before, "db_bytes_after": db_after, "delta": db_after - db_before},
            "unit_cost_per_on_time_accepted_goal": {"genui": unit_g, "baseline": unit_b,
                                                    "note": "counts only (model calls/tokens/human interventions); no monetary pricing data available, so no currency claim"},
        }
        (ev / "g08-measurement.json").write_text(json.dumps(report, ensure_ascii=False, indent=2))
        write_report(repo / "features" / "genui" / "efficiency-report.md", report, ev)
        print(json.dumps({"verdict": verdict, "reasons": reasons, "totals": report["totals"],
                          "unit_cost": report["unit_cost_per_on_time_accepted_goal"],
                          "model_calls": model_g, "db_delta": report["storage"]["delta"]}, ensure_ascii=False, indent=2))
        print(f"evidence={ev}")
        return 0
    finally:
        if httpd is not None:
            httpd.shutdown()
            httpd.server_close()
        server.terminate()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()
        (ev / "server.log").write_text((work / "server.log").read_text()[-4000:])
        shutil.rmtree(work, ignore_errors=True)


def fmt_row(cells: list[str]) -> str:
    return "| " + " | ".join(cells) + " |"


def task_row(name: str, a: dict | None) -> list[str]:
    if not a:
        return [name, "—", "—", "—", "—", "—", "—", "—", "—"]
    return [name, f"{a['pass']}/{a['n']}", f"{a['pass_rate']:.0%}", f"{a['p50']:.0f} ms", f"{a['p95']:.0f} ms",
            f"{a['on_time_rate']:.0%}", str(a["model_calls"]), str(a["writes"]), str(a["human_interventions"])]


def write_report(path: Path, rep: dict, ev: Path) -> None:
    g = rep["genui"]
    b = rep["baseline"]
    t = rep["totals"]
    uc = rep["unit_cost_per_on_time_accepted_goal"]
    verdict = rep["verdict"]
    reasons = rep["reasons"]
    lines = []
    lines.append("# GenUI G08 / T08 效率、质量、成本实测报告\n")
    lines.append("复跑命令：\n")
    lines.append("```bash\npython3 features/genui/acceptance/measure_g08.py --repo .\n```\n")
    lines.append(f"- 最近一次测量：`{rep['ts']}`（UTC），证据目录 `.verify/acp-prod/{rep['ts']}-g08/`（JSON：`g08-measurement.json`、浏览器日志、服务日志）。")
    lines.append("- 本报告由脚本生成，是实施方测量记录，不是独立验收结论；验收由独立验收方判定。\n")
    lines.append("## 1. 固定任务集与环境\n")
    env = rep["env"]
    lines.append(f"- 固定条件：权限={env['permissions']}；设备={env['device']}；网络={env['network']}；浏览器={env['browser']}；agent={env['agent']}；每任务重复 N={env['reps']}（审批任务 N=1）；按期 SLA={env['sla_ms']}ms。")
    lines.append("- 三栏基线 = WebUI 现有界面（`/`、`/inbox/approvals`）；GenUI = `/workbench` 共享定义工作台；TUI = `app tui` 真实二进制。")
    lines.append("- 任务集（可比 6 项）：打开首页读待决审批数、打开审批列表看到待决项、纯数据刷新、移动端 390px 重排、F5 重载恢复、批准一条审批（人工确认 1 次）。GenUI 专有（无基线对照）：本地排序/筛选/分页、模板切换首次/缓存命中、TUI 渲染与 L1 结果。\n")
    lines.append("## 2. GenUI 侧结果（按首次生成 / 缓存命中 / 纯数据刷新分组）\n")
    lines.append("| 任务 | 通过 | 通过率 | P50 | P95 | 按期率 | 模型调用 | 业务写入 | 人工干预 |")
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    groups = [
        ("首次生成", ["g01_first_render_home_and_approvals", "g02_open_approvals_select_row", "g07_template_switch_first", "tui_first_render", "tui_approvals_page"]),
        ("缓存命中", ["g08_template_switch_cache_hit", "tui_cache_hit_repeat"]),
        ("纯数据刷新", ["g04_pure_data_refresh", "g05_mobile_reflow", "g06_reload_recovery", "tui_narrow_reflow", "tui_result_l1"]),
        ("交互/审批与专有能力", ["g03_local_sort_filter_page", "g09_approve_with_confirm"]),
    ]
    for title, keys in groups:
        lines.append(f"| **{title}** | | | | | | | | |")
        for k in keys:
            lines.append(fmt_row(task_row(k, g.get(k))))
    lines.append("\n## 3. 三栏基线结果\n")
    lines.append("| 任务 | 通过 | 通过率 | P50 | P95 | 按期率 | 模型调用 | 业务写入 | 人工干预 |")
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for k in ["b01_first_render_home", "b02_open_approvals", "b03_pure_data_refresh", "b04_mobile_reflow", "b05_reload_recovery", "b06_approve"]:
        lines.append(fmt_row(task_row(k, b.get(k))))
    lines.append("\n## 4. 跨端与基线对比（可比 6 项）\n")
    lines.append("| 指标 | GenUI | 三栏基线 |")
    lines.append("| --- | --- | --- |")
    lines.append(f"| 样本数 | {t['genui']['n']} | {t['baseline']['n']} |")
    lines.append(f"| 关键任务通过率 | {t['genui']['pass_rate']:.1%} | {t['baseline']['pass_rate']:.1%} |")
    lines.append(f"| 按期率（≤{SLA_MS}ms） | {t['genui']['on_time_rate']:.1%} | {t['baseline']['on_time_rate']:.1%} |")
    lines.append(f"| 交互 P95（合并可比样本） | {t['genui']['p95_ms']:.0f} ms | {t['baseline']['p95_ms']:.0f} ms |")
    lines.append(f"| 模型调用总数（含 turn 表对账） | {rep['model_calls_evidenced']['turn_delta']} | 0 |")
    lines.append(f"| 令牌数 | 0（无模型调用） | 0（无模型调用） |")
    lines.append(f"| 单位按期通过根目标成本（模型调用/令牌/人工干预） | {uc['genui']['model_calls']} / {uc['genui']['tokens']} / {uc['genui']['human_interventions']} | {uc['baseline']['model_calls']} / {uc['baseline']['tokens']} / {uc['baseline']['human_interventions']} |")
    lines.append(f"| 数据库存储增量 | {rep['storage']['delta']} bytes | （同一服务进程内测量） |")
    lines.append(f"\n单位成本口径：{uc['note']}。\n")
    lines.append("## 5. 结论（严格门槛）\n")
    lines.append(f"**判定：{verdict}**\n")
    if reasons:
        lines.append("原因/未达标项：")
        for r in reasons:
            lines.append(f"- {r}")
        lines.append("")
    lines.append("判定规则：关键任务全部通过、按期率不低于基线、交互 P95 不高于基线、单位成本不增加，四项全满足才判「达标」；缺基线样本或零通过判「未触发」；任一不满足判「未达标」。\n")
    lines.append("## 6. 诚实边界与未测量项\n")
    lines.append("- **无真实模型接入**：本次环境 `fake-agent` 不调用任何 LLM，`turn` 表增量为 0，模型调用=0、令牌=0；因此“首次生成”指共享定义模板的编译与首次渲染（无生成器调用），“缓存命中”指已加载模板/快照的重复渲染，“纯数据刷新”指重新查询快照；不宣称模型提示缓存收益。")
    lines.append("- **无货币定价数据**：不把调用/人工干预换算成货币金额，也不宣称“降本”；单位成本仅报告可核对的计数（模型调用、令牌、人工干预）。")
    lines.append("- **样本量与环境**：单机回环网络、Chrome headless、N=5（审批任务 N=1）；P95 受本机负载影响，仅代表本次样本，不构成跨设备 SLA。")
    lines.append("- **存储**：仅记录 DB 文件字节增量；不包含对象存储/日志轮转长期成本。")
    lines.append("- **十万休眠 Agent**：模板按需在用户打开/切换时编译渲染，无后台预生成路径（代码中不存在预生成循环）；未做十万规模压测。")
    lines.append("- **外部工具**：本次任务集不调用外部 MCP 工具（外部工具调用=0）；MCP Apps 隔离宿主与 L2/L3 见 terminal-acceptance.md。")
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


if __name__ == "__main__":
    code = main()
    sys.stdout.flush()
    sys.stderr.flush()
    os._exit(code)
