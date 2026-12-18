#!/usr/bin/env python3
"""G08 scale test: 1000 dormant agents + triggers, cold start, DB size and
zero model calls / zero workbench pre-generation evidence.

Usage: python3 features/genui/acceptance/measure_g08_scale.py --repo .
"""
from __future__ import annotations
import argparse, datetime, json, os, shutil, socket, sqlite3, subprocess, sys, tempfile, time, urllib.error, urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p

def main():
    ap = argparse.ArgumentParser(); ap.add_argument("--repo", default=str(Path(__file__).resolve().parents[3]))
    ap.add_argument("--agents", type=int, default=1000)
    ap.add_argument("--triggers", type=int, default=20)
    args = ap.parse_args(); repo = Path(args.repo).resolve()
    work = Path(tempfile.mkdtemp(prefix="acp-g08-scale-")); b = work / "bin"; d = work / "data"; c = work / "cfg"
    for x in (b, d, c): x.mkdir(parents=True, exist_ok=True)
    ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    ev = repo / ".verify" / "acp-prod" / f"{ts}-g08-scale"; ev.mkdir(parents=True, exist_ok=True)
    token = "g08-scale-" + datetime.datetime.now().strftime("%H%M%S"); port = free_port(); base = f"http://127.0.0.1:{port}"
    for name, pkg in (("acp-prod", "./cmd/server"), ("fake-agent", "./cmd/fake-agent"), ("acp", "./cmd/acp")):
        r = subprocess.run(["go", "build", "-o", str(b / name), pkg], cwd=repo, env={**os.environ, "CGO_ENABLED": "0"}, capture_output=True, text=True)
        if r.returncode != 0: raise SystemExit(f"build {name}: {r.stderr}")
    log = open(work / "server.log", "a")
    def start():
        p = subprocess.Popen([str(b / "acp-prod"), "--listen", f"127.0.0.1:{port}", "--db", str(d / "acp.db"),
            "--object-root", str(d / "objects"), "--config-root", str(c), "--agent-key", "fake", "--agent-cmd", str(b / "fake-agent")],
            env={**os.environ, "ACP_PROD_TOKEN": token, "ACP_PROD_RATE_LIMIT": "20000"}, stdout=log, stderr=log)
        t0 = time.time(); deadline = t0 + 120
        while time.time() < deadline:
            try:
                if urllib.request.urlopen(base + "/healthz", timeout=1).status == 200 and urllib.request.urlopen(base + "/readyz", timeout=1).status == 200:
                    return p, round((time.time() - t0) * 1000, 1)
            except Exception: time.sleep(0.1)
        raise SystemExit("server never ready")
    def http(method, path, body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(base + path, data=data, method=method); req.add_header("Authorization", "Bearer " + token)
        if data is not None: req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=30) as res: return res.status, json.loads(res.read().decode() or "{}")
        except urllib.error.HTTPError as e: return e.code, json.loads(e.read().decode() or "{}")
    server, cold0 = start()
    try:
        # one control session (agent "fake"); the other agents stay dormant (no session)
        code, sess = http("POST", "/v1/sessions", {"agent": "fake", "name": "g08-scale-control"}); sid = sess.get("session_id") or sess.get("id")
        created, errors, create_ms = 0, {}, 0.0
        def make(i):
            code, body = http("POST", "/v1/agents", {"name": f"dormant-{i:04d}", "key": f"dormant-{i:04d}", "adapter": "fake", "argv": [str(b / "fake-agent")]})
            return code, body
        t0 = time.time()
        with ThreadPoolExecutor(max_workers=16) as ex:
            results = list(ex.map(make, range(args.agents)))
        create_ms = round((time.time() - t0) * 1000, 1)
        for code, body in results:
            if code == 201: created += 1
            else: errors[str(code)] = errors.get(str(code), 0) + 1
        triggers_ok, trigger_errors = 0, {}
        for i in range(args.triggers):
            code, body = http("POST", "/v1/triggers", {"name": f"scale-trigger-{i}", "key": f"scale-trigger-{i}",
                "type": "manual", "target": {"kind": "session", "session": sid}})
            if code == 201: triggers_ok += 1
            else: trigger_errors[str(code)] = trigger_errors.get(str(code), 0) + 1
        db = d / "acp.db"; size_before = db.stat().st_size
        con = sqlite3.connect(str(db))
        def q(sql, *a): return con.execute(sql, a).fetchone()[0]
        before = {"agents": q("select count(*) from agent"), "sessions": q("select count(*) from agent_session"),
                  "turns": q("select count(*) from turn"), "genui_workbench": q("select count(*) from genui_workbench"),
                  "genui_result": q("select count(*) from genui_result"),
                  "usage_tokens": q("select COALESCE(SUM(input_tokens),0)+COALESCE(SUM(output_tokens),0) from usage_record")}
        con.close()
        server.terminate(); server.wait(timeout=10)
        server, cold_ms = start()
        con = sqlite3.connect(str(db))
        def q2(sql): return con.execute(sql).fetchone()[0]
        after = {"agents": q2("select count(*) from agent"), "sessions": q2("select count(*) from agent_session"),
                 "turns": q2("select count(*) from turn"), "genui_workbench": q2("select count(*) from genui_workbench"),
                 "genui_result": q2("select count(*) from genui_result"),
                 "usage_tokens": q2("select COALESCE(SUM(input_tokens),0)+COALESCE(SUM(output_tokens),0) from usage_record")}
        con.close()
        out = {"ts": ts, "requested_agents": args.agents, "created_agents": created, "create_errors": errors,
               "create_ms": create_ms, "triggers_requested": args.triggers, "triggers_created": triggers_ok, "trigger_errors": trigger_errors,
               "db_bytes": db.stat().st_size, "db_bytes_before_restart": size_before,
               "cold_start_ms_first": cold0, "cold_start_ms_with_dormant_agents": cold_ms,
               "counts_before_restart": before, "counts_after_restart": after,
               "zero_model_calls": after["turns"] == 0 and after["usage_tokens"] == 0,
               "zero_workbench_pregeneration": after["genui_workbench"] == 0,
               "note": "agents created with adapter=fake; triggers may be rejected by schedule validation — errors are reported, not hidden",
               "evidence": str(ev)}
        (ev / "scale.json").write_text(json.dumps(out, ensure_ascii=False, indent=2))
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0
    finally:
        server.terminate()
        try: server.wait(timeout=10)
        except subprocess.TimeoutExpired: server.kill()
        (ev / "server.log").write_text((work / "server.log").read_text()[-4000:])
        shutil.rmtree(work, ignore_errors=True)

if __name__ == "__main__":
    rc = main(); sys.stdout.flush(); sys.stderr.flush(); os._exit(rc)
