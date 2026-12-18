#!/usr/bin/env python3
"""G08 real-model-in-the-loop + zero-cost read path measurement.

Starts a real acp-prod with a real ACP agent (default pi-acp, provider/model
read from the local pi config), runs ONE real turn (cost control: N=1), then
re-runs the GenUI read-path tasks (browser + app tui) on the same service and
proves they make zero model calls / zero token usage. Template compile/render
cost is reported separately from the real model generation cost.

Usage: python3 features/genui/acceptance/measure_g08_real.py --repo .
"""
from __future__ import annotations

import argparse, datetime, http.server, json, os, shutil, socket, socketserver, subprocess, sys, tempfile, threading, time, urllib.error, urllib.request
from pathlib import Path

def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p

class Proxy(http.server.BaseHTTPRequestHandler):
    dist = ""; upstream = ""; protocol_version = "HTTP/1.1"
    def log_message(self, *a): return
    def _proxy(self, method):
        n = int(self.headers.get("Content-Length", "0") or "0")
        body = self.rfile.read(n) if n else None
        req = urllib.request.Request(self.upstream + self.path, data=body, method=method)
        for h in ("Authorization", "Content-Type", "Accept", "X-Request-ID"):
            if self.headers.get(h): req.add_header(h, self.headers[h])
        try:
            with urllib.request.urlopen(req, timeout=30) as res:
                data = res.read(); self.send_response(res.status)
                self.send_header("Content-Type", res.headers.get("Content-Type", "application/json"))
                self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)
        except urllib.error.HTTPError as e:
            data = e.read(); self.send_response(e.code)
            self.send_header("Content-Type", "application/problem+json")
            self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)
        except Exception:
            try:
                self.send_response(204); self.send_header("Content-Length", "0"); self.end_headers()
            except Exception: pass
    def _static(self):
        path = self.path.split("?")[0]; root = Path(self.dist); target = (root / path.lstrip("/")).resolve()
        if not str(target).startswith(str(root.resolve())) or not target.is_file(): target = root / "index.html"
        data = target.read_bytes(); ct = {".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json"}.get(target.suffix, "application/octet-stream")
        self.send_response(200); self.send_header("Content-Type", ct); self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        if self.path.startswith(("/v1/", "/app-view/", "/hooks/")) or self.path in ("/healthz", "/readyz"): self._proxy("GET")
        else: self._static()
    def do_POST(self): self._proxy("POST")
    def do_PUT(self): self._proxy("PUT")
    def do_DELETE(self): self._proxy("DELETE")

