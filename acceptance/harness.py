"""Black-box harness for the independent ACP Prod acceptance project.

No package under ``internal/`` is imported here.  The harness builds the real
binaries, starts the real server with a temporary database, and talks to it over
HTTP/stdio/CLI, so a passing case is evidence about the product surface rather
than about another unit test's mocks.
"""

from __future__ import annotations

import json
import os
import shutil
import signal
import socket
import subprocess
import tempfile
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Iterable

TOKEN = "acceptance-token-not-a-secret"
DEFAULT_TIMEOUT = 20.0


class AcceptanceFailure(AssertionError):
    pass


def require(condition: bool, message: str) -> None:
    if not condition:
        raise AcceptanceFailure(message)


class Response:
    def __init__(self, status: int, headers: dict[str, str], body: bytes, url: str):
        self.status = status
        self.headers = {k.lower(): v for k, v in headers.items()}
        self.body = body
        self.url = url

    @property
    def text(self) -> str:
        return self.body.decode("utf-8", "replace")

    def json(self) -> Any:
        if not self.body:
            return None
        return json.loads(self.text)


class HTTP:
    def __init__(self, base_url: str, token: str = TOKEN, timeout: float = DEFAULT_TIMEOUT):
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def request(
        self,
        method: str,
        path: str,
        body: Any = None,
        headers: dict[str, str] | None = None,
        token: str | None = None,
        timeout: float | None = None,
        raw_body: bytes | None = None,
    ) -> Response:
        url = self.base_url + path
        data = raw_body
        hdrs = {"Accept": "application/json"}
        if body is not None:
            data = json.dumps(body).encode()
            hdrs["Content-Type"] = "application/json"
        if headers:
            hdrs.update(headers)
        tok = self.token if token is None else token
        if tok:
            hdrs["Authorization"] = "Bearer " + tok
        req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout or self.timeout) as resp:
                return Response(resp.status, dict(resp.headers), resp.read(), url)
        except urllib.error.HTTPError as exc:
            return Response(exc.code, dict(exc.headers), exc.read(), url)

    def get(self, path: str, **kw: Any) -> Response:
        return self.request("GET", path, **kw)

    def post(self, path: str, body: Any = None, **kw: Any) -> Response:
        return self.request("POST", path, body=body, **kw)

    def patch(self, path: str, body: Any = None, **kw: Any) -> Response:
        return self.request("PATCH", path, body=body, **kw)

    def delete(self, path: str, **kw: Any) -> Response:
        return self.request("DELETE", path, **kw)


def _tail(path: Path, limit: int = 40) -> str:
    try:
        lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError:
        return ""
    return "\n".join(lines[-limit:])


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def wait_until(fn: Callable[[], bool], timeout: float, interval: float = 0.1) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if fn():
                return True
        except Exception:
            pass
        time.sleep(interval)
    return False


class ServerFixture:
    """Builds and runs the real product binaries for one acceptance run.

    ``token`` is the deployment's bearer credential.  It defaults to the shared
    acceptance token so every existing case is unchanged, while an isolation
    case can give each independent deployment its own API key.
    """

    def __init__(self, repo_root: Path, work_root: Path | None = None, token: str = TOKEN):
        self.repo_root = repo_root
        self.token = token
        self.work_root = Path(work_root) if work_root else Path(tempfile.mkdtemp(prefix="acp-acceptance-"))
        self.bin_dir = self.work_root / "bin"
        self.data_dir = self.work_root / "data"
        self.config_dir = self.work_root / "config"
        self.log_path = self.work_root / "server.log"
        self.proc: subprocess.Popen[bytes] | None = None
        self.port = 0
        self.base_url = ""
        self._log_handle = None
        self.build_output = ""

    def build(self) -> None:
        self.bin_dir.mkdir(parents=True, exist_ok=True)
        self.data_dir.mkdir(parents=True, exist_ok=True)
        self.config_dir.mkdir(parents=True, exist_ok=True)
        targets = {
            "acp-prod": "./cmd/server",
            "fake-agent": "./cmd/fake-agent",
            "acp-mcp": "./cmd/acp-mcp",
            "acp": "./cmd/acp",
            "telegram-channel": "./cmd/telegram-channel",
        }
        env = dict(os.environ)
        env.setdefault("CGO_ENABLED", "0")
        for name, pkg in targets.items():
            out = self.bin_dir / name
            cmd = ["go", "build", "-o", str(out), pkg]
            proc = subprocess.run(
                cmd,
                cwd=self.repo_root,
                env=env,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                timeout=180,
            )
            self.build_output += f"$ {' '.join(cmd)}\n{proc.stdout}\n"
            if proc.returncode != 0:
                raise RuntimeError(f"build {name} failed ({proc.returncode}):\n{proc.stdout}")

    def start(self, env_overrides: dict[str, str] | None = None, agent_args: list[str] | None = None) -> None:
        # The fixture attribute is the supported way to give a deployment its
        # own credential.  A conflicting ACP_PROD_TOKEN in env_overrides would
        # silently decouple the running server from self.token (and from the
        # readiness probe below), so reject it instead of guessing.
        if env_overrides and "ACP_PROD_TOKEN" in env_overrides and env_overrides["ACP_PROD_TOKEN"] != self.token:
            raise ValueError(
                "ServerFixture.start(): use ServerFixture(token=...) to set the fixture bearer, "
                "not a conflicting ACP_PROD_TOKEN in env_overrides"
            )
        self.build()
        self.port = free_port()
        self.base_url = f"http://127.0.0.1:{self.port}"
        env = dict(os.environ)
        env.update(
            {
                "ACP_PROD_TOKEN": self.token,
                "ACP_PROD_LISTEN": f"127.0.0.1:{self.port}",
                "ACP_PROD_DB": str(self.data_dir / "acp.db"),
                "ACP_PROD_OBJECT_ROOT": str(self.data_dir / "objects"),
                "ACP_PROD_RATE_LIMIT": "600",
                "ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE": "1",
                "ACCEPTANCE_WEBHOOK_SECRET": "acceptance-webhook-secret",
            }
        )
        if env_overrides:
            env.update(env_overrides)
        self._log_handle = self.log_path.open("wb")
        self.proc = subprocess.Popen(
            [
                str(self.bin_dir / "acp-prod"),
                "--listen", f"127.0.0.1:{self.port}",
                "--db", str(self.data_dir / "acp.db"),
                "--object-root", str(self.data_dir / "objects"),
                "--config-root", str(self.config_dir),
                "--agent-key", "fake",
                "--agent-cmd", str(self.bin_dir / "fake-agent"),
                "--agent-args", " ".join(agent_args or []),
            ],
            cwd=self.repo_root,
            env=env,
            stdout=self._log_handle,
            stderr=subprocess.STDOUT,
        )
        http = HTTP(self.base_url, token=self.token)
        ok = wait_until(
            lambda: http.get("/healthz").status == 200 and http.get("/readyz").status == 200,
            timeout=30,
        )
        if not ok:
            tail = _tail(self.log_path)
            self.stop()
            raise RuntimeError(f"server did not become ready on {self.base_url}\n{tail}")

    def stop(self) -> None:
        if self.proc is not None and self.proc.poll() is None:
            self.proc.send_signal(signal.SIGTERM)
            try:
                self.proc.wait(timeout=8)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(timeout=5)
        self.proc = None
        if self._log_handle is not None:
            self._log_handle.close()
            self._log_handle = None

    def bin(self, name: str) -> Path:
        return self.bin_dir / name

    def log_tail(self, limit: int = 80) -> str:
        return _tail(self.log_path, limit)

    def cleanup(self) -> None:
        self.stop()
        shutil.rmtree(self.work_root, ignore_errors=True)


