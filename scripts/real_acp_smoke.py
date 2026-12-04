#!/usr/bin/env python3
"""Real-ACP smoke test for acp_prod.

Builds the real server + MCP binary, starts a temporary runtime with a real ACP
agent over stdio, creates a session, submits one prompt, and requires the turn to
reach ``succeeded``. No fake agent is used.

Default agent command is Hermes ACP (``hermes-acp``); set
``ACP_SMOKE_AGENT_CMD`` to another real ACP agent executable. The command must
speak ACP JSON-RPC over stdio and carry its own credentials in the environment.

Usage:
  python3 scripts/real_acp_smoke.py
  ACP_SMOKE_AGENT_CMD=/path/to/codex-acp python3 scripts/real_acp_smoke.py
"""
from __future__ import annotations

import json
import os
import shutil
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TOKEN = "real-acp-smoke-token-not-a-secret"


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def request(base: str, method: str, path: str, body: dict | None = None, timeout: float = 180) -> tuple[int, bytes]:
    data = json.dumps(body).encode() if body is not None else None
    headers = {"Authorization": "Bearer " + TOKEN, "Accept": "application/json"}
    if data is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def call(base: str, method: str, path: str, body: dict | None = None) -> tuple[int, dict]:
    status, raw = request(base, method, path, body)
    return status, (json.loads(raw) if raw else {})


def build(work: Path, name: str, pkg: str) -> Path:
    out = work / name
    subprocess.run(["go", "build", "-o", str(out), pkg], cwd=ROOT, check=True)
    return out


def main() -> int:
    agent_cmd = os.environ.get("ACP_SMOKE_AGENT_CMD", "/Users/mac/.local/bin/hermes-acp")
    agent_key = os.environ.get("ACP_SMOKE_AGENT_KEY", "hermes")
    if not Path(agent_cmd).is_file():
        raise SystemExit(f"real ACP agent command not found: {agent_cmd}")
    work = Path(tempfile.mkdtemp(prefix="acp-real-smoke-", dir=os.environ.get("TMPDIR", "/tmp")))
    proc: subprocess.Popen[bytes] | None = None
    try:
        server = build(work, "acp-prod", "./cmd/server")
        mcp = build(work, "acp-mcp", "./cmd/acp-mcp")
        (work / "config").mkdir()
        (work / "objects").mkdir()
        port = free_port()
        base = f"http://127.0.0.1:{port}"
        env = dict(os.environ)
        env.update({"ACP_PROD_TOKEN": TOKEN, "ACP_PROD_RATE_LIMIT": "600"})
        log = (work / "server.log").open("wb")
        proc = subprocess.Popen(
            [
                str(server), "--listen", f"127.0.0.1:{port}",
                "--db", str(work / "acp.db"),
                "--object-root", str(work / "objects"),
                "--config-root", str(work / "config"),
                "--agent-key", agent_key, "--agent-cmd", agent_cmd,
                "--mcp-command", str(mcp),
            ],
            cwd=ROOT, env=env, stdout=log, stderr=subprocess.STDOUT,
        )
        deadline = time.monotonic() + 40
        while time.monotonic() < deadline:
            try:
                if request(base, "GET", "/healthz", timeout=2)[0] == 200:
                    break
            except Exception:
                pass
            time.sleep(0.25)
        else:
            raise RuntimeError(f"server did not become healthy\n{log.name}")

        status, created = call(base, "POST", "/v1/sessions", {"agent": agent_key, "name": "real-acp-smoke"})
        print(f"create session: HTTP {status} {created}")
        if status != 201:
            raise RuntimeError("session/new failed")
        sid = created["session_id"]
        status, turn = call(base, "POST", f"/v1/sessions/{sid}/turns", {"text": "Reply with exactly: REAL_ACP_OK"})
        print(f"submit turn: HTTP {status} {turn}")
        if status != 202:
            raise RuntimeError("session/prompt was not accepted")
        tid = turn.get("turn_id") or turn.get("id")
        last: dict = {}
        for _ in range(360):
            _, last = call(base, "GET", f"/v1/turns/{tid}")
            if last.get("status") in ("succeeded", "failed", "cancelled"):
                break
            time.sleep(0.5)
        print(f"turn final: {last}")
        if last.get("status") != "succeeded":
            raise RuntimeError("real ACP turn did not succeed")
        print("REAL ACP SMOKE: PASS")
        return 0
    finally:
        if proc is not None and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        shutil.rmtree(work, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