def main():
    ap = argparse.ArgumentParser(); ap.add_argument("--repo", default=str(Path(__file__).resolve().parents[3]))
    ap.add_argument("--agent-cmd", default=os.environ.get("G08_REAL_AGENT_CMD", "/Users/mac/.npm-global/bin/pi-acp"))
    ap.add_argument("--agent-key", default=os.environ.get("G08_REAL_AGENT_KEY", "pi"))
    args = ap.parse_args(); repo = Path(args.repo).resolve()
    if not Path(args.agent_cmd).exists(): raise SystemExit(f"agent cmd not found: {args.agent_cmd}")
    work = Path(tempfile.mkdtemp(prefix="acp-g08-real-")); b = work / "bin"; d = work / "data"; c = work / "cfg"
    for x in (b, d, c): x.mkdir(parents=True, exist_ok=True)
    ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    ev = repo / ".verify" / "acp-prod" / f"{ts}-g08-real"; ev.mkdir(parents=True, exist_ok=True)
    token = "g08-real-" + datetime.datetime.now().strftime("%H%M%S"); port = free_port(); base = f"http://127.0.0.1:{port}"
    for name, pkg in (("acp-prod", "./cmd/server"), ("app", "./app"), ("acp", "./cmd/acp")):
        r = subprocess.run(["go", "build", "-o", str(b / name), pkg], cwd=repo, env={**os.environ, "CGO_ENABLED": "0"}, capture_output=True, text=True)
        if r.returncode != 0: raise SystemExit(f"build {name}: {r.stderr}")
    webui = repo / "webui"
    if not (webui / "dist" / "index.html").is_file():
        r = subprocess.run(["npm", "run", "build"], cwd=webui, capture_output=True, text=True)
        if r.returncode != 0: raise SystemExit("webui build failed")
    log = open(work / "server.log", "w")
    server = subprocess.Popen([str(b / "acp-prod"), "--listen", f"127.0.0.1:{port}", "--db", str(d / "acp.db"),
        "--object-root", str(d / "objects"), "--config-root", str(c), "--agent-key", args.agent_key, "--agent-cmd", args.agent_cmd],
        env={**os.environ, "ACP_PROD_TOKEN": token, "ACP_PROD_RATE_LIMIT": "2000"}, stdout=log, stderr=log)
    httpd = None
    def http(method, path, body=None, tok=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(base + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + (tok or token))
        if data is not None: req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=30) as res:
                raw = res.read().decode()
                try: return res.status, json.loads(raw)
                except json.JSONDecodeError: return res.status, raw
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            try: return e.code, json.loads(raw)
            except json.JSONDecodeError: return e.code, raw
    def usage():
        code, u = http("GET", "/v1/usage?group_by=session")
        rows = u.get("data", []) if isinstance(u, dict) else []
        return sum(int(r.get("input_tokens", 0)) for r in rows), sum(int(r.get("output_tokens", 0)) for r in rows)
    try:
        deadline = time.time() + 30
        while time.time() < deadline:
            try:
                if urllib.request.urlopen(base + "/healthz", timeout=1).status == 200 and urllib.request.urlopen(base + "/readyz", timeout=1).status == 200: break
            except Exception: time.sleep(0.2)
        else: raise SystemExit("server not ready")
        # local pi provider/model (informational; the agent may pick its own default)
        model_info = {}
        try:
            home = Path(os.path.expanduser("~"))
            models = json.loads((home / ".pi/agent/models.json").read_text())
            settings = json.loads((home / ".pi/agent/settings.json").read_text())
            prov = settings.get("defaultProvider"); mid = settings.get("defaultModel")
            model_info = {"provider": prov, "model": mid, "source": "~/.pi/agent/{settings,models}.json"}
            if prov and not mid:
                ms = models.get("providers", {}).get(prov, {}).get("models", [])
                if ms: model_info["model"] = ms[0]["id"]
        except Exception as e:
            model_info = {"provider": "unknown", "model": "unknown", "error": str(e)}
        # --- one real model turn (cost control: N=1) ---
        turns_before = http("GET", "/v1/sessions")
        code, sess = http("POST", "/v1/sessions", {"agent": args.agent_key, "name": "g08-real"})
        sid = sess.get("session_id") or sess.get("id") if isinstance(sess, dict) else ""
        if not sid: raise SystemExit(f"session create failed: {code} {sess}")
        in0, out0 = usage()
        real = {"status": "not_triggered", "attempts": 0, "provider_model": model_info,
                "note": "真实模型在环未触发：provider/网络错误（最多 2 次有界重试）"}
        for attempt in (1, 2):
            real["attempts"] = attempt
            try:
                t0 = time.time()
                code, created = http("POST", f"/v1/sessions/{sid}/turns", {"text": "Reply with exactly: ping", "idempotency_key": f"g08-real-{attempt}"})
                tid = created.get("turn_id") if isinstance(created, dict) else ""
                if code not in (200, 202) or not tid:
                    real.update({"status": "failed", "error": f"turn create: {code} {str(created)[:200]}", "wall_ms": round((time.time() - t0) * 1000, 1)})
                    time.sleep(2)
                    continue
                status, turn = "", {}
                deadline = time.time() + 180
                while time.time() < deadline:
                    code, turn = http("GET", f"/v1/turns/{tid}")
                    status = turn.get("status", "") if isinstance(turn, dict) else ""
                    if status in ("succeeded", "failed", "cancelled"):
                        break
                    time.sleep(0.5)
                in1, out1 = usage()
                real.update({"status": status, "wall_ms": round((time.time() - t0) * 1000, 1), "turn_id": tid,
                             "output": str((turn or {}).get("output"))[:200],
                             "input_tokens": in1 - in0, "output_tokens": out1 - out0,
                             "model_calls": 1 if status == "succeeded" else 0})
                if status in ("succeeded", "failed", "cancelled"):
                    break
            except Exception as e:
                real.update({"status": "not_triggered", "error": f"{type(e).__name__}: {e}", "wall_ms": round((time.time() - t0) * 1000, 1)})
                time.sleep(2)
        if real.get("status") == "not_triggered":
            real["model_calls"] = 0
        else:
            real.pop("note", None)
        in1, out1 = usage()
        # --- GenUI read path on the same real-agent service ---
        http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})
        apr_keep = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        apr_g = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        apr_b = http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell"}})[1]["id"]
        http("PUT", "/v1/genui/results/call_real", {"structured": {"value": 3, "unit": "条"}, "safe_text": "real l1"})
        pport = free_port()
        class Quiet(socketserver.ThreadingTCPServer):
            daemon_threads = True; allow_reuse_address = True
            def handle_error(self, r, a): return
        handler = type("P", (Proxy,), {"dist": str(webui / "dist"), "upstream": base})
        httpd = Quiet(("127.0.0.1", pport), handler); threading.Thread(target=httpd.serve_forever, daemon=True).start()
        cfg_path = work / "browser.json"
        cfg_path.write_text(json.dumps({"repo": str(repo), "base": f"http://127.0.0.1:{pport}", "api": base, "token": token,
            "evidence": str(ev), "sid": sid, "aprKeep": apr_keep, "aprG": apr_g, "aprB": apr_b, "reps": 1}))
        br = subprocess.run(["node", str(repo / "features/genui/acceptance/measure_g08_browser.cjs"), str(cfg_path)], capture_output=True, text=True, timeout=600)
        (ev / "browser.log").write_text(br.stdout + "\n" + br.stderr)
        browser = json.loads((ev / "measure-browser.json").read_text())
        in2, out2 = usage()
        tui_tasks = {
            "first_render": (["--once", "--template", "sessions-approvals", "--width", "100", "--color", "never"], "会话与审批"),
            "cache_hit_repeat": (["--once", "--template", "incident-triage", "--width", "100", "--color", "never"], "异常排查"),
            "pure_refresh": (["--once", "--page", "approvals", "--width", "100", "--color", "never"], apr_keep),
            "narrow_reflow": (["--once", "--page", "approvals", "--width", "40", "--color", "never"], "类型: permission"),
            "result_l1": (["--result", "call_real", "--width", "100", "--color", "never"], "L1/structured"),
        }
        tui = {}
        for name, (targs, expect) in tui_tasks.items():
            t0 = time.time()
            r = subprocess.run([str(b / "app"), "tui", *targs], env={**os.environ, "ACP_PROD_API_URL": base, "ACP_PROD_TOKEN": token, "NO_COLOR": "1"}, capture_output=True, text=True, timeout=60)
            ms = round((time.time() - t0) * 1000, 1)
            tui[name] = {"ms": ms, "pass": r.returncode == 0 and expect in r.stdout}
        in3, out3 = usage()
        def pct(xs, p):
            if not xs:
                return None
            s2 = sorted(xs)
            return s2[min(len(s2) - 1, int(len(s2) * p))]
        def task_summary(v):
            if not isinstance(v, dict):
                return {"raw": str(v)[:120]}
            lat = v.get("latencies") or []
            n = v.get("n", v.get("count", len(lat) or None))
            p50 = v.get("p50", v.get("median", pct(lat, 0.50)))
            p95 = v.get("p95", pct(lat, 0.95))
            return {"n": n, "pass": v.get("pass"), "p50": p50, "p95": p95, "model_calls": v.get("model_calls", 0)}
        first = next(iter(browser.get("genui", {}).values()), {})
        print("browser task entry keys:", sorted(first.keys()) if isinstance(first, dict) else type(first).__name__, flush=True)
        read_path = {"browser_tasks": {k: task_summary(v) for k, v in browser.get("genui", {}).items()},
                     "tui_tasks": tui,
                     "tokens_after_real_turn": {"input": in3 - in1, "output": out3 - out1},
                     "model_calls_after_real_turn": sum(1 for r in browser.get("requests", []) if r.get("method") == "POST" and r.get("path", "").endswith("/turns")),
                     "turns_total": len(http("GET", f"/v1/sessions/{sid}/turns")[1].get("data", []))}
        import sqlite3
        con = sqlite3.connect(str(d / "acp.db"))
        db_counts = {t: con.execute(f"select count(*) from {t}").fetchone()[0] for t in ("agent", "agent_session", "turn", "genui_workbench", "genui_result", "usage_record")}
        con.close()
        db_bytes = (d / "acp.db").stat().st_size
        out = {"ts": ts, "agent_cmd": args.agent_cmd, "agent_key": args.agent_key, "provider_model": model_info,
               "real_turn": real, "template_compile_render": {"note": "GenUI 读路径（模板编译/渲染）与真实模型生成分开计费", **read_path},
               "db": {"bytes": db_bytes, "counts": db_counts}, "evidence": str(ev)}
        (ev / "real.json").write_text(json.dumps(out, ensure_ascii=False, indent=2))
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0
    finally:
        if httpd: httpd.shutdown(); httpd.server_close()
        server.terminate()
        try: server.wait(timeout=5)
        except subprocess.TimeoutExpired: server.kill()
        (ev / "server.log").write_text((work / "server.log").read_text()[-4000:])
        shutil.rmtree(work, ignore_errors=True)

if __name__ == "__main__":
    rc = main()
    sys.stdout.flush(); sys.stderr.flush(); os._exit(rc)