@dataclass
class Case:
    id: str
    title: str
    requirements: tuple[str, ...]
    fn: Callable[["CaseContext"], list[str]]
    description: str = ""


@dataclass
class CaseResult:
    id: str
    title: str
    requirements: list[str]
    description: str
    status: str
    duration_ms: int
    evidence: list[str] = field(default_factory=list)
    error: str = ""
    traceback: str = ""


class CaseContext:
    def __init__(self, repo_root: Path, server: ServerFixture, http: HTTP):
        self.repo_root = repo_root
        self.server = server
        self.http = http
        self.token = TOKEN

    def evidence(self, message: str) -> None:
        # The runner captures this through the case's return list; helper kept
        # for readability in case bodies.
        pass

    def cli(self, args: list[str], env_extra: dict[str, str] | None = None, timeout: float = 30) -> subprocess.CompletedProcess[str]:
        env = dict(os.environ)
        env.update({"ACP_PROD_API_URL": self.server.base_url, "ACP_PROD_TOKEN": self.token})
        if env_extra:
            env.update(env_extra)
        return subprocess.run(
            [str(self.server.bin("acp"))] + args,
            cwd=self.repo_root,
            env=env,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=timeout,
        )

    def mcp(self, args: list[str], stdin: str, timeout: float = 30) -> subprocess.CompletedProcess[str]:
        env = dict(os.environ)
        env.update({"ACP_PROD_MCP_TOKEN": self.token})
        return subprocess.run(
            [str(self.server.bin("acp-mcp"))] + args,
            cwd=self.repo_root,
            env=env,
            input=stdin,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=timeout,
        )

    def start_mcp_http(self) -> tuple[subprocess.Popen[bytes], int]:
        port = free_port()
        env = dict(os.environ)
        env.update({"ACP_PROD_MCP_TOKEN": self.token})
        proc = subprocess.Popen(
            [
                str(self.server.bin("acp-mcp")),
                "--spec", str(self.repo_root / "contracts" / "openapi.yaml"),
                "--url", self.server.base_url,
                "--http", f"127.0.0.1:{port}",
            ],
            cwd=self.repo_root,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        healthy = wait_until(lambda: _tcp_open(port), timeout=10)
        if not healthy:
            proc.kill()
            raise RuntimeError("acp-mcp --http did not listen")
        return proc, port


def _tcp_open(port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.settimeout(0.5)
        return s.connect_ex(("127.0.0.1", port)) == 0


def run_case(case: Case, ctx: CaseContext) -> CaseResult:
    started = time.monotonic()
    evidence: list[str] = []
    try:
        evidence = case.fn(ctx) or []
        status = "PASS"
        error = ""
        tb = ""
    except Exception as exc:  # noqa: BLE001 - report all failures, including assertions
        status = "FAIL"
        error = f"{type(exc).__name__}: {exc}"
        tb = traceback.format_exc()
        evidence = []
    elapsed = int((time.monotonic() - started) * 1000)
    return CaseResult(
        id=case.id,
        title=case.title,
        requirements=list(case.requirements),
        description=case.description,
        status=status,
        duration_ms=elapsed,
        evidence=evidence,
        error=error,
        traceback=tb,
    )
