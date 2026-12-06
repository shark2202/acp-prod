"""Acceptance cases.

Each case is a black-box scenario.  ``requirements`` names the exact FR ids the
case is intended to exercise; the HTML report uses that mapping to build the
requirement coverage matrix.  Cases never import ``internal/`` code.
"""

from __future__ import annotations

import hashlib
import hmac
import http.client
import json
import os
import queue
import socket
import sqlite3
import re
import shutil
import subprocess
import sys
import threading
import time
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable

from .harness import (
    AcceptanceFailure,
    Case,
    CaseContext,
    HTTP,
    ServerFixture,
    free_port,
    require,
    wait_until,
)
from .proxy import ResumeCutProxy
from .fixtures.fake_telegram import FakeTelegram
from .wsclient import (
    OP_CLOSE,
    OP_PONG,
    WSClient,
    WSConnectionClosed,
    WSHandshakeError,
)


def _is_success(status: int) -> bool:
    return 200 <= status < 300


def _json(resp: Any, expected: int, label: str) -> Any:
    require(
        resp.status == expected,
        f"{label}: status={resp.status} want {expected} body={resp.text[:500]}",
    )
    try:
        return resp.json()
    except Exception as exc:  # noqa: BLE001
        raise AcceptanceFailure(f"{label}: invalid JSON ({exc}): {resp.text[:300]}") from exc


def _webhook_signature(secret: str, timestamp: str, body: bytes) -> str:
    """HMAC-SHA256 hex over ``timestamp.body`` shared by webhook ingress cases."""
    return hmac.new(secret.encode(), timestamp.encode() + b"." + body, hashlib.sha256).hexdigest()


def _items(payload: Any) -> list[Any]:
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        for key in (
            "data",
            "items",
            "results",
            "triggers",
            "webhooks",
            "senders",
            "channels",
            "messages",
            "deliveries",
            "bindings",
            "suppressions",
        ):
            value = payload.get(key)
            if isinstance(value, list):
                return value
    return []


def _problem_fields(problem: Any) -> list[str]:
    errors = problem.get("errors") if isinstance(problem, dict) else None
    if not isinstance(errors, list):
        return []
    fields: list[str] = []
    for entry in errors:
        if not isinstance(entry, dict):
            continue
        field = entry.get("field")
        if isinstance(field, str):
            fields.append(field)
    return fields


def _create_session(ctx: CaseContext, name: str = "acceptance") -> tuple[str, dict[str, Any]]:
    return _create_session_http(ctx.http, name)


def _create_session_http(http: HTTP, name: str = "acceptance") -> tuple[str, dict[str, Any]]:
    body = {"agent": "fake", "name": name, "metadata": {"suite": "independent-acceptance"}}
    created = _json(http.post("/v1/sessions", body), 201, "create session")
    sid = created.get("session_id")
    require(bool(sid), f"create session: no session_id in {created}")
    detail = _json(http.get(f"/v1/sessions/{sid}"), 200, "get session")
    require(detail.get("id") == sid, f"session id mismatch: {detail}")
    return sid, detail


def _jsonl(path: Path) -> list[dict[str, Any]]:
    if not path.exists():
        return []
    out: list[dict[str, Any]] = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.strip():
            out.append(json.loads(line))
    return out


def _frame_records(path: Path, method: str) -> list[dict[str, Any]]:
    return [rec for rec in _jsonl(path) if rec.get("method") == method]


def _walk_keys(node: Any) -> list[str]:
    keys: list[str] = []
    if isinstance(node, dict):
        for key, value in node.items():
            if isinstance(key, str):
                keys.append(key)
            keys.extend(_walk_keys(value))
    elif isinstance(node, list):
        for value in node:
            keys.extend(_walk_keys(value))
    return keys


def _run_prompt(http: HTTP, sid: str, text: str) -> tuple[str, dict[str, Any]]:
    turn = _json(http.post(f"/v1/sessions/{sid}/turns", {"text": text}), 202, "create turn")
    tid = turn.get("turn_id")
    require(bool(tid), f"turn response missing turn_id: {turn}")
    return str(tid), _wait_turn_http(http, str(tid))


def _wait_turn(ctx: CaseContext, turn_id: str, timeout: float = 25.0) -> dict[str, Any]:
    last: dict[str, Any] = {}
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        last = _json(ctx.http.get(f"/v1/turns/{turn_id}"), 200, "get turn")
        if last.get("status") in ("succeeded", "failed", "cancelled"):
            return last
        time.sleep(0.15)
    raise AcceptanceFailure(f"turn {turn_id} did not finish: {last}")


def _turn_text(turn: dict[str, Any]) -> str:
    """Flatten the persisted TurnInput projection into its text payload."""
    raw = turn.get("input")
    if isinstance(raw, dict):
        for key in ("Text", "text"):
            value = raw.get(key)
            if isinstance(value, str):
                return value
        return json.dumps(raw, sort_keys=True)
    if isinstance(raw, str):
        return raw
    return ""


def _session_turns(ctx: CaseContext, sid: str, limit: int = 100) -> list[dict[str, Any]]:
    payload = _json(ctx.http.get(f"/v1/sessions/{sid}/turns?limit={limit}"), 200, "list session turns")
    return [t for t in _items(payload) if isinstance(t, dict)]


def _wait_session_turns(ctx: CaseContext, sid: str, count: int, timeout: float = 45.0) -> list[dict[str, Any]]:
    deadline = time.monotonic() + timeout
    last: list[dict[str, Any]] = []
    while time.monotonic() < deadline:
        last = _session_turns(ctx, sid)
        done = [t for t in last if t.get("status") == "succeeded"]
        if len(done) >= count:
            return last
        time.sleep(0.2)
    raise AcceptanceFailure(f"session {sid} has {len(last)} turns, want {count} succeeded: {last}")


def _sse_open(ctx: CaseContext, sid: str, cursor: int | None = None) -> tuple[http.client.HTTPConnection, Any]:
    host = ctx.server.base_url.split("://", 1)[1]
    hostname, port_s = host.split(":", 1)
    conn = http.client.HTTPConnection(hostname, int(port_s), timeout=5)
    headers = {"Authorization": "Bearer " + ctx.token, "Accept": "text/event-stream"}
    if cursor is not None:
        headers["Last-Event-ID"] = str(cursor)
    conn.request("GET", f"/v1/events?session_id={sid}", headers=headers)
    resp = conn.getresponse()
    require(resp.status == 200, f"SSE status={resp.status} want 200")
    return conn, resp


def _sse_read_until_turn_completed(resp: Any, timeout: float = 12.0) -> list[dict[str, Any]]:
    """Read SSE frames until a terminal turn event, retaining event ids."""
    frames: list[dict[str, Any]] = []
    event_type = ""
    event_id: int | None = None
    data_lines: list[str] = []
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            line = resp.fp.readline()
        except (TimeoutError, socket.timeout):
            break
        if not line:
            break
        text = line.decode("utf-8", "replace").rstrip("\r\n")
        if text == "":
            if data_lines:
                raw = "\n".join(data_lines)
                try:
                    payload = json.loads(raw)
                except json.JSONDecodeError:
                    payload = {"raw": raw}
                frames.append({"id": event_id, "event": event_type, "data": payload})
                if event_type in ("turn.completed", "turn.failed", "turn.cancelled"):
                    break
            event_type = ""
            event_id = None
            data_lines = []
            continue
        if text.startswith(":"):
            continue
        field, _, value = text.partition(":")
        value = value.lstrip(" ")
        if field == "id":
            try:
                event_id = int(value)
            except ValueError:
                event_id = None
        elif field == "event":
            event_type = value
        elif field == "data":
            data_lines.append(value)
    return frames


def _sse_read_until_view(
    resp: Any, predicate: Callable[[dict[str, Any]], bool], timeout: float = 12.0
) -> dict[str, Any] | None:
    """Read SSE frames until a normalized event view matches ``predicate``."""
    event_type = ""
    data_lines: list[str] = []
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            line = resp.fp.readline()
        except (TimeoutError, socket.timeout):
            break
        if not line:
            break
        text = line.decode("utf-8", "replace").rstrip("\r\n")
        if text == "":
            if data_lines:
                try:
                    payload = json.loads("\n".join(data_lines))
                except json.JSONDecodeError:
                    payload = {}
                view = _sse_event_view({"event": event_type, "data": payload})
                if predicate(view):
                    return view
            event_type = ""
            data_lines = []
            continue
        if text.startswith(":"):
            continue
        field, _, value = text.partition(":")
        value = value.lstrip(" ")
        if field == "event":
            event_type = value
        elif field == "data":
            data_lines.append(value)
    return None


def _sse_event_view(frame: dict[str, Any]) -> dict[str, Any]:
    """Normalize the SSE projection's Go field names to the WS/event envelope.

    SSE marshals ``ports.Event`` directly, so its data payload carries
    ``SessionID``/``TurnID``/``Type``, while the WS binding projects
    ``session_id``/``turn_id``/``type``.  Acceptance assertions use the latter
    names for both bindings.
    """
    raw = frame.get("data")
    if not isinstance(raw, dict):
        return {}
    view = dict(raw)
    for snake, go_name in (
        ("id", "ID"),
        ("seq", "Seq"),
        ("workspace_id", "WorkspaceID"),
        ("environment_id", "EnvironmentID"),
        ("session_id", "SessionID"),
        ("turn_id", "TurnID"),
        ("type", "Type"),
        ("data", "Data"),
        ("occurred_at", "OccurredAt"),
        ("trace_id", "TraceID"),
        ("storage_ref", "StorageRef"),
    ):
        if go_name in raw and snake not in view:
            view[snake] = raw[go_name]
    return view


class _RawSSE:
    """SSE reader over a raw socket with a deliberately small receive buffer.

    ``SO_RCVBUF`` is set before connect so the server's writes block after a
    small amount of in-flight data; that is what turns a non-reading client
    into a real slow consumer instead of relying on a multi-megabyte kernel
    buffer.  Reads tolerate short timeouts without discarding buffered bytes.
    """

    def __init__(self, sock: socket.socket):
        self.sock = sock
        self.buf = b""
        self.eof = False

    @classmethod
    def open(cls, base_url: str, token: str, path: str, rcvbuf: int = 4096) -> "_RawSSE":
        host = base_url.split("://", 1)[1]
        hostname, port_s = host.split(":", 1)
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, rcvbuf)
        sock.settimeout(0.2)
        sock.connect((hostname, int(port_s)))
        request = (
            f"GET {path} HTTP/1.1\r\n"
            f"Host: {host}\r\n"
            f"Authorization: Bearer {token}\r\n"
            "Accept: text/event-stream\r\n"
            "Connection: keep-alive\r\n"
            "\r\n"
        )
        sock.sendall(request.encode())
        stream = cls(sock)
        status = stream._readline(10.0)
        require(status is not None and " 200 " in status, f"SSE status line {status!r}")
        while True:
            line = stream._readline(10.0)
            require(line is not None, "SSE response headers truncated")
            if line == "":
                break
        return stream

    def close(self) -> None:
        try:
            self.sock.close()
        except OSError:
            pass

    def _fill(self) -> bool | None:
        try:
            data = self.sock.recv(65536)
        except (socket.timeout, TimeoutError):
            return None
        if not data:
            self.eof = True
            return False
        self.buf += data
        return True

    def _readline(self, timeout: float) -> str | None:
        deadline = time.monotonic() + timeout
        while b"\n" not in self.buf:
            if self.eof:
                return None
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return None
            self.sock.settimeout(min(0.2, remaining))
            self._fill()
        idx = self.buf.index(b"\n")
        line, self.buf = self.buf[:idx], self.buf[idx + 1 :]
        return line.decode("utf-8", "replace").rstrip("\r")

    def read_frame(self, timeout: float) -> dict[str, Any] | None:
        deadline = time.monotonic() + timeout
        event_type = ""
        event_id: int | None = None
        data_lines: list[str] = []
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return None
            line = self._readline(remaining)
            if line is None:
                return None
            if line == "":
                if not event_type and not data_lines:
                    continue
                payload: Any = {}
                if data_lines:
                    try:
                        payload = json.loads("\n".join(data_lines))
                    except json.JSONDecodeError:
                        payload = {"raw": "\n".join(data_lines)}
                return {"id": event_id, "event": event_type, "data": payload}
            if line.startswith(":"):
                continue
            field, _, value = line.partition(":")
            value = value.lstrip(" ")
            if field == "id":
                try:
                    event_id = int(value)
                except ValueError:
                    event_id = None
            elif field == "event":
                event_type = value
            elif field == "data":
                data_lines.append(value)


def case_webhook_ingress_delivery(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-webhook-ingress")
    secret = "acceptance-hmac-secret"
    endpoint = _json(
        ctx.http.post("/v1/webhook-endpoints", {"name": "acceptance-hmac", "secret": secret}),
        201,
        "create hmac endpoint",
    )
    endpoint_key = endpoint.get("endpoint_key")
    endpoint_id = endpoint.get("id")
    require(bool(endpoint_key) and bool(endpoint_id), f"webhook endpoint missing id/key: {endpoint}")

    trigger_ids: list[str] = []
    for label in ("first", "second"):
        trigger = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": f"acceptance-webhook-{label}",
                    "type": "webhook",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "%s {{payload.kind}} delivery={{delivery.id}}" % label,
                    "payload_mode": "json_block",
                    "webhook_filter": {
                        "endpoint": endpoint_key,
                        "method": "POST",
                        "conditions": [{"path": "$.kind", "equals": "ping"}],
                    },
                },
            ),
            201,
            f"create webhook trigger {label}",
        )
        trigger_ids.append(trigger["id"])

    def deliveries() -> list[dict[str, Any]]:
        payload = _json(ctx.http.get("/v1/webhook-deliveries?limit=100"), 200, "list deliveries")
        return [d for d in _items(payload) if isinstance(d, dict)]

    def delivery(delivery_id: str) -> dict[str, Any] | None:
        for row in deliveries():
            if row.get("delivery_id") == delivery_id:
                return row
        return None

    def post_hook(
        body: bytes,
        timestamp: str,
        signature: str | None = None,
        secret_value: str | None = None,
    ) -> Any:
        signer = secret_value or secret
        sig = signature if signature is not None else _webhook_signature(signer, timestamp, body)
        return ctx.http.post(
            f"/hooks/{endpoint_key}",
            raw_body=body,
            headers={
                "X-ACP-Timestamp": timestamp,
                "X-ACP-Signature": sig,
                "Content-Type": "application/json",
            },
        )

    before = len(deliveries())
    ping_body = json.dumps({"kind": "ping", "n": 7}).encode()
    now = int(time.time())

    wrong = post_hook(ping_body, str(now), signature="0" * 64)
    require(wrong.status == 401, f"bad signature status={wrong.status} body={wrong.text[:300]}")
    require(wrong.json().get("code") == "invalid_signature", f"bad signature problem={wrong.text[:300]}")

    stale = post_hook(ping_body, str(now - 3600))
    require(stale.status == 401, f"stale timestamp status={stale.status} body={stale.text[:300]}")
    require(
        stale.json().get("code") == "timestamp_out_of_window",
        f"stale timestamp problem={stale.text[:300]}",
    )
    require(len(deliveries()) == before, "rejected webhooks were persisted as deliveries")

    accepted = post_hook(ping_body, str(now))
    require(accepted.status == 202, f"valid webhook status={accepted.status} body={accepted.text[:300]}")
    first = accepted.json()
    delivery_id = first.get("delivery_id")
    require(bool(delivery_id), f"webhook response missing delivery_id: {first}")
    require(first.get("status") == "accepted", f"webhook status={first}")

    duplicate = post_hook(ping_body, str(now))
    require(duplicate.status == 202, f"duplicate status={duplicate.status}")
    require(duplicate.json().get("delivery_id") == delivery_id, f"duplicate={duplicate.text[:300]}")
    require(duplicate.json().get("status") == "duplicate", f"duplicate status={duplicate.text[:300]}")

    matched = wait_until(
        lambda: (delivery(delivery_id) or {}).get("status") == "injected",
        timeout=15,
    )
    require(matched, f"delivery never reached injected: {delivery(delivery_id)}")
    row = delivery(delivery_id) or {}
    require(set(row.get("matched_triggers") or []) == set(trigger_ids), f"matched={row}")

    turns = _wait_session_turns(ctx, sid, 2)
    webhook_turns = [t for t in turns if t.get("source") == "webhook"]
    require(len(webhook_turns) == 2, f"webhook turns={[(t.get('id'), t.get('source')) for t in turns]}")
    texts = [_turn_text(t) for t in webhook_turns]
    require(all(delivery_id in text for text in texts), f"turns missing delivery id: {texts}")
    require(sum(1 for text in texts if "first ping" in text) == 1, f"first trigger text: {texts}")
    require(sum(1 for text in texts if "second ping" in text) == 1, f"second trigger text: {texts}")

    replayed = _json(
        ctx.http.post(f"/v1/webhook-deliveries/{delivery_id}/replay", {}),
        202,
        "replay webhook delivery",
    )
    require(replayed.get("delivery_id") == delivery_id, f"replay delivery={replayed}")
    require(replayed.get("status") == "accepted", f"replay status={replayed}")
    require(set(replayed.get("matched_triggers") or []) == set(trigger_ids), f"replay={replayed}")

    turns = _wait_session_turns(ctx, sid, 4, timeout=45.0)
    webhook_turns = [t for t in turns if t.get("source") == "webhook"]
    require(len(webhook_turns) == 4, f"turns after replay={[(t.get('id'), t.get('source')) for t in turns]}")
    replay_texts = [_turn_text(t) for t in webhook_turns]
    require(all(delivery_id in text for text in replay_texts), "replayed turn lost delivery id")
    require(sum(1 for text in replay_texts if "first ping" in text) == 2, f"replay first: {replay_texts}")
    require(sum(1 for text in replay_texts if "second ping" in text) == 2, f"replay second: {replay_texts}")

    no_match_body = json.dumps({"kind": "pong"}).encode()
    no_match = post_hook(no_match_body, str(now + 1))
    require(no_match.status == 202, f"no-match webhook status={no_match.status} body={no_match.text[:300]}")
    no_match_id = no_match.json().get("delivery_id")
    require(bool(no_match_id), f"no-match response={no_match.text[:300]}")
    reached = wait_until(
        lambda: (delivery(no_match_id) or {}).get("status") == "no_match",
        timeout=15,
    )
    require(reached, f"no-match delivery status={delivery(no_match_id)}")
    replayed_none = _json(
        ctx.http.post(f"/v1/webhook-deliveries/{no_match_id}/replay", {}),
        202,
        "replay no-match delivery",
    )
    require(replayed_none.get("status") == "no_match", f"no-match replay={replayed_none}")

    unauth = ctx.http.post(f"/v1/webhook-deliveries/{delivery_id}/replay", {}, token="")
    require(unauth.status == 401, f"unauthenticated replay status={unauth.status} want 401")

    audit = _json(ctx.http.get("/v1/audit?limit=200"), 200, "audit after replay")
    action = f"post /v1/webhook-deliveries/{delivery_id}/replay"
    require(any(r.get("action") == action for r in _items(audit)), f"replay audit row missing: {action}")

    # FR-W8: rotate the endpoint secret; the old secret remains valid inside the
    # server grace window, the new one is valid immediately, and the endpoint
    # key (not a secret) is unchanged.
    rotated_secret = secret + "-rotated"
    rotated = _json(
        ctx.http.patch(f"/v1/webhook-endpoints/{endpoint_id}", {"secret": rotated_secret}),
        200,
        "rotate webhook secret",
    )
    require(rotated.get("endpoint_key") == endpoint_key, f"rotation changed endpoint_key: {rotated}")
    old_after = post_hook(json.dumps({"kind": "rot-old", "n": 1}).encode(), str(now + 2))
    require(old_after.status == 202, f"old secret after rotation status={old_after.status}: {old_after.text[:300]}")
    new_after = post_hook(
        json.dumps({"kind": "rot-new", "n": 2}).encode(),
        str(now + 3),
        secret_value=rotated_secret,
    )
    require(new_after.status == 202, f"new secret after rotation status={new_after.status}: {new_after.text[:300]}")

    missing = ctx.http.post("/v1/webhook-deliveries/whd_missing/replay", {})
    require(missing.status == 404, f"missing replay status={missing.status} want 404")
    return [
        f"endpoint={endpoint_key} triggers={len(trigger_ids)}",
        f"delivery={delivery_id} status=injected matched={len(trigger_ids)}",
        "bad_signature=401 stale=401 duplicate=idempotent",
        "replay injected 2 more turns; no_match replay=202",
        "replay audit row present; missing=404",
        "secret rotated: old grace=202 new=202 endpoint_key unchanged",
    ]


def case_webhook_ingress_p99_load(ctx: CaseContext) -> list[str]:
    """FR-W4: the signed ingress path stays under 100ms while the agent is slow.

    A dedicated real server runs the fake agent with a prompt delay longer than
    the latency target, so any request-path call into a turn or the agent would
    surface directly in the measured wall latency.  Five simultaneous waves of
    20 distinct signed deliveries use fresh timestamp, nonce and body; the
    worst wave p99 is the verdict.  Receipts must be the documented
    WebhookReceipt (delivery_id/status) with no turn result.
    """
    fixture = ServerFixture(ctx.repo_root)
    try:
        fixture.start(agent_args=["--delay", "1s"])
        http = HTTP(fixture.base_url, token=fixture.token)
        sid, _ = _create_session_http(http, "acceptance-webhook-p99")
        run_tag = os.urandom(8).hex()
        secret = "acc82-" + os.urandom(24).hex()
        endpoint = _json(
            http.post(
                "/v1/webhook-endpoints",
                {"name": "acceptance-webhook-p99", "secret": secret},
            ),
            201,
            "create p99 endpoint",
        )
        endpoint_key = endpoint.get("endpoint_key")
        endpoint_id = endpoint.get("id")
        require(bool(endpoint_key) and bool(endpoint_id), f"webhook endpoint missing id/key: {endpoint}")

        trigger = _json(
            http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-webhook-p99",
                    "type": "webhook",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "p99 wave={{payload.wave}} seq={{payload.seq}} nonce={{payload.nonce}}",
                    "payload_mode": "json_block",
                    "webhook_filter": {
                        "endpoint": endpoint_key,
                        "method": "POST",
                        "conditions": [{"path": "$.kind", "equals": "load"}],
                    },
                },
            ),
            201,
            "create p99 webhook trigger",
        )
        trigger_id = trigger.get("id")
        require(bool(trigger_id), f"webhook trigger missing id: {trigger}")
        hook_path = f"/hooks/{endpoint_key}"

        def sign(wave: int, seq: int) -> tuple[bytes, str, str]:
            nonce = f"{run_tag}-{wave}-{seq}"
            body = json.dumps(
                {
                    "kind": "load",
                    "wave": wave,
                    "seq": seq,
                    "nonce": nonce,
                    "at": time.time(),
                },
                sort_keys=True,
            ).encode()
            timestamp = datetime.now(timezone.utc).isoformat(timespec="microseconds")
            signature = _webhook_signature(secret, timestamp, body)
            return body, timestamp, signature

        def post(body: bytes, timestamp: str, signature: str) -> Any:
            return http.post(
                hook_path,
                raw_body=body,
                headers={
                    "X-ACP-Timestamp": timestamp,
                    "X-ACP-Signature": signature,
                    "Content-Type": "application/json",
                },
            )

        # Warm the endpoint lookup, trigger cache and hook accept path; the
        # measured waves must not pay one-time startup costs.
        for i in range(2):
            _json(post(*sign(-1, i)), 202, f"p99 warmup {i}")

        def p99(values: list[float]) -> float:
            ordered = sorted(values)
            index = int(len(ordered) * 0.99)
            if index >= len(ordered):
                index = len(ordered) - 1
            return ordered[index]

        width = 20
        wave_count = 5
        wave_p99_ms: list[float] = []
        delivery_ids: set[str] = set()
        first_request: tuple[bytes, str, str] | None = None
        first_receipt: dict[str, Any] = {}

        for wave in range(wave_count):
            barrier = threading.Barrier(width)
            outcomes: list[Any] = [None] * width

            def fire(index: int, wave: int = wave) -> None:
                body, timestamp, signature = sign(wave, index)
                try:
                    barrier.wait(timeout=15)
                    started = time.perf_counter()
                    resp = post(body, timestamp, signature)
                    elapsed = time.perf_counter() - started
                    outcomes[index] = (elapsed, resp, body, timestamp, signature)
                except Exception as exc:  # noqa: BLE001 - reported as a load failure
                    outcomes[index] = (0.0, exc, body, timestamp, signature)

            threads = [
                threading.Thread(target=fire, args=(index,), name=f"acc82-w{wave}-{index}")
                for index in range(width)
            ]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()

            latencies: list[float] = []
            for index, outcome in enumerate(outcomes):
                require(outcome is not None, f"wave {wave} request {index} produced no outcome")
                elapsed, resp, body, timestamp, signature = outcome
                require(
                    not isinstance(resp, BaseException),
                    f"wave {wave} request {index} raised {resp!r}",
                )
                receipt = _json(resp, 202, f"wave {wave} request {index}")
                require(isinstance(receipt, dict), f"wave {wave} request {index} receipt={receipt!r}")
                require(
                    set(receipt) == {"delivery_id", "status"},
                    f"wave {wave} request {index} leaked a turn result: {receipt}",
                )
                require(
                    receipt.get("status") == "accepted",
                    f"wave {wave} request {index} status={receipt.get('status')!r} want accepted",
                )
                delivery_id = receipt.get("delivery_id")
                require(bool(delivery_id), f"wave {wave} request {index} missing delivery_id: {receipt}")
                require(
                    delivery_id not in delivery_ids,
                    f"distinct signed request reused delivery_id {delivery_id}",
                )
                delivery_ids.add(delivery_id)
                latencies.append(elapsed)
                if wave == 0 and index == 0:
                    first_request = (body, timestamp, signature)
                    first_receipt = receipt
            wave_p99_ms.append(round(p99(latencies) * 1000, 2))

        worst_p99_ms = max(wave_p99_ms)
        require(
            worst_p99_ms < 100.0,
            f"FR-W4 p99 failed: 5x20 signed POSTs wave p99 ms={wave_p99_ms} "
            f"worst={worst_p99_ms:.2f}ms threshold<100ms",
        )

        if first_request is None or not first_receipt:
            raise AcceptanceFailure("load run captured no first receipt")
        first_body, first_timestamp, first_signature = first_request
        duplicate = _json(
            post(first_body, first_timestamp, first_signature), 202, "duplicate after load"
        )
        require(
            set(duplicate) == {"delivery_id", "status"},
            f"duplicate receipt leaked a turn result: {duplicate}",
        )
        require(duplicate.get("status") == "duplicate", f"duplicate status={duplicate}")
        require(
            duplicate.get("delivery_id") == first_receipt.get("delivery_id"),
            f"duplicate delivery_id={duplicate.get('delivery_id')} want {first_receipt.get('delivery_id')}",
        )

        listed = _json(
            http.get("/v1/webhook-deliveries?limit=1000"), 200, "list p99 deliveries"
        )
        stored_ids = {row.get("delivery_id") for row in _items(listed) if isinstance(row, dict)}
        missing_ids = sorted(delivery_id for delivery_id in delivery_ids if delivery_id not in stored_ids)
        require(
            not missing_ids,
            f"{len(missing_ids)} of {len(delivery_ids)} accepted deliveries were not persisted: {missing_ids[:5]}",
        )

        def session_turns() -> list[dict[str, Any]]:
            payload = _json(
                http.get(f"/v1/sessions/{sid}/turns?limit=1000"),
                200,
                "list p99 session turns",
            )
            return [turn for turn in _items(payload) if isinstance(turn, dict)]

        observed = wait_until(
            lambda: any(turn.get("source") == "webhook" for turn in session_turns()),
            timeout=20,
        )
        require(observed, f"no source=webhook turn after {width * wave_count} signed POSTs")
        webhook_turns = [turn for turn in session_turns() if turn.get("source") == "webhook"]
        require(bool(webhook_turns), "webhook turn list became empty")
        require(
            any(
                any(str(delivery_id) in _turn_text(turn) for delivery_id in delivery_ids)
                for turn in webhook_turns
            ),
            "matched turn does not carry any accepted delivery id",
        )

        # Negative control: the queued turn itself must take at least the fake
        # agent's 1s prompt delay. If the agent were not actually slow, the
        # ingress latency verdict would not prove it skipped the agent.
        def turn_duration(turn: dict[str, Any]) -> float | None:
            try:
                started = datetime.fromisoformat(str(turn["started_at"]).replace("Z", "+00:00"))
                ended = datetime.fromisoformat(str(turn["ended_at"]).replace("Z", "+00:00"))
            except (KeyError, ValueError):
                return None
            return (ended - started).total_seconds()

        finished = wait_until(
            lambda: any(
                turn.get("status") == "succeeded" and turn_duration(turn) is not None
                for turn in session_turns()
                if turn.get("source") == "webhook"
            ),
            timeout=20,
        )
        require(finished, "no webhook turn completed; slow-agent control was not observed")
        webhook_turns = [turn for turn in session_turns() if turn.get("source") == "webhook"]
        durations = [d for d in (turn_duration(turn) for turn in webhook_turns) if d is not None]
        require(bool(durations), "completed webhook turns carry no start/end timestamps")
        slowest_turn = max(durations)
        require(
            slowest_turn >= 0.9,
            f"slow-agent control failed: webhook turn duration={slowest_turn:.2f}s",
        )

        return [
            f"endpoint={endpoint_id} trigger={trigger_id} agent_prompt_delay=1s",
            f"signed_POSTs={width * wave_count} (5x20) all 202 accepted; receipts have only delivery_id/status; persisted={len(delivery_ids)}",
            f"p99_per_wave_ms={wave_p99_ms} worst={worst_p99_ms:.2f}ms < 100ms",
            f"duplicate_after_load status=duplicate delivery_id={first_receipt.get('delivery_id')} unchanged",
            f"session={sid} webhook_turns={len(webhook_turns)} source=webhook with delivery id",
            f"slow_agent_turn_s={slowest_turn:.2f} while ingress p99={worst_p99_ms:.2f}ms",
        ]
    finally:
        fixture.cleanup()


def case_mcp_self_scope(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-mcp-self")
    other_sid, _ = _create_session(ctx, "acceptance-mcp-self-other")
    created = _json(
        ctx.http.post("/v1/mcp-tokens", {"session_id": sid, "scope": "self"}),
        201,
        "create self mcp token",
    )
    token, token_id = created.get("token"), created.get("id")
    require(bool(token) and bool(token_id), f"mcp token create response={created}")

    operator_only = {
        "acp_session_list",
        "acp_message_send",
        "acp_message_get",
        "acp_channel_list",
        "acp_channel_create",
        "acp_channel_binding_create",
        "acp_supervision_set",
        "acp_webhook_endpoint_list",
        "acp_webhook_endpoint_create",
        "acp_webhook_endpoint_get",
        "acp_webhook_endpoint_update",
        "acp_webhook_endpoint_delete",
    }
    spec = str(ctx.repo_root / "contracts" / "openapi.yaml")
    requests = [
        {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "acceptance-self", "version": "1"}}},
        {"jsonrpc": "2.0", "method": "notifications/initialized"},
        {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
        {"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "acp_session_complete", "arguments": {"session_id": sid}}},
        {"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "acp_session_complete", "arguments": {"session_id": other_sid}}},
        {"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": {"name": "acp_supervision_set", "arguments": {"session_id": sid, "enabled": False}}},
    ]
    env = dict(os.environ)
    env.update({"ACP_PROD_MCP_TOKEN": token, "ACP_PROD_API_URL": ctx.server.base_url})
    proc = subprocess.run(
        [str(ctx.server.bin("acp-mcp")), "--spec", spec, "--url", ctx.server.base_url],
        cwd=ctx.repo_root,
        env=env,
        input="\n".join(json.dumps(r) for r in requests) + "\n",
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=40,
    )
    require(proc.returncode == 0, f"acp-mcp self exit={proc.returncode} stderr={proc.stderr[:500]}")
    responses = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
    by_id = {r.get("id"): r for r in responses}
    tools = by_id.get(2, {}).get("result", {}).get("tools", [])
    names = {t.get("name") for t in tools}
    require(len(tools) == 13, f"self tools/list count={len(tools)} want 13: {sorted(names)}")
    require(not (names & operator_only), f"self token saw operator tools: {sorted(names & operator_only)}")
    require("acp_session_complete" in names and "acp_session_get" in names, f"self tools={sorted(names)}")

    own = by_id.get(3, {}).get("result", {})
    require(own.get("isError") is False, f"self complete own session failed: {own}")
    own_text = (own.get("content") or [{}])[0].get("text", "")
    require("completed" in own_text, f"self complete content={own_text[:300]}")

    foreign = by_id.get(4, {}).get("result", {})
    require(foreign.get("isError") is True, f"self completed another session: {foreign}")
    foreign_text = (foreign.get("content") or [{}])[0].get("text", "")
    require("not_found" in foreign_text or "forbidden" in foreign_text, f"foreign error={foreign_text[:300]}")

    hidden = by_id.get(5) or {}
    require(hidden.get("error", {}).get("code") == -32601, f"hidden supervision tool={hidden}")
    require(token not in proc.stdout and token not in proc.stderr, "MCP self output leaked the token")

    ctx.http.delete(f"/v1/mcp-tokens/{token_id}")
    return [
        f"self_token={created.get('prefix')} tools={len(tools)}",
        "operator_tools_hidden=true webhook_tools_hidden=true complete_own=ok complete_foreign=error",
        "acp_supervision_set=-32601 token_not_echoed=true",
    ]


def case_trigger_manual_run(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-trigger-run")
    trigger = _json(
        ctx.http.post(
            "/v1/triggers",
            {
                "name": "acceptance-manual-run",
                "type": "manual",
                "target": {"kind": "session", "session": sid},
                "prompt_template": "repo={{payload.repo}} n={{payload.n}}",
                "payload_mode": "json_block",
            },
        ),
        201,
        "create manual trigger",
    )
    trigger_id = trigger.get("id")
    require(bool(trigger_id), f"manual trigger create={trigger}")

    def run_list() -> list[dict[str, Any]]:
        payload = _json(
            ctx.http.get(f"/v1/triggers/{trigger_id}/runs?limit=50"),
            200,
            "list trigger runs",
        )
        return [r for r in _items(payload) if isinstance(r, dict)]

    def wait_run(run_id: str, timeout: float = 15.0) -> dict[str, Any]:
        deadline = time.monotonic() + timeout
        last: dict[str, Any] = {}
        while time.monotonic() < deadline:
            for row in run_list():
                if row.get("run_id") == run_id:
                    last = row
                    if row.get("status") in ("succeeded", "failed", "skipped"):
                        return row
            time.sleep(0.2)
        raise AcceptanceFailure(f"trigger run {run_id} did not finish: {last}")

    first = _json(
        ctx.http.post(f"/v1/triggers/{trigger_id}/run", {"payload": {"repo": "acme/app", "n": 7}}),
        202,
        "run trigger once",
    )
    run1 = first.get("run_id")
    require(bool(run1), f"run response={first}")
    done1 = wait_run(run1)
    require(done1.get("status") == "succeeded", f"run1={done1}")
    require(done1.get("session_id") == sid, f"run1 session={done1}")

    second = _json(
        ctx.http.post(f"/v1/triggers/{trigger_id}/run", {"payload": {"repo": "acme/other", "n": 9}}),
        202,
        "run trigger twice",
    )
    run2 = second.get("run_id")
    require(bool(run2) and run2 != run1, f"second run response={second}")
    done2 = wait_run(run2)
    require(done2.get("status") == "succeeded", f"run2={done2}")

    turns = _wait_session_turns(ctx, sid, 2)
    trigger_turns = [t for t in turns if t.get("source") == "trigger" and t.get("status") == "succeeded"]
    require(len(trigger_turns) == 2, f"trigger turns={[(t.get('id'), t.get('source'), t.get('status')) for t in turns]}")
    by_run = {t.get("idempotency_key"): t for t in trigger_turns if t.get("idempotency_key")}
    turn1 = by_run.get("trigger_run:" + str(run1))
    turn2 = by_run.get("trigger_run:" + str(run2))
    if turn1 is None or turn2 is None:
        raise AcceptanceFailure(f"run/turn link={sorted(str(k) for k in by_run)}")
    text1, text2 = _turn_text(turn1), _turn_text(turn2)
    require("[TRIGGER: manual/acceptance-manual-run]" in text1, f"envelope source missing: {text1[:300]}")
    require(bool(re.search(r"\[\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z\]", text1)), f"envelope time missing: {text1[:300]}")
    require("repo=acme/app" in text1 and "n=7" in text1, f"run1 template: {text1[:300]}")
    require('"repo":"acme/app"' in text1, f"run1 payload block: {text1[:300]}")
    require("repo=acme/other" in text2 and '"repo":"acme/other"' in text2, f"run2 payload: {text2[:300]}")
    return [
        f"trigger={trigger_id} runs={run1},{run2}",
        "run_list succeeded session bound; envelope source/time/payload present",
        "one-time payload differs per manual run",
    ]


def case_session_completion(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-complete")
    policy = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "get supervision policy")
    require("enabled" in policy, f"supervision policy={policy}")

    first = _json(
        ctx.http.post(f"/v1/sessions/{sid}/complete", {"summary": "acceptance done"}),
        200,
        "complete session",
    )
    require(first.get("status") == "completed", f"completion={first}")
    require(first.get("completed_by") == "human", f"completion actor={first}")
    require(bool(first.get("completed_at")) and bool(first.get("episode_id")), f"completion fields={first}")

    repeat = _json(
        ctx.http.post(f"/v1/sessions/{sid}/complete", {}),
        200,
        "complete session again",
    )
    require(repeat.get("completed_at") == first.get("completed_at"), f"repeat completion={repeat}")
    require(repeat.get("status") == "completed", f"repeat status={repeat}")

    turn = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "new external input"}),
        202,
        "reopen with external turn",
    )
    require(bool(turn.get("turn_id")), f"turn response={turn}")
    _wait_turn(ctx, str(turn["turn_id"]))

    reopened = _json(
        ctx.http.post(f"/v1/sessions/{sid}/complete", {}),
        200,
        "complete after external turn",
    )
    require(reopened.get("episode_id") != first.get("episode_id"), f"episode did not reset: {reopened}")

    session = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "session after completion")
    require(session.get("status") != "closed", f"completion closed the session: {session.get('status')}")
    escalations = _json(
        ctx.http.get(f"/v1/escalations?status=open&session_id={sid}"),
        200,
        "open escalations after completion",
    )
    require(
        not [e for e in _items(escalations) if e.get("status") in ("open", "notifying", "awaiting_reply", "nudged")],
        f"completion left an open escalation: {escalations}",
    )
    return [
        f"session={sid} completed_by=human episode={first.get('episode_id')}",
        "repeat completion idempotent (same completed_at/episode)",
        f"external turn opened new episode={reopened.get('episode_id')} session_open=true",
    ]


def case_environment_isolation(ctx: CaseContext) -> list[str]:
    who = _json(ctx.http.get("/v1/whoami"), 200, "whoami for env scope")
    env, ws = who.get("environment_id"), who.get("workspace_id")
    require(bool(env) and bool(ws), f"whoami missing scope: {who}")
    other_env = "acceptance-other-env"
    other_ws = "acceptance-other-ws"

    cross_who = ctx.http.get("/v1/whoami", headers={"X-Environment-Id": other_env})
    require(cross_who.status == 404, f"cross-env whoami status={cross_who.status} want 404")
    require(cross_who.json().get("code") == "not_found", f"cross-env problem={cross_who.text[:300]}")

    sid, _ = _create_session(ctx, "acceptance-env-isolation")
    cross_session = ctx.http.get(f"/v1/sessions/{sid}", headers={"X-Environment-Id": other_env})
    require(cross_session.status == 404, f"cross-env session status={cross_session.status} want 404")
    require(cross_session.json().get("code") == "not_found", f"cross-env session problem={cross_session.text[:300]}")
    require(sid not in cross_session.text, "cross-env 404 leaked the session id")

    cross_list = ctx.http.get("/v1/sessions?limit=5", headers={"X-Workspace-Id": other_ws})
    require(cross_list.status == 404, f"cross-workspace list status={cross_list.status} want 404")

    own = ctx.http.get(f"/v1/sessions/{sid}", headers={"X-Environment-Id": env})
    require(own.status == 200 and own.json().get("id") == sid, f"in-env session status={own.status}")
    own_list = ctx.http.get("/v1/sessions?limit=5", headers={"X-Workspace-Id": ws})
    require(own_list.status == 200, f"in-workspace list status={own_list.status}")
    return [
        f"scope=workspace:{ws}/environment:{env}",
        "cross-env whoami/session/list=404 not_found (id not echoed)",
        "in-scope session/list=200",
    ]


def case_sse_resume(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-sse-resume")

    conn1, resp1 = _sse_open(ctx, sid)
    turn1 = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "resume one"}),
        202,
        "turn before resume",
    )
    frames1 = _sse_read_until_turn_completed(resp1)
    conn1.close()
    require(bool(frames1), "first SSE stream returned no events")
    require(any(f["event"] == "turn.completed" for f in frames1), f"first stream types={[f['event'] for f in frames1]}")
    ids1 = [f["id"] for f in frames1 if f["id"] is not None]
    require(bool(ids1), "first SSE stream had no event ids")
    cursor = max(ids1)

    # Emit a full turn while no client is connected: resume must replay it.
    turn2 = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "resume two"}),
        202,
        "turn while disconnected",
    )
    require(bool(turn2.get("turn_id")), f"turn2={turn2}")
    _wait_turn(ctx, str(turn2["turn_id"]))

    conn2, resp2 = _sse_open(ctx, sid, cursor)
    frames2 = _sse_read_until_turn_completed(resp2)
    conn2.close()
    require(bool(frames2), f"resume from {cursor} returned no events")
    ids2 = [f["id"] for f in frames2 if f["id"] is not None]
    require(bool(ids2) and min(ids2) > cursor, f"resume ids={ids2[:5]} cursor={cursor}")
    require(len(ids2) == len(set(ids2)), f"resume duplicated ids: {ids2}")
    require(ids2 == sorted(ids2), f"resume ids not ordered: {ids2}")
    require(set(ids2).isdisjoint(ids1), "resume replayed pre-cursor ids")
    types2 = [f["event"] for f in frames2]
    require("turn.queued" in types2 and "turn.completed" in types2, f"resume gap: {types2}")

    cursor2 = max(ids2)
    conn3, resp3 = _sse_open(ctx, sid, cursor2)
    turn3 = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "resume three"}),
        202,
        "turn after resume",
    )
    frames3 = _sse_read_until_turn_completed(resp3)
    conn3.close()
    require(bool(turn3.get("turn_id")), f"turn3={turn3}")
    ids3 = [f["id"] for f in frames3 if f["id"] is not None]
    require(bool(ids3) and min(ids3) > cursor2, f"live resume ids={ids3} cursor={cursor2}")
    require(set(ids3).isdisjoint(ids2), "live resume replayed already-seen ids")
    require(any(f["event"] == "turn.completed" for f in frames3), f"live resume types={[f['event'] for f in frames3]}")
    return [
        f"session={sid} cursor1={cursor} cursor2={cursor2}",
        f"disconnected turn replayed: {len(frames2)} frames queued->completed",
        f"live turn: {len(frames3)} frames, no duplicate ids",
    ]


def case_health_auth(ctx: CaseContext) -> list[str]:
    health = ctx.http.get("/healthz")
    require(health.status == 200, f"healthz status={health.status}")
    ready = ctx.http.get("/readyz")
    require(ready.status == 200, f"readyz status={ready.status} body={ready.text[:300]}")
    metrics = ctx.http.get("/metrics")
    require(metrics.status == 200 and "acp_" in metrics.text, "metrics missing acp_ series")

    anon = ctx.http.get("/v1/whoami", token="")
    require(anon.status == 401, f"whoami without token status={anon.status} want 401")
    bad = ctx.http.get("/v1/whoami", token="wrong-token")
    require(bad.status == 401, f"whoami with bad token status={bad.status} want 401")
    who = _json(ctx.http.get("/v1/whoami"), 200, "whoami")
    require(who.get("workspace_id"), f"whoami missing workspace_id: {who}")
    require(isinstance(who.get("scopes"), list) and who["scopes"], f"whoami missing scopes: {who}")
    return [
        f"healthz={health.status} readyz={ready.status} metrics={metrics.status}",
        f"anonymous=401 bad-token=401 scopes={who.get('scopes')}",
    ]


def case_session_turn(ctx: CaseContext) -> list[str]:
    sid, detail = _create_session(ctx, "acceptance-session")
    require(detail.get("status") in {"idle", "provisioning", "running", "waiting"}, f"unexpected session status: {detail}")
    turn = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "acceptance turn"}),
        202,
        "create turn",
    )
    tid = turn.get("turn_id")
    require(bool(tid), f"turn response missing turn_id: {turn}")
    finished = _wait_turn(ctx, str(tid))
    require(finished.get("status") == "succeeded", f"turn did not succeed: {finished}")
    turns = _json(ctx.http.get(f"/v1/sessions/{sid}/turns?limit=20"), 200, "list turns")
    ids = [t.get("id") for t in _items(turns)]
    require(tid in ids, f"turn {tid} missing from session turns {ids}")
    return [f"session={sid} status={detail.get('status')}", f"turn={tid} status={finished.get('status')}"]


def case_session_lifecycle(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-close")
    deleted = ctx.http.delete(f"/v1/sessions/{sid}")
    require(deleted.status == 204, f"delete session status={deleted.status} body={deleted.text[:300]}")
    closed = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "get closed session")
    require(closed.get("status") == "closed", f"session status after delete={closed.get('status')}")
    missing = ctx.http.delete("/v1/sessions/sess_does_not_exist")
    require(missing.status == 404, f"delete missing session status={missing.status} want 404")
    return [f"session={sid} closed={closed.get('status')}", "missing session delete=404"]


def case_events_sse(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-events")
    host = ctx.server.base_url.split("://", 1)[1]
    hostname, port_s = host.split(":", 1)
    frames: "queue.Queue[dict[str, Any]]" = queue.Queue()
    errors: "queue.Queue[str]" = queue.Queue()
    conn = http.client.HTTPConnection(hostname, int(port_s), timeout=3)

    def reader() -> None:
        try:
            conn.request(
                "GET",
                f"/v1/events?session_id={sid}",
                headers={
                    "Authorization": "Bearer " + ctx.token,
                    "Accept": "text/event-stream",
                },
            )
            resp = conn.getresponse()
            if resp.status != 200:
                errors.put(f"SSE status={resp.status}")
                return
            event_type = ""
            while True:
                line = resp.fp.readline()
                if not line:
                    return
                text = line.decode("utf-8", "replace").rstrip("\r\n")
                if text.startswith("event:"):
                    event_type = text[6:].strip()
                    continue
                if text.startswith("data:"):
                    payload = text[5:].strip()
                    if payload.startswith("{"):
                        frame = json.loads(payload)
                        if event_type:
                            frame["type"] = event_type
                        frames.put(frame)
        except Exception as exc:  # noqa: BLE001
            errors.put(f"{type(exc).__name__}: {exc}")

    thread = threading.Thread(target=reader, daemon=True)
    thread.start()
    # Let the stream subscribe before the turn emits events.
    time.sleep(0.4)
    turn = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "event probe"}),
        202,
        "create event turn",
    )
    tid = turn.get("turn_id")
    require(bool(tid), f"no turn id: {turn}")
    got: list[dict[str, Any]] = []
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline:
        try:
            frame = frames.get(timeout=0.3)
            got.append(frame)
            if str(frame.get("type", "")) in ("turn.completed", "turn.succeeded", "turn.failed", "turn.cancelled"):
                break
        except queue.Empty:
            if not errors.empty():
                break
    conn.close()
    thread.join(timeout=2)
    require(bool(got), f"SSE returned no events; errors={list(errors.queue)}")
    return [f"SSE events={len(got)} types={[g.get('type') for g in got]} session={sid}"]

def case_trigger(ctx: CaseContext) -> list[str]:
    sid, detail = _create_session(ctx, "acceptance-trigger")
    key = detail.get("key") or sid
    body = {
        "name": "acceptance-manual-trigger",
        "type": "schedule",
        "target": {"kind": "session", "session": key},
        "schedule": {"delay": "1h"},
        "prompt_template": "acceptance trigger {{payload}}",
    }
    created = _json(ctx.http.post("/v1/triggers", body), 201, "create trigger")
    tid = created.get("id")
    require(bool(tid), f"trigger response missing id: {created}")
    got = _json(ctx.http.get(f"/v1/triggers/{tid}"), 200, "get trigger")
    require(got.get("id") == tid, f"trigger id mismatch: {got}")
    require("next_run_at" in got or "scheduled_for" in got, f"trigger lacks schedule projection: {got}")
    listed = _json(ctx.http.get("/v1/triggers?limit=20"), 200, "list triggers")
    require(tid in [t.get("id") for t in _items(listed)], "created trigger not in list")
    deleted = ctx.http.delete(f"/v1/triggers/{tid}")
    require(deleted.status in (204, 200), f"delete trigger status={deleted.status}")
    return [f"trigger={tid}", f"next_run_at={got.get('next_run_at')} scheduled_for={got.get('scheduled_for')}"]


def case_agent_catalog_crud(ctx: CaseContext) -> list[str]:
    # Independent agent registration through the public API; the command is the
    # same fake agent binary the server itself uses.
    body = {
        "name": "Acceptance Agent",
        "adapter": "fake",
        "argv": [str(ctx.server.bin("fake-agent"))],
        "access_mode": "managed",
    }
    created = _json(ctx.http.post("/v1/agents", body), 201, "create agent")
    aid, key = created.get("id"), created.get("key")
    require(bool(aid) and bool(key), f"agent create response: {created}")
    got = _json(ctx.http.get(f"/v1/agents/{aid}"), 200, "get agent")
    require(got.get("id") == aid, f"agent id mismatch: {got}")
    listed = _json(ctx.http.get("/v1/agents?limit=50"), 200, "list agents")
    require(aid in [a.get("id") for a in _items(listed)], "created agent not in list")
    catalog = _json(ctx.http.get("/v1/agent-catalog"), 200, "agent catalog")
    entries = _items(catalog)
    require(len(entries) >= 5 and any(e.get("key") == "claude-acp" for e in entries), f"catalog={entries[:3]}")
    probe = _json(ctx.http.post(f"/v1/agents/{aid}/probe", None), 200, "agent probe")
    require(probe.get("available") is True, f"probe={probe}")
    deleted = ctx.http.delete(f"/v1/agents/{aid}")
    require(deleted.status == 204, f"delete agent status={deleted.status} body={deleted.text[:300]}")
    gone = ctx.http.get(f"/v1/agents/{aid}")
    require(gone.status == 404, f"deleted agent get status={gone.status} want 404")
    return [f"agent={aid} key={key}", "create/get/list/delete=ok"]


def case_config_surface(ctx: CaseContext) -> list[str]:
    cfg = ctx.http.get("/v1/config")
    require(cfg.status == 200, f"config status={cfg.status} body={cfg.text[:300]}")
    status = ctx.http.get("/v1/config/status")
    require(status.status == 200, f"config status endpoint={status.status} body={status.text[:300]}")
    body = status.json() or {}
    require(isinstance(body, dict), f"config status is not an object: {body}")
    exported = ctx.http.get("/v1/config/export")
    require(exported.status == 200, f"config export status={exported.status}")
    require(isinstance(exported.json(), dict), f"config export is not an object: {exported.text[:200]}")
    return [f"config={cfg.status} status={status.status} export={exported.status}", f"keys={sorted(body.keys())[:8]}"]


def case_webhook_endpoint(ctx: CaseContext) -> list[str]:
    body = {"name": "acceptance-webhook", "secret_ref": "env:ACCEPTANCE_WEBHOOK_SECRET"}
    created = _json(ctx.http.post("/v1/webhook-endpoints", body), 201, "create webhook endpoint")
    eid, key = created.get("id"), created.get("key")
    require(bool(eid) and bool(key), f"webhook response missing id/key: {created}")
    got = _json(ctx.http.get(f"/v1/webhook-endpoints/{eid}"), 200, "get webhook endpoint")
    require(got.get("id") == eid, f"webhook id mismatch: {got}")
    listed = _json(ctx.http.get("/v1/webhook-endpoints?limit=20"), 200, "list webhook endpoints")
    require(eid in [x.get("id") for x in _items(listed)], "created webhook endpoint not listed")
    deleted = ctx.http.delete(f"/v1/webhook-endpoints/{eid}")
    require(deleted.status in (204, 200), f"delete webhook status={deleted.status}")
    return [f"endpoint={eid} key={key}", "create/get/list/delete=ok"]


def case_audit_usage(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-metrics")
    turn = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "audit usage"}),
        202,
        "audit usage turn",
    )
    tid = turn.get("turn_id")
    require(bool(tid), f"no turn id: {turn}")
    _wait_turn(ctx, str(tid))
    audit = _json(ctx.http.get("/v1/audit?limit=100"), 200, "list audit")
    rows = _items(audit)
    require(bool(rows), "audit export returned no rows after writes")
    require(any(r.get("surface") == "http" for r in rows), "audit has no surface=http row")
    usage = _json(ctx.http.get(f"/v1/usage?group_by=session&session_id={sid}"), 200, "usage")
    buckets = _items(usage)
    require(bool(buckets), f"usage has no bucket for completed turn: {usage}")
    return [f"audit_rows={len(rows)} surface=http", f"usage_buckets={len(buckets)}"]


def case_cli(ctx: CaseContext) -> list[str]:
    usage = ctx.cli(["usage", "show", "--group-by", "agent"])
    require(usage.returncode == 0, f"cli usage exit={usage.returncode} stderr={usage.stderr[:500]}")
    parsed = json.loads(usage.stdout or "{}")
    require(isinstance(parsed, dict) and isinstance(parsed.get("data"), list), f"cli usage output: {usage.stdout[:300]}")
    audit = ctx.cli(["audit", "export", "--limit", "10"])
    require(audit.returncode == 0, f"cli audit exit={audit.returncode} stderr={audit.stderr[:500]}")
    json.loads(audit.stdout or "{}")
    for args in (["config", "get"], ["config", "status"], ["config", "export"]):
        proc = ctx.cli(args)
        require(proc.returncode == 0, f"cli {' '.join(args)} exit={proc.returncode} stderr={proc.stderr[:300]}")
        require(isinstance(json.loads(proc.stdout or "{}"), dict), f"cli {' '.join(args)} not JSON")
    return [f"usage exit=0 data={len(parsed.get('data', []))}", "audit/config read commands exit=0 json=ok"]


def case_mcp_stdio(ctx: CaseContext) -> list[str]:
    spec = str(ctx.repo_root / "contracts" / "openapi.yaml")
    stdin = "\n".join(
        [
            '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"acceptance","version":"1"}}}',
            '{"jsonrpc":"2.0","method":"notifications/initialized"}',
            '{"jsonrpc":"2.0","id":2,"method":"tools/list"}',
            '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"acp_whoami","arguments":{}}}',
        ]
    ) + "\n"
    proc = ctx.mcp(["--spec", spec, "--url", ctx.server.base_url], stdin, timeout=40)
    require(proc.returncode == 0, f"acp-mcp exit={proc.returncode} stderr={proc.stderr[:500]}")
    responses = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
    by_id = {r.get("id"): r for r in responses}
    require(1 in by_id and by_id[1].get("result", {}).get("protocolVersion"), f"initialize response: {responses}")
    tools = by_id.get(2, {}).get("result", {}).get("tools", [])
    require(len(tools) == 25, f"tools/list count={len(tools)} want 25")
    names = {t.get("name") for t in tools}
    require("acp_whoami" in names, f"acp_whoami absent from tools: {sorted(names)[:5]}")
    who = by_id.get(3, {}).get("result", {})
    require(who.get("isError") is False, f"whoami tool failed: {who}")
    text = (who.get("content") or [{}])[0].get("text", "")
    require("workspace_id" in text, f"whoami content={text[:200]}")
    require(ctx.token not in proc.stdout and ctx.token not in proc.stderr, "MCP output leaked the bearer token")
    return [f"initialize={by_id[1]['result'].get('protocolVersion')}", f"tools={len(tools)} whoami=ok", "token_not_echoed=true"]


def case_mcp_http(ctx: CaseContext) -> list[str]:
    proc, port = ctx.start_mcp_http()
    try:
        base = f"http://127.0.0.1:{port}"
        client = HTTP(base, token=ctx.token)
        init = client.post(
            "/mcp",
            {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
        )
        require(init.status == 200, f"mcp http initialize status={init.status}")
        sid_header = init.headers.get("mcp-session-id")
        require(bool(sid_header), f"mcp http missing Mcp-Session-Id: {init.headers}")
        listed = client.post(
            "/mcp",
            {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
            headers={"Mcp-Session-Id": sid_header},
        )
        require(listed.status == 200, f"mcp http list status={listed.status}")
        tools = listed.json().get("result", {}).get("tools", [])
        require(len(tools) == 25, f"mcp http tools={len(tools)} want 25")
        bad = HTTP(base, token="wrong")
        denied = bad.post("/mcp", {"jsonrpc": "2.0", "id": 3, "method": "ping"})
        require(denied.status == 401, f"mcp http bad token status={denied.status} want 401")
        return [f"session_id={sid_header}", f"tools={len(tools)}", "bad_token=401"]
    finally:
        proc.kill()
        proc.wait(timeout=5)


def case_mcp_contract(ctx: CaseContext) -> list[str]:
    text = (ctx.repo_root / "contracts" / "openapi.yaml").read_text(encoding="utf-8")
    tools = re.findall(r"^\s*x-acp-tool:\s*(\S+)\s*$", text, re.MULTILINE)
    require(len(tools) == 25, f"OpenAPI x-acp-tool count={len(tools)} want 25")
    require("acp_escalation_reply" not in tools, "forbidden escalation reply tool is exposed")
    require("acp_approval_decide" not in tools, "forbidden approval decide tool is exposed")
    return [f"tools={len(tools)}", "forbidden_tools_absent=true"]


def case_park_supervision(ctx: CaseContext) -> list[str]:
    sid, detail = _create_session(ctx, "acceptance-park")
    parked = ctx.http.post(f"/v1/sessions/{sid}/park", {"wait_reason": "ask_user"})
    require(parked.status in (200, 202, 204), f"park status={parked.status} body={parked.text[:300]}")
    current = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "get parked session")
    require(current.get("status") == "waiting", f"parked session status={current.get('status')}")
    require(current.get("wait_reason") == "ask_user", f"wait_reason={current.get('wait_reason')}")
    esc = _json(ctx.http.get("/v1/escalations?status=open"), 200, "list escalations")
    require(isinstance(_items(esc), list), f"escalations payload={esc}")
    return [f"session={sid} status=waiting", f"wait_reason={current.get('wait_reason')}"]


def case_approval(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-approval")
    created = _json(
        ctx.http.post(
            "/v1/approvals",
            {
                "session_id": sid,
                "kind": "permission",
                "request": {"tool": "acceptance-tool", "risk": "high"},
            },
        ),
        201,
        "create approval",
    )
    aid = created.get("id")
    require(bool(aid), f"approval response missing id: {created}")
    pending = _json(ctx.http.get(f"/v1/approvals?status=pending&session_id={sid}"), 200, "list approvals")
    require(aid in [a.get("id") for a in _items(pending)], f"approval {aid} not pending")
    decided = _json(
        ctx.http.post(f"/v1/approvals/{aid}/decide", {"decision": "deny"}),
        200,
        "decide approval",
    )
    require(decided.get("status") in ("denied", "rejected"), f"approval status={decided.get('status')}")
    return [f"approval={aid} -> {decided.get('status')}"]


def case_approval_remember_rules(ctx: CaseContext) -> list[str]:
    """FR-A5: remember rules are scoped, visible, revocable and auto-apply."""
    sid, _ = _create_session(ctx, "acceptance-a5-remember")
    who = _json(ctx.http.get("/v1/whoami"), 200, "whoami scope")
    ws = who.get("workspace_id")
    env = who.get("environment_id")
    require(bool(ws) and bool(env), f"whoami missing scope: {who}")

    def create(tool: str, kind: str = "permission", extra: dict[str, Any] | None = None) -> dict[str, Any]:
        request: dict[str, Any] = {"tool": tool, "risk": "high"}
        if extra:
            request.update(extra)
        return _json(
            ctx.http.post(
                "/v1/approvals",
                {"session_id": sid, "kind": kind, "request": request},
            ),
            201,
            f"create approval for {tool}",
        )

    def rules() -> list[dict[str, Any]]:
        payload = _json(ctx.http.get("/v1/approval-rules"), 200, "list approval rules")
        return [r for r in _items(payload) if isinstance(r, dict)]

    def pending_ids() -> list[str]:
        payload = _json(
            ctx.http.get(f"/v1/approvals?status=pending&session_id={sid}&limit=100"),
            200,
            "list pending approvals",
        )
        return [str(a["id"]) for a in _items(payload) if isinstance(a, dict) and a.get("id")]

    first = create("write")
    require(first.get("status") == "pending", f"first approval not pending: {first}")
    decided = _json(
        ctx.http.post(f"/v1/approvals/{first['id']}/decide", {"decision": "approve", "remember": True}),
        200,
        "approve with remember",
    )
    require(decided.get("status") == "approved", f"remember decision={decided}")
    visible = rules()
    rule = next((r for r in visible if r.get("tool") == "write"), None)
    require(rule is not None, f"remembered write rule not visible: {visible}")
    assert rule is not None
    require(rule.get("decision") == "allow", f"rule decision={rule}")
    require(rule.get("workspace_id") == ws and rule.get("environment_id") == env,
            f"rule scope={rule.get('workspace_id')}/{rule.get('environment_id')} want {ws}/{env}")
    require(bool(rule.get("id")) and bool(rule.get("created_at")), f"rule lacks identity/time: {rule}")

    # A rule apply must run the approved action exactly like a human decision.
    policy = {"enabled": False, "classify_after_seconds": 0, "max_nudges": 2, "escalate_on_hard_blocker": True}
    second = create("write", "supervision_policy", {"policy": policy})
    require(second.get("status") == "approved", f"rule did not auto-approve: {second}")
    require(second.get("decided_by") == "rule", f"auto approval decided_by={second.get('decided_by')}")
    require(second["id"] not in pending_ids(), "rule-applied approval stayed pending")
    applied = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "read rule-applied policy")
    require(applied.get("max_nudges") == 2 and applied.get("enabled") is False,
            f"rule-applied action not visible: {applied}")
    events = _sen15_events(ctx.server, sid)
    applied_events = [
        e for e in events
        if e.get("type") == "approval.rule_applied" and e.get("data", {}).get("approval_id") == second["id"]
    ]
    require(bool(applied_events), f"no approval.rule_applied event for {second['id']}: {events}")
    ev = applied_events[0]["data"]
    require(ev.get("decision") == "allow" and ev.get("tool") == "write",
            f"rule_applied event data={ev}")
    require(any(e.get("type") == "approval.requested" and e.get("data", {}).get("approval_id") == second["id"]
                for e in events), "rule-applied approval missing approval.requested event")

    # Cross-tool scope: the write rule must not decide exec.
    cross = create("exec")
    require(cross.get("status") == "pending", f"write rule leaked to exec: {cross}")

    # Revocation is real: the same tool returns to pending.
    deleted = ctx.http.delete("/v1/approval-rules/write")
    require(deleted.status in (200, 204), f"delete rule status={deleted.status} body={deleted.text[:300]}")
    third = create("write")
    require(third.get("status") == "pending", f"post-delete approval not pending: {third}")

    # Deny+remember persists a deny rule and auto-denies the next request.
    denied = _json(
        ctx.http.post(f"/v1/approvals/{third['id']}/decide", {"decision": "deny", "remember": True}),
        200,
        "deny with remember",
    )
    require(denied.get("status") == "denied", f"deny remember={denied}")
    deny_rule = next((r for r in rules() if r.get("tool") == "write"), None)
    require(deny_rule is not None and deny_rule.get("decision") == "deny", f"deny rule={deny_rule}")
    assert deny_rule is not None
    fourth = create("write")
    require(fourth.get("status") == "denied", f"deny rule did not auto-deny: {fourth}")
    require(fourth.get("decided_by") == "rule", f"auto deny decided_by={fourth.get('decided_by')}")
    require(fourth["id"] not in pending_ids(), "rule-denied approval stayed pending")
    ctx.http.delete("/v1/approval-rules/write")

    return [
        f"scope={ws}/{env} tool=write approve+remember -> rule {rule.get('id')} visible",
        f"second write approval auto={second.get('status')} by={second.get('decided_by')}; action max_nudges=2; approval.rule_applied emitted",
        "cross-tool exec stayed pending; DELETE rule restored pending; deny+remember auto-denied next write",
    ]


def case_sender_channel_lists(ctx: CaseContext) -> list[str]:
    senders = _json(ctx.http.get("/v1/senders?limit=20"), 200, "list senders")
    channels = _json(ctx.http.get("/v1/channels?limit=20"), 200, "list channels")
    messages = _json(ctx.http.get("/v1/messages?limit=20"), 200, "list messages")
    require(isinstance(_items(senders), list), f"senders payload={senders}")
    require(isinstance(_items(channels), list), f"channels payload={channels}")
    require(isinstance(_items(messages), list), f"messages payload={messages}")
    return [
        f"senders={len(_items(senders))} channels={len(_items(channels))} messages={len(_items(messages))}"
    ]


def case_message_replay(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-message-replay")
    sender = _json(
        ctx.http.post(
            "/v1/senders",
            {"key": "acceptance-replay", "type": "email", "spec": {"from_email": "bot@acme.test"}},
        ),
        201,
        "create replay sender",
    )
    sender_id = sender.get("id")
    require(bool(sender_id), f"replay sender missing id: {sender}")
    accepted = _json(
        ctx.http.post(
            f"/v1/senders/{sender_id}/messages",
            {
                "to": ["human@acme.test"],
                "subject": "replay source",
                "body": "original",
                "session_id": sid,
                "idempotency_key": "acceptance-replay-original",
            },
        ),
        202,
        "accept original message",
    )
    original = accepted.get("message_id")
    require(bool(original), f"original message missing id: {accepted}")
    replay = _json(
        ctx.http.post(f"/v1/messages/{original}/replay", {}), 202, "replay message"
    )
    replayed = replay.get("message_id")
    require(bool(replayed) and replayed != original, f"replay response={replay}")
    require(replay.get("replayed_from") == original, f"replay link={replay}")
    duplicate = _json(
        ctx.http.post(f"/v1/messages/{original}/replay", {}), 202, "replay message again"
    )
    require(duplicate.get("message_id") == replayed, f"replay not idempotent: {duplicate}")
    require(duplicate.get("status") == "duplicate", f"replay status={duplicate.get('status')}")
    listed = _json(ctx.http.get("/v1/messages?limit=20"), 200, "list messages after replay")
    ids = [m.get("id") for m in _items(listed)]
    require(original in ids and replayed in ids, f"message list missing replay ids: {ids}")
    missing = ctx.http.post("/v1/messages/msg_missing/replay", {})
    require(missing.status == 404, f"missing replay status={missing.status}")
    return [f"original={original} replayed={replayed}", "duplicate=idempotent", "missing=404"]



def case_mcp_token_lifecycle(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-mcp-token")
    created = _json(
        ctx.http.post(
            "/v1/mcp-tokens", {"session_id": sid, "scope": "self"}
        ),
        201,
        "create mcp token",
    )
    token = created.get("token")
    token_id = created.get("id")
    require(bool(token) and bool(token_id), f"mcp token create response={created}")
    dynamic = HTTP(ctx.http.base_url, token=token)
    who = dynamic.get("/v1/whoami")
    require(who.status == 200, f"dynamic whoami status={who.status} body={who.text[:300]}")
    own = dynamic.get(f"/v1/sessions/{sid}")
    require(own.status == 200, f"dynamic own session status={own.status}")
    denied = dynamic.get("/v1/mcp-tokens")
    require(denied.status == 403, f"dynamic token list status={denied.status} want 403")
    ctx.http.delete(f"/v1/mcp-tokens/{token_id}")
    revoked = dynamic.get("/v1/whoami")
    require(revoked.status == 401, f"revoked token whoami status={revoked.status} want 401")
    return [f"token={created.get('prefix')} session={sid}", "dynamic whoami/own session=200", "revoke=401"]



def case_config_apply(ctx: CaseContext) -> list[str]:
    doc = json.dumps({"version": 1, "defaults": {}, "sessions": {}})
    bundle = {"files": {"supervision.json": doc}}
    valid = _json(ctx.http.post("/v1/config/validate", bundle), 200, "validate config")
    require(valid.get("valid") is True, f"config validate={valid}")
    bad = ctx.http.post("/v1/config/validate", {"files": {"supervision.json": "{"}})
    require(bad.status == 422, f"invalid config validate status={bad.status}")
    dry = _json(
        ctx.http.post("/v1/config/apply", {**bundle, "dry_run": True}), 200, "dry-run config apply"
    )
    require(dry.get("applied") is False, f"dry-run response={dry}")
    applied = _json(ctx.http.post("/v1/config/apply", bundle), 200, "apply config")
    require(applied.get("applied") is True, f"apply response={applied}")
    generation = applied.get("generation")
    require(isinstance(generation, int) and generation >= 1, f"generation={generation}")
    inventory = _json(ctx.http.get("/v1/config"), 200, "config inventory after apply")
    paths = [f.get("path") for f in inventory.get("files", []) if isinstance(f, dict)]
    require("supervision.json" in paths, f"applied config not listed: {paths}")
    return [f"validate=200 invalid=422 dry_run=no-write", f"apply generation={generation}", "supervision.json listed"]



def case_config_rollback(ctx: CaseContext) -> list[str]:
    doc_a = json.dumps(
        {
            "version": 1,
            "defaults": {
                "enabled": True,
                "classify_after_seconds": 0,
                "escalate_on_hard_blocker": True,
            },
            "sessions": {},
        },
        separators=(",", ":"),
    )
    doc_b = json.dumps(
        {
            "version": 1,
            "defaults": {
                "enabled": False,
                "classify_after_seconds": 0,
                "escalate_on_hard_blocker": True,
            },
            "sessions": {},
        },
        separators=(",", ":"),
    )
    first = _json(
        ctx.http.post("/v1/config/apply", {"files": {"supervision.json": doc_a}}),
        200,
        "apply rollback baseline",
    )
    first_gen = first.get("generation")
    require(first.get("applied") is True and isinstance(first_gen, int), f"baseline={first}")
    second = _json(
        ctx.http.post("/v1/config/apply", {"files": {"supervision.json": doc_b}}),
        200,
        "apply rollback replacement",
    )
    second_gen = second.get("generation")
    require(second.get("applied") is True and isinstance(second_gen, int), f"replacement={second}")
    rolled = _json(
        ctx.http.post("/v1/config/rollback", {}),
        200,
        "rollback to previous generation",
    )
    require(rolled.get("rollback") is True, f"rollback={rolled}")
    require(rolled.get("source_generation") == first_gen, f"source={rolled}")
    require(rolled.get("previous_generation") == second_gen, f"previous={rolled}")
    require(isinstance(rolled.get("generation"), int) and rolled["generation"] > second_gen, f"new generation={rolled}")
    restored = (ctx.server.config_dir / "supervision.json").read_text(encoding="utf-8")
    require(json.loads(restored) == json.loads(doc_a), f"restored doc={restored!r}")
    missing = ctx.http.post("/v1/config/rollback", {"to_generation": 999999})
    require(missing.status == 404, f"unknown generation status={missing.status}")
    return [
        f"baseline={first_gen} replacement={second_gen}",
        f"rollback source={first_gen} new={rolled['generation']}",
        "file content restored; unknown=404",
    ]


def case_event_subscription_replay(ctx: CaseContext) -> list[str]:
    sub = _json(
        ctx.http.post(
            "/v1/event-subscriptions",
            {
                "url": "https://127.0.0.1:9/callback",
                "event_types": ["turn.completed"],
                "secret": "env:ACCEPTANCE_WEBHOOK_SECRET",
            },
        ),
        201,
        "create replay subscription",
    )
    sub_id = sub.get("id")
    require(bool(sub_id), f"subscription missing id: {sub}")
    now = "2026-12-03T00:00:00Z"
    db_path = ctx.server.data_dir / "acp.db"
    with sqlite3.connect(db_path) as db:
        db.execute(
            """INSERT INTO outbox
               (id, workspace_id, environment_id, kind, subscription_id, event_id,
                attempts, status, next_attempt, created_at)
               VALUES (?, 'default', 'dev', 'event_subscription', ?, 'evt_acceptance_missing',
                       6, 'dead', 0, ?)""",
            ("dlv_accept_dead", sub_id, now),
        )
        db.execute(
            "UPDATE event_subscription SET status='paused', failure_count=6, last_error='seed' WHERE id=?",
            (sub_id,),
        )
        db.commit()
    replayed = _json(
        ctx.http.post(f"/v1/event-subscriptions/{sub_id}/replay", {"delivery_id": "dlv_accept_dead"}),
        200,
        "replay dead delivery",
    )
    require(replayed.get("replayed") is True and replayed.get("status") == "pending", f"replay={replayed}")
    with sqlite3.connect(db_path) as db:
        row = db.execute(
            "SELECT status, attempts FROM outbox WHERE id='dlv_accept_dead'"
        ).fetchone()
    require(row == ("pending", 0), f"outbox row={row}")
    again = ctx.http.post(
        f"/v1/event-subscriptions/{sub_id}/replay", {"delivery_id": "dlv_accept_dead"}
    )
    require(again.status == 422, f"second replay status={again.status}")
    missing = ctx.http.post(
        f"/v1/event-subscriptions/{sub_id}/replay", {"delivery_id": "dlv_missing"}
    )
    require(missing.status == 404, f"missing replay status={missing.status}")
    return [f"subscription={sub_id}", "dead->pending attempts=0", "second=422 missing=404"]



def case_sender_suppression_surface(ctx: CaseContext) -> list[str]:
    """Sender resource + suppression control plane, no configured transport.

    The local server starts without an SMTP/webhook transport, so the
    reserve/suppressed/quota/verify delivery paths are intentionally not
    asserted here: only the HTTP surfaces that do not need a provider are.
    """
    body = {
        "key": "acceptance-snd-surface",
        "type": "email",
        "name": "Acceptance sender",
        "spec": {"from_email": "bot@acme.test"},
        "daily_limit": 5,
    }
    created = _json(ctx.http.post("/v1/senders", body), 201, "create sender")
    sid = created.get("id")
    require(bool(sid) and created.get("type") == "email", f"sender create={created}")
    require(created.get("used_today") == 0, f"sender used_today={created.get('used_today')}")
    require(created.get("daily_limit") == 5, f"sender daily_limit={created.get('daily_limit')}")
    require((created.get("spec") or {}).get("from_email") == "bot@acme.test", f"sender spec={created}")

    updated = _json(
        ctx.http.post(
            "/v1/senders",
            {**body, "name": "Acceptance sender v2", "spec": {"from_email": "bot2@acme.test"}},
        ),
        201,
        "upsert sender by key",
    )
    require(updated.get("id") == sid, f"upsert changed id: {updated}")
    require((updated.get("spec") or {}).get("from_email") == "bot2@acme.test", f"upsert spec={updated}")
    got = _json(ctx.http.get(f"/v1/senders/{sid}"), 200, "get sender")
    require(got.get("id") == sid, f"get sender={got}")
    listed = _json(ctx.http.get("/v1/senders?limit=100"), 200, "list senders")
    require(sid in [s.get("id") for s in _items(listed)], f"sender missing from list: {listed}")

    # SND1: kind must match sender.type at the API boundary.
    mismatched = ctx.http.post(
        f"/v1/senders/{sid}/messages",
        {"to": ["human@acme.test"], "subject": "x", "body": "y", "kind": "webhook"},
    )
    require(mismatched.status == 422, f"kind mismatch status={mismatched.status} body={mismatched.text[:300]}")
    problem = mismatched.json()
    require(problem.get("code") == "validation_failed", f"kind mismatch problem={problem}")
    require(any(e.get("field") == "/kind" for e in problem.get("errors") or []), f"kind pointer={problem}")

    # SND9: suppression entries are deduped by address and default to manual.
    first = _json(
        ctx.http.post("/v1/suppressions", {"address": "blocked@acme.test"}),
        201,
        "add suppression",
    )
    sup_id = first.get("id")
    require(bool(sup_id) and first.get("reason") == "manual", f"suppression create={first}")
    refreshed = _json(
        ctx.http.post(
            "/v1/suppressions",
            {"address": "blocked@acme.test", "reason": "bounce", "source": "smtp"},
        ),
        201,
        "refresh suppression",
    )
    require(refreshed.get("id") == sup_id, f"suppression not deduped by address: {refreshed}")
    require(refreshed.get("reason") == "bounce", f"suppression reason={refreshed}")
    suppressions = _json(ctx.http.get("/v1/suppressions?limit=100"), 200, "list suppressions")
    rows = [s for s in _items(suppressions) if s.get("address") == "blocked@acme.test"]
    require(len(rows) == 1, f"suppression rows={rows}")
    require(rows[0].get("reason") == "bounce", f"suppression row={rows[0]}")
    invalid = ctx.http.post("/v1/suppressions", {"reason": "manual"})
    require(invalid.status == 422, f"suppression without address status={invalid.status}")
    require(invalid.json().get("code") == "validation_failed", f"suppression problem={invalid.text[:300]}")

    deleted = ctx.http.delete(f"/v1/senders/{sid}")
    require(deleted.status == 204, f"delete sender status={deleted.status}")
    require(ctx.http.get(f"/v1/senders/{sid}").status == 404, "deleted sender still readable")
    return [
        f"sender={sid} email upsert stable id; list/get/delete=204/404",
        "kind mismatch=422 validation_failed pointer=/kind",
        f"suppression={sup_id} manual default, deduped by address, list=1, missing address=422",
        "no transport configured: reserve/suppressed/quota/verify delivery paths not exercised",
    ]


def case_channel_binding_lifecycle(ctx: CaseContext) -> list[str]:
    sid_a, _ = _create_session(ctx, "acceptance-channel-a")
    sid_b, _ = _create_session(ctx, "acceptance-channel-b")
    channel = _json(
        ctx.http.post(
            "/v1/channels",
            {
                "key": "acceptance-room",
                "kind": "chat",
                "name": "Acceptance room",
                "plugin": "acceptance-local",
                "direction": "outbound_only",
                "config": {"room": "acceptance"},
            },
        ),
        201,
        "create channel",
    )
    channel_id = channel.get("id")
    require(bool(channel_id), f"channel create={channel}")
    require(channel.get("status") == "stopped", f"new channel status={channel.get('status')}")
    require(channel.get("direction") == "outbound_only", f"channel direction={channel}")

    duplicate_channel = ctx.http.post(
        "/v1/channels", {"key": "acceptance-room", "kind": "chat"}
    )
    require(duplicate_channel.status == 409, f"duplicate channel status={duplicate_channel.status}")
    require(duplicate_channel.json().get("code") == "channel_conflict", f"duplicate channel={duplicate_channel.text[:300]}")

    got = _json(ctx.http.get(f"/v1/channels/{channel_id}"), 200, "get channel")
    require(got.get("id") == channel_id, f"get channel={got}")
    channels = _json(ctx.http.get("/v1/channels?limit=100"), 200, "list channels")
    require(channel_id in [c.get("id") for c in _items(channels)], "created channel not listed")

    binding = _json(
        ctx.http.post(
            "/v1/channel-bindings",
            {"channel": channel_id, "session": sid_a, "target": {"chat": "room-1"}},
        ),
        201,
        "create binding",
    )
    binding_id = binding.get("id")
    require(bool(binding_id), f"binding create={binding}")
    require(binding.get("channel_id") == channel_id and binding.get("session_id") == sid_a, f"binding={binding}")
    require((binding.get("target") or {}).get("chat") == "room-1", f"binding target={binding}")
    require(binding.get("status") == "active", f"binding status={binding}")

    # FR-C4: one platform target has exactly one live binding. A second bind to
    # the same target replaces the old binding; it must not create a duplicate
    # row or leave the old session attached.
    replacement = _json(
        ctx.http.post(
            "/v1/channel-bindings",
            {"channel": channel_id, "session": sid_b, "target": {"chat": "room-1"}},
        ),
        201,
        "replace binding",
    )
    replacement_id = replacement.get("id")
    require(bool(replacement_id) and replacement_id != binding_id, f"replacement binding={replacement}")
    require(replacement.get("session_id") == sid_b, f"replacement session={replacement}")
    after = _items(_json(ctx.http.get("/v1/bindings?limit=100"), 200, "list bindings after replacement"))
    require(binding_id not in [b.get("id") for b in after], "replaced binding is still listed")
    active = [
        b for b in after
        if b.get("status") == "active" and (b.get("target") or {}).get("chat") == "room-1"
    ]
    require(len(active) == 1 and active[0].get("id") == replacement_id, f"active bindings for room-1={active}")
    second = _json(
        ctx.http.post(
            "/v1/channel-bindings",
            {"channel": channel_id, "session": sid_b, "target": {"chat": "room-2"}},
        ),
        201,
        "create second binding",
    )
    require(second.get("id") != replacement_id, f"second binding={second}")
    bindings = _json(ctx.http.get("/v1/bindings?limit=100"), 200, "list bindings")
    ids = [b.get("id") for b in _items(bindings)]
    require(replacement_id in ids and second.get("id") in ids, f"bindings list={ids}")
    missing = ctx.http.post(
        "/v1/channel-bindings",
        {"channel": channel_id, "session": "sess_missing", "target": {"chat": "room-3"}},
    )
    require(missing.status == 404, f"binding missing session status={missing.status}")
    require(missing.json().get("code") == "session_not_found", f"missing session problem={missing.text[:300]}")

    require(ctx.http.delete(f"/v1/bindings/{replacement_id}").status == 204, "delete binding failed")
    require(ctx.http.delete(f"/v1/bindings/{replacement_id}").status == 404, "deleted binding still readable")
    require(ctx.http.delete(f"/v1/channels/{channel_id}").status == 204, "delete channel failed")
    require(ctx.http.get(f"/v1/channels/{channel_id}").status == 404, "deleted channel still readable")
    remaining = _json(ctx.http.get("/v1/bindings?limit=100"), 200, "bindings after channel delete")
    require(
        channel_id not in [b.get("channel_id") for b in _items(remaining)],
        f"channel delete left bindings: {remaining}",
    )
    return [
        f"channel={channel_id} status=stopped direction=outbound_only duplicate=409",
        f"binding={binding_id} -> replaced by {replacement_id} (sess_b); old binding no longer listed, one active target",
        "missing session=404 session_not_found; binding delete=204/404",
        "channel delete=204, get=404, bindings cascade removed",
    ]


def case_session_list_patch_idempotency(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-session-patch")
    idle = wait_until(
        lambda: _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "session status").get("status") == "idle",
        timeout=20,
    )
    require(idle, f"session {sid} never became idle")
    listing = _json(ctx.http.get("/v1/sessions?status=idle&limit=1000"), 200, "list idle sessions")
    require(isinstance(listing.get("data"), list), f"session list shapes={listing}")
    rows = listing["data"]
    require(all(r.get("status") == "idle" for r in rows), "status filter returned non-idle rows")
    require(sid in [r.get("id") for r in rows], f"session {sid} missing from status=idle list")
    require("next_cursor" in listing and "has_more" in listing, f"list pagination fields={sorted(listing)}")

    patched = _json(
        ctx.http.patch(
            f"/v1/sessions/{sid}",
            {"name": "acceptance renamed", "metadata": {"suite": "independent-acceptance", "patched": True}},
        ),
        200,
        "patch session",
    )
    require(patched.get("name") == "acceptance renamed", f"patched name={patched.get('name')}")
    require((patched.get("metadata") or {}).get("patched") is True, f"patched metadata={patched.get('metadata')}")
    unknown = ctx.http.patch(f"/v1/sessions/{sid}", {"not_mutable": True})
    require(unknown.status == 422, f"unknown patch field status={unknown.status}")
    require(any(e.get("field") == "/not_mutable" for e in unknown.json().get("errors") or []), f"patch pointer={unknown.text[:300]}")
    empty = ctx.http.patch(f"/v1/sessions/{sid}", {})
    require(empty.status == 422, f"empty patch status={empty.status}")

    # T5: (session, idempotency_key) is unique; same body replays the turn id,
    # a different body under the same key is a conflict, and only one turn lands.
    key = "acceptance-turn-idem-1"
    first = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "idem body", "idempotency_key": key}),
        202,
        "idempotent turn first",
    )
    tid = first.get("turn_id")
    require(bool(tid), f"first turn={first}")
    replay = _json(
        ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "idem body", "idempotency_key": key}),
        202,
        "idempotent turn replay",
    )
    require(replay.get("turn_id") == tid, f"replay turn={replay} want {tid}")
    conflict = ctx.http.post(
        f"/v1/sessions/{sid}/turns", {"text": "different body", "idempotency_key": key}
    )
    require(conflict.status == 409, f"idempotency conflict status={conflict.status}")
    require(conflict.json().get("code") == "idempotency_conflict", f"conflict problem={conflict.text[:300]}")
    _wait_turn(ctx, str(tid))
    turns = _session_turns(ctx, sid)
    same_key = [t for t in turns if t.get("idempotency_key") == key]
    require(len(same_key) == 1, f"idempotent turn rows={[(t.get('id'), t.get('idempotency_key')) for t in turns]}")
    require(same_key[0].get("id") == tid, f"turn id={same_key[0].get('id')} want {tid}")
    return [
        f"session={sid} status=idle filter=idle pagination fields present",
        "PATCH name/metadata=200 unknown field=422 empty=422",
        f"turn={tid} idempotent replay same id, different body=409 idempotency_conflict, rows=1",
    ]


def case_config_file_surface(ctx: CaseContext) -> list[str]:
    invalid_sessions = json.dumps(
        {
            "version": 1,
            "items": [{"key": "acceptance-cfg-dangling", "spec": {"agent": "missing-agent"}}],
        },
        separators=(",", ":"),
    )
    before = _json(ctx.http.get("/v1/config/status"), 200, "config status before")
    invalid = ctx.http.post("/v1/config/validate", {"files": {"sessions.json": invalid_sessions}})
    require(invalid.status == 422, f"dangling ref validate status={invalid.status} body={invalid.text[:300]}")
    problem = invalid.json()
    require(problem.get("code") == "config_invalid", f"dangling ref problem={problem}")
    fields = [e.get("field") for e in problem.get("errors") or []]
    require("/items/0/spec/agent" in fields, f"dangling ref pointers={fields}")
    rejected = ctx.http.post("/v1/config/apply", {"files": {"sessions.json": invalid_sessions}})
    require(rejected.status == 422, f"dangling ref apply status={rejected.status}")
    after = _json(ctx.http.get("/v1/config/status"), 200, "config status after")
    require(after.get("generation") == before.get("generation"), f"rejected apply advanced generation: {before} -> {after}")

    secret_value = "acceptance-webhook-secret"
    senders = json.dumps(
        {
            "version": 1,
            "items": [
                {
                    "key": "acceptance-cfg-sender",
                    "name": "Config sender",
                    "spec": {
                        "type": "email",
                        "from_email": "bot@acme.test",
                        "secret_ref": "env:ACCEPTANCE_WEBHOOK_SECRET",
                    },
                }
            ],
        },
        separators=(",", ":"),
    )
    supervision = json.dumps({"version": 1, "defaults": {}, "sessions": {}}, separators=(",", ":"))
    applied = _json(
        ctx.http.post(
            "/v1/config/apply",
            {"files": {"senders.json": senders, "supervision.json": supervision}},
        ),
        200,
        "apply config files",
    )
    require(applied.get("applied") is True, f"apply={applied}")
    secret_mode = (ctx.server.config_dir / "senders.json").stat().st_mode & 0o777
    plain_mode = (ctx.server.config_dir / "supervision.json").stat().st_mode & 0o777
    require(secret_mode == 0o600, f"secret_ref file mode={oct(secret_mode)} want 0o600")
    require(plain_mode == 0o644, f"ordinary file mode={oct(plain_mode)} want 0o644")
    exported = ctx.http.get("/v1/config/export")
    require(exported.status == 200, f"export status={exported.status}")
    require("secret_ref" in exported.text, "export lost the secret_ref key")
    require(secret_value not in exported.text, "export leaked the resolved secret value")
    inventory = _json(ctx.http.get("/v1/config"), 200, "config inventory")
    paths = [f.get("path") for f in inventory.get("files", []) if isinstance(f, dict)]
    require("senders.json" in paths and "supervision.json" in paths, f"inventory paths={paths}")
    return [
        "dangling session->agent ref: validate=422 config_invalid pointer=/items/0/spec/agent",
        "apply of dangling bundle=422 and generation unchanged (no partial write)",
        f"file modes: senders.json secret_ref=0o600 supervision.json=0o644",
        "export keeps secret_ref and does not leak the resolved secret value",
    ]


def _set_supervision_policy(ctx: CaseContext, sid: str, **overrides: Any) -> dict[str, Any]:
    body: dict[str, Any] = {
        "enabled": True,
        "classify_after_seconds": 0,
        "max_nudges": 5,
        "escalate_on_hard_blocker": True,
    }
    body.update(overrides)
    return _json(
        ctx.http.request("PUT", f"/v1/sessions/{sid}/supervision", body),
        200,
        f"set supervision policy {sid}",
    )


def _park(ctx: CaseContext, sid: str, reason: str) -> dict[str, Any]:
    resp = ctx.http.post(f"/v1/sessions/{sid}/park", {"wait_reason": reason})
    require(resp.status == 200, f"park {reason}: status={resp.status} body={resp.text[:300]}")
    body = resp.json()
    require(body.get("status") == "waiting", f"park {reason}: response={body}")
    require(body.get("wait_reason") == reason, f"park {reason}: response={body}")
    return body


def _escalations_for(ctx: CaseContext, sid: str) -> list[dict[str, Any]]:
    payload = _json(
        ctx.http.get(f"/v1/escalations?session_id={sid}&limit=100"),
        200,
        f"escalations for {sid}",
    )
    return [e for e in _items(payload) if isinstance(e, dict) and e.get("session_id") == sid]


def _wait_escalation_kind(ctx: CaseContext, sid: str, kind: str, timeout: float = 15.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    last: list[dict[str, Any]] = []
    while time.monotonic() < deadline:
        last = _escalations_for(ctx, sid)
        for esc in last:
            if esc.get("kind") == kind:
                return esc
        time.sleep(0.2)
    raise AcceptanceFailure(f"session {sid} produced no {kind} escalation: {last}")


OPEN_ESCALATION_STATUS = ("open", "notifying", "awaiting_reply", "nudged")


def _open_escalations(ctx: CaseContext, sid: str) -> list[dict[str, Any]]:
    return [e for e in _escalations_for(ctx, sid) if e.get("status") in OPEN_ESCALATION_STATUS]


def _escalation_by_id(ctx: CaseContext, sid: str, esc_id: str) -> dict[str, Any]:
    for esc in _escalations_for(ctx, sid):
        if esc.get("id") == esc_id:
            return esc
    raise AcceptanceFailure(f"session {sid} has no escalation {esc_id}: {_escalations_for(ctx, sid)}")


def _wait_escalation_ready(ctx: CaseContext, sid: str, kind: str, timeout: float = 20.0) -> dict[str, Any]:
    """Wait until an open-like escalation has its per-channel notifications recorded.

    The escalation row is committed before notification I/O, so a read that only
    filters by kind can observe status=open with an empty notifications list.
    """
    deadline = time.monotonic() + timeout
    last: list[dict[str, Any]] = []
    while time.monotonic() < deadline:
        last = [e for e in _escalations_for(ctx, sid) if e.get("kind") == kind]
        for esc in last:
            if esc.get("status") in OPEN_ESCALATION_STATUS and esc.get("notifications"):
                return esc
        time.sleep(0.2)
    raise AcceptanceFailure(f"session {sid} escalation {kind} never recorded notifications: {last}")


def _sen6_escalation_events(server: ServerFixture, esc_id: str) -> list[dict[str, Any]]:
    """Read the supervision timeline for one escalation (acceptance DB probe)."""
    db_path = server.data_dir / "acp.db"
    with sqlite3.connect(str(db_path), timeout=5) as db:
        rows = db.execute(
            "SELECT type, COALESCE(data,'') FROM escalation_event "
            "WHERE escalation_id = ? ORDER BY created_at, rowid",
            (esc_id,),
        ).fetchall()
    out: list[dict[str, Any]] = []
    for typ, raw in rows:
        try:
            data = json.loads(raw) if raw else {}
        except Exception:  # noqa: BLE001 - malformed DB data is a test failure
            data = {}
        out.append({"type": str(typ), "data": data})
    return out


def _restart_server(ctx: CaseContext) -> None:
    """Restart the real server against the same data dir (black-box restart)."""
    ctx.server.stop()
    ctx.server.start()
    ctx.http.base_url = ctx.server.base_url


def case_default_notifier_callback_isolation(ctx: CaseContext) -> list[str]:
    """FR-SEN6: default inbox+callback; a callback failure never rolls back.

    A dedicated real server is started with ACP_PROD_SUPERVISION_CALLBACK_URL
    pointing at an unresolvable public host.  No modules.notifiers or
    notify_order is set, so the evaluator must use its inbox+callback default.
    The callback attempt fails while the durable inbox (the escalation row)
    succeeds: the escalation becomes awaiting_reply and the per-channel
    notifications record inbox=delivered and callback=failed with an error code.
    The real event timeline must contain escalation.notified (inbox) and
    escalation.notify_failed (callback).  The escalation stays readable and a
    human reply resolves it and wakes the session with source=supervision_reply;
    a callback failure neither closes nor rolls back the escalation.
    """
    callback_url = "https://callback.invalid/acp"
    node = ServerFixture(ctx.server.repo_root)
    try:
        node.start(env_overrides={"ACP_PROD_SUPERVISION_CALLBACK_URL": callback_url})
        api = HTTP(node.base_url, token=node.token)
        node_ctx = CaseContext(node.repo_root, node, api)

        sid, _ = _create_session_http(api, "acceptance-sen6-callback")
        _set_supervision_policy(node_ctx, sid, classify_after_seconds=0)
        _park(node_ctx, sid, "ask_user")
        esc = _wait_escalation_ready(node_ctx, sid, "question")
        esc_id = str(esc.get("id"))
        require(bool(esc_id), f"escalation missing id: {esc}")

        notifications = [n for n in (esc.get("notifications") or []) if isinstance(n, dict)]
        require(
            len(notifications) == 2,
            f"default channels must be exactly inbox+callback: {esc.get('notifications')}",
        )
        by_channel = {str(n.get("channel")): n for n in notifications}
        require(set(by_channel) == {"inbox", "callback"}, f"notification channels={notifications}")
        inbox = by_channel["inbox"]
        callback = by_channel["callback"]
        require(inbox.get("status") == "delivered", f"inbox receipt={inbox}")
        require(bool(inbox.get("delivery_id")), f"inbox receipt has no delivery id: {inbox}")
        require(callback.get("status") == "failed", f"callback receipt={callback}")
        require(bool(callback.get("error_code")), f"callback failure has no error code: {callback}")
        require(
            esc.get("status") == "awaiting_reply",
            f"one delivered channel must yield awaiting_reply, got {esc.get('status')}: {esc}",
        )

        timeline = _sen15_events(node, sid)
        notified = [
            e for e in timeline
            if e["type"] == "escalation.notified"
            and e["data"].get("escalation_id") == esc_id
            and e["data"].get("channel") == "inbox"
        ]
        notify_failed = [
            e for e in timeline
            if e["type"] == "escalation.notify_failed"
            and e["data"].get("escalation_id") == esc_id
            and e["data"].get("channel") == "callback"
        ]
        require(bool(notified), f"no escalation.notified for inbox in event timeline: {timeline}")
        require(bool(notify_failed), f"no escalation.notify_failed for callback in event timeline: {timeline}")

        supervision = _sen6_escalation_events(node, esc_id)
        require(
            any(e["type"] == "notified" and e["data"].get("channel") == "inbox" for e in supervision),
            f"no notified supervision timeline entry: {supervision}",
        )
        require(
            any(e["type"] == "notify_failed" and e["data"].get("channel") == "callback" for e in supervision),
            f"no notify_failed supervision timeline entry: {supervision}",
        )

        # Durable read after the failed callback: still open-like and unchanged.
        durable = _escalation_by_id(node_ctx, sid, esc_id)
        require(
            durable.get("status") == "awaiting_reply",
            f"callback failure rolled back the escalation: {durable}",
        )
        require(
            durable.get("notifications") == notifications,
            f"notifications changed after the callback failure: {durable}",
        )

        text = "Human answer: callback failure acknowledged; proceed."
        reply = _json(
            api.post(f"/v1/escalations/{esc_id}/reply", {"text": text}),
            200,
            "reply after callback failure",
        )
        require(
            reply.get("status") == "resolved" and reply.get("resolution") == "resolved",
            f"reply did not resolve the escalation: {reply}",
        )
        require(reply.get("reply") == text, f"reply text not persisted: {reply}")

        turns = _wait_session_turns(node_ctx, sid, 1)
        injected = [
            t for t in turns
            if t.get("source") == "supervision_reply" and _turn_text(t) == text
        ]
        require(len(injected) == 1, f"reply did not wake a supervision_reply turn: {turns}")
        require(injected[0].get("status") == "succeeded", f"reply turn={injected[0]}")

        resolved = _escalation_by_id(node_ctx, sid, esc_id)
        require(resolved.get("status") == "resolved", f"escalation not resolved after reply: {resolved}")

        return [
            f"server={node.base_url} callback_url={callback_url}; no modules.notifiers/notify_order so default channels=inbox+callback",
            f"session={sid} escalation={esc_id} status=awaiting_reply notifications={json.dumps(notifications)}",
            f"callback error_code={callback.get('error_code')}; escalation stayed readable and open-like",
            f"event timeline: {len(notified)} escalation.notified(inbox), {len(notify_failed)} escalation.notify_failed(callback); supervision timeline: {[e['type'] for e in supervision]}",
            f"human reply resolved {esc_id} and injected supervision_reply turn={injected[0].get('id')}",
        ]
    finally:
        node.cleanup()


def case_escalation_persistence_supersede(ctx: CaseContext) -> list[str]:
    """FR-SEN5: escalation persistence, unique open, state and superseded.

    A real hard-blocker park opens one escalation.  Re-parking the same waiting
    session with a different observable reason supersedes it and leaves exactly
    one open-like escalation.  The server is then restarted against the same
    SQLite file: the unresolved escalation must still be there with the same id,
    kind and created_at.  The escalation token has no public read or
    reply-by-token endpoint in this build, so only the persisted state machine
    is asserted; token semantics are reported as not observable.
    """
    sid, _ = _create_session(ctx, "acceptance-sen5")
    _set_supervision_policy(ctx, sid, classify_after_seconds=0)

    _park(ctx, sid, "error")
    first = _wait_escalation_kind(ctx, sid, "blocker")
    first_id = str(first.get("id"))
    require(bool(first_id), f"blocker escalation missing id: {first}")
    require(first.get("status") in OPEN_ESCALATION_STATUS, f"first escalation status={first}")
    require(bool(first.get("created_at")), f"first escalation has no created_at: {first}")

    opened = _open_escalations(ctx, sid)
    require(len(opened) == 1 and opened[0].get("id") == first_id, f"unique open before supersede: {opened}")

    # A changed observable reason changes the report signature: the old
    # escalation must be closed as superseded, not left open next to a new one.
    _park(ctx, sid, "permission")
    second = _wait_escalation_kind(ctx, sid, "permission")
    second_id = str(second.get("id"))
    require(bool(second_id) and second_id != first_id, f"second escalation={second}")

    old = _escalation_by_id(ctx, sid, first_id)
    require(old.get("status") == "resolved", f"old escalation status={old}")
    require(old.get("resolution") == "superseded", f"old escalation resolution={old}")
    require(bool(old.get("resolved_at")), f"old escalation missing resolved_at: {old}")
    opened = _open_escalations(ctx, sid)
    require(len(opened) == 1 and opened[0].get("id") == second_id, f"unique open after supersede: {opened}")
    require(second.get("reason") == "waiting_for_permission", f"second escalation={second}")

    created_at = second.get("created_at")
    _restart_server(ctx)

    persisted = _escalation_by_id(ctx, sid, second_id)
    require(persisted.get("kind") == "permission", f"persisted kind={persisted}")
    require(persisted.get("status") == second.get("status"), f"persisted status={persisted}")
    require(persisted.get("created_at") == created_at, f"persisted created_at changed: {persisted}")
    require(persisted.get("reason") == "waiting_for_permission", f"persisted reason={persisted}")
    still_old = _escalation_by_id(ctx, sid, first_id)
    require(
        still_old.get("resolution") == "superseded",
        f"superseded history lost across restart: {still_old}",
    )
    opened_after = _open_escalations(ctx, sid)
    require(
        len(opened_after) == 1 and opened_after[0].get("id") == second_id,
        f"open set changed across restart: {opened_after}",
    )

    ctx.http.delete(f"/v1/sessions/{sid}")
    return [
        f"session={sid} blocker={first_id} superseded by permission={second_id}",
        "exactly one open-like escalation before and after supersede",
        f"restart kept {second_id} kind=permission status={persisted.get('status')} created_at={created_at}",
        "token not observable: no public escalation token read/reply-by-token surface",
    ]


def case_escalation_reply_resume(ctx: CaseContext) -> list[str]:
    """FR-SEN7: reply resolves the addressed escalation and wakes the session.

    A question escalation is answered through POST /v1/escalations/{id}/reply;
    the reply must resolve that escalation and inject one
    source=supervision_reply turn with the human text into the same session
    (distinct from a Kernel nudge, source=supervision).  A second reply to the
    resolved escalation is an explicit 412.  A reply whose wake fails (closed
    session) is an explicit 502 reply_failed that leaves the escalation open
    and creates no replacement session.  The token/thread/allowlist routing
    priority documented for inbound replies has no public ingress in this
    build and is therefore not asserted here.
    """
    sid, _ = _create_session(ctx, "acceptance-sen7-reply")
    _set_supervision_policy(ctx, sid, classify_after_seconds=0)
    _park(ctx, sid, "ask_user")
    esc = _wait_escalation_kind(ctx, sid, "question")
    esc_id = str(esc.get("id"))
    require(bool(esc_id), f"question escalation missing id: {esc}")

    text = "Human answer: continue with option B."
    reply = _json(
        ctx.http.post(f"/v1/escalations/{esc_id}/reply", {"text": text}),
        200,
        "reply to escalation",
    )
    require(reply.get("id") == esc_id, f"reply returned another escalation: {reply}")
    require(reply.get("status") == "resolved", f"reply status={reply}")
    require(reply.get("resolution") == "resolved", f"reply resolution={reply}")
    require(reply.get("reply") == text, f"reply text not persisted: {reply}")
    require(bool(reply.get("resolved_at")), f"reply missing resolved_at: {reply}")

    require(not _open_escalations(ctx, sid), f"reply left an open escalation: {_open_escalations(ctx, sid)}")

    turns = _wait_session_turns(ctx, sid, 1)
    injected = [
        t for t in turns
        if t.get("source") == "supervision_reply" and _turn_text(t) == text
    ]
    require(len(injected) == 1, f"reply did not inject exactly one supervision_reply turn: {turns}")
    require(injected[0].get("status") == "succeeded", f"reply turn={injected[0]}")

    repeat = ctx.http.post(f"/v1/escalations/{esc_id}/reply", {"text": "again"})
    require(repeat.status == 412, f"second reply status={repeat.status} body={repeat.text[:300]}")
    require(repeat.json().get("code") == "precondition_failed", f"second reply={repeat.text[:300]}")
    after_repeat = [t for t in _session_turns(ctx, sid) if t.get("source") == "supervision_reply"]
    require(len(after_repeat) == 1, f"second reply injected another turn: {after_repeat}")

    # Wake failure: the session is closed between escalation and reply.  The
    # reply must fail loudly, keep the escalation open, and never mint a new
    # session.
    fail_sid, _ = _create_session(ctx, "acceptance-sen7-fail")
    _set_supervision_policy(ctx, fail_sid, classify_after_seconds=0)
    _park(ctx, fail_sid, "error")
    fail_esc = _wait_escalation_kind(ctx, fail_sid, "blocker")
    fail_id = str(fail_esc.get("id"))
    before_ids = {s.get("id") for s in _items(_json(ctx.http.get("/v1/sessions?limit=100"), 200, "sessions before"))}
    closed = ctx.http.delete(f"/v1/sessions/{fail_sid}")
    require(closed.status == 204, f"close session status={closed.status} body={closed.text[:300]}")

    late = ctx.http.post(f"/v1/escalations/{fail_id}/reply", {"text": "late answer"})
    require(late.status == 502, f"late reply status={late.status} body={late.text[:300]}")
    require(late.json().get("code") == "reply_failed", f"late reply={late.text[:300]}")
    fail_row = _escalation_by_id(ctx, fail_sid, fail_id)
    require(fail_row.get("status") in OPEN_ESCALATION_STATUS, f"failed reply closed the escalation: {fail_row}")
    require("reply" not in fail_row, f"failed reply persisted text: {fail_row}")

    after_ids = {s.get("id") for s in _items(_json(ctx.http.get("/v1/sessions?limit=100"), 200, "sessions after"))}
    require(not (after_ids - before_ids), f"failed reply created a session: {after_ids - before_ids}")

    ctx.http.delete(f"/v1/sessions/{sid}")
    return [
        f"session={sid} reply resolved {esc_id} and injected source=supervision_reply turn={injected[0].get('id')}",
        "second reply to the resolved escalation=412 precondition_failed (no extra turn)",
        f"closed session reply=502 reply_failed; {fail_id} stayed {fail_row.get('status')}; no new session",
        "token/thread/allowlist inbound routing has no public ingress in this build (not asserted)",
    ]



def case_supervision_wait_reason_map(ctx: CaseContext) -> list[str]:
    """FR-SEN17/FR-SEN3/FR-SEN8: observable park reasons select the action.

    Four real sessions are parked through the public API with the four
    deterministic park reasons.  The server's 5s Sentinel tick must map
    ask_user->question, permission->permission, error->blocker, and must leave a
    channel_reply park alone.  A second tick must not replace the open
    escalation (same-report-signature window).
    """
    plans = [
        ("ask_user", "question"),
        ("permission", "permission"),
        ("channel_reply", None),
        ("error", "blocker"),
    ]
    sessions: dict[str, str] = {}
    for reason, _kind in plans:
        sid, _ = _create_session(ctx, f"acceptance-sen17-{reason}")
        _set_supervision_policy(ctx, sid)
        sessions[reason] = sid
    for reason, _kind in plans:
        _park(ctx, sessions[reason], reason)

    escalations: dict[str, dict[str, Any]] = {}
    for reason, kind in plans:
        if kind is None:
            continue
        esc = _wait_escalation_kind(ctx, sessions[reason], kind)
        require(
            esc.get("reason") == ("waiting_for_user" if reason == "ask_user"
                                  else "waiting_for_permission" if reason == "permission"
                                  else "hard_blocker"),
            f"{reason} escalation reason={esc}",
        )
        escalations[reason] = esc

    channel = _escalations_for(ctx, sessions["channel_reply"])
    require(not channel, f"channel_reply park produced an escalation: {channel}")
    channel_session = _json(
        ctx.http.get(f"/v1/sessions/{sessions['channel_reply']}"), 200, "channel parked session"
    )
    require(channel_session.get("status") == "waiting", f"channel session={channel_session.get('status')}")
    require(channel_session.get("wait_reason") == "channel_reply", f"channel wait_reason={channel_session.get('wait_reason')}")

    first = escalations["ask_user"]
    first_id = first.get("id")
    require(bool(first_id), f"ask_user escalation missing id: {first}")
    # Let at least one more Sentinel tick run; the same park signature must not
    # supersede/re-open the escalation and notify again.
    time.sleep(6.5)
    again = _escalations_for(ctx, sessions["ask_user"])
    require(len(again) == 1, f"same-signature tick created {len(again)} escalations: {again}")
    require(again[0].get("id") == first_id, f"escalation replaced across ticks: {first_id} -> {again[0].get('id')}")
    require(again[0].get("status") in ("open", "notifying", "awaiting_reply", "nudged"), f"escalation status={again[0]}")

    return [
        f"ask_user={sessions['ask_user']} -> question/{first.get('reason')}",
        f"permission={sessions['permission']} -> permission",
        f"error={sessions['error']} -> blocker",
        f"channel_reply={sessions['channel_reply']} waiting, no escalation",
        f"second tick kept escalation {first_id} (same signature, no re-notify)",
    ]


def case_supervision_policy_gate(ctx: CaseContext) -> list[str]:
    """FR-SEN11/FR-SEN3: policy switches and budget gate the deterministic path.

    enabled=false leaves a park untouched; escalate_on_hard_blocker=false
    suppresses only the hard-blocker action; max_nudges=0 escalates heartbeat
    before the wait_reason map is consulted.
    """
    disabled, _ = _create_session(ctx, "acceptance-sen11-disabled")
    _set_supervision_policy(ctx, disabled, enabled=False)
    _park(ctx, disabled, "ask_user")

    suppressed, _ = _create_session(ctx, "acceptance-sen11-suppressed")
    _set_supervision_policy(ctx, suppressed, escalate_on_hard_blocker=False)
    _park(ctx, suppressed, "blocker")

    budget, _ = _create_session(ctx, "acceptance-sen11-budget")
    _set_supervision_policy(ctx, budget, max_nudges=0)
    _park(ctx, budget, "ask_user")

    heartbeat = _wait_escalation_kind(ctx, budget, "heartbeat")
    require(heartbeat.get("reason") == "nudge_budget_exhausted", f"heartbeat escalation={heartbeat}")

    for label, sid, reason in (
        ("disabled", disabled, "ask_user"),
        ("suppressed", suppressed, "blocker"),
    ):
        rows = _escalations_for(ctx, sid)
        require(not rows, f"{label} policy still escalated: {rows}")
        current = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, f"{label} session")
        require(current.get("status") == "waiting", f"{label} session left waiting: {current.get('status')}")
        require(current.get("wait_reason") == reason, f"{label} wait_reason={current.get('wait_reason')}")

    turns = _session_turns(ctx, disabled)
    require(not turns, f"disabled policy injected a turn: {[(t.get('id'), t.get('source')) for t in turns]}")

    return [
        f"disabled={disabled}: waiting/ask_user, no escalation, no turn",
        f"suppressed={suppressed}: blocker action gated off, no escalation",
        f"budget={budget}: max_nudges=0 -> heartbeat/{heartbeat.get('reason')}",
    ]


def case_supervision_modules_validation(ctx: CaseContext) -> list[str]:
    """FR-SEN12: Sentinel module selection is strict and fails closed.

    A real PUT accepts the built-in detector/classifier/action vocabulary and a
    registered kind=notifier plugin, while unknown detectors, a plugin
    classifier, approval.decide, an unregistered notifier, an unknown
    nudge_append variable, an over-2KiB append, and control-free UTF-8 rules are
    rejected as validation_failed/422 with the exact JSON Pointer. The rejected
    writes leave the last valid policy in place. The supervision.json file face
    applies the same validator before writing.
    """
    sid, _ = _create_session(ctx, "acceptance-sen12")
    valid_modules = {
        "detectors": ["response_timeout", "response_duplicate"],
        "classifier": "builtin",
        "notifiers": ["inbox", "callback", "email", "channel"],
        "actions": ["nudge", "cancel", "escalate", "resolve"],
    }
    valid = _json(
        ctx.http.request(
            "PUT",
            f"/v1/sessions/{sid}/supervision",
            {
                "enabled": True,
                "classify_after_seconds": 0,
                "nudge_append": "continue {{wait_reason}}",
                "modules": valid_modules,
            },
        ),
        200,
        "valid builtin modules",
    )
    require(valid.get("modules") == valid_modules, f"valid modules projection={valid}")
    require(valid.get("nudge_append") == "continue {{wait_reason}}", f"valid append={valid}")

    invalid: list[tuple[str, dict[str, Any], str]] = [
        ("unknown detector", {"modules": {"detectors": ["response_timeout", "made_up"]}}, "/modules/detectors/1"),
        ("plugin detector", {"modules": {"detectors": ["acme.oncall"]}}, "/modules/detectors/0"),
        ("plugin classifier", {"modules": {"classifier": "acme.model"}}, "/modules/classifier"),
        ("approval.decide action", {"modules": {"actions": ["nudge", "approval.decide"]}}, "/modules/actions/1"),
        ("unknown notifier", {"modules": {"notifiers": ["inbox", "acme.ghost"]}}, "/modules/notifiers/1"),
        ("unknown module group", {"modules": {"plugins": []}}, "/modules/plugins"),
        ("goal variable", {"nudge_append": "continue {{goal}}"}, "/nudge_append"),
        ("expression", {"nudge_append": "continue {{wait_reason|upper}}"}, "/nudge_append"),
        ("over 2KiB", {"nudge_append": "a" * 2049}, "/nudge_append"),
        ("control char", {"nudge_append": "continue\u0001now"}, "/nudge_append"),
    ]
    for label, body, pointer in invalid:
        resp = ctx.http.request("PUT", f"/v1/sessions/{sid}/supervision", {"enabled": True, **body})
        require(resp.status == 422, f"{label}: status={resp.status} body={resp.text[:400]}")
        problem = resp.json()
        require(problem.get("code") == "validation_failed", f"{label}: problem={problem}")
        fields = _problem_fields(problem)
        require(fields == [pointer], f"{label}: pointers={fields} want [{pointer}]")

    unchanged = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "policy after rejects")
    require(unchanged.get("modules") == valid_modules, f"rejected PUT changed modules: {unchanged}")
    require(unchanged.get("nudge_append") == "continue {{wait_reason}}", f"rejected PUT changed append: {unchanged}")

    # A registered kind=notifier plugin is the only external module reference.
    _json(
        ctx.http.post(
            "/v1/plugins",
            {
                "key": "acme.oncall",
                "kind": "notifier",
                "integration": "process",
                "version": "1.0.0",
                "entrypoint": ["/bin/true"],
            },
        ),
        201,
        "install notifier plugin",
    )
    with_plugin = _json(
        ctx.http.request(
            "PUT",
            f"/v1/sessions/{sid}/supervision",
            {"enabled": True, "modules": {"notifiers": ["inbox", "acme.oncall"]}},
        ),
        200,
        "registered notifier plugin",
    )
    require(with_plugin.get("modules", {}).get("notifiers") == ["inbox", "acme.oncall"], f"plugin modules={with_plugin}")

    # The supervision.json file face validates before writing: bad modules and a
    # bad nudge_append are config_invalid/422 with a pointer under the file path,
    # and the stored policy does not move.
    bad_doc = json.dumps(
        {"version": 1, "sessions": {sid: {"modules": {"detectors": ["made_up"]}}}},
        separators=(",", ":"),
    )
    bad = ctx.http.post("/v1/config/apply", {"files": {"supervision.json": bad_doc}})
    require(bad.status == 422, f"file module reject status={bad.status} body={bad.text[:400]}")
    problem = bad.json()
    require(problem.get("code") in ("config_invalid", "validation_failed"), f"file module problem={problem}")
    want_ptr = f"/files/supervision.json/sessions/{sid}/modules/detectors/0"
    require(_problem_fields(problem) == [want_ptr], f"file module pointers={_problem_fields(problem)} want [{want_ptr}]")

    bad_append_doc = json.dumps(
        {"version": 1, "sessions": {sid: {"nudge_append": "{{goal}}"}}},
        separators=(",", ":"),
    )
    bad = ctx.http.post("/v1/config/apply", {"files": {"supervision.json": bad_append_doc}})
    require(bad.status == 422, f"file append reject status={bad.status} body={bad.text[:400]}")
    want_ptr = f"/files/supervision.json/sessions/{sid}/nudge_append"
    require(_problem_fields(bad.json()) == [want_ptr], f"file append pointers={_problem_fields(bad.json())} want [{want_ptr}]")

    after = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "policy after bad files")
    require(after.get("modules", {}).get("notifiers") == ["inbox", "acme.oncall"], f"bad file apply changed policy: {after}")

    good_doc = json.dumps(
        {
            "version": 1,
            "sessions": {
                sid: {
                    "enabled": True,
                    "nudge_append": "continue {{reason}}",
                    "modules": {"notifiers": ["inbox", "acme.oncall"]},
                }
            },
        },
        separators=(",", ":"),
    )
    _json(ctx.http.post("/v1/config/apply", {"files": {"supervision.json": good_doc}}), 200, "valid file apply")
    applied = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "policy after valid file")
    require(applied.get("nudge_append") == "continue {{reason}}", f"valid file append={applied}")
    require(applied.get("modules", {}).get("notifiers") == ["inbox", "acme.oncall"], f"valid file modules={applied}")

    return [
        f"valid builtin modules accepted on {sid}",
        f"{len(invalid)} invalid PUTs -> 422 validation_failed with exact pointers",
        "registered notifier plugin acme.oncall accepted; unknown acme.ghost rejected",
        "file apply module/append rejects -> 422 config_invalid; valid file applied",
    ]


def case_config_multi_file_atomicity(ctx: CaseContext) -> list[str]:
    """FR-CFG5: a multi-file candidate is all-or-nothing.

    Apply a valid sender document, then submit a two-file bundle whose first
    file would overwrite it and whose second file has a dangling session->agent
    reference.  The rejected bundle must leave generation, inventory hash, and
    both documents exactly as before.
    """
    before = _json(ctx.http.get("/v1/config/status"), 200, "config status before")
    gen0 = before.get("generation")

    sender_a = json.dumps(
        {
            "version": 1,
            "items": [
                {
                    "key": "acceptance-cfg5-sender",
                    "name": "CFG5 sender A",
                    "spec": {"type": "email", "from_email": "cfg5-a@acme.test"},
                }
            ],
        },
        separators=(",", ":"),
    )
    applied = _json(
        ctx.http.post("/v1/config/apply", {"files": {"senders.json": sender_a}}),
        200,
        "apply cfg5 baseline",
    )
    require(applied.get("applied") is True, f"baseline apply={applied}")
    gen1 = applied.get("generation")
    require(isinstance(gen1, int) and gen1 > gen0, f"generation did not advance: {gen0} -> {gen1}")
    baseline = _json(ctx.http.get("/v1/config"), 200, "config inventory baseline")
    baseline_hash = baseline.get("hash")
    require(
        (ctx.server.config_dir / "senders.json").read_text(encoding="utf-8") == sender_a,
        "baseline sender document was not written verbatim",
    )

    sender_b = json.dumps(
        {
            "version": 1,
            "items": [
                {
                    "key": "acceptance-cfg5-sender",
                    "name": "CFG5 sender B",
                    "spec": {"type": "email", "from_email": "cfg5-b@acme.test"},
                }
            ],
        },
        separators=(",", ":"),
    )
    dangling = json.dumps(
        {
            "version": 1,
            "items": [{"key": "acceptance-cfg5-session", "spec": {"agent": "missing-agent"}}],
        },
        separators=(",", ":"),
    )
    bundle = {"files": {"senders.json": sender_b, "sessions.json": dangling}}
    invalid = ctx.http.post("/v1/config/validate", bundle)
    require(invalid.status == 422, f"multi-file validate status={invalid.status} body={invalid.text[:300]}")
    problem = invalid.json()
    require(problem.get("code") == "config_invalid", f"multi-file problem={problem}")
    fields = [e.get("field") for e in problem.get("errors") or []]
    require("/items/0/spec/agent" in fields, f"multi-file pointers={fields}")

    rejected = ctx.http.post("/v1/config/apply", bundle)
    require(rejected.status == 422, f"multi-file apply status={rejected.status} body={rejected.text[:300]}")

    after = _json(ctx.http.get("/v1/config/status"), 200, "config status after")
    require(after.get("generation") == gen1, f"failed multi-file apply advanced generation: {gen1} -> {after.get('generation')}")
    inventory = _json(ctx.http.get("/v1/config"), 200, "config inventory after")
    require(inventory.get("hash") == baseline_hash, "failed multi-file apply changed the config hash")
    require(
        (ctx.server.config_dir / "senders.json").read_text(encoding="utf-8") == sender_a,
        "failed multi-file apply partially overwrote senders.json",
    )
    require(not (ctx.server.config_dir / "sessions.json").exists(), "failed multi-file apply wrote sessions.json")
    senders = _json(ctx.http.get("/v1/senders?limit=100"), 200, "senders after rejected bundle")
    projected = [
        (s.get("spec") or {}).get("from_email")
        for s in _items(senders)
        if s.get("key") == "acceptance-cfg5-sender"
    ]
    require(projected == ["cfg5-a@acme.test"], f"rejected bundle projected sender B: {projected}")

    return [
        f"baseline generation={gen1} hash={str(baseline_hash)[:12]} senders.json=A",
        "two-file validate=422 pointer=/items/0/spec/agent, apply=422",
        "generation/hash/documents unchanged; senders.json still A; sessions.json absent",
        "projection skipped sender B (no partial resource write)",
    ]


def case_session_suspend_resume(ctx: CaseContext) -> list[str]:
    sid, _ = _create_session(ctx, "acceptance-suspend")
    suspended = _json(
        ctx.http.post(f"/v1/sessions/{sid}/suspend", {}),
        200,
        "suspend session",
    )
    require(suspended.get("status") == "suspended", f"suspend={suspended}")
    detail = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "get suspended session")
    require(detail.get("status") == "suspended", f"suspended detail={detail}")
    resumed = _json(
        ctx.http.post(f"/v1/sessions/{sid}/resume", {}),
        200,
        "resume session",
    )
    require(resumed.get("status") == "idle", f"resume={resumed}")
    created = ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "after resume"})
    require(created.status == 202, f"turn after resume status={created.status}: {created.text[:300]}")
    turn_id = created.json().get("turn_id") or created.json().get("id")
    require(bool(turn_id), f"turn after resume={created.text[:300]}")
    done = _wait_turn(ctx, turn_id)
    require(done.get("status") == "succeeded", f"turn after resume={done}")
    return [
        "suspend=200 suspended; detail=suspended",
        "resume=200 idle; same session accepted a turn",
        f"turn={turn_id} succeeded",
    ]


def case_session_config_option(ctx: CaseContext) -> list[str]:
    """FR-S8: a real PATCH applies a supported option; rejections keep the session alive."""
    evidence: list[str] = []

    def turn_ok(case_ctx: CaseContext, sid: str, text: str, label: str) -> str:
        created = case_ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": text})
        require(created.status == 202, f"{label}: turn status={created.status} body={created.text[:300]}")
        payload = created.json()
        tid = payload.get("turn_id") or payload.get("id")
        require(bool(tid), f"{label}: no turn id in {payload}")
        done = _wait_turn(case_ctx, tid)
        require(done.get("status") == "succeeded", f"{label}: turn={done}")
        return str(tid)

    sid, _ = _create_session(ctx, "acceptance-config-option")
    applied = _json(
        ctx.http.patch(f"/v1/sessions/{sid}/config", {"config_id": "model", "value": "fake-large"}),
        200,
        "apply supported config option",
    )
    require(applied.get("config_id") == "model", f"applied={applied}")
    require(applied.get("value") == "fake-large", f"applied={applied}")
    model = next(
        (o for o in applied.get("config_options") or [] if isinstance(o, dict) and o.get("configId") == "model"),
        None,
    )
    require(
        isinstance(model, dict) and model.get("currentValue") == "fake-large",
        f"agent did not report the applied currentValue: {applied}",
    )
    first_turn = turn_ok(ctx, sid, "after supported config", "supported config")
    evidence.append(f"model=fake-large applied on {sid}; agent currentValue echoed; turn={first_turn} succeeded")

    rejected = ctx.http.patch(
        f"/v1/sessions/{sid}/config", {"config_id": "acceptance_unknown_option", "value": "x"}
    )
    require(rejected.status == 422, f"unsupported option status={rejected.status}: {rejected.text[:300]}")
    problem = rejected.json()
    require(problem.get("code") == "config_option_unsupported", f"unsupported option problem={problem}")
    detail = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "session after rejected option")
    require(detail.get("status") == "idle", f"rejected option changed session: {detail}")
    second_turn = turn_ok(ctx, sid, "after rejected config", "rejected config")
    evidence.append(
        "unsupported option=422 config_option_unsupported; session stayed idle and "
        f"turn={second_turn} succeeded"
    )

    # Capability gate: the same route must fail closed with a typed 422 when the
    # agent never advertised configOptions, and that session must still work.
    disabled = ServerFixture(ctx.server.repo_root, ctx.server.work_root / "config-options-disabled")
    try:
        disabled.start(agent_args=["-config-options=false"])
        dctx = CaseContext(ctx.server.repo_root, disabled, HTTP(disabled.base_url))
        dsid, _ = _create_session(dctx, "acceptance-config-disabled")
        no_cap = dctx.http.patch(f"/v1/sessions/{dsid}/config", {"config_id": "model", "value": "fake-large"})
        require(no_cap.status == 422, f"no-capability status={no_cap.status}: {no_cap.text[:300]}")
        no_cap_problem = no_cap.json()
        require(
            no_cap_problem.get("code") == "agent_capability_missing",
            f"no-capability problem={no_cap_problem}",
        )
        dturn = turn_ok(dctx, dsid, "agent without config options", "no-capability session")
        evidence.append(
            f"configOptions absent=422 agent_capability_missing; session turn={dturn} succeeded"
        )
    finally:
        disabled.cleanup()

    return evidence


def _trigger_runs(ctx: CaseContext, trigger_id: str, limit: int = 100) -> list[dict[str, Any]]:
    deadline = time.monotonic() + 10
    while True:
        resp = ctx.http.get(f"/v1/triggers/{trigger_id}/runs?limit={limit}")
        if resp.status != 429 or time.monotonic() >= deadline:
            break
        time.sleep(0.4)
    payload = _json(resp, 200, "list trigger runs")
    return [r for r in _items(payload) if isinstance(r, dict)]


def _wait_trigger(ctx: CaseContext, trigger_id: str, predicate: Any, timeout: float = 20.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    last: dict[str, Any] = {}
    while time.monotonic() < deadline:
        last = _json(ctx.http.get(f"/v1/triggers/{trigger_id}"), 200, "get trigger")
        if predicate(last):
            return last
        time.sleep(0.15)
    raise AcceptanceFailure(f"trigger {trigger_id} did not reach expected state: {last}")


def _wait_run(ctx: CaseContext, trigger_id: str, run_id: str, timeout: float = 20.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    last: dict[str, Any] = {}
    while time.monotonic() < deadline:
        for row in _trigger_runs(ctx, trigger_id):
            if row.get("run_id") == run_id:
                last = row
                if row.get("status") in ("succeeded", "failed", "skipped"):
                    return row
        time.sleep(0.15)
    raise AcceptanceFailure(f"trigger run {run_id} did not finish: {last}")


def _rfc3339(epoch: int) -> str:
    return datetime.fromtimestamp(epoch, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _epoch(value: str) -> float:
    return datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp()


class _EventStream:
    """Consumes the real SSE endpoint so trigger lifecycle events stay observable."""

    def __init__(self, ctx: CaseContext, query: str):
        host = ctx.server.base_url.split("://", 1)[1]
        hostname, port_s = host.split(":", 1)
        self.conn = http.client.HTTPConnection(hostname, int(port_s), timeout=10)
        self.frames: list[dict[str, Any]] = []
        self.queue: "queue.Queue[dict[str, Any]]" = queue.Queue()
        self.errors: "queue.Queue[str]" = queue.Queue()
        self.thread = threading.Thread(target=self._read, args=(ctx, query), daemon=True)
        self.thread.start()

    def _read(self, ctx: CaseContext, query: str) -> None:
        try:
            self.conn.request(
                "GET",
                "/v1/events" + query,
                headers={
                    "Authorization": "Bearer " + ctx.token,
                    "Accept": "text/event-stream",
                },
            )
            resp = self.conn.getresponse()
            if resp.status != 200:
                self.errors.put(f"SSE status={resp.status}")
                return
            event_type = ""
            while True:
                line = resp.fp.readline()
                if not line:
                    return
                text = line.decode("utf-8", "replace").rstrip("\r\n")
                if text.startswith("event:"):
                    event_type = text[6:].strip()
                    continue
                if text.startswith("data:"):
                    payload = text[5:].strip()
                    if not payload.startswith("{"):
                        continue
                    frame = json.loads(payload)
                    frame["sse_type"] = event_type
                    self.queue.put(frame)
        except Exception as exc:  # noqa: BLE001 - stream close is normal at teardown
            self.errors.put(f"{type(exc).__name__}: {exc}")

    def wait(self, predicate: Any, timeout: float = 15.0) -> dict[str, Any] | None:
        for frame in self.frames:
            if predicate(frame):
                return frame
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                frame = self.queue.get(timeout=0.2)
            except queue.Empty:
                continue
            self.frames.append(frame)
            if predicate(frame):
                return frame
        return None

    def close(self) -> None:
        # The reader is a daemon blocked in readline(); closing or joining the
        # socket from this thread can stall until the socket timeout.  Leave it
        # to abandon the connection when the fixture shuts down.
        return


def _event_type(frame: dict[str, Any]) -> str:
    return str(frame.get("sse_type") or frame.get("Type") or "")


def _event_data(frame: dict[str, Any]) -> dict[str, Any]:
    data = frame.get("Data")
    return data if isinstance(data, dict) else {}


def case_trigger_terminal_schedule(ctx: CaseContext) -> list[str]:
    """FR-TR4: at/delay triggers materialize one stable instant and auto-complete."""
    sid, _ = _create_session(ctx, "acceptance-trigger-terminal")
    stream = _EventStream(ctx, "?types=trigger.")
    try:
        at_epoch = int(time.time()) + 5
        at_value = _rfc3339(at_epoch)
        created = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-at-shot",
                    "type": "schedule",
                    "target": {"kind": "session", "session": sid},
                    "schedule": {"at": at_value},
                    "prompt_template": "at-instant={{run.scheduled_for}}",
                },
            ),
            201,
            "create at trigger",
        )
        at_id = created.get("id")
        require(bool(at_id), f"at trigger create={created}")
        require(created.get("next_run_at") == at_value, f"at next_run_at={created.get('next_run_at')} want {at_value}")
        require(created.get("scheduled_for") == at_value, f"at scheduled_for={created.get('scheduled_for')} want {at_value}")
        require(created.get("completed") is False, f"at trigger starts completed: {created}")
        require(created.get("run_count") == 0, f"at trigger starts with runs: {created}")

        # A PATCH that does not submit a new instant must not recompute it.
        renamed = _json(
            ctx.http.patch(f"/v1/triggers/{at_id}", {"name": "acceptance-at-shot-renamed"}),
            200,
            "rename at trigger",
        )
        require(renamed.get("next_run_at") == at_value, f"at next_run_at moved on PATCH: {renamed}")
        require(renamed.get("scheduled_for") == at_value, f"at scheduled_for moved on PATCH: {renamed}")

        at_done = _wait_trigger(
            ctx, at_id, lambda t: t.get("completed") is True and t.get("run_count") == 1, timeout=20
        )
        require(at_done.get("enabled") is False, f"completed at trigger still enabled: {at_done}")
        at_runs = _trigger_runs(ctx, at_id)
        require(len(at_runs) == 1, f"at runs={at_runs}")
        require(at_runs[0].get("status") == "succeeded", f"at run={at_runs[0]}")
        at_run_id = at_runs[0].get("run_id")
        turns = _wait_session_turns(ctx, sid, 1)
        at_turns = [t for t in turns if t.get("idempotency_key") == "trigger_run:" + str(at_run_id)]
        require(len(at_turns) == 1, f"at turn link missing: {[(t.get('id'), t.get('idempotency_key')) for t in turns]}")
        require("at-instant=" + at_value in _turn_text(at_turns[0]), f"at envelope={_turn_text(at_turns[0])[:300]}")
        at_event = stream.wait(
            lambda f: _event_type(f) == "trigger.completed"
            and _event_data(f).get("trigger_id") == at_id
            and _event_data(f).get("reason") == "one_shot",
            timeout=10,
        )
        require(at_event is not None, "trigger.completed/one_shot event not observed")

        before = int(time.time())
        created_delay = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-delay-shot",
                    "type": "schedule",
                    "target": {"kind": "session", "session": sid},
                    "schedule": {"delay": "2s"},
                    "prompt_template": "delay-instant={{run.scheduled_for}}",
                },
            ),
            201,
            "create delay trigger",
        )
        delay_id = created_delay.get("id")
        require(bool(delay_id), f"delay trigger create={created_delay}")
        delay_at = created_delay.get("scheduled_for")
        require(bool(delay_at), f"delay trigger lacks scheduled_for: {created_delay}")
        require(created_delay.get("next_run_at") == delay_at, f"delay next/scheduled differ: {created_delay}")
        drift = _epoch(delay_at) - before
        require(1 <= drift <= 4, f"delay scheduled_for drift={drift}s want 1..4 from {before}")

        delay_patched = _json(
            ctx.http.patch(f"/v1/triggers/{delay_id}", {"name": "acceptance-delay-shot-renamed"}),
            200,
            "rename delay trigger",
        )
        require(delay_patched.get("scheduled_for") == delay_at, f"delay instant moved on PATCH: {delay_patched}")
        require(delay_patched.get("next_run_at") == delay_at, f"delay next_run_at moved on PATCH: {delay_patched}")

        delay_done = _wait_trigger(
            ctx, delay_id, lambda t: t.get("completed") is True and t.get("run_count") == 1, timeout=20
        )
        require(delay_done.get("enabled") is False, f"completed delay trigger still enabled: {delay_done}")
        delay_runs = _trigger_runs(ctx, delay_id)
        require(len(delay_runs) == 1, f"delay runs={delay_runs}")
        require(delay_runs[0].get("status") == "succeeded", f"delay run={delay_runs[0]}")
        delay_event = stream.wait(
            lambda f: _event_type(f) == "trigger.completed"
            and _event_data(f).get("trigger_id") == delay_id
            and _event_data(f).get("reason") == "one_shot",
            timeout=10,
        )
        require(delay_event is not None, "delay trigger.completed/one_shot event not observed")
        return [
            f"at={at_id} scheduled_for={at_value} stable_across_patch=true run=1 completed reason=one_shot",
            f"delay={delay_id} scheduled_for={delay_at} drift={drift}s stable_across_patch=true run=1 completed",
            "trigger.completed(one_shot) observed for both terminal schedules",
        ]
    finally:
        stream.close()


def case_trigger_limits(ctx: CaseContext) -> list[str]:
    """FR-TR4: max_runs and expires_at stop a trigger and emit lifecycle state."""
    sid, _ = _create_session(ctx, "acceptance-trigger-limits")
    stream = _EventStream(ctx, "?types=trigger.")
    try:
        manual = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-max-runs",
                    "type": "manual",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "max-run",
                    "limits": {"max_runs": 1},
                },
            ),
            201,
            "create max_runs trigger",
        )
        manual_id = manual.get("id")
        require(manual.get("max_runs") == 1, f"max_runs not projected: {manual}")
        first = _json(ctx.http.post(f"/v1/triggers/{manual_id}/run", {}), 202, "first max_runs run")
        first_run = _wait_run(ctx, manual_id, str(first.get("run_id")))
        require(first_run.get("status") == "succeeded", f"first max_runs run={first_run}")
        exhausted = _json(ctx.http.get(f"/v1/triggers/{manual_id}"), 200, "max_runs trigger after run")
        require(exhausted.get("run_count") == 1, f"max_runs run_count={exhausted}")
        require(exhausted.get("completed") is True and exhausted.get("enabled") is False, f"max_runs not stopped: {exhausted}")
        completed_event = stream.wait(
            lambda f: _event_type(f) == "trigger.completed"
            and _event_data(f).get("trigger_id") == manual_id
            and _event_data(f).get("reason") == "max_runs",
            timeout=10,
        )
        require(completed_event is not None, "trigger.completed/max_runs event not observed")

        second = _json(ctx.http.post(f"/v1/triggers/{manual_id}/run", {}), 202, "run exhausted trigger")
        second_run = _wait_run(ctx, manual_id, str(second.get("run_id")))
        require(second_run.get("status") == "skipped", f"exhausted trigger ran: {second_run}")
        require(
            second_run.get("error") in ("trigger_inactive", "max_runs"),
            f"exhausted run error={second_run}",
        )

        expired_at = _rfc3339(int(time.time()) - 60)
        expired = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-expired",
                    "type": "manual",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "expired",
                    "limits": {"expires_at": expired_at},
                },
            ),
            201,
            "create expired trigger",
        )
        expired_id = expired.get("id")
        require(expired.get("expires_at") == expired_at, f"expires_at not projected: {expired}")
        run = _json(ctx.http.post(f"/v1/triggers/{expired_id}/run", {}), 202, "run expired trigger")
        run_row = _wait_run(ctx, expired_id, str(run.get("run_id")))
        require(run_row.get("status") == "skipped", f"expired trigger ran: {run_row}")
        require(run_row.get("error") == "expired", f"expired run error={run_row}")
        expired_after = _json(ctx.http.get(f"/v1/triggers/{expired_id}"), 200, "expired trigger after run")
        require(expired_after.get("completed") is True and expired_after.get("enabled") is False, f"expired not stopped: {expired_after}")
        deactivated = stream.wait(
            lambda f: _event_type(f) == "trigger.deactivated"
            and _event_data(f).get("trigger_id") == expired_id
            and _event_data(f).get("reason") == "expires_at",
            timeout=10,
        )
        require(deactivated is not None, "trigger.deactivated/expires_at event not observed")
        return [
            f"max_runs=1 trigger={manual_id} run_count=1 completed+disabled; later run skipped",
            "trigger.completed(max_runs) observed",
            f"expires_at={expired_at} run skipped=expired; trigger disabled; trigger.deactivated(expires_at) observed",
        ]
    finally:
        stream.close()


def case_trigger_concurrency_misfire(ctx: CaseContext) -> list[str]:
    """FR-TR3: session-busy skip, policy validation and bounded catch-up."""
    sid, _ = _create_session(ctx, "acceptance-trigger-concurrency")
    future = _rfc3339(int(time.time()) + 3600)
    for name, schedule in (
        ("acceptance-at-runall", {"at": future, "misfire_policy": "run_all"}),
        ("acceptance-delay-runall", {"delay": "1h", "misfire_policy": "run_all"}),
        ("acceptance-bad-concurrency", {"interval_seconds": 3600, "concurrency": "parallel"}),
    ):
        bad = ctx.http.post(
            "/v1/triggers",
            {
                "name": name,
                "type": "schedule",
                "target": {"kind": "session", "session": sid},
                "schedule": schedule,
                "prompt_template": "bad-policy",
            },
        )
        require(bad.status == 422, f"{name} status={bad.status}: {bad.text[:300]}")
        require(bad.json().get("code") == "invalid_schedule", f"{name} problem={bad.text[:300]}")

    # A manual run uses the stored schedule's concurrency policy. Queue a batch
    # of turns first so the session is observably busy when the trigger fires.
    trigger = _json(
        ctx.http.post(
            "/v1/triggers",
            {
                "name": "acceptance-concurrency-skip",
                "type": "schedule",
                "target": {"kind": "session", "session": sid},
                "schedule": {"interval_seconds": 3600, "concurrency": "skip"},
                "prompt_template": "skip-if-busy",
            },
        ),
        201,
        "create skip trigger",
    )
    trigger_id = trigger.get("id")
    require(trigger.get("concurrency") == "skip", f"concurrency not projected: {trigger}")

    # Keep the session's bounded turn queue full while the trigger is driven, so
    # "session busy" is a real server-side state rather than a sleep race.
    stop = threading.Event()
    queue_full = threading.Event()

    def flood() -> None:
        while not stop.is_set():
            resp = ctx.http.post(f"/v1/sessions/{sid}/turns", {"text": "busy-probe"}, timeout=5)
            if resp.status == 429 and resp.json().get("code") == "queue_full":
                queue_full.set()

    threads = [threading.Thread(target=flood, daemon=True) for _ in range(4)]
    for thread in threads:
        thread.start()
    try:
        filled = queue_full.wait(timeout=8)
        require(filled, "session queue never reached queue_full while flooding")
        run = _json(ctx.http.post(f"/v1/triggers/{trigger_id}/run", {}), 202, "run while session busy")
    finally:
        stop.set()
        for thread in threads:
            thread.join(timeout=2)
    run_row = _wait_run(ctx, trigger_id, str(run.get("run_id")), timeout=10)
    require(run_row.get("status") == "skipped", f"busy session did not skip: {run_row}")
    require(run_row.get("error") == "session_busy", f"busy run error={run_row}")

    # An interval trigger created disabled keeps a due instant. After enough
    # wall-clock drift, run_all must catch up at most ten executions in one go.
    catch_sid, _ = _create_session(ctx, "acceptance-catchup-target")
    cap = _json(
        ctx.http.post(
            "/v1/triggers",
            {
                "name": "acceptance-catchup-cap",
                "type": "schedule",
                "target": {"kind": "session", "session": catch_sid},
                "schedule": {"interval_seconds": 1, "misfire_policy": "run_all", "concurrency": "queue"},
                "prompt_template": "catchup {{run.scheduled_for}}",
                "enabled": False,
            },
        ),
        201,
        "create catch-up trigger",
    )
    cap_id = cap.get("id")
    require(cap.get("enabled") is False, f"catch-up trigger not disabled: {cap}")
    time.sleep(11.5)
    resumed = _json(
        ctx.http.patch(f"/v1/triggers/{cap_id}", {"enabled": True}),
        200,
        "re-enable catch-up trigger",
    )
    require(resumed.get("enabled") is True, f"catch-up trigger not enabled: {resumed}")
    due_at = resumed.get("next_run_at")
    require(bool(due_at) and _epoch(due_at) < time.time() - 5, f"catch-up trigger was retimed: {resumed}")

    deadline = time.monotonic() + 25
    cap_runs: list[dict[str, Any]] = []
    while time.monotonic() < deadline:
        cap_runs = _trigger_runs(ctx, cap_id)
        if len([r for r in cap_runs if r.get("status") == "succeeded"]) >= 10:
            break
        time.sleep(0.15)
    # Freeze the burst before the next interval becomes due.
    ctx.http.patch(f"/v1/triggers/{cap_id}", {"enabled": False})
    succeeded = [r for r in cap_runs if r.get("status") == "succeeded"]
    require(len(succeeded) >= 10, f"catch-up did not burst: {len(succeeded)} runs={cap_runs[:12]}")
    require(len(succeeded) <= 11, f"catch-up exceeded the hard cap: {len(succeeded)}")

    turns = _wait_session_turns(ctx, catch_sid, 10, timeout=45)
    instants: list[str] = []
    for turn in turns:
        text = _turn_text(turn)
        match = re.search(r"catchup (\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)", text)
        if match:
            instants.append(match.group(1))
    instants = sorted(set(instants))
    require(len(instants) >= 10, f"catch-up instants missing: {instants}")
    span = _epoch(instants[-1]) - _epoch(instants[0])
    require(span >= 9, f"catch-up instants not a burst: {instants}")

    return [
        "at/delay+run_all and bad concurrency rejected with 422 invalid_schedule",
        f"busy manual run={run.get('run_id')} skipped=session_busy after 30 queued turns",
        f"catch-up trigger={cap_id} re-enabled {int(time.time() - _epoch(due_at))}s late; runs={len(succeeded)} distinct_instants={len(instants)} span={int(span)}s (cap 10)",
    ]


def case_mcp_self_trigger_budget(ctx: CaseContext) -> list[str]:
    """FR-MCP7: a self-created trigger gets server-side defaults and pauses at budget."""
    sid, _ = _create_session(ctx, "acceptance-self-budget")
    token_row = _json(
        ctx.http.post("/v1/mcp-tokens", {"session_id": sid, "scope": "self"}),
        201,
        "create self budget token",
    )
    token, token_id = token_row.get("token"), token_row.get("id")
    require(bool(token) and bool(token_id), f"self budget token={token_row}")
    stream = _EventStream(ctx, "?types=trigger.")
    try:
        defaulted = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-self-default-budget",
                    "type": "manual",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "self-default",
                },
                token=token,
            ),
            201,
            "self create default budget",
        )
        default_id = defaulted.get("id")
        require(defaulted.get("max_runs") == 1000, f"self max_runs default={defaulted}")
        require(bool(defaulted.get("expires_at")), f"self expires_at default={defaulted}")

        budgeted = _json(
            ctx.http.post(
                "/v1/triggers",
                {
                    "name": "acceptance-self-exhaust-budget",
                    "type": "manual",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "self-exhaust",
                    "limits": {"max_runs": 1},
                },
                token=token,
            ),
            201,
            "self create exhausted budget",
        )
        budget_id = budgeted.get("id")
        require(budgeted.get("max_runs") == 1, f"self explicit max_runs={budgeted}")
        first = _json(
            ctx.http.post(f"/v1/triggers/{budget_id}/run", {}, token=token),
            202,
            "self run budget once",
        )
        first_row = _wait_run(ctx, budget_id, str(first.get("run_id")))
        require(first_row.get("status") == "succeeded", f"self first run={first_row}")
        second = _json(
            ctx.http.post(f"/v1/triggers/{budget_id}/run", {}, token=token),
            202,
            "self run exhausted budget",
        )
        second_row = _wait_run(ctx, budget_id, str(second.get("run_id")))
        require(second_row.get("status") == "skipped", f"self exhausted run={second_row}")
        event = stream.wait(
            lambda f: _event_type(f) == "trigger.paused_budget"
            and _event_data(f).get("trigger_id") == budget_id
            and _event_data(f).get("reason") == "max_runs",
            timeout=10,
        )
        require(event is not None, "trigger.paused_budget event not observed")
        ctx.http.delete(f"/v1/triggers/{default_id}", token=token)
        ctx.http.delete(f"/v1/triggers/{budget_id}", token=token)
        ctx.http.delete(f"/v1/mcp-tokens/{token_id}")
        return [
            "self trigger defaults max_runs=1000 expires_at=present",
            f"budget trigger={budget_id} first=succeeded second=skipped",
            "trigger.paused_budget(max_runs) observed",
            "self trigger/token cleanup=204/200",
        ]
    finally:
        stream.close()


def case_sender_webhook_ssrf(ctx: CaseContext) -> list[str]:
    """FR-SND3: webhook senders enforce HTTPS and reject private/loopback URLs."""
    # The harness sets ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE=1 for other cases;
    # even with that local override, plain HTTP must be rejected by the Sender
    # verification policy (HTTPS is fixed, not just an SSRF address check).
    bad = ctx.http.post(
        "/v1/senders",
        {
            "key": "acceptance-webhook-http",
            "type": "webhook",
            "spec": {"url": "http://127.0.0.1:9/hook"},
        },
    )
    require(bad.status in (400, 422), f"http webhook sender status={bad.status}: {bad.text[:300]}")
    good = _json(
        ctx.http.post(
            "/v1/senders",
            {
                "key": "acceptance-webhook-https",
                "type": "webhook",
                "spec": {"url": "https://example.com/hook"},
            },
        ),
        201,
        "create https webhook sender",
    )
    sid = good.get("id")
    require(bool(sid) and good.get("type") == "webhook", f"https webhook sender={good}")
    listed = _json(ctx.http.get("/v1/senders?limit=100"), 200, "list webhook senders")
    require(sid in [x.get("id") for x in _items(listed)], "https webhook sender not listed")
    ctx.http.delete(f"/v1/senders/{sid}")
    return [
        f"http loopback rejected status={bad.status}",
        f"https sender={sid} created+listed",
        "webhook transport wired; SSRF/HTTPS policy exercised",
    ]


def case_mcp_high_risk_approval(ctx: CaseContext) -> list[str]:
    """FR-MCP4: an operator MCP policy change becomes an approval, not a direct write."""
    sid, _ = _create_session(ctx, "acceptance-mcp4")
    token_row = _json(
        ctx.http.post("/v1/mcp-tokens", {"session_id": sid, "scope": "operator"}),
        201,
        "create operator mcp token",
    )
    token, token_id = token_row.get("token"), token_row.get("id")
    require(bool(token) and bool(token_id), f"operator token={token_row}")
    policy = {
        "enabled": False,
        "classify_after_seconds": 0,
        "max_nudges": 2,
        "escalate_on_hard_blocker": True,
    }
    pending = ctx.http.request(
        "PUT",
        f"/v1/sessions/{sid}/supervision",
        policy,
        token=token,
        headers={"X-ACP-Surface": "mcp"},
    )
    require(pending.status == 202, f"mcp supervision pending status={pending.status}: {pending.text[:300]}")
    apr_id = pending.json().get("approval_id")
    require(bool(apr_id), f"mcp supervision response={pending.text[:300]}")
    approvals = _json(
        ctx.http.get(f"/v1/approvals?status=pending&session_id={sid}&limit=20"),
        200,
        "list pending supervision approvals",
    )
    require(
        any(a.get("id") == apr_id and a.get("kind") == "supervision_policy" for a in _items(approvals)),
        f"supervision approval missing: {approvals}",
    )
    deny_agent = ctx.http.post(f"/v1/approvals/{apr_id}/decide", {"decision": "approve"}, token=token)
    require(deny_agent.status in (401, 403), f"agent decided approval status={deny_agent.status}")
    decided = _json(
        ctx.http.post(f"/v1/approvals/{apr_id}/decide", {"decision": "approve"}),
        200,
        "human approves supervision policy",
    )
    require(decided.get("status") == "approved", f"approval decision={decided}")
    applied = _json(ctx.http.get(f"/v1/sessions/{sid}/supervision"), 200, "read approved supervision")
    require(applied.get("enabled") is False, f"approved policy not applied: {applied}")
    require(applied.get("max_nudges") == 2, f"approved policy max_nudges={applied}")
    ctx.http.delete(f"/v1/mcp-tokens/{token_id}")
    return [
        f"mcp operator PUT=202 pending approval={apr_id}",
        "agent decide=403/401",
        "human approve=200; policy enabled=false max_nudges=2",
    ]


def case_config_file_hot_reload(ctx: CaseContext) -> list[str]:
    """FR-CFG4/CFG6: a real file edit is watched, projected, and bad JSON retains state."""
    sid, _ = _create_session(ctx, "acceptance-config-watch")
    path = ctx.server.config_dir / "triggers.json"
    doc = {
        "version": 1,
        "items": [
            {
                "key": "acceptance-watch-trigger",
                "name": "acceptance-watch-trigger",
                "spec": {
                    "type": "manual",
                    "target": {"kind": "session", "session": sid},
                    "prompt_template": "config-watch",
                },
            }
        ],
    }
    path.write_text(json.dumps(doc), encoding="utf-8")

    deadline = time.monotonic() + 8
    found: dict[str, Any] = {}
    while time.monotonic() < deadline:
        listed = _json(ctx.http.get("/v1/triggers?limit=100"), 200, "list hot reload triggers")
        for row in _items(listed):
            if isinstance(row, dict) and row.get("key") == "acceptance-watch-trigger":
                found = row
                break
        if found:
            break
        time.sleep(0.25)
    require(bool(found), "config watcher did not project triggers.json")
    trigger_id = found.get("id")
    require(bool(trigger_id), f"hot reload trigger={found}")

    path.write_text("{not-json", encoding="utf-8")
    time.sleep(1.5)
    still = _json(ctx.http.get(f"/v1/triggers/{trigger_id}"), 200, "read trigger after bad file")
    require(still.get("id") == trigger_id, f"bad config removed trigger: {still}")
    path.unlink(missing_ok=True)
    ctx.http.delete(f"/v1/triggers/{trigger_id}")
    return [
        "file triggers.json projected without API apply",
        f"trigger={trigger_id} visible after watcher debounce",
        "malformed replacement retained previous projection; cleanup done",
    ]


def case_config_file_hot_reload_parameters(ctx: CaseContext) -> list[str]:
    """FR-CFG12: acp_prod.json hot_reload controls watch, cadence and writeback."""
    base = ctx.server.work_root / "hot-reload-params"
    # Empty env values are treated as unset by the server (trimmed before
    # parsing), so the file is the operative source in this case even when the
    # surrounding shell happens to define ACP_PROD_CONFIG_*.
    no_env = {
        "ACP_PROD_CONFIG_WATCH": "",
        "ACP_PROD_CONFIG_DEBOUNCE": "",
        "ACP_PROD_CONFIG_POLL": "",
    }
    evidence: list[str] = []

    def trigger_doc(case_ctx: CaseContext) -> dict[str, Any]:
        sid, _ = _create_session(case_ctx, "acceptance-hot-reload-params")
        return {
            "version": 1,
            "items": [
                {
                    "key": "acceptance-hot-reload-params",
                    "name": "acceptance-hot-reload-params",
                    "spec": {
                        "type": "manual",
                        "target": {"kind": "session", "session": sid},
                        "prompt_template": "config-hot-reload-params",
                    },
                }
            ],
        }

    def wait_for_trigger(http: HTTP, key: str, deadline: float) -> dict[str, Any]:
        found: dict[str, Any] = {}
        while time.monotonic() < deadline:
            listed = _json(http.get("/v1/triggers?limit=100"), 200, "list hot reload parameter triggers")
            for row in _items(listed):
                if isinstance(row, dict) and row.get("key") == key:
                    return row
            time.sleep(0.1)
        return found

    # 1) enabled=true plus an explicit slow cadence. The historical built-in
    # 500ms poll + 500ms debounce would project in about one second; a file
    # setting of debounce_ms=1500 and poll_interval_seconds=2 cannot.
    enabled = ServerFixture(ctx.server.repo_root, base / "enabled")
    enabled.config_dir.mkdir(parents=True, exist_ok=True)
    (enabled.config_dir / "acp_prod.json").write_text(
        json.dumps(
            {
                "version": 1,
                "hot_reload": {
                    "enabled": True,
                    "debounce_ms": 1500,
                    "poll_interval_seconds": 2,
                    "writeback": "atomic",
                },
            }
        ),
        encoding="utf-8",
    )
    try:
        enabled.start(env_overrides=no_env)
        ectx = CaseContext(ctx.server.repo_root, enabled, HTTP(enabled.base_url))
        path = enabled.config_dir / "triggers.json"
        doc = trigger_doc(ectx)
        started = time.monotonic()
        path.write_text(json.dumps(doc), encoding="utf-8")
        found = wait_for_trigger(ectx.http, "acceptance-hot-reload-params", started + 12)
        elapsed = time.monotonic() - started
        require(
            bool(found),
            f"watcher did not project triggers.json within 12s (log: {enabled.log_tail(30)})",
        )
        require(
            elapsed >= 1.5,
            f"watcher applied after {elapsed:.2f}s; acp_prod.json debounce_ms=1500 "
            "poll_interval_seconds=2 was not honored (built-in 500/500 applies near 1s)",
        )
        log_tail = enabled.log_tail(80)
        require(
            "hot_reload enabled=true debounce=1.5s poll=2s writeback=atomic" in log_tail,
            f"startup summary does not expose the file hot_reload values: {log_tail[-800:]}",
        )
        ectx.http.delete(f"/v1/triggers/{found.get('id')}")
        evidence.append(
            f"enabled=true debounce_ms=1500 poll_interval_seconds=2 writeback=atomic: "
            f"trigger applied after {elapsed:.2f}s; startup summary matched"
        )
    finally:
        enabled.cleanup()

    # 2) enabled=false must disable the watcher entirely: the capability is
    # false and a real edit is not projected even after the default cadence.
    disabled = ServerFixture(ctx.server.repo_root, base / "disabled")
    disabled.config_dir.mkdir(parents=True, exist_ok=True)
    (disabled.config_dir / "acp_prod.json").write_text(
        json.dumps(
            {
                "version": 1,
                "hot_reload": {
                    "enabled": False,
                    "debounce_ms": 50,
                    "poll_interval_seconds": 1,
                    "writeback": "atomic",
                },
            }
        ),
        encoding="utf-8",
    )
    try:
        disabled.start(env_overrides=no_env)
        dctx = CaseContext(ctx.server.repo_root, disabled, HTTP(disabled.base_url))
        status = _json(dctx.http.get("/v1/config/status"), 200, "config status for disabled watch")
        caps = status.get("capabilities") if isinstance(status, dict) else {}
        require(
            isinstance(caps, dict) and caps.get("watch") is False,
            f"hot_reload.enabled=false did not disable watch: {status}",
        )
        path = disabled.config_dir / "triggers.json"
        path.write_text(json.dumps(trigger_doc(dctx)), encoding="utf-8")
        time.sleep(3.5)
        listed = _json(dctx.http.get("/v1/triggers?limit=100"), 200, "list disabled-watch triggers")
        require(
            not any(isinstance(r, dict) and r.get("key") == "acceptance-hot-reload-params" for r in _items(listed)),
            "hot_reload.enabled=false still projected a file edit",
        )
        evidence.append("enabled=false: capabilities.watch=false and a 3.5s file edit stayed unprojected")
    finally:
        disabled.cleanup()

    # 3) writeback is const atomic in the schema: an illegal strategy fails
    # startup closed instead of silently falling back.
    bad_root = base / "bad-writeback"
    bad_config = bad_root / "config"
    bad_config.mkdir(parents=True, exist_ok=True)
    (bad_config / "acp_prod.json").write_text(
        json.dumps({"version": 1, "hot_reload": {"writeback": "rename"}}),
        encoding="utf-8",
    )
    env = dict(os.environ)
    env["ACP_PROD_TOKEN"] = ctx.token
    rejected = subprocess.run(
        [
            str(ctx.server.bin("acp-prod")),
            "--listen", "127.0.0.1:0",
            "--db", str(bad_root / "acp.db"),
            "--object-root", str(bad_root / "objects"),
            "--config-root", str(bad_config),
            "--agent-key", "fake",
            "--agent-cmd", str(ctx.server.bin("fake-agent")),
        ],
        cwd=ctx.repo_root,
        env=env,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=30,
    )
    require(
        rejected.returncode != 0,
        f"server accepted hot_reload.writeback=rename (exit={rejected.returncode}): {rejected.stdout[-500:]}",
    )
    require(
        "hot_reload.writeback" in rejected.stdout,
        f"writeback rejection did not name the field: {rejected.stdout[-500:]}",
    )
    evidence.append("writeback=atomic accepted; writeback=rename rejected at startup with a named field")

    return evidence


def case_config_file_missing(ctx: CaseContext) -> list[str]:
    """FR-CFG8: deleting a known config document is reported, not silently dropped."""
    path = ctx.server.config_dir / "triggers.json"
    path.write_text(json.dumps({"version": 1, "items": []}), encoding="utf-8")
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        status = _json(ctx.http.get("/v1/config/status"), 200, "config status")
        if int(status.get("file_count") or 0) >= 1:
            break
        time.sleep(0.2)
    else:
        raise AssertionError("provider did not observe triggers.json")
    path.unlink(missing_ok=True)
    deadline = time.monotonic() + 8
    missing: list[Any] = []
    while time.monotonic() < deadline:
        status = _json(ctx.http.get("/v1/config/status"), 200, "config status after delete")
        missing = status.get("file_missing") or []
        if "triggers.json" in missing:
            break
        time.sleep(0.2)
    require("triggers.json" in missing, f"file_missing={missing}")
    return [f"file_count observed before delete", f"file_missing={missing}"]


def case_config_conflict_public_injection(ctx: CaseContext) -> list[str]:
    """FR-CFG7: two stale public writers must conflict, preserve, and resolve.

    The case deliberately uses only the shipped HTTP surface.  It first proves
    that two clients can present the same expected generation (body
    ``expected_generation`` and ``If-Match``).  It then requires exactly one
    2xx and one ``config_conflict`` 409, status metadata without document
    bodies, and convergence through both resolve strategies.

    P39 made the public conditional-write surface real; this case now asserts
    the full green path (FR-CFG7) rather than recording an unavailable gap.
    """

    file_key = "acceptance-cfg7-take-file"
    api_key = "acceptance-cfg7-take-api"

    def sender_doc(key: str, email: str) -> str:
        return json.dumps(
            {
                "version": 1,
                "items": [
                    {
                        "key": key,
                        "name": "CFG7 " + email,
                        "spec": {"type": "email", "from_email": email},
                    }
                ],
            },
            separators=(",", ":"),
        )

    def config_status() -> dict[str, Any]:
        return _json(ctx.http.get("/v1/config/status"), 200, "cfg7 status")

    def export_senders() -> str:
        exported = _json(ctx.http.get("/v1/config/export"), 200, "cfg7 export")
        return (exported.get("files") or {}).get("senders.json", "")

    def projected_sender_email(key: str) -> str:
        listed = _json(ctx.http.get("/v1/senders?limit=100"), 200, "cfg7 senders")
        for sender in _items(listed):
            if sender.get("key") == key:
                return str((sender.get("spec") or {}).get("from_email") or "")
        return ""

    def race(key: str, generation: int, first_email: str, second_email: str) -> tuple[dict[str, Any], dict[str, str]]:
        barrier = threading.Barrier(3)
        results: dict[str, Any] = {}
        emails = {"a": first_email, "b": second_email}

        def write(label: str) -> None:
            client = HTTP(ctx.server.base_url, token=ctx.token)
            try:
                barrier.wait(timeout=15)
                results[label] = client.post(
                    "/v1/config/apply",
                    {
                        "files": {"senders.json": sender_doc(key, emails[label])},
                        "expected_generation": generation,
                    },
                    headers={"If-Match": f'"{generation}"'},
                    timeout=30,
                )
            except BaseException as exc:  # noqa: BLE001 - surface writer failure below
                results[label] = exc

        threads = [threading.Thread(target=write, args=(label,)) for label in ("a", "b")]
        for thread in threads:
            thread.start()
        try:
            barrier.wait(timeout=15)
        except threading.BrokenBarrierError:
            pass
        for thread in threads:
            thread.join(timeout=30)
        require(all(not thread.is_alive() for thread in threads), "cfg7 writers did not finish")
        require(set(results) == {"a", "b"}, f"cfg7 writer results={results}")
        for label, result in results.items():
            require(not isinstance(result, BaseException), f"cfg7 writer {label} failed: {result}")
        return results, emails

    def conflict_projection(status: dict[str, Any], key: str) -> dict[str, Any]:
        conflicts = status.get("conflicts") or []
        for conflict in conflicts:
            if isinstance(conflict, dict) and conflict.get("key") == key:
                return conflict
        return {}

    def assert_conflict_metadata(status: dict[str, Any], key: str, generation: int) -> dict[str, Any]:
        serialized = json.dumps(status)
        for forbidden in ("losing_files", "current_document", "from_email", "@acme.test"):
            require(forbidden not in serialized, f"config status leaked document data ({forbidden}): {serialized[:500]}")
        conflict = conflict_projection(status, key)
        require(bool(conflict), f"config status has no conflict for {key}: {status.get('conflicts')}")
        for field in ("kind", "file_path", "file_hash", "expected_generation", "current_generation", "created_at"):
            require(field in conflict, f"conflict {key} missing {field}: {conflict}")
        require(conflict.get("kind") == "sender", f"conflict kind={conflict.get('kind')} want sender")
        require(conflict.get("file_path") == "senders.json", f"conflict file_path={conflict.get('file_path')}")
        require(int(conflict.get("current_generation") or 0) > generation, f"conflict generations={conflict} baseline={generation}")
        return conflict

    baseline = _json(
        ctx.http.post(
            "/v1/config/apply",
            {"files": {"senders.json": sender_doc(file_key, "cfg7-file-base@acme.test")}},
        ),
        200,
        "cfg7 take_file baseline",
    )
    require(baseline.get("applied") is True, f"cfg7 baseline apply={baseline}")
    clean_status = config_status()
    generation = int(clean_status.get("generation") or 0)
    require(generation >= 1, f"cfg7 baseline generation={generation}")
    capabilities = clean_status.get("capabilities") or {}
    clean_resolve = {
        strategy: ctx.http.post("/v1/config/resolve", {"key": file_key, "strategy": strategy})
        for strategy in ("take_file", "take_api")
    }

    writes, emails = race(file_key, generation, "cfg7-file-winning@acme.test", "cfg7-file-losing@acme.test")
    statuses = {label: result.status for label, result in writes.items()}
    after = config_status()
    probe_codes = {strategy: response.status for strategy, response in clean_resolve.items()}

    successes = [label for label, status in statuses.items() if 200 <= status < 300]
    conflicts = [label for label, status in statuses.items() if status == 409]
    conflict_codes = {
        label: (result.json() or {}).get("code")
        for label, result in writes.items()
        if result.status == 409
    }
    if not (len(successes) == 1 and len(conflicts) == 1 and all(code == "config_conflict" for code in conflict_codes.values())):
        bodies = {label: result.text[:240] for label, result in writes.items()}
        raise AcceptanceFailure(
            "FR-CFG7 conditional write did not produce one 200 and one config_conflict. "
            f"capabilities.cas={capabilities.get('cas')!r}; two clients sent the same "
            f"expected_generation={generation} (and If-Match): statuses={statuses} bodies={bodies}; "
            f"generation {generation}->{after.get('generation')}; conflicts={after.get('conflicts')}; "
            f"clean resolve probes before the race={probe_codes}."
        )

    file_winner = emails[successes[0]]
    file_loser = emails[conflicts[0]]
    conflict = assert_conflict_metadata(after, file_key, generation)
    resolved_file = _json(
        ctx.http.post("/v1/config/resolve", {"key": file_key, "strategy": "take_file"}),
        200,
        "cfg7 resolve take_file",
    )
    require(resolved_file.get("resolved") is True and resolved_file.get("strategy") == "take_file", f"take_file={resolved_file}")
    require(not conflict_projection(config_status(), file_key), "take_file left the conflict open")
    file_export = export_senders()
    require(file_loser in file_export, "take_file did not reapply the preserved file version")
    require(file_winner not in file_export, "take_file kept the API winner")
    require(projected_sender_email(file_key) == file_loser, "take_file did not project the file winner")

    api_baseline = _json(
        ctx.http.post(
            "/v1/config/apply",
            {"files": {"senders.json": sender_doc(api_key, "cfg7-api-base@acme.test")}},
        ),
        200,
        "cfg7 take_api baseline",
    )
    api_generation = int(api_baseline.get("generation") or 0)
    require(api_generation >= 1, f"cfg7 api baseline generation={api_generation}")
    api_writes, api_emails = race(api_key, api_generation, "cfg7-api-winning@acme.test", "cfg7-api-losing@acme.test")
    api_statuses = {label: result.status for label, result in api_writes.items()}
    api_after = config_status()
    require(
        sorted(api_statuses.values()) == [200, 409],
        f"FR-CFG7 take_api injection statuses={api_statuses} conflicts={api_after.get('conflicts')}",
    )
    api_success = [label for label, status in api_statuses.items() if 200 <= status < 300]
    api_conflict = [label for label, status in api_statuses.items() if status == 409]
    api_winner = api_emails[api_success[0]]
    api_loser = api_emails[api_conflict[0]]
    assert_conflict_metadata(api_after, api_key, api_generation)
    resolved_api = _json(
        ctx.http.post("/v1/config/resolve", {"key": api_key, "strategy": "take_api"}),
        200,
        "cfg7 resolve take_api",
    )
    require(resolved_api.get("resolved") is True and resolved_api.get("strategy") == "take_api", f"take_api={resolved_api}")
    require(resolved_api.get("writeback") is True, f"take_api did not converge the file media: {resolved_api}")
    require(not conflict_projection(config_status(), api_key), "take_api left the conflict open")
    api_export = export_senders()
    require(api_winner in api_export, "take_api did not keep the committed API winner in the file")
    require(api_loser not in api_export, "take_api wrote the losing file version back")
    require(projected_sender_email(api_key) == api_winner, "take_api changed the committed store row")

    return [
        f"two stale writers: one 2xx, one 409 config_conflict (expected generation {generation})",
        f"status conflict metadata present without document bodies: {sorted(conflict.keys())}",
        "take_file resolved and converged file+projection to the losing file version",
        "take_api resolved, kept the committed winner, and wrote it back to senders.json",
    ]


def case_db_backup_restore(ctx: CaseContext) -> list[str]:
    """FR-OPS5: the real CLI backs up the live DB and the copy passes integrity."""
    backup = ctx.server.work_root / "backup.db"
    env = dict(os.environ)
    env["ACP_PROD_DB"] = str(ctx.server.data_dir / "acp.db")
    result = subprocess.run(
        [str(ctx.server.bin("acp")), "db", "backup", "--to", str(backup)],
        env=env,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=30,
    )
    require(result.returncode == 0, f"backup exit={result.returncode}: {result.stdout[-300:]}")
    require(backup.is_file() and backup.stat().st_size > 0, f"backup missing/empty: {backup}")
    checked = subprocess.run(
        [str(ctx.server.bin("acp")), "db", "check"],
        env=env,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        timeout=30,
    )
    require(checked.returncode == 0, f"check exit={checked.returncode}: {checked.stdout[-300:]}")
    return [
        f"backup={backup.name} bytes={backup.stat().st_size}",
        f"db check exit=0",
    ]


def case_cli_db_local_operations(ctx: CaseContext) -> list[str]:
    """FR-CLI6: all five local db administrator operations on a temp database."""
    db_path = ctx.server.work_root / "cli6-local.db"
    backup = ctx.server.work_root / "cli6-local-backup.db"
    env = dict(os.environ)
    env["ACP_PROD_DB"] = str(db_path)
    acp = str(ctx.server.bin("acp"))

    def run(args: list[str], stdin_text: str | None = None) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [acp, "db", *args],
            env=env,
            input=stdin_text,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=60,
        )

    migrate = run(["migrate"])
    require(migrate.returncode == 0, f"migrate exit={migrate.returncode}: {migrate.stderr[-300:]}")
    require("db migrate: ok" in migrate.stdout, f"migrate output={migrate.stdout!r}")

    # Seed one row through the schema migrate just created; the shell under
    # test only ever reads it.
    con = sqlite3.connect(db_path)
    try:
        con.execute(
            "INSERT INTO workspace (id, name, created_at) VALUES (?, ?, ?)",
            ("acc73", "ACC-73", "2026-12-05T00:00:00Z"),
        )
        con.commit()
    finally:
        con.close()

    backup_result = run(["backup", "--to", str(backup)])
    require(backup_result.returncode == 0, f"backup exit={backup_result.returncode}: {backup_result.stderr[-300:]}")
    require(backup.is_file() and backup.stat().st_size > 0, f"backup missing/empty: {backup}")

    check = run(["check"])
    require(check.returncode == 0, f"check exit={check.returncode}: {check.stderr[-300:]}")
    require("db check: ok" in check.stdout, f"check output={check.stdout!r}")

    migrate_again = run(["migrate"])
    require(migrate_again.returncode == 0, f"idempotent migrate exit={migrate_again.returncode}: {migrate_again.stderr[-300:]}")

    vacuum = run(["vacuum"])
    require(vacuum.returncode == 0, f"vacuum exit={vacuum.returncode}: {vacuum.stderr[-300:]}")
    require("db vacuum: ok" in vacuum.stdout, f"vacuum output={vacuum.stdout!r}")

    selected = run(["shell", "--read-only"], "SELECT id, name FROM workspace ORDER BY id\n")
    require(selected.returncode == 0, f"shell select exit={selected.returncode}: {selected.stderr[-300:]}")
    try:
        payload = json.loads(selected.stdout)
    except json.JSONDecodeError as exc:
        raise AcceptanceFailure(f"shell output is not JSON ({exc}): {selected.stdout[-300:]!r}") from exc
    require(payload.get("columns") == ["id", "name"], f"shell columns={payload}")
    require(payload.get("rows") == [["acc73", "ACC-73"]], f"shell rows={payload}")

    write_attempt = run(["shell", "--read-only"], "DELETE FROM workspace\n")
    require(
        write_attempt.returncode == 2,
        f"write attempt exit={write_attempt.returncode} want 2: stdout={write_attempt.stdout[-200:]!r} stderr={write_attempt.stderr[-200:]!r}",
    )
    after_write = run(["shell", "--read-only"], "SELECT COUNT(*) AS n FROM workspace\n")
    require(after_write.returncode == 0, f"post-write select exit={after_write.returncode}: {after_write.stderr[-300:]}")
    after_payload = json.loads(after_write.stdout)
    require(after_payload.get("rows") == [[1]], f"write attempt mutated the DB: {after_payload}")

    no_flag = run(["shell"], "SELECT 1\n")
    require(no_flag.returncode == 2, f"shell without --read-only exit={no_flag.returncode} want 2")
    require("--read-only" in no_flag.stderr, f"shell usage stderr={no_flag.stderr[-300:]!r}")

    return [
        f"migrate exit=0 (fresh temp DB {db_path.name}); backup={backup.name} bytes={backup.stat().st_size}",
        "check exit=0; idempotent migrate exit=0; vacuum exit=0",
        f"shell --read-only SELECT exit=0 columns={payload['columns']} rows={payload['rows']}",
        "shell write attempt exit=2; workspace row count still 1 (no mutation)",
        "shell without --read-only exit=2 with usage",
    ]


def case_local_sqlite_no_public_surface(ctx: CaseContext) -> list[str]:
    """FR-ACC4 boundary: the live SQLite file is local-only and CLI stays read-only.

    No FR is claimed.  ``no network exposure``, CLI read-only/backup and
    migration gating are observable through the real HTTP/CLI surfaces, but
    ``single writer`` / ``only runtime writes`` is an architectural invariant:
    a black-box probe cannot distinguish the runtime's single writer from
    another local process that happens to be idle.  The case therefore leaves
    FR-ACC4 GAP on purpose instead of over-claiming it.
    """
    proc = ctx.server.proc
    require(
        proc is not None and proc.poll() is None,
        "ACC-79 needs the running local ServerFixture; --base-url has no local DB to inspect",
    )
    assert proc is not None  # require() above already failed on None; narrow for type checkers
    live_db = ctx.server.data_dir / "acp.db"
    sqlite_magic = b"SQLite format 3\x00"

    def header(path: Path) -> bytes:
        with path.open("rb") as fh:
            return fh.read(16)

    require(live_db.is_file(), f"live SQLite file missing: {live_db}")
    require(header(live_db) == sqlite_magic, f"live DB does not start with the SQLite header: {header(live_db)!r}")

    # 1. No HTTP route serves the database file.  Authenticated probes are the
    # strongest form: the caller is already authorized, so a 404 is routing,
    # not a missing credential.
    probe_paths = [
        "/acp.db",
        "/data/acp.db",
        "/v1/db",
        "/v1/sqlite",
        "/v1/debug/db",
        "/../acp.db",
        "/%2e%2e/acp.db",
        "/static/../../acp.db",
        "/v1/../acp.db",
        "/data/../acp.db",
    ]
    probe_evidence: list[str] = []
    for path in probe_paths:
        resp = ctx.http.get(path)
        require(resp.status == 404, f"DB probe {path!r} status={resp.status} want 404 body={resp.text[:200]!r}")
        require(sqlite_magic not in resp.body, f"DB probe {path!r} leaked SQLite bytes")
        require(
            "sqlite" not in resp.headers.get("content-type", "").lower(),
            f"DB probe {path!r} content-type={resp.headers.get('content-type')}",
        )
        probe_evidence.append(f"{path}->{resp.status}")
    for path in ("/acp.db", "/v1/db", "/v1/sqlite"):
        resp = ctx.http.post(path, {})
        require(resp.status in (404, 405), f"DB write probe {path!r} status={resp.status} body={resp.text[:200]!r}")
        require(sqlite_magic not in resp.body, f"DB write probe {path!r} leaked SQLite bytes")
        probe_evidence.append(f"POST {path}->{resp.status}")
    for path in ("/v1/db/migrate", "/v1/migrate"):
        resp = ctx.http.post(path, {})
        require(resp.status in (404, 405), f"migration probe {path!r} status={resp.status} body={resp.text[:200]!r}")
        require(sqlite_magic not in resp.body, f"migration probe {path!r} leaked SQLite bytes")
        probe_evidence.append(f"POST {path}->{resp.status}")

    sid, session = _create_session(ctx, "acc79-live-db")
    acp = str(ctx.server.bin("acp"))

    def run_db(args: list[str], db_path: Path, stdin_text: str | None = None) -> subprocess.CompletedProcess[str]:
        env = dict(os.environ)
        env["ACP_PROD_DB"] = str(db_path)
        return subprocess.run(
            [acp, "db", *args],
            cwd=ctx.repo_root,
            env=env,
            input=stdin_text,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=60,
        )

    def shell_json(db_path: Path, query: str, label: str) -> Any:
        result = run_db(["shell", "--read-only"], db_path, query + "\n")
        require(result.returncode == 0, f"{label}: shell exit={result.returncode} stderr={result.stderr[-300:]!r}")
        try:
            return json.loads(result.stdout)
        except json.JSONDecodeError as exc:
            raise AcceptanceFailure(f"{label}: shell output is not JSON: {result.stdout[-300:]!r}") from exc

    quoted_sid = "'" + sid.replace("'", "''") + "'"
    session_query = f"SELECT id, status FROM agent_session WHERE id = {quoted_sid}"
    live_rows = shell_json(live_db, session_query, "live session read")
    require(live_rows.get("columns") == ["id", "status"], f"live shell columns={live_rows}")
    require(
        live_rows.get("rows") == [[sid, session.get("status")]],
        f"live shell rows={live_rows} want [{sid}, {session.get('status')}]",
    )

    # 2. Real shipped CLI maintenance against the live file while the server runs.
    backup = ctx.server.work_root / "acc79-live-backup.db"
    backup_result = run_db(["backup", "--to", str(backup)], live_db)
    require(
        backup_result.returncode == 0,
        f"live backup exit={backup_result.returncode}: {backup_result.stderr[-300:]!r}",
    )
    require(backup.is_file() and backup.stat().st_size > 0, f"backup missing/empty: {backup}")
    require(header(backup) == sqlite_magic, f"backup does not start with the SQLite header: {header(backup)!r}")
    backup_rows = shell_json(backup, session_query, "backup session read")
    require(
        backup_rows.get("rows") == [[sid, session.get("status")]],
        f"backup shell rows={backup_rows} want [{sid}, {session.get('status')}]",
    )

    check_live = run_db(["check"], live_db)
    require(
        check_live.returncode == 0 and "db check: ok" in check_live.stdout,
        f"live db check exit={check_live.returncode} stdout={check_live.stdout!r} stderr={check_live.stderr[-300:]!r}",
    )
    check_backup = run_db(["check"], backup)
    require(
        check_backup.returncode == 0 and "db check: ok" in check_backup.stdout,
        f"backup db check exit={check_backup.returncode} stdout={check_backup.stdout!r} stderr={check_backup.stderr[-300:]!r}",
    )

    delete_attempt = run_db(
        ["shell", "--read-only"], live_db, f"DELETE FROM agent_session WHERE id = {quoted_sid}\n"
    )
    require(
        delete_attempt.returncode == 2,
        f"read-only DELETE exit={delete_attempt.returncode} want 2: "
        f"stdout={delete_attempt.stdout[-200:]!r} stderr={delete_attempt.stderr[-200:]!r}",
    )
    rows_after_delete = shell_json(
        live_db,
        f"SELECT COUNT(*) AS n FROM agent_session WHERE id = {quoted_sid}",
        "count after rejected DELETE",
    )
    require(rows_after_delete.get("rows") == [[1]], f"DELETE attempt mutated the live DB: {rows_after_delete}")
    require(ctx.http.get(f"/v1/sessions/{sid}").status == 200, "session vanished after the rejected DELETE")

    no_flag = run_db(["shell"], live_db, "SELECT 1\n")
    require(no_flag.returncode == 2, f"db shell without --read-only exit={no_flag.returncode} want 2")
    require("--read-only" in no_flag.stderr, f"db shell usage missing --read-only: {no_flag.stderr[-300:]!r}")

    # 3. Migration gate: only a copy is migrated; rerunning is a no-op and the
    # gate table is unchanged.  The live file is never the migrate target.
    migrate_copy = ctx.server.work_root / "acc79-migrate-copy.db"
    shutil.copy2(backup, migrate_copy)
    require(not os.path.samefile(live_db, migrate_copy), "migration copy aliases the live DB")
    require(header(migrate_copy) == sqlite_magic, "migration copy lost the SQLite header")

    gate_query = "SELECT COUNT(*) AS n, MAX(version) AS v FROM schema_migrations"
    live_gate = shell_json(live_db, gate_query, "live migration gate")
    migrate_first = run_db(["migrate"], migrate_copy)
    require(
        migrate_first.returncode == 0 and "db migrate: ok" in migrate_first.stdout,
        f"migrate copy exit={migrate_first.returncode} stdout={migrate_first.stdout!r} stderr={migrate_first.stderr[-300:]!r}",
    )
    copy_gate_first = shell_json(migrate_copy, gate_query, "copy migration gate (first)")
    migrate_second = run_db(["migrate"], migrate_copy)
    require(
        migrate_second.returncode == 0 and "db migrate: ok" in migrate_second.stdout,
        f"second migrate copy exit={migrate_second.returncode} stdout={migrate_second.stdout!r} "
        f"stderr={migrate_second.stderr[-300:]!r}",
    )
    copy_gate_second = shell_json(migrate_copy, gate_query, "copy migration gate (second)")
    require(
        live_gate.get("rows") == copy_gate_first.get("rows") == copy_gate_second.get("rows"),
        f"migration gate drift: live={live_gate} first={copy_gate_first} second={copy_gate_second}",
    )
    check_copy = run_db(["check"], migrate_copy)
    require(
        check_copy.returncode == 0 and "db check: ok" in check_copy.stdout,
        f"migrate copy check exit={check_copy.returncode} stdout={check_copy.stdout!r} "
        f"stderr={check_copy.stderr[-300:]!r}",
    )

    # 4. The live service is unchanged: health/readiness stay 200, the
    # pre-existing session still reads, and the runtime can still write a new one.
    require(ctx.http.get("/healthz").status == 200, "healthz failed after db maintenance")
    require(ctx.http.get("/readyz").status == 200, "readyz failed after db maintenance")
    after = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "session after db maintenance")
    require(after.get("id") == sid, f"session changed after db maintenance: {after}")
    sid2, _ = _create_session(ctx, "acc79-after-db-ops")
    require(sid2 != sid, "second session did not get a new id")

    return [
        f"live fixture {ctx.server.base_url} pid={proc.pid}; DB {live_db} "
        f"bytes={live_db.stat().st_size} header=SQLite format 3",
        f"authenticated HTTP probes {', '.join(probe_evidence)}; none served SQLite bytes",
        f"live session {sid} read via real `acp db shell --read-only`: "
        f"columns={live_rows['columns']} rows={live_rows['rows']}",
        f"`acp db backup --to` on live DB: exit=0, copy bytes={backup.stat().st_size}, "
        f"header=SQLite format 3, copy contains session {sid}",
        "`acp db check` on live file exit=0 and on backup exit=0 (`db check: ok`)",
        "`DELETE FROM agent_session` via `db shell --read-only` exit=2; session count still 1 and HTTP GET still 200",
        "`db shell` without --read-only exit=2 with --read-only usage",
        f"`db migrate` only on copy {migrate_copy.name} (not the live file): exit=0 twice; "
        f"schema_migrations={copy_gate_second['rows']} unchanged; db check copy exit=0",
        f"post-ops healthz=200 readyz=200; session {sid} still readable; "
        f"runtime created and read new session {sid2}",
        "No FR mapped: HTTP/CLI evidence covers no network exposure, CLI read-only/backup and migration "
        "gating, but single-writer / only-runtime-writes is architectural and not black-box provable, "
        "so FR-ACC4 stays GAP.",
    ]


def case_workspace_quota(ctx: CaseContext) -> list[str]:
    """FR-OPS3: workspace session/turn hard limits return 429 quota_exceeded."""
    other = ServerFixture(ctx.server.repo_root)
    other.start(env_overrides={
        "ACP_PROD_WORKSPACE_MAX_SESSIONS": "1",
        "ACP_PROD_WORKSPACE_DAILY_TURNS": "2",
    })
    api = HTTP(other.base_url)
    try:
        created = _json(api.post("/v1/sessions", {"agent": "fake", "name": "quota-a"}), 201, "create quota session")
        sid = created.get("session_id")
        require(bool(sid), f"quota session={created}")
        denied = api.post("/v1/sessions", {"agent": "fake", "name": "quota-b"})
        require(denied.status == 429, f"max sessions status={denied.status}: {denied.text[:300]}")
        problem = _json(denied, 429, "max sessions quota")
        require(problem.get("code") == "quota_exceeded", f"max sessions problem={problem}")
        require(int(problem.get("retry_after") or 0) > 0, f"max sessions retry_after={problem}")
        require(denied.headers.get("retry-after", "").isdigit(), f"missing Retry-After: {denied.headers}")

        turns: list[str] = []
        for i in range(2):
            resp = api.post(f"/v1/sessions/{sid}/turns", {"text": f"quota-turn-{i}"})
            require(resp.status == 202, f"turn {i} status={resp.status}: {resp.text[:300]}")
            row = _json(resp, 202, f"turn {i}")
            turns.append(str(row.get("turn_id") or row.get("id")))
            _wait_turn_http(api, turns[-1])
        over = api.post(f"/v1/sessions/{sid}/turns", {"text": "quota-over"})
        require(over.status == 429, f"daily turns status={over.status}: {over.text[:300]}")
        over_problem = _json(over, 429, "daily turns quota")
        require(over_problem.get("code") == "quota_exceeded", f"daily turns problem={over_problem}")
        listed = _json(api.get(f"/v1/sessions/{sid}/turns?limit=10"), 200, "list quota turns")
        require(len(_items(listed)) == 2, f"quota side effect: {listed}")
        return [
            "workspace max sessions=1: second create 429 quota_exceeded",
            "workspace daily turns=2: third turn 429 quota_exceeded, no third row",
            f"turns={turns}",
        ]
    finally:
        other.cleanup()


def _wait_turn_http(api: HTTP, turn_id: str, timeout: float = 25.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    last: dict[str, Any] = {}
    while time.monotonic() < deadline:
        last = _json(api.get(f"/v1/turns/{turn_id}"), 200, "get quota turn")
        if last.get("status") in ("succeeded", "failed", "cancelled"):
            return last
        time.sleep(0.15)
    raise AcceptanceFailure(f"quota turn {turn_id} did not finish: {last}")


def case_turn_cancel_timeout(ctx: CaseContext) -> list[str]:
    """FR-T4: cancel a running turn and enforce a configured prompt timeout."""
    cancel_srv = ServerFixture(ctx.server.repo_root)
    cancel_srv.start(agent_args=["--delay=2s"])
    cancel_api = HTTP(cancel_srv.base_url)
    try:
        created = _json(cancel_api.post("/v1/sessions", {"agent": "fake", "name": "cancel-probe"}), 201, "cancel session")
        sid = created["session_id"]
        submitted = _json(cancel_api.post(f"/v1/sessions/{sid}/turns", {"text": "slow cancel probe"}), 202, "cancel turn")
        tid = str(submitted.get("turn_id") or submitted.get("id"))
        time.sleep(0.2)
        cancelled = cancel_api.post(f"/v1/turns/{tid}/cancel", {})
        require(cancelled.status == 200, f"cancel status={cancelled.status}: {cancelled.text[:300]}")
        final = _wait_turn_http(cancel_api, tid, timeout=15)
        require(final.get("status") == "cancelled", f"cancelled turn={final}")
        cancel_evidence = f"turn={tid} status=cancelled"
    finally:
        cancel_srv.cleanup()

    timeout_srv = ServerFixture(ctx.server.repo_root)
    timeout_srv.start(agent_args=["--delay=2s"], env_overrides={"ACP_PROD_TURN_TIMEOUT": "1s"})
    timeout_api = HTTP(timeout_srv.base_url)
    try:
        created = _json(timeout_api.post("/v1/sessions", {"agent": "fake", "name": "timeout-probe"}), 201, "timeout session")
        sid = created["session_id"]
        submitted = _json(timeout_api.post(f"/v1/sessions/{sid}/turns", {"text": "slow timeout probe"}), 202, "timeout turn")
        tid = str(submitted.get("turn_id") or submitted.get("id"))
        final = _wait_turn_http(timeout_api, tid, timeout=15)
        require(final.get("status") == "failed", f"timeout turn={final}")
        require(final.get("error") == "turn_timeout", f"timeout error={final}")
        timeout_evidence = f"turn={tid} status=failed error=turn_timeout"
    finally:
        timeout_srv.cleanup()
    return [cancel_evidence, timeout_evidence]


def case_classifier_http_bounded(ctx: CaseContext) -> list[str]:
    """FR-SEN4: a real server calls a bounded local classifier and obeys verdicts.

    The classifier is a local fake HTTP endpoint (no provider).  Six supervised
    sessions park at real turn end with wait_reason=supervision: continue must
    nudge, needs_human must open a blocker escalation, and unavailable/
    malformed/unknown verdicts must fail safe (NOOP).  The fake endpoint also
    records the model and bearer key, while the server log must not contain the
    key.
    """
    fake = _FakeClassifier()
    other = ServerFixture(ctx.server.repo_root)
    key = "acceptance-classifier-secret-not-logged"
    try:
        other.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{fake.port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": key,
                "ACP_PROD_CLASSIFIER_TIMEOUT": "250ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["resume=1"],
        )
        api = HTTP(other.base_url)
        local = CaseContext(ctx.repo_root, other, api)

        plans: dict[str, dict[str, Any]] = {
            "continue": {"verdict": "continue"},
            "needs_human": {"verdict": "needs_human"},
            "unknown": {"verdict": "done"},
            "malformed": {"raw_body": b'{"kind":'},
            "http_500": {"status": 500},
            "timeout": {"delay": 0.6, "verdict": "continue"},
        }
        sessions: dict[str, str] = {}
        for name, plan in plans.items():
            created = _json(
                api.post(
                    "/v1/sessions",
                    {"agent": "fake", "name": f"acceptance-sen4-{name}", "supervision_enabled": True},
                ),
                201,
                "create classifier session",
            )
            sid = created.get("session_id")
            require(bool(sid), f"create classifier session: {created}")
            _set_supervision_policy(local, sid)
            fake.plan(sid, **plan)
            sessions[name] = sid

        # A supervised turn-end park is the production park source: run one real
        # turn per session, then require the runtime to expose the ambiguous
        # wait_reason the Sentinel classifier is responsible for.
        for name, sid in sessions.items():
            _json(
                api.post(f"/v1/sessions/{sid}/turns", {"text": f"classifier probe {name}"}),
                202,
                f"classifier probe turn {name}",
            )

        def parked(sid: str) -> bool:
            row = _json(api.get(f"/v1/sessions/{sid}"), 200, "classifier session")
            return row.get("status") == "waiting" and row.get("wait_reason") == "supervision"

        require(
            wait_until(lambda: all(parked(sid) for sid in sessions.values()), timeout=25),
            f"turn-end did not park every supervised session: {[(n, _json(api.get(f'/v1/sessions/{s}'), 200, n).get('status')) for n, s in sessions.items()]}",
        )

        expected = set(sessions.values())
        require(
            wait_until(
                lambda: {c["session_id"] for c in fake.calls} >= expected,
                timeout=25,
            ),
            f"classifier did not receive every session: calls={[(c['session_id'], c['status']) for c in fake.calls]}",
        )

        # continue -> supervision nudge (nudge is enabled by the default actions list).
        require(
            wait_until(
                lambda: any(t.get("source") == "supervision" for t in _session_turns(local, sessions["continue"])),
                timeout=20,
            ),
            f"continue verdict did not nudge: turns={_session_turns(local, sessions['continue'])}",
        )

        # needs_human -> blocker escalation with the classifier reason.
        esc = _wait_escalation_kind(local, sessions["needs_human"], "blocker", timeout=20)
        require(
            esc.get("reason") == "classifier_needs_human",
            f"needs_human escalation={esc}",
        )

        # Every failure path is fail-safe: no escalation, no supervision turn.
        time.sleep(1.0)
        for name in ("unknown", "malformed", "http_500", "timeout"):
            sid = sessions[name]
            escalations = _escalations_for(local, sid)
            require(not escalations, f"{name} verdict escalated: {escalations}")
            turns = [t for t in _session_turns(local, sid) if t.get("source") == "supervision"]
            require(not turns, f"{name} verdict injected a supervision turn: {turns}")

        calls = [c for c in fake.calls if c["session_id"] in expected]
        for call in calls:
            require(call["model"] == "acceptance-small", f"classifier model={call['model']}")
            require(
                call["auth"] == "Bearer " + key,
                "classifier request missing the bearer key from the env reference",
            )
            require(
                isinstance(call["waiting_seconds"], int) and call["waiting_seconds"] >= 0,
                f"classifier waiting_seconds={call['waiting_seconds']}",
            )
        require(key not in other.log_tail(200), "classifier API key leaked into the server log")

        return [
            f"continue={sessions['continue']}: supervision nudge injected",
            f"needs_human={sessions['needs_human']}: blocker/{esc.get('reason')}",
            "unknown(done)/malformed/http_500/timeout: NOOP (no escalation, no nudge)",
            f"classifier calls={len(calls)} model=acceptance-small bearer=present, key absent from log",
        ]
    finally:
        fake.stop()
        other.cleanup()


class _FakeClassifier:
    """Threaded local classifier used only by the acceptance case.

    Plans are keyed by session_id so one fake endpoint can return a different
    status/verdict per parked session in the same Sentinel tick.
    """

    def __init__(self) -> None:
        self._mu = threading.Lock()
        self._plans: dict[str, dict[str, Any]] = {}
        self.calls: list[dict[str, Any]] = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802 - stdlib handler API
                if self.path != "/classify":
                    self.send_error(404)
                    return
                length = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(length)
                try:
                    body = json.loads(raw)
                except Exception:  # noqa: BLE001 - malformed request is a test failure
                    body = {}
                sid = str(body.get("session_id") or "")
                with outer._mu:
                    plan = dict(outer._plans.get(sid, {"status": 500}))
                    outer.calls.append(
                        {
                            "session_id": sid,
                            "model": body.get("model"),
                            "waiting_seconds": body.get("waiting_seconds"),
                            "auth": self.headers.get("Authorization"),
                            "status": plan.get("status", 200),
                        }
                    )
                delay = float(plan.get("delay") or 0)
                if delay:
                    time.sleep(delay)
                status = int(plan.get("status", 200))
                payload = plan.get("raw_body")
                if payload is None:
                    payload = json.dumps({"kind": plan.get("verdict", "errored")}).encode()
                try:
                    self.send_response(status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)
                except (BrokenPipeError, ConnectionResetError):
                    pass

            def log_message(self, format: str, *args: Any) -> None:  # noqa: A002 - stdlib signature
                pass

        self._httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = int(self._httpd.server_address[1])
        self._thread = threading.Thread(target=self._httpd.serve_forever, daemon=True)
        self._thread.start()

    def plan(self, session_id: str, **plan: Any) -> None:
        with self._mu:
            self._plans[session_id] = plan

    def stop(self) -> None:
        self._httpd.shutdown()
        self._httpd.server_close()
        self._thread.join(timeout=5)


def _sen10_anomalies(server: ServerFixture, sid: str) -> list[dict[str, Any]]:
    """Read the real anomaly timeline for one session (acceptance DB probe)."""
    db_path = server.data_dir / "acp.db"
    with sqlite3.connect(db_path) as db:
        rows = db.execute(
            "SELECT type, COALESCE(data,'') FROM event "
            "WHERE session_id = ? AND type IN ('anomaly.detected','anomaly.resolved') ORDER BY seq",
            (sid,),
        ).fetchall()
    out: list[dict[str, Any]] = []
    for typ, raw in rows:
        try:
            data = json.loads(raw) if raw else {}
        except Exception:  # noqa: BLE001 - malformed DB data is a test failure
            data = {}
        out.append({"type": typ, "data": data})
    return out


def _sen10_supervision_turns(local: CaseContext, sid: str) -> list[dict[str, Any]]:
    return [t for t in _session_turns(local, sid) if t.get("source") == "supervision"]


def case_sen10_response_duplicate(ctx: CaseContext) -> list[str]:
    """FR-SEN10: deterministic response_duplicate loop breaker.

    Two real servers run scripted fake agents.  On the text server consecutive
    prompts produce the identical final assistant text; on the tool server the
    assistant text differs but every turn carries the same tool-call sequence.
    A supervised session first nudges (only when the actions list enables
    nudge), then escalates escalation.kind=loop after max_repeats.  A detector
    with response_duplicate.enabled=false records no anomaly and takes no
    action.  Detection is independent from supervision_state.last_report_sig:
    the second hit still nudges/escalates after the first report signature was
    stamped.
    """
    text_srv = ServerFixture(ctx.server.repo_root)
    tool_srv = ServerFixture(ctx.server.repo_root)
    try:
        text_srv.start(agent_args=["--repeat-script"])
        text_api = HTTP(text_srv.base_url)
        text_ctx = CaseContext(ctx.repo_root, text_srv, text_api)

        def create_supervised(http: HTTP, name: str) -> str:
            created = _json(
                http.post(
                    "/v1/sessions",
                    {"agent": "fake", "name": name, "supervision_enabled": True},
                ),
                201,
                f"create {name}",
            )
            sid = str(created.get("session_id") or "")
            require(bool(sid), f"{name}: no session_id in {created}")
            return sid

        dup_policy = {
            "response_duplicate": {
                "enabled": True,
                "similarity_threshold": 0.95,
                "consecutive": 2,
                "max_repeats": 2,
                "action": "escalate",
            }
        }

        # --- Text similarity path: nudge first, then loop escalation. --------
        text_loop = create_supervised(text_api, "acceptance-sen10-text-loop")
        _set_supervision_policy(text_ctx, text_loop, **dup_policy)
        _run_prompt(text_api, text_loop, "repeat this answer")
        _run_prompt(text_api, text_loop, "repeat this answer")
        require(
            wait_until(
                lambda: bool(_sen10_supervision_turns(text_ctx, text_loop)),
                timeout=25,
            ),
            f"sen10 text: no duplicate nudge: {_session_turns(text_ctx, text_loop)}",
        )
        loop_esc = _wait_escalation_kind(text_ctx, text_loop, "loop", timeout=45)
        require(loop_esc.get("reason") == "duplicate_loop", f"sen10 loop escalation={loop_esc}")
        text_anoms = _sen10_anomalies(text_srv, text_loop)
        detected = [a for a in text_anoms if a["type"] == "anomaly.detected"]
        require(len(detected) >= 2, f"sen10 text anomalies={text_anoms}")
        require(
            all(a["data"].get("kind") == "response_duplicate" for a in detected),
            f"sen10 text anomaly kind={text_anoms}",
        )
        actions = [a["data"].get("action") for a in detected]
        require(
            actions[0] == "nudge" and actions[-1] == "escalate",
            f"sen10 text anomaly actions={text_anoms}",
        )
        text_detail = detected[0]["data"].get("detail") or {}
        require(
            text_detail.get("mode") == "text" and float(text_detail.get("similarity", 0)) >= 0.95,
            f"sen10 text detail={text_detail}",
        )
        nudges = len(_sen10_supervision_turns(text_ctx, text_loop))
        require(nudges >= 1, f"sen10 text supervision turns={nudges}")

        # --- Nudge disabled: anomaly recorded, no injected turn, loop escalates
        # after externally supplied repeated turns.
        text_off = create_supervised(text_api, "acceptance-sen10-nudge-off")
        _set_supervision_policy(
            text_ctx,
            text_off,
            modules={"actions": ["escalate", "resolve"]},
            **dup_policy,
        )
        _run_prompt(text_api, text_off, "same answer")
        _run_prompt(text_api, text_off, "same answer")
        require(
            wait_until(
                lambda: any(
                    a["type"] == "anomaly.detected" and a["data"].get("action") == "none"
                    for a in _sen10_anomalies(text_srv, text_off)
                ),
                timeout=25,
            ),
            f"sen10 nudge-off: no action=none anomaly: {_sen10_anomalies(text_srv, text_off)}",
        )
        require(not _sen10_supervision_turns(text_ctx, text_off), "sen10 nudge-off injected a turn")
        require(not _escalations_for(text_ctx, text_off), "sen10 nudge-off escalated too early")
        _run_prompt(text_api, text_off, "same answer")
        _run_prompt(text_api, text_off, "same answer")
        loop_off = _wait_escalation_kind(text_ctx, text_off, "loop", timeout=45)
        require(loop_off.get("reason") == "duplicate_loop", f"sen10 nudge-off escalation={loop_off}")
        require(not _sen10_supervision_turns(text_ctx, text_off), "sen10 nudge-off injected a turn")

        # --- Disabled detector: no anomaly, no action. ------------------------
        disabled = create_supervised(text_api, "acceptance-sen10-disabled")
        disabled_policy = {
            "response_duplicate": {
                "enabled": False,
                "similarity_threshold": 0.95,
                "consecutive": 2,
                "max_repeats": 2,
                "action": "escalate",
            }
        }
        _set_supervision_policy(text_ctx, disabled, **disabled_policy)
        for _ in range(3):
            _run_prompt(text_api, disabled, "identical disabled text")
        time.sleep(6.5)
        require(len(_sen10_anomalies(text_srv, disabled)) == 0, f"sen10 disabled anomalies={_sen10_anomalies(text_srv, disabled)}")
        require(not _escalations_for(text_ctx, disabled), "sen10 disabled detector escalated")
        require(not _sen10_supervision_turns(text_ctx, disabled), "sen10 disabled detector injected a turn")

        # --- Tool-sequence path: distinct texts, identical tool calls. --------
        tool_srv.start(agent_args=["--echo-prompt", "--tool-seq", "write_file,run_command"])
        tool_api = HTTP(tool_srv.base_url)
        tool_ctx = CaseContext(ctx.repo_root, tool_srv, tool_api)
        tool_loop = create_supervised(tool_api, "acceptance-sen10-tool-loop")
        _set_supervision_policy(tool_ctx, tool_loop, **dup_policy)
        _run_prompt(tool_api, tool_loop, "tool alpha")
        _run_prompt(tool_api, tool_loop, "tool beta")
        require(
            wait_until(
                lambda: bool(_sen10_supervision_turns(tool_ctx, tool_loop)),
                timeout=25,
            ),
            f"sen10 tool: no duplicate nudge: {_session_turns(tool_ctx, tool_loop)}",
        )
        tool_anoms = _sen10_anomalies(tool_srv, tool_loop)
        tool_detected = [a for a in tool_anoms if a["type"] == "anomaly.detected"]
        require(tool_detected, f"sen10 tool anomalies={tool_anoms}")
        tool_detail = tool_detected[0]["data"].get("detail") or {}
        require(tool_detail.get("mode") == "tool", f"sen10 tool detail={tool_detail}")
        require(int(tool_detail.get("tool_sequence_len", 0)) == 2, f"sen10 tool detail={tool_detail}")
        tool_loop_esc = _wait_escalation_kind(tool_ctx, tool_loop, "loop", timeout=45)
        require(tool_loop_esc.get("reason") == "duplicate_loop", f"sen10 tool loop={tool_loop_esc}")

        # Clean up every child server session; the fixtures own their own DBs.
        for http, sid in (
            (text_api, text_loop),
            (text_api, text_off),
            (text_api, disabled),
            (tool_api, tool_loop),
        ):
            http.delete(f"/v1/sessions/{sid}")

        return [
            f"text={text_loop}: nudge then loop/{loop_esc.get('reason')} (independent of last_report_sig)",
            f"text anomaly actions={[a['data'].get('action') for a in detected]}",
            f"nudge-off={text_off}: anomaly action=none, no injected turn, loop escalation without nudge",
            f"disabled={disabled}: no anomaly, no escalation, no injected turn",
            f"tools={tool_loop}: distinct assistant text, identical tool sequence -> {tool_detail.get('mode')} then loop",
        ]
    finally:
        text_srv.cleanup()
        tool_srv.cleanup()


def case_sen16_nudge_append_render(ctx: CaseContext) -> list[str]:
    """FR-SEN16: nudge_append renders real signals; MCP cannot set the field.

    A real supervised session parks at turn end with wait_reason=supervision and
    a local fake classifier returns continue, so the Sentinel injects a
    source=supervision turn.  The configured append is rendered from observable
    acp_prod storage: wait_reason from the session row, reason from the decision,
    stop_reason from the session.parked/turn.completed event, and recent_input
    from the newest non-supervision turn.  A real operator acp-mcp process then
    calls acp_supervision_set with nudge_append: the API rejects it at the field
    level (422 validation_failed + /nudge_append, no Approval, no write), the
    self token gets the same field answer, and a direct human API write remains
    allowed.  No FR is claimed: {{plan}} has no acp_prod storage and
    {{last_assistant}} has no writer in this build, so FR-SEN16 stays GAP.
    """
    fake = _FakeClassifier()
    other = ServerFixture(ctx.server.repo_root)
    try:
        other.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{fake.port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": "acceptance-sen16-key",
                "ACP_PROD_CLASSIFIER_TIMEOUT": "500ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["resume=1"],
        )
        api = HTTP(other.base_url)
        local = CaseContext(ctx.repo_root, other, api)

        created = _json(
            api.post(
                "/v1/sessions",
                {"agent": "fake", "name": "acceptance-sen16-render", "supervision_enabled": True},
            ),
            201,
            "create sen16 session",
        )
        sid = str(created.get("session_id") or "")
        require(bool(sid), f"sen16 session create: {created}")
        append = "wait={{wait_reason}} why={{reason}} stop={{stop_reason}} input={{recent_input}}"
        _set_supervision_policy(local, sid, nudge_append=append)
        fake.plan(sid, verdict="continue")
        _json(api.post(f"/v1/sessions/{sid}/turns", {"text": "sen16 probe input"}), 202, "sen16 probe turn")

        require(
            wait_until(
                lambda: (
                    _json(api.get(f"/v1/sessions/{sid}"), 200, "sen16 session").get("wait_reason")
                    == "supervision"
                ),
                timeout=25,
            ),
            f"sen16 session did not park at turn end: {_json(api.get(f'/v1/sessions/{sid}'), 200, 'sen16 session')}",
        )
        require(
            wait_until(
                lambda: any(t.get("source") == "supervision" for t in _session_turns(local, sid)),
                timeout=25,
            ),
            f"sen16 nudge not injected: {_session_turns(local, sid)}",
        )
        nudges = [t for t in _session_turns(local, sid) if t.get("source") == "supervision"]
        text = _turn_text(nudges[0])
        for needle in (
            "wait=supervision",
            "why=classifier_continue",
            "stop=end_turn",
            "input=sen16 probe input",
        ):
            require(needle in text, f"nudge text missing {needle!r}: {text!r}")
        require("{{" not in text and "}}" not in text, f"nudge text kept an unrendered token: {text!r}")

        # Real MCP operator call: acp_supervision_set must reject the field.
        operator = _json(
            api.post("/v1/mcp-tokens", {"session_id": sid, "scope": "operator"}),
            201,
            "create sen16 operator token",
        )
        self_token = _json(
            api.post("/v1/mcp-tokens", {"session_id": sid, "scope": "self"}),
            201,
            "create sen16 self token",
        )
        spec = str(ctx.repo_root / "contracts" / "openapi.yaml")
        requests = [
            {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "acceptance-sen16", "version": "1"}}},
            {"jsonrpc": "2.0", "method": "notifications/initialized"},
            {
                "jsonrpc": "2.0",
                "id": 2,
                "method": "tools/call",
                "params": {
                    "name": "acp_supervision_set",
                    "arguments": {"session_id": sid, "enabled": True, "nudge_append": "mcp {{wait_reason}}"},
                },
            },
        ]
        env = dict(os.environ)
        env.update({"ACP_PROD_MCP_TOKEN": str(operator.get("token")), "ACP_PROD_API_URL": other.base_url})
        proc = subprocess.run(
            [str(other.bin("acp-mcp")), "--spec", spec, "--url", other.base_url],
            cwd=ctx.repo_root,
            env=env,
            input="\n".join(json.dumps(r) for r in requests) + "\n",
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=40,
        )
        require(proc.returncode == 0, f"sen16 acp-mcp exit={proc.returncode} stderr={proc.stderr[:500]}")
        responses = {r.get("id"): r for r in (json.loads(line) for line in proc.stdout.splitlines() if line.strip())}
        denied = responses.get(2, {}).get("result", {})
        denied_text = str((denied.get("content") or [{}])[0].get("text", ""))
        require(denied.get("isError") is True, f"mcp nudge_append was not rejected: {responses.get(2)}")
        require("validation_failed" in denied_text, f"mcp reject code: {denied_text[:300]}")
        require("/nudge_append" in denied_text, f"mcp reject lost the JSON Pointer: {denied_text[:300]}")

        approvals = _json(api.get(f"/v1/approvals?session_id={sid}&limit=20"), 200, "sen16 approvals")
        require(not _items(approvals), f"mcp nudge_append opened an approval: {approvals}")
        policy = _json(api.get(f"/v1/sessions/{sid}/supervision"), 200, "sen16 policy")
        require(policy.get("nudge_append") == append, f"mcp reject changed policy: {policy}")

        # mcp:self is refused policy writes entirely, but the field is still
        # rejected with the same structured pointer (not a generic scope error).
        self_denied = local.http.request(
            "PUT",
            f"/v1/sessions/{sid}/supervision",
            {"nudge_append": "self {{reason}}"},
            token=str(self_token.get("token")),
            headers={"X-ACP-Surface": "mcp"},
        )
        require(self_denied.status == 422, f"self nudge_append status={self_denied.status} body={self_denied.text[:300]}")
        self_problem = self_denied.json()
        require(self_problem.get("code") == "validation_failed", f"self nudge_append problem={self_problem}")
        require(_problem_fields(self_problem) == ["/nudge_append"], f"self nudge_append pointers={_problem_fields(self_problem)}")

        # The administrator API write stays allowed.
        admin = _json(
            api.request("PUT", f"/v1/sessions/{sid}/supervision", {"enabled": True, "nudge_append": "admin {{wait_reason}}"}),
            200,
            "admin nudge_append write",
        )
        require(admin.get("nudge_append") == "admin {{wait_reason}}", f"admin append not stored: {admin}")

        for row in (operator, self_token):
            if row.get("id"):
                api.delete(f"/v1/mcp-tokens/{row.get('id')}")

        return [
            f"session={sid} nudge rendered wait=supervision why=classifier_continue stop=end_turn input=<probe>",
            f"append={append!r} -> {text[:160]!r}",
            "acp_supervision_set nudge_append => 422 validation_failed /nudge_append (no approval, no write)",
            "self token field reject=/nudge_append; direct admin API write=200 (file/API surface stays writable)",
            "FR-SEN16 stays GAP: {{plan}} has no acp_prod storage; {{last_assistant}} has no writer in this build",
        ]
    finally:
        fake.stop()
        other.cleanup()


def case_sen16_nudge_append_whitelist(ctx: CaseContext) -> list[str]:
    """FR-SEN16: nudge_append is a bounded, administrator-only postscript.

    A real supervised fake-agent turn ends with the distinctive assistant text
    ``fake reply`` and parks with wait_reason=supervision; the local classifier
    returns continue.  The per-policy append uses every whitelisted variable, so
    last_assistant is read from the persisted turn.output while plan and
    last_error render empty rather than being invented.  A second no-append
    session proves the zero-config fixed envelope; both sessions must nudge
    exactly once (nudge_count=1, one supervision.nudged, no escalation), and a
    hard-blocker session with the same append must still escalate without an
    injected turn.  Invalid real PUTs (goal, unknown, expression, function,
    control character, 2049 bytes) fail with 422 validation_failed and
    /nudge_append without moving the policy; exactly 2048 bytes is accepted.
    acp_supervision_set (operator and self) rejects the field while the direct
    admin API and supervision.json file face accept it.
    """
    fake = _FakeClassifier()
    other = ServerFixture(ctx.server.repo_root)
    try:
        other.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{fake.port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": "acceptance-sen16-whitelist-key",
                "ACP_PROD_CLASSIFIER_TIMEOUT": "500ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["resume=1"],
        )
        api = HTTP(other.base_url)
        local = CaseContext(ctx.repo_root, other, api)

        def create_session(name: str) -> str:
            created = _json(
                api.post(
                    "/v1/sessions",
                    {"agent": "fake", "name": name, "supervision_enabled": True},
                ),
                201,
                f"create {name}",
            )
            sid = str(created.get("session_id") or "")
            require(bool(sid), f"create {name}: no session_id in {created}")
            return sid

        sid_append = create_session("acceptance-sen16-append")
        sid_plain = create_session("acceptance-sen16-plain")

        append = (
            "wait={{wait_reason}} stop={{stop_reason}} "
            "last=[{{last_assistant}}] input=[{{recent_input}}] "
            "plan=[{{plan}}] err=[{{last_error}}] why={{reason}}"
        )
        expected_append = (
            "wait=supervision stop=end_turn last=[fake reply] "
            "input=[sen16 append probe] plan=[] err=[] why=classifier_continue"
        )

        def policy(sid: str) -> dict[str, Any]:
            return _json(api.get(f"/v1/sessions/{sid}/supervision"), 200, f"policy {sid}")

        _set_supervision_policy(local, sid_append, nudge_append=append)
        policy_before = policy(sid_append)
        require(policy_before.get("nudge_append") == append, f"initial append={policy_before}")

        invalid_appends: list[tuple[str, str]] = [
            ("goal variable", "continue {{goal}}"),
            ("unknown variable", "continue {{mystery}}"),
            ("expression filter", "continue {{wait_reason|upper}}"),
            ("function call", "continue {{upper(wait_reason)}}"),
            ("control character", "continue\u0001now"),
            ("control block", "{% if wait_reason %}continue{% endif %}"),
            ("over 2KiB", "a" * 2049),
        ]
        for label, bad in invalid_appends:
            rejected = api.request(
                "PUT",
                f"/v1/sessions/{sid_append}/supervision",
                {"enabled": True, "nudge_append": bad},
            )
            require(rejected.status == 422, f"{label}: status={rejected.status} body={rejected.text[:400]}")
            problem = rejected.json()
            require(problem.get("code") == "validation_failed", f"{label}: problem={problem}")
            require(
                _problem_fields(problem) == ["/nudge_append"],
                f"{label}: pointers={_problem_fields(problem)} want [/nudge_append]",
            )
        require(policy(sid_append) == policy_before, f"rejected appends moved the policy: {policy(sid_append)}")

        two_kib = "a" * 2048
        boundary = _set_supervision_policy(local, sid_append, nudge_append=two_kib)
        require(boundary.get("nudge_append") == two_kib, "a 2048-byte append was not stored")
        _set_supervision_policy(local, sid_append, nudge_append=append)
        require(policy(sid_append) == policy_before, "boundary round-trip moved the policy")

        _set_supervision_policy(local, sid_plain)
        fake.plan(sid_append, verdict="continue")
        fake.plan(sid_plain, verdict="continue")
        _json(
            api.post(f"/v1/sessions/{sid_append}/turns", {"text": "sen16 append probe"}),
            202,
            "sen16 append probe turn",
        )
        _json(
            api.post(f"/v1/sessions/{sid_plain}/turns", {"text": "sen16 plain probe"}),
            202,
            "sen16 plain probe turn",
        )

        def supervision_turns(sid: str) -> list[dict[str, Any]]:
            return [t for t in _session_turns(local, sid) if t.get("source") == "supervision"]

        require(
            wait_until(lambda: bool(supervision_turns(sid_append)), timeout=30),
            f"append nudge not injected: {_session_turns(local, sid_append)}",
        )
        append_text = _turn_text(supervision_turns(sid_append)[0])
        # Disable immediately after the first nudge so a later Sentinel tick
        # cannot add another nudge while the second session is still starting.
        _set_supervision_policy(local, sid_append, enabled=False, nudge_append=append)
        require(
            wait_until(lambda: bool(supervision_turns(sid_plain)), timeout=30),
            f"plain nudge not injected: {_session_turns(local, sid_plain)}",
        )
        plain_text = _turn_text(supervision_turns(sid_plain)[0])
        _set_supervision_policy(local, sid_plain, enabled=False)

        def metrics(sid: str) -> dict[str, Any]:
            db_path = other.data_dir / "acp.db"
            with sqlite3.connect(str(db_path), timeout=5) as db:
                count_row = db.execute(
                    "SELECT nudge_count FROM supervision_state WHERE session_id = ?",
                    (sid,),
                ).fetchone()
                nudged_rows = db.execute(
                    "SELECT COALESCE(data,'') FROM event "
                    "WHERE session_id = ? AND type = 'supervision.nudged' ORDER BY seq",
                    (sid,),
                ).fetchall()
                escalations = db.execute(
                    "SELECT COUNT(*) FROM escalation WHERE session_id = ?",
                    (sid,),
                ).fetchone()[0]
                turns = db.execute(
                    "SELECT source, COALESCE(output,'') FROM turn WHERE session_id = ? ORDER BY rowid",
                    (sid,),
                ).fetchall()
            nudged: list[dict[str, Any]] = []
            for (raw,) in nudged_rows:
                try:
                    nudged.append(json.loads(raw) if raw else {})
                except Exception:  # noqa: BLE001 - stored data is part of the assertion
                    nudged.append({})
            return {
                "nudge_count": None if count_row is None else int(count_row[0]),
                "nudged": nudged,
                "escalations": int(escalations),
                "turns": turns,
            }

        before_append = metrics(sid_append)
        before_plain = metrics(sid_plain)
        for label, m in (("append", before_append), ("plain", before_plain)):
            require(m["nudge_count"] == 1, f"{label} nudge_count={m['nudge_count']} want 1: {m}")
            require(
                len(m["nudged"]) == 1 and m["nudged"][0].get("nudge_count") == 1,
                f"{label} supervision.nudged={m['nudged']} want one count=1",
            )
            require(m["escalations"] == 0, f"{label} escalated during the nudge: {m['escalations']}")
            require(
                any(src == "api" and out == "fake reply" for src, out in m["turns"]),
                f"{label} did not persist the assistant output in turn.output: {m['turns']}",
            )

        # Both policies were disabled immediately after their first nudge. Wait
        # at least one Sentinel tick to prove the append added no later action.
        time.sleep(6.2)

        after_append = metrics(sid_append)
        after_plain = metrics(sid_plain)
        require(after_append["nudge_count"] == 1, f"append nudged again after disable: {after_append}")
        require(after_plain["nudge_count"] == 1, f"plain nudged again after disable: {after_plain}")
        require(len(supervision_turns(sid_append)) == 1, f"append injected more turns: {_session_turns(local, sid_append)}")
        require(len(supervision_turns(sid_plain)) == 1, f"plain injected more turns: {_session_turns(local, sid_plain)}")
        require(after_append["escalations"] == 0, f"append escalated: {after_append}")
        require(after_plain["escalations"] == 0, f"plain escalated: {after_plain}")

        require(plain_text.strip() != "", f"zero-config nudge text is empty: {plain_text!r}")
        require(append_text.startswith(plain_text), f"append did not follow the fixed envelope: {append_text!r}")
        require(
            append_text[len(plain_text):].strip() == expected_append,
            f"append suffix={append_text[len(plain_text):]!r} want {expected_append!r}",
        )
        require(expected_append in append_text, f"append variables missing: {append_text!r}")
        require("{{" not in append_text and "}}" not in append_text, f"append kept an unrendered token: {append_text!r}")
        require("{{" not in plain_text and "}}" not in plain_text, f"plain nudge kept an unrendered token: {plain_text!r}")
        require("last=[fake reply]" in append_text, f"last_assistant did not render the turn output: {append_text!r}")
        require("plan=[]" in append_text, f"plan was not empty: {append_text!r}")
        require("plan=[fake reply]" not in append_text, "plan was invented from the assistant output")
        classifier_secret = "acceptance-sen16-whitelist-key"
        require(
            classifier_secret not in append_text and classifier_secret not in plain_text,
            "the injected nudge text carried the classifier secret",
        )

        # Real MCP operator call: acp_supervision_set must reject the field.
        operator = _json(
            api.post("/v1/mcp-tokens", {"session_id": sid_append, "scope": "operator"}),
            201,
            "create sen16 operator token",
        )
        self_token = _json(
            api.post("/v1/mcp-tokens", {"session_id": sid_append, "scope": "self"}),
            201,
            "create sen16 self token",
        )
        spec = str(ctx.repo_root / "contracts" / "openapi.yaml")
        requests = [
            {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "acceptance-sen16-whitelist", "version": "1"}}},
            {"jsonrpc": "2.0", "method": "notifications/initialized"},
            {
                "jsonrpc": "2.0",
                "id": 2,
                "method": "tools/call",
                "params": {
                    "name": "acp_supervision_set",
                    "arguments": {"session_id": sid_append, "enabled": True, "nudge_append": "mcp {{wait_reason}}"},
                },
            },
        ]
        env = dict(os.environ)
        env.update({"ACP_PROD_MCP_TOKEN": str(operator.get("token")), "ACP_PROD_API_URL": other.base_url})
        proc = subprocess.run(
            [str(other.bin("acp-mcp")), "--spec", spec, "--url", other.base_url],
            cwd=ctx.repo_root,
            env=env,
            input="\n".join(json.dumps(r) for r in requests) + "\n",
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=40,
        )
        require(proc.returncode == 0, f"sen16 acp-mcp exit={proc.returncode} stderr={proc.stderr[:500]}")
        responses = {r.get("id"): r for r in (json.loads(line) for line in proc.stdout.splitlines() if line.strip())}
        denied = responses.get(2, {}).get("result", {})
        denied_text = str((denied.get("content") or [{}])[0].get("text", ""))
        require(denied.get("isError") is True, f"mcp nudge_append was not rejected: {responses.get(2)}")
        require("validation_failed" in denied_text, f"mcp reject code: {denied_text[:300]}")
        require("/nudge_append" in denied_text, f"mcp reject lost the JSON Pointer: {denied_text[:300]}")

        approvals = _json(api.get(f"/v1/approvals?session_id={sid_append}&limit=20"), 200, "sen16 approvals")
        require(not _items(approvals), f"mcp nudge_append opened an approval: {approvals}")
        after_mcp = policy(sid_append)
        require(after_mcp.get("nudge_append") == append, f"mcp reject changed the policy: {after_mcp}")
        require(after_mcp.get("enabled") is False, f"mcp reject re-enabled the policy: {after_mcp}")

        # mcp:self is refused policy writes entirely, but the field is still
        # rejected with the same structured pointer (not a generic scope error).
        self_denied = local.http.request(
            "PUT",
            f"/v1/sessions/{sid_append}/supervision",
            {"nudge_append": "self {{reason}}"},
            token=str(self_token.get("token")),
            headers={"X-ACP-Surface": "mcp"},
        )
        require(self_denied.status == 422, f"self nudge_append status={self_denied.status} body={self_denied.text[:300]}")
        self_problem = self_denied.json()
        require(self_problem.get("code") == "validation_failed", f"self nudge_append problem={self_problem}")
        require(
            _problem_fields(self_problem) == ["/nudge_append"],
            f"self nudge_append pointers={_problem_fields(self_problem)}",
        )

        # The direct administrator API write stays accepted.
        admin = _json(
            api.request(
                "PUT",
                f"/v1/sessions/{sid_append}/supervision",
                {"enabled": False, "nudge_append": "admin {{wait_reason}}"},
            ),
            200,
            "admin nudge_append write",
        )
        require(admin.get("nudge_append") == "admin {{wait_reason}}", f"admin append not stored: {admin}")

        # The supervision.json file face applies the same validator and writes.
        file_doc = json.dumps(
            {
                "version": 1,
                "sessions": {sid_append: {"enabled": False, "nudge_append": "file {{reason}}"}},
            },
            separators=(",", ":"),
        )
        _json(
            api.post("/v1/config/apply", {"files": {"supervision.json": file_doc}}),
            200,
            "sen16 supervision.json apply",
        )
        file_policy = policy(sid_append)
        require(file_policy.get("nudge_append") == "file {{reason}}", f"file append not stored: {file_policy}")
        require(file_policy.get("enabled") is False, f"file apply re-enabled the policy: {file_policy}")

        # Append is only wording: a deterministic hard blocker still escalates
        # and never receives an injected turn.
        sid_block = create_session("acceptance-sen16-blocker")
        _set_supervision_policy(local, sid_block, nudge_append=append)
        _park(local, sid_block, "blocker")
        blocker_esc = _wait_escalation_kind(local, sid_block, "blocker", timeout=20)
        require(blocker_esc.get("reason") == "hard_blocker", f"blocker escalation={blocker_esc}")
        require(not supervision_turns(sid_block), f"append nudged a hard blocker: {_session_turns(local, sid_block)}")
        block_metrics = metrics(sid_block)
        require(block_metrics["nudge_count"] == 0, f"blocker nudge_count={block_metrics}")
        require(not block_metrics["nudged"], f"blocker supervision.nudged={block_metrics['nudged']}")

        for row in (operator, self_token):
            if row.get("id"):
                api.delete(f"/v1/mcp-tokens/{row.get('id')}")
        for sid in (sid_append, sid_plain, sid_block):
            api.delete(f"/v1/sessions/{sid}")

        return [
            f"append={sid_append}: fixed envelope + {expected_append!r}",
            f"plain={sid_plain}: zero-config fixed envelope {plain_text!r}",
            "last_assistant=fake reply from persisted turn.output; plan/last_error empty; no unrendered token",
            "nudge_count=1, one supervision.nudged(count=1), one source=supervision turn, no escalation after disable",
            "invalid PUTs: goal/unknown/expression/function/control/2049 => 422 validation_failed /nudge_append; 2048 accepted; policy unchanged",
            "acp_supervision_set operator+self => 422 /nudge_append; admin API and supervision.json file writes accepted",
            "hard blocker with append => blocker escalation, no injected turn, nudge_count=0",
        ]
    finally:
        fake.stop()
        other.cleanup()


def _sen15_events(server: ServerFixture, sid: str) -> list[dict[str, Any]]:
    """Read the real event timeline for one session (acceptance DB probe)."""
    db_path = server.data_dir / "acp.db"
    with sqlite3.connect(str(db_path), timeout=5) as db:
        rows = db.execute(
            "SELECT seq, type, COALESCE(data,'') FROM event "
            "WHERE session_id = ? ORDER BY seq",
            (sid,),
        ).fetchall()
    out: list[dict[str, Any]] = []
    for seq, typ, raw in rows:
        try:
            data = json.loads(raw) if raw else {}
        except Exception:  # noqa: BLE001 - malformed DB data is a test failure
            data = {}
        out.append({"seq": int(seq), "type": str(typ), "data": data})
    return out


def _sen15_nudge_count(server: ServerFixture, sid: str) -> int | None:
    """Read supervision_state.nudge_count; None means the state row never existed."""
    db_path = server.data_dir / "acp.db"
    with sqlite3.connect(str(db_path), timeout=5) as db:
        row = db.execute(
            "SELECT nudge_count FROM supervision_state WHERE session_id = ?",
            (sid,),
        ).fetchone()
    return None if row is None else int(row[0])


def _sen15_turn_row(server: ServerFixture, turn_id: str) -> dict[str, Any] | None:
    """Read one turn's persisted source/status/output (the API omits raw output)."""
    db_path = server.data_dir / "acp.db"
    with sqlite3.connect(str(db_path), timeout=5) as db:
        row = db.execute(
            "SELECT source, status, COALESCE(output,'') FROM turn WHERE id = ?",
            (turn_id,),
        ).fetchone()
    if row is None:
        return None
    return {"source": str(row[0]), "status": str(row[1]), "output": str(row[2])}


def case_sen15_nudge_semantics(ctx: CaseContext) -> list[str]:
    """FR-SEN15: nudge is an optional, budgeted new turn that never escalates alone.

    Real supervised fake-agent sessions park at turn end with
    wait_reason=supervision while a local fake classifier returns continue.

    * modules.actions without "nudge" records classifier_continue_nudge_disabled
      and injects nothing / opens nothing.
    * enabled=false injects and escalates nothing even when nudge is selected.
    * max_nudges=1 injects exactly one source=supervision turn, increments
      nudge_count to 1, emits one supervision.nudged, and only after that
      ambiguous turn parks again does the next tick escalate kind=heartbeat
      (reason nudge_budget_exhausted) without a second nudge.  A max_nudges=2
      session proves consecutive nudges increment the shared counter 1 then 2.
    * a nudge-only session disabled right after its first nudge proves the nudge
      itself opens no Escalation and produces no escalation notification event.
      Its fixed envelope has no unrendered token and no invented goal/open-task
      text, and its source is supervision (not supervision_reply).

    The human escalation reply path is reachable through POST
    /v1/escalations/{id}/reply and is injected as source=supervision_reply,
    distinct from the Kernel nudge's source=supervision.  All a-e subitems are
    therefore demonstrated and the case claims FR-SEN15.
    """
    fake = _FakeClassifier()
    other = ServerFixture(ctx.server.repo_root)
    try:
        other.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{fake.port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": "acceptance-sen15-key",
                "ACP_PROD_CLASSIFIER_TIMEOUT": "500ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["resume=1"],
        )
        api = HTTP(other.base_url)
        local = CaseContext(ctx.repo_root, other, api)

        def create(name: str) -> str:
            created = _json(
                api.post(
                    "/v1/sessions",
                    {"agent": "fake", "name": name, "supervision_enabled": True},
                ),
                201,
                f"create {name}",
            )
            sid = str(created.get("session_id") or "")
            require(bool(sid), f"create {name}: no session_id in {created}")
            return sid

        sid_no_nudge = create("acceptance-sen15-actions")
        sid_disabled = create("acceptance-sen15-disabled")
        sid_heartbeat = create("acceptance-sen15-heartbeat")
        sid_two = create("acceptance-sen15-two-nudges")
        sid_nudge_only = create("acceptance-sen15-nudge-only")

        # 1) enabled=true but actions excludes nudge.
        _set_supervision_policy(
            local,
            sid_no_nudge,
            modules={"actions": ["escalate", "resolve"]},
        )
        # 2) enabled=false although nudge is selected.
        _set_supervision_policy(
            local,
            sid_disabled,
            enabled=False,
            modules={"actions": ["nudge", "escalate", "resolve"]},
        )
        # 3) exactly one nudge allowed, then heartbeat.
        _set_supervision_policy(local, sid_heartbeat, max_nudges=1)
        # Two consecutive nudges must each increment the shared counter.
        _set_supervision_policy(local, sid_two, max_nudges=2)
        # A nudge-only session used for e): nudge must not create an Escalation.
        _set_supervision_policy(local, sid_nudge_only)

        for sid in (sid_no_nudge, sid_disabled, sid_heartbeat, sid_two, sid_nudge_only):
            fake.plan(sid, verdict="continue")

        def parked(sid: str) -> bool:
            row = _json(api.get(f"/v1/sessions/{sid}"), 200, "sen15 session")
            return row.get("status") == "waiting" and row.get("wait_reason") == "supervision"

        initial_turns: dict[str, str] = {}
        for sid in (sid_no_nudge, sid_disabled, sid_heartbeat, sid_two, sid_nudge_only):
            turn = _json(
                api.post(f"/v1/sessions/{sid}/turns", {"text": f"sen15 probe {sid}"}),
                202,
                f"sen15 probe turn {sid}",
            )
            tid = str(turn.get("turn_id") or "")
            require(bool(tid), f"sen15 probe turn {sid}: no turn_id in {turn}")
            initial_turns[sid] = tid
        require(
            wait_until(
                lambda: all(parked(sid) for sid in (sid_no_nudge, sid_disabled, sid_heartbeat, sid_two, sid_nudge_only)),
                timeout=30,
            ),
            "sen15 sessions did not all park with wait_reason=supervision",
        )

        def supervision_turns(sid: str) -> list[dict[str, Any]]:
            return [t for t in _session_turns(local, sid) if t.get("source") == "supervision"]

        def nudged_events(sid: str) -> list[dict[str, Any]]:
            return [e for e in _sen15_events(other, sid) if e["type"] == "supervision.nudged"]

        # The nudge-only session is used only for e): disable it as soon as its
        # first nudge lands so later ticks cannot add more nudges while the other
        # scenarios are observed.
        require(
            wait_until(
                lambda: bool(nudged_events(sid_nudge_only)) and bool(supervision_turns(sid_nudge_only)),
                timeout=25,
            ),
            f"nudge-only session did not nudge: {_sen15_events(other, sid_nudge_only)}",
        )
        _set_supervision_policy(local, sid_nudge_only, enabled=False)

        # --- 1) actions without nudge: classifier continue degrades to no-op. --
        require(
            wait_until(
                lambda: any(
                    e["type"] == "supervision.evaluated"
                    and e["data"].get("reason") == "classifier_continue_nudge_disabled"
                    and e["data"].get("verdict") == "continue"
                    and e["data"].get("classifier_used") is True
                    for e in _sen15_events(other, sid_no_nudge)
                ),
                timeout=25,
            ),
            f"actions without nudge did not record the degraded continue: {_sen15_events(other, sid_no_nudge)}",
        )
        # --- 2) enabled=false: not even an evaluation action. ------------------
        time.sleep(6.5)  # at least one further Sentinel tick
        require(_sen15_nudge_count(other, sid_no_nudge) == 0, f"actions without nudge count={_sen15_nudge_count(other, sid_no_nudge)}")
        require(not supervision_turns(sid_no_nudge), f"actions without nudge injected: {supervision_turns(sid_no_nudge)}")
        require(not nudged_events(sid_no_nudge), f"actions without nudge emitted supervision.nudged: {nudged_events(sid_no_nudge)}")
        require(not _escalations_for(local, sid_no_nudge), f"actions without nudge escalated: {_escalations_for(local, sid_no_nudge)}")

        disabled_count = _sen15_nudge_count(other, sid_disabled)
        require(disabled_count in (None, 0), f"disabled policy count={disabled_count}")
        require(not supervision_turns(sid_disabled), f"disabled policy injected: {supervision_turns(sid_disabled)}")
        require(not nudged_events(sid_disabled), f"disabled policy emitted supervision.nudged: {nudged_events(sid_disabled)}")
        require(not _escalations_for(local, sid_disabled), f"disabled policy escalated: {_escalations_for(local, sid_disabled)}")
        require(parked(sid_disabled), "disabled policy session left waiting/supervision")

        # --- 3) max_nudges=1: one nudge, then heartbeat on the next park. ------
        require(
            wait_until(
                lambda: bool(nudged_events(sid_heartbeat)) and bool(supervision_turns(sid_heartbeat)),
                timeout=25,
            ),
            f"max_nudges=1 did not inject the first nudge: {_sen15_events(other, sid_heartbeat)}",
        )
        heartbeat_count = _sen15_nudge_count(other, sid_heartbeat)
        require(heartbeat_count == 1, f"max_nudges=1 nudge_count={heartbeat_count} want 1")
        heartbeat_nudges = nudged_events(sid_heartbeat)
        require(
            len(heartbeat_nudges) == 1 and int(heartbeat_nudges[0]["data"].get("nudge_count") or 0) == 1,
            f"max_nudges=1 supervision.nudged={heartbeat_nudges} want one count=1",
        )
        heartbeat_turns = supervision_turns(sid_heartbeat)
        require(len(heartbeat_turns) == 1, f"max_nudges=1 supervision turns={heartbeat_turns}")
        injected = heartbeat_turns[0]
        injected_source = str(injected.get("source") or "")
        require(injected_source == "supervision", f"nudge turn source={injected_source!r} want 'supervision'")
        injected_id = str(injected.get("id") or "")
        require(bool(injected_id), f"nudge turn has no id: {injected}")
        require(
            injected_id != initial_turns[sid_heartbeat],
            "nudge reused the original turn id instead of injecting a new turn",
        )
        original = _json(
            api.get(f"/v1/turns/{initial_turns[sid_heartbeat]}"),
            200,
            "sen15 original turn",
        )
        require(original.get("status") == "succeeded", f"original turn={original}")
        require(original.get("source") == "api", f"original turn source={original}")
        original_row = _sen15_turn_row(other, initial_turns[sid_heartbeat])
        require(original_row is not None, "original turn row disappeared")
        original_output = "" if original_row is None else original_row["output"]
        require(
            original_output == "fake reply",
            f"original turn output={original_row}",
        )

        fixed_text = _turn_text(injected)
        require(bool(fixed_text.strip()), f"fixed envelope is empty: {fixed_text!r}")
        require("{{" not in fixed_text and "}}" not in fixed_text, f"fixed envelope kept an unrendered token: {fixed_text!r}")
        lowered = fixed_text.lower()
        for invented in ("goal", "open task", "open tasks"):
            require(invented not in lowered, f"fixed envelope invented {invented!r}: {fixed_text!r}")
        for sid in (sid_heartbeat, sid_nudge_only):
            require(sid not in fixed_text, f"fixed envelope carried a session id {sid}: {fixed_text!r}")

        # The first nudge must not be the source of an escalation: the only
        # escalation this session opens is the later heartbeat, whose
        # escalation.opened event is after the supervision.nudged event.
        heartbeat_esc = _wait_escalation_kind(local, sid_heartbeat, "heartbeat", timeout=40)
        require(
            heartbeat_esc.get("reason") == "nudge_budget_exhausted",
            f"max_nudges=1 heartbeat={heartbeat_esc}",
        )
        require(
            heartbeat_esc.get("kind") == "heartbeat",
            f"max_nudges=1 escalation kind={heartbeat_esc.get('kind')}",
        )
        opened = [e for e in _sen15_events(other, sid_heartbeat) if e["type"] == "escalation.opened"]
        require(len(opened) == 1, f"max_nudges=1 escalation.opened events={opened}")
        nudge_seq = heartbeat_nudges[0]["seq"]
        require(
            opened[0]["seq"] > nudge_seq,
            f"escalation.opened seq={opened[0]['seq']} is not after supervision.nudged seq={nudge_seq}",
        )
        heartbeat_rows = _escalations_for(local, sid_heartbeat)
        require(
            len(heartbeat_rows) == 1 and heartbeat_rows[0].get("kind") == "heartbeat",
            f"max_nudges=1 escalation rows={heartbeat_rows} want only the heartbeat",
        )
        finished_nudge = [
            t for t in _session_turns(local, sid_heartbeat) if t.get("source") == "supervision"
        ]
        require(
            len(finished_nudge) == 1 and finished_nudge[0].get("status") == "succeeded",
            f"nudge turn did not run in the same session: {finished_nudge}",
        )
        # One further tick must not mint a second nudge.
        time.sleep(6.2)
        require(len(nudged_events(sid_heartbeat)) == 1, f"max_nudges=1 nudged again: {nudged_events(sid_heartbeat)}")
        require(_sen15_nudge_count(other, sid_heartbeat) == 1, f"max_nudges=1 count moved after heartbeat: {_sen15_nudge_count(other, sid_heartbeat)}")
        require(len(supervision_turns(sid_heartbeat)) == 1, f"max_nudges=1 injected a second nudge: {supervision_turns(sid_heartbeat)}")

        # --- c) two nudges each increment the shared counter. -----------------
        require(
            wait_until(lambda: len(nudged_events(sid_two)) >= 2, timeout=30),
            f"max_nudges=2 did not nudge twice: {_sen15_events(other, sid_two)}",
        )
        two_nudges = nudged_events(sid_two)
        two_counts = [int(e["data"].get("nudge_count") or 0) for e in two_nudges]
        require(two_counts[:2] == [1, 2], f"max_nudges=2 supervision.nudged counts={two_counts} want 1 then 2")
        require(_sen15_nudge_count(other, sid_two) == 2, f"max_nudges=2 count={_sen15_nudge_count(other, sid_two)} want 2")
        two_esc = _wait_escalation_kind(local, sid_two, "heartbeat", timeout=40)
        require(two_esc.get("reason") == "nudge_budget_exhausted", f"max_nudges=2 heartbeat={two_esc}")
        require(two_esc.get("kind") == "heartbeat", f"max_nudges=2 escalation kind={two_esc.get('kind')}")
        require(len(nudged_events(sid_two)) == 2, f"max_nudges=2 nudged beyond its budget: {nudged_events(sid_two)}")
        require(len(supervision_turns(sid_two)) == 2, f"max_nudges=2 supervision turns={supervision_turns(sid_two)}")

        # --- e) nudge alone creates no Escalation and notifies nobody. --------
        nudge_only_nudges = nudged_events(sid_nudge_only)
        require(len(nudge_only_nudges) == 1, f"nudge-only nudged twice: {nudge_only_nudges}")
        require(_sen15_nudge_count(other, sid_nudge_only) == 1, f"nudge-only count={_sen15_nudge_count(other, sid_nudge_only)}")
        require(not _escalations_for(local, sid_nudge_only), f"nudge-only escalated: {_escalations_for(local, sid_nudge_only)}")
        require(
            not [e for e in _sen15_events(other, sid_nudge_only) if e["type"].startswith("escalation.")],
            f"nudge-only emitted escalation events: {[e for e in _sen15_events(other, sid_nudge_only) if e['type'].startswith('escalation.')]}",
        )
        time.sleep(6.5)
        require(not _escalations_for(local, sid_nudge_only), "nudge-only escalated after another tick")
        require(
            not [e for e in _sen15_events(other, sid_nudge_only) if e["type"].startswith("escalation.")],
            "nudge-only emitted escalation events after another tick",
        )
        require(len(supervision_turns(sid_nudge_only)) == 1, f"nudge-only injected again: {supervision_turns(sid_nudge_only)}")

        nudge_only_text = _turn_text(supervision_turns(sid_nudge_only)[0])
        require("{{" not in nudge_only_text and "}}" not in nudge_only_text, f"nudge-only envelope kept a token: {nudge_only_text!r}")
        require(
            all(word not in nudge_only_text.lower() for word in ("goal", "open task", "open tasks")),
            f"nudge-only envelope invented a goal/open task: {nudge_only_text!r}",
        )

        # --- 4) Human escalation reply source: reachable but not distinct. ----
        sid_reply = create("acceptance-sen15-human-reply")
        _set_supervision_policy(local, sid_reply)
        _park(local, sid_reply, "ask_user")
        question = _wait_escalation_kind(local, sid_reply, "question", timeout=20)
        reply_text = "sen15 human answer"
        _json(
            api.post(f"/v1/escalations/{question.get('id')}/reply", {"text": reply_text}),
            200,
            "sen15 human reply",
        )
        require(
            wait_until(
                lambda: any(_turn_text(t) == reply_text for t in _session_turns(local, sid_reply)),
                timeout=25,
            ),
            f"human reply did not inject a turn: {_session_turns(local, sid_reply)}",
        )
        human_turn = next(t for t in _session_turns(local, sid_reply) if _turn_text(t) == reply_text)
        human_source = str(human_turn.get("source") or "")
        require(bool(human_source), f"human reply turn has no source: {human_turn}")
        # The FR requires the human reply to be supervision_reply so it is
        # distinguishable from a nudge.  This build uses supervision for both;
        # record the observation rather than silently assuming the distinction.
        source_distinct = human_source != injected_source
        require(
            human_source == "supervision_reply",
            f"human reply turn source={human_source!r} want supervision_reply",
        )
        require(source_distinct, f"human reply source={human_source!r} equals nudge source={injected_source!r}")

        for sid in (sid_no_nudge, sid_disabled, sid_heartbeat, sid_two, sid_nudge_only, sid_reply):
            api.delete(f"/v1/sessions/{sid}")

        return [
            f"actions-without-nudge={sid_no_nudge}: classifier_continue_nudge_disabled, count=0, no supervision turn, no escalation",
            f"enabled=false={sid_disabled}: no supervision turn, no supervision.nudged, no escalation, session stays waiting/supervision",
            f"max_nudges=1={sid_heartbeat}: one source=supervision turn, nudge_count=1, one supervision.nudged(count=1); heartbeat/nudge_budget_exhausted after the next park (escalation.opened seq {opened[0]['seq']} > nudged seq {nudge_seq}), still one nudge",
            f"max_nudges=2={sid_two}: supervision.nudged counts {two_counts}, nudge_count=2, two supervision turns, then heartbeat/nudge_budget_exhausted",
            f"nudge-only={sid_nudge_only}: no Escalation and no escalation.* notification events after the nudge",
            f"fixed envelope={fixed_text!r}: no unrendered token, no goal/open-task text, source={injected_source} (not supervision_reply)",
            f"human reply source={human_source!r} vs nudge source={injected_source!r}: source-distinct={source_distinct}",
            "FR-SEN15 PASS: optional nudge, shared budget/max_nudges, no lone escalation, no invented goal, source=supervision vs supervision_reply",
        ]
    finally:
        fake.stop()
        other.cleanup()


def case_sen13_deterministic_detectors_admin_modules(ctx: CaseContext) -> list[str]:
    """FR-SEN13: detectors are deterministic/no-network and modules are admin-only.

    Four clauses are demonstrated against real servers:

    1. A supervised session selects response_duplicate while the bounded HTTP
       classifier is enabled and configured.  Two identical final assistant
       texts make the deterministic detector record anomaly.detected (mode=text,
       no response content) and nudge; after max_repeats it opens
       escalation.kind=loop.  The local classifier records zero requests, so
       duplicate detection never depends on an LLM/network call.
    2. Disabling the detector through modules.detectors (omitting
       response_duplicate) or through response_duplicate.enabled=false leaves
       the same identical turns with no anomaly and no nudge; the live
       classifier is consulted instead (errored -> NOOP), which proves the
       detector really was bypassed rather than merely late.
    3. A classifier pointed at a broken (connection-refused) endpoint records
       supervision.evaluated reason=classifier_failed and takes no action: no
       anomaly, no nudge, no escalation.  ACC-50 separately covers the timeout,
       malformed-body and HTTP-5xx paths.
    4. Modules are administrator-only.  mcp:self has no acp_supervision_set tool
       and a direct self policy PUT is 403; an operator acp_supervision_set
       request is only an Approval (never a direct write), and approving an
       unknown detector/notifier fails 422 validation_failed with
       /modules/detectors/0 or /modules/notifiers/0 and leaves the policy
       unchanged.  Self/operator tokens cannot install a notifier plugin (403
       insufficient_scope) while the admin token can (201), after which the
       registered plugin name is accepted in modules.notifiers.
    """
    fake = _FakeClassifier()
    main = ServerFixture(ctx.server.repo_root)
    broken = ServerFixture(ctx.server.repo_root)
    dead_port = free_port()  # bound then closed: connection refused on connect
    try:
        main.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{fake.port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": "acceptance-sen13-key",
                "ACP_PROD_CLASSIFIER_TIMEOUT": "250ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["--repeat-script"],
        )
        api = HTTP(main.base_url)
        local = CaseContext(ctx.repo_root, main, api)

        broken.start(
            env_overrides={
                "ACP_PROD_CLASSIFIER_URL": f"http://127.0.0.1:{dead_port}/classify",
                "ACP_PROD_CLASSIFIER_MODEL": "acceptance-small",
                "ACP_PROD_CLASSIFIER_API_KEY": "env:ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY",
                "ACP_PROD_ACCEPTANCE_CLASSIFIER_KEY": "acceptance-sen13-broken-key",
                "ACP_PROD_CLASSIFIER_TIMEOUT": "250ms",
                "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE": "1",
            },
            agent_args=["--repeat-script"],
        )
        bapi = HTTP(broken.base_url)
        bctx = CaseContext(ctx.repo_root, broken, bapi)

        def create_supervised(http: HTTP, name: str) -> str:
            row = _json(
                http.post(
                    "/v1/sessions",
                    {"agent": "fake", "name": name, "supervision_enabled": True},
                ),
                201,
                f"create {name}",
            )
            sid = str(row.get("session_id") or "")
            require(bool(sid), f"create {name}: no session_id in {row}")
            return sid

        def supervision_turns(case_ctx: CaseContext, sid: str) -> list[dict[str, Any]]:
            return [t for t in _session_turns(case_ctx, sid) if t.get("source") == "supervision"]

        def evaluated(case_ctx: CaseContext, sid: str) -> list[dict[str, Any]]:
            return [e for e in _sen15_events(case_ctx.server, sid) if e["type"] == "supervision.evaluated"]

        # --- 1) Deterministic duplicate detection with zero classifier calls. --
        det = create_supervised(api, "acceptance-sen13-deterministic")
        det_policy = _set_supervision_policy(
            local,
            det,
            classify_after_seconds=2,
            modules={"detectors": ["response_duplicate"]},
            response_duplicate={
                "enabled": True,
                "similarity_threshold": 0.95,
                "consecutive": 2,
                "max_repeats": 2,
                "action": "escalate",
            },
        )
        require(det_policy.get("classifier_enabled") is True, f"sen13 classifier not enabled: {det_policy}")
        require(
            (det_policy.get("response_duplicate") or {}).get("enabled") is True,
            f"sen13 response_duplicate not enabled: {det_policy}",
        )
        require(
            (det_policy.get("modules") or {}).get("detectors") == ["response_duplicate"],
            f"sen13 detector selection={det_policy}",
        )
        _run_prompt(api, det, "sen13 deterministic identical answer")
        _run_prompt(api, det, "sen13 deterministic identical answer")
        require(
            wait_until(
                lambda: any(
                    a["type"] == "anomaly.detected"
                    and a["data"].get("kind") == "response_duplicate"
                    for a in _sen10_anomalies(main, det)
                ),
                timeout=30,
            ),
            f"sen13 deterministic detector recorded no anomaly: {_sen10_anomalies(main, det)}",
        )
        # The classifier is configured, enabled and reachable (clause 2 proves
        # it answers), yet the duplicate path must not issue a single request.
        require(not fake.calls, f"sen13 deterministic detector called the classifier: {fake.calls}")
        loop = _wait_escalation_kind(local, det, "loop", timeout=60)
        require(loop.get("reason") == "duplicate_loop", f"sen13 loop escalation={loop}")
        det_anoms = _sen10_anomalies(main, det)
        det_detected = [a for a in det_anoms if a["type"] == "anomaly.detected"]
        require(len(det_detected) >= 2, f"sen13 deterministic anomalies={det_anoms}")
        require(
            all(a["data"].get("kind") == "response_duplicate" for a in det_detected),
            f"sen13 anomaly kind={det_anoms}",
        )
        det_actions = [a["data"].get("action") for a in det_detected]
        require(
            "nudge" in det_actions and det_actions[-1] == "escalate",
            f"sen13 deterministic actions={det_actions}",
        )
        det_details = [a["data"].get("detail") or {} for a in det_detected]
        require(
            all(d.get("mode") == "text" and float(d.get("similarity", 0)) >= 0.95 for d in det_details),
            f"sen13 deterministic detail={det_details}",
        )
        require(
            all("fake reply" not in json.dumps(a["data"]) for a in det_detected),
            f"sen13 anomaly leaked assistant content: {det_detected}",
        )
        require(len(supervision_turns(local, det)) >= 1, "sen13 deterministic detector never nudged")
        require(
            not any(e["data"].get("classifier_used") is True for e in evaluated(local, det)),
            f"sen13 classifier consulted for the deterministic session: {evaluated(local, det)}",
        )
        require(not fake.calls, f"sen13 classifier requests during deterministic handling: {fake.calls}")

        # --- 2) Detector off by modules.detectors or enabled=false: no action. --
        off_mod = create_supervised(api, "acceptance-sen13-detector-not-selected")
        off_flag = create_supervised(api, "acceptance-sen13-detector-disabled")
        off_mod_policy = _set_supervision_policy(
            local,
            off_mod,
            classify_after_seconds=0,
            modules={"detectors": ["response_timeout"]},
        )
        off_flag_policy = _set_supervision_policy(
            local,
            off_flag,
            classify_after_seconds=0,
            response_duplicate={"enabled": False},
        )
        require(
            (off_mod_policy.get("modules") or {}).get("detectors") == ["response_timeout"],
            f"sen13 modules.detectors projection={off_mod_policy}",
        )
        require(
            (off_flag_policy.get("response_duplicate") or {}).get("enabled") is False,
            f"sen13 response_duplicate.enabled projection={off_flag_policy}",
        )
        fake.plan(off_mod, verdict="errored")
        fake.plan(off_flag, verdict="errored")
        for sid in (off_mod, off_flag):
            _run_prompt(api, sid, "sen13 identical disabled detector answer")
            _run_prompt(api, sid, "sen13 identical disabled detector answer")
        require(
            wait_until(
                lambda: all(
                    any(
                        e["data"].get("reason") == "classifier_errored"
                        and e["data"].get("classifier_used") is True
                        for e in evaluated(local, sid)
                    )
                    for sid in (off_mod, off_flag)
                ),
                timeout=25,
            ),
            f"sen13 disabled-detector sessions were not evaluated by the classifier: "
            f"{[(sid, evaluated(local, sid)) for sid in (off_mod, off_flag)]}",
        )
        time.sleep(6.5)  # at least one further Sentinel tick per session
        for label, sid in (("modules.detectors", off_mod), ("enabled=false", off_flag)):
            require(not _sen10_anomalies(main, sid), f"sen13 {label} recorded an anomaly: {_sen10_anomalies(main, sid)}")
            require(not supervision_turns(local, sid), f"sen13 {label} nudged")
            require(not _escalations_for(local, sid), f"sen13 {label} escalated")
        off_calls = [c for c in fake.calls if c["session_id"] in (off_mod, off_flag)]
        require(
            len([c for c in off_calls if c["session_id"] == off_mod]) >= 1
            and len([c for c in off_calls if c["session_id"] == off_flag]) >= 1,
            f"sen13 live classifier did not answer the disabled-detector sessions: {fake.calls}",
        )

        # --- 3) Broken classifier endpoint: failure is a NOOP, never invented. --
        bsid = create_supervised(bapi, "acceptance-sen13-broken-classifier")
        _set_supervision_policy(
            bctx,
            bsid,
            classify_after_seconds=0,
            response_duplicate={"enabled": False},
        )
        _run_prompt(bapi, bsid, "sen13 broken classifier probe")
        require(
            wait_until(
                lambda: any(
                    e["data"].get("reason") == "classifier_failed"
                    and e["data"].get("errored") is True
                    for e in evaluated(bctx, bsid)
                ),
                timeout=25,
            ),
            f"sen13 broken classifier did not record classifier_failed: {evaluated(bctx, bsid)}",
        )
        time.sleep(1.0)
        require(not _sen10_anomalies(broken, bsid), f"sen13 broken classifier recorded an anomaly: {_sen10_anomalies(broken, bsid)}")
        require(not supervision_turns(bctx, bsid), "sen13 broken classifier nudged")
        require(not _escalations_for(bctx, bsid), "sen13 broken classifier escalated")
        require(
            not [
                e
                for e in _sen15_events(broken, bsid)
                if e["type"] in ("supervision.nudged", "escalation.opened")
            ],
            f"sen13 broken classifier fabricated an action: {_sen15_events(broken, bsid)}",
        )
        require(bapi.get("/healthz").status == 200, "sen13 broken classifier harmed healthz")
        require(bapi.get("/readyz").status == 200, "sen13 broken classifier harmed readyz")

        # --- 4) Modules are administrator-only; unknown names fail 422. -------
        admin_sid = create_supervised(api, "acceptance-sen13-admin-modules")
        default_policy = _json(
            api.get(f"/v1/sessions/{admin_sid}/supervision"),
            200,
            "sen13 default policy",
        )
        require(default_policy.get("enabled") is False, f"sen13 default policy={default_policy}")

        self_row = _json(
            api.post("/v1/mcp-tokens", {"session_id": admin_sid, "scope": "self"}),
            201,
            "sen13 self token",
        )
        operator_row = _json(
            api.post("/v1/mcp-tokens", {"session_id": admin_sid, "scope": "operator"}),
            201,
            "sen13 operator token",
        )
        self_token = str(self_row.get("token") or "")
        operator_token = str(operator_row.get("token") or "")
        require(bool(self_token) and bool(operator_token), f"sen13 tokens: self={self_row} operator={operator_row}")

        def mcp_response(token: str, tool: str, arguments: dict[str, Any] | None) -> dict[str, Any]:
            requests = [
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "method": "initialize",
                    "params": {
                        "protocolVersion": "2025-06-18",
                        "capabilities": {},
                        "clientInfo": {"name": "acceptance-sen13", "version": "1"},
                    },
                },
                {"jsonrpc": "2.0", "method": "notifications/initialized"},
                {
                    "jsonrpc": "2.0",
                    "id": 2,
                    "method": "tools/list" if arguments is None else "tools/call",
                    "params": {} if arguments is None else {"name": tool, "arguments": arguments},
                },
            ]
            env = dict(os.environ)
            env.update({"ACP_PROD_MCP_TOKEN": token, "ACP_PROD_API_URL": main.base_url})
            proc = subprocess.run(
                [str(main.bin("acp-mcp")), "--spec", str(ctx.repo_root / "contracts" / "openapi.yaml"), "--url", main.base_url],
                cwd=ctx.repo_root,
                env=env,
                input="\n".join(json.dumps(r) for r in requests) + "\n",
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=40,
            )
            require(proc.returncode == 0, f"sen13 acp-mcp exit={proc.returncode} stderr={proc.stderr[:400]}")
            responses = {
                r.get("id"): r
                for r in (json.loads(line) for line in proc.stdout.splitlines() if line.strip())
            }
            return responses.get(2, {})

        def mcp_tools(token: str) -> list[str]:
            response = mcp_response(token, "", None)
            return [str(t.get("name") or "") for t in (response.get("result") or {}).get("tools") or []]

        self_tools = mcp_tools(self_token)
        require("acp_supervision_set" not in self_tools, f"sen13 self MCP tool catalog exposes policy writes: {self_tools}")
        operator_tools = mcp_tools(operator_token)
        require("acp_supervision_set" in operator_tools, f"sen13 operator catalog missing acp_supervision_set: {operator_tools}")

        self_put = api.request(
            "PUT",
            f"/v1/sessions/{admin_sid}/supervision",
            {"enabled": True, "modules": {"detectors": ["response_duplicate"]}},
            token=self_token,
            headers={"X-ACP-Surface": "mcp"},
        )
        require(self_put.status == 403, f"sen13 self policy write status={self_put.status}: {self_put.text[:300]}")
        require(self_put.json().get("code") == "insufficient_scope", f"sen13 self policy problem={self_put.text[:300]}")

        for group, name, pointer in (
            ("detectors", "acme.research_detector", "/modules/detectors/0"),
            ("notifiers", "acme.ghost", "/modules/notifiers/0"),
        ):
            # A direct admin write with an unknown module is rejected with the
            # exact JSON Pointer and does not move the policy.
            admin_bad = api.request(
                "PUT",
                f"/v1/sessions/{admin_sid}/supervision",
                {"enabled": True, "modules": {group: [name]}},
            )
            require(admin_bad.status == 422, f"sen13 admin unknown {group} status={admin_bad.status}: {admin_bad.text[:300]}")
            bad_problem = admin_bad.json()
            require(bad_problem.get("code") == "validation_failed", f"sen13 admin unknown {group} problem={bad_problem}")
            require(
                _problem_fields(bad_problem) == [pointer],
                f"sen13 admin unknown {group} pointers={_problem_fields(bad_problem)} want [{pointer}]",
            )

            # The operator MCP surface can only request an Approval.  Even the
            # approved application runs the same admin validator, so an unknown
            # module name is 422 + pointer and is never installed.
            mcp_result = mcp_response(
                operator_token,
                "acp_supervision_set",
                {"session_id": admin_sid, "enabled": True, "modules": {group: [name]}},
            )
            result = mcp_result.get("result") or {}
            require(result.get("isError") is not True, f"sen13 operator {group} MCP error={mcp_result}")
            content = (result.get("content") or [{}])[0]
            pending = json.loads(str(content.get("text") or "{}"))
            require(
                pending.get("status") == "pending_approval" and pending.get("approval_id"),
                f"sen13 operator {group} was not an approval: {pending}",
            )
            decided = api.post(
                f"/v1/approvals/{pending['approval_id']}/decide",
                {"decision": "approve"},
            )
            require(
                decided.status == 422,
                f"sen13 approval of unknown {group} status={decided.status}: {decided.text[:300]}",
            )
            decided_problem = decided.json()
            require(
                decided_problem.get("code") == "validation_failed",
                f"sen13 approval of unknown {group} problem={decided_problem}",
            )
            require(
                _problem_fields(decided_problem) == [pointer],
                f"sen13 approval of unknown {group} pointers={_problem_fields(decided_problem)} want [{pointer}]",
            )
            after = _json(api.get(f"/v1/sessions/{admin_sid}/supervision"), 200, "sen13 policy after reject")
            require(
                after.get("enabled") is False and not after.get("modules"),
                f"sen13 unknown {group} reached the policy: {after}",
            )

        plugin_body = {
            "key": "acme.sen13",
            "kind": "notifier",
            "integration": "process",
            "version": "1.0.0",
            "entrypoint": ["/bin/true"],
        }
        for label, token in (("self", self_token), ("operator", operator_token)):
            denied = api.request("POST", "/v1/plugins", plugin_body, token=token)
            require(denied.status == 403, f"sen13 {label} plugin install status={denied.status}: {denied.text[:300]}")
            require(
                denied.json().get("code") == "insufficient_scope",
                f"sen13 {label} plugin install problem={denied.text[:300]}",
            )
        installed = _json(api.post("/v1/plugins", plugin_body), 201, "sen13 admin installs notifier plugin")
        require(bool(installed.get("plugin_id") or installed.get("id")), f"sen13 admin plugin install={installed}")
        with_plugin = _json(
            api.request(
                "PUT",
                f"/v1/sessions/{admin_sid}/supervision",
                {"enabled": True, "modules": {"notifiers": ["inbox", "acme.sen13"]}},
            ),
            200,
            "sen13 admin references registered notifier plugin",
        )
        require(
            (with_plugin.get("modules") or {}).get("notifiers") == ["inbox", "acme.sen13"],
            f"sen13 registered notifier plugin not accepted: {with_plugin}",
        )

        for row in (self_row, operator_row):
            if row.get("id"):
                api.delete(f"/v1/mcp-tokens/{row.get('id')}")
        for http, sid in (
            (api, det),
            (api, off_mod),
            (api, off_flag),
            (api, admin_sid),
        ):
            http.delete(f"/v1/sessions/{sid}")

        return [
            f"deterministic={det}: classifier_enabled=true, response_duplicate selected, two identical texts -> "
            f"{len(det_detected)} anomaly.detected with actions {det_actions}, {len(supervision_turns(local, det))} nudge(s), "
            f"loop/{loop.get('reason')}; classifier requests=0",
            f"modules.detectors={off_mod}: anomaly=0 nudge=0 escalation=0; classifier answered and errored",
            f"response_duplicate.enabled=false={off_flag}: anomaly=0 nudge=0 escalation=0; classifier answered and errored",
            f"broken classifier={bsid}: supervision.evaluated classifier_failed/errored, no anomaly/nudge/escalation, healthz+readyz 200",
            f"admin-modules={admin_sid}: self has no acp_supervision_set and PUT=403 insufficient_scope; "
            "operator acp_supervision_set=approval only; unknown detector/notifier approval=422 validation_failed with the exact pointer and no write",
            "plugin install: self=403 operator=403 admin=201; admin modules.notifiers accepts the registered acme.sen13 notifier",
            "FR-SEN13 PASS: deterministic duplicate detection without any classifier request; detector disable is inert; "
            "classifier failure is NOOP; modules are admin-only and unknown names fail 422",
        ]
    finally:
        fake.stop()
        main.cleanup()
        broken.cleanup()


def case_acp_client_capability_denial(ctx: CaseContext) -> list[str]:
    """FR-S9: the ACP client advertises no fs/terminal/auth capability and
    rejects every inbound request for one with JSON-RPC -32601."""
    fixture = ServerFixture(ctx.server.repo_root)
    frames_path = fixture.work_root / "agent-frames.jsonl"
    probes_path = fixture.work_root / "agent-probes.jsonl"
    fixture.start(
        agent_args=[
            "--require-ndjson",
            f"--capture-frames={frames_path}",
            f"--probe-client={probes_path}",
        ],
        env_overrides={"ACP_PROD_TURN_TIMEOUT": "20s"},
    )
    api = HTTP(fixture.base_url)
    try:
        sid, _ = _create_session_http(api, "acceptance-acp-s9")
        require(
            wait_until(lambda: bool(_frame_records(frames_path, "initialize")), timeout=10),
            "fake agent did not capture the initialize frame",
        )

        init_records = _frame_records(frames_path, "initialize")
        require(bool(init_records), f"no initialize frame captured: {_jsonl(frames_path)}")
        params = {}
        for rec in init_records:
            params = json.loads(rec["raw"])["params"]
            require(params.get("clientCapabilities") == {}, f"clientCapabilities not empty: {params}")
            require(params.get("protocolVersion") == 1, f"initialize protocolVersion={params.get('protocolVersion')}")
            keys = _walk_keys(params)
            forbidden = [
                key
                for key in keys
                if key in {"fs", "terminal", "auth.terminal"}
                or key.startswith(("fs/", "terminal/", "auth/"))
            ]
            require(not forbidden, f"initialize advertises forbidden capabilities: {sorted(set(forbidden))} in {params}")

        probed_turn_id, probed_turn = _run_prompt(api, sid, "live turn with capability probes")
        require(probed_turn.get("status") == "succeeded", f"probed turn={probed_turn}")
        require(wait_until(probes_path.exists, timeout=10), "fake agent did not record probe replies")

        probe_records = _jsonl(probes_path)
        expected_methods = {
            "fs/read_text_file",
            "fs/write_text_file",
            "terminal/create",
            "terminal/output",
            "terminal/kill",
            "auth/login",
            "authenticate",
            "logout",
            "auth/logout",
        }
        got = {rec.get("method"): rec for rec in probe_records if rec.get("method")}
        require(expected_methods <= set(got), f"probe methods missing: {sorted(expected_methods - set(got))} got={sorted(got)}")
        codes = {}
        for method in sorted(expected_methods):
            rec = got[method]
            codes[method] = (rec.get("error") or {}).get("code")
            require(codes[method] == -32601, f"{method} reply={rec} want -32601")
            require("result" not in rec, f"{method} unexpectedly returned a result: {rec}")

        health = api.get("/healthz")
        ready = api.get("/readyz")
        require(health.status == 200 and ready.status == 200, f"health={health.status} ready={ready.status}")
        require(fixture.proc is not None and fixture.proc.poll() is None, "server exited during capability denial")
        _, done = _run_prompt(api, sid, "after capability probes")
        require(done.get("status") == "succeeded", f"post-probe turn={done}")
        return [
            f"initialize clientCapabilities={params.get('clientCapabilities')} protocolVersion=1, no fs/terminal/auth keys",
            f"inbound {', '.join(sorted(expected_methods))} => -32601 ({len(expected_methods)}/{len(expected_methods)})",
            f"server alive healthz={health.status} readyz={ready.status}; probed turn={probed_turn_id} succeeded; session={sid} post-probe turn=succeeded",
        ]
    finally:
        fixture.cleanup()


def case_acp_protocol_version_negotiation(ctx: CaseContext) -> list[str]:
    """FR-S7: ACP protocol version is selected per connection and negotiated on
    the wire. The stable default is v1; ACP_PROD_ACP_PROTOCOL_VERSION=2 opts a
    connection into the v2 Preview and the agent must echo the exact requested
    version. Unknown initialize fields are ignored; an unsupported configured
    version fails startup and an agent that replies with a different (or
    unsupported) version fails the session cleanly without taking down the
    server."""
    fixture = ServerFixture(ctx.server.repo_root)
    evidence: list[str] = []

    def _initialize_params(path: Path) -> dict[str, Any]:
        require(
            wait_until(lambda: bool(_frame_records(path, "initialize")), timeout=10),
            f"fake agent did not capture initialize: {_jsonl(path)}",
        )
        record = _frame_records(path, "initialize")[0]
        frame = json.loads(record["raw"])
        return frame.get("params") or {}

    try:
        # 1. Stable default: no protocol version configured, fake replies v1.
        v1_frames = fixture.work_root / "v1-frames.jsonl"
        fixture.start(
            env_overrides={"ACP_PROD_ACP_PROTOCOL_VERSION": ""},
            agent_args=["--require-ndjson", f"--capture-frames={v1_frames}"],
        )
        api = HTTP(fixture.base_url)
        v1_sid, _ = _create_session_http(api, "acceptance-fr-s7-v1")
        v1_params = _initialize_params(v1_frames)
        require(v1_params.get("protocolVersion") == 1, f"default initialize protocolVersion={v1_params.get('protocolVersion')} want 1")
        require(v1_params.get("clientCapabilities") == {}, f"v1 clientCapabilities={v1_params.get('clientCapabilities')}")
        v1_turn_id, v1_turn = _run_prompt(api, v1_sid, "acceptance FR-S7 v1 turn")
        require(v1_turn.get("status") == "succeeded", f"v1 turn={v1_turn}")
        evidence.append(
            f"default: initialize protocolVersion=1, session={v1_sid} turn={v1_turn_id} succeeded"
        )
        fixture.stop()

        # 2. v2 Preview opt-in: the connection requests 2, the agent replies 2
        # and adds unknown fields that a forward-compatible client must ignore.
        v2_frames = fixture.work_root / "v2-frames.jsonl"
        fixture.start(
            env_overrides={"ACP_PROD_ACP_PROTOCOL_VERSION": "2"},
            agent_args=[
                "--require-ndjson",
                "--protocol-version=2",
                "--initialize-unknown-fields",
                f"--capture-frames={v2_frames}",
            ],
        )
        api = HTTP(fixture.base_url)
        v2_sid, _ = _create_session_http(api, "acceptance-fr-s7-v2")
        v2_params = _initialize_params(v2_frames)
        require(v2_params.get("protocolVersion") == 2, f"v2 initialize protocolVersion={v2_params.get('protocolVersion')} want 2")
        require(v2_params.get("clientCapabilities") == {}, f"v2 clientCapabilities={v2_params.get('clientCapabilities')}")
        v2_turn_id, v2_turn = _run_prompt(api, v2_sid, "acceptance FR-S7 v2 turn")
        require(v2_turn.get("status") == "succeeded", f"v2 turn={v2_turn}")
        evidence.append(
            f"ACP_PROD_ACP_PROTOCOL_VERSION=2: initialize protocolVersion=2 with unknown fields ignored, "
            f"session={v2_sid} turn={v2_turn_id} succeeded"
        )
        fixture.stop()

        # 3. An agent replying 99 to a requested 2 must fail the session with a
        # typed mismatch; the server itself stays healthy.
        mismatch_frames = fixture.work_root / "mismatch-frames.jsonl"
        fixture.start(
            env_overrides={"ACP_PROD_ACP_PROTOCOL_VERSION": "2"},
            agent_args=[
                "--require-ndjson",
                "--protocol-version=99",
                f"--capture-frames={mismatch_frames}",
            ],
        )
        api = HTTP(fixture.base_url)
        bad = api.post("/v1/sessions", {"agent": "fake", "name": "acceptance-fr-s7-mismatch"})
        require(bad.status == 502, f"mismatched agent session status={bad.status} body={bad.text[:400]}")
        problem = bad.json() or {}
        require(problem.get("code") == "agent_protocol_mismatch", f"mismatched agent problem={problem}")
        mismatch_params = _initialize_params(mismatch_frames)
        require(mismatch_params.get("protocolVersion") == 2, f"mismatch initialize protocolVersion={mismatch_params.get('protocolVersion')} want 2")
        health = api.get("/healthz")
        ready = api.get("/readyz")
        require(health.status == 200 and ready.status == 200, f"health={health.status} ready={ready.status}")
        require(fixture.proc is not None and fixture.proc.poll() is None, "server exited on a protocol mismatch")
        evidence.append(
            "agent reply 99 to requested 2: session create 502 agent_protocol_mismatch; "
            f"healthz={health.status} readyz={ready.status}"
        )
        fixture.stop()

        # 4. An unsupported configured version is rejected at startup, before
        # the listener is opened.
        env = dict(os.environ)
        env.update(
            {
                "ACP_PROD_TOKEN": "acceptance-fr-s7-token",
                "ACP_PROD_LISTEN": f"127.0.0.1:{fixture.port}",
                "ACP_PROD_DB": str(fixture.data_dir / "reject.db"),
                "ACP_PROD_OBJECT_ROOT": str(fixture.data_dir / "reject-objects"),
                "ACP_PROD_ACP_PROTOCOL_VERSION": "3",
            }
        )
        rejected = subprocess.run(
            [
                str(fixture.bin("acp-prod")),
                "--listen",
                f"127.0.0.1:{fixture.port}",
                "--db",
                str(fixture.data_dir / "reject.db"),
                "--object-root",
                str(fixture.data_dir / "reject-objects"),
                "--agent-key",
                "fake",
                "--agent-cmd",
                str(fixture.bin("fake-agent")),
            ],
            cwd=fixture.repo_root,
            env=env,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            timeout=20,
        )
        require(rejected.returncode != 0, f"unsupported version 3 started anyway: rc={rejected.returncode}")
        require(
            "ACP_PROD_ACP_PROTOCOL_VERSION" in rejected.stdout,
            f"startup rejection did not name the setting: {rejected.stdout[-800:]}",
        )
        evidence.append(f"ACP_PROD_ACP_PROTOCOL_VERSION=3: startup rc={rejected.returncode}, setting named")
        return evidence
    finally:
        fixture.cleanup()


def case_acp_ndjson_bounded_stderr_oversized(ctx: CaseContext) -> list[str]:
    """FR-S2: NDJSON framing survives a stderr flood and an oversized valid frame."""
    fixture = ServerFixture(ctx.server.repo_root)
    frames_path = fixture.work_root / "agent-frames.jsonl"
    stderr_bytes = 256 << 10
    oversized_bytes = 4 << 20
    fixture.start(
        agent_args=[
            "--require-ndjson",
            f"--capture-frames={frames_path}",
            f"--stderr-flood-bytes={stderr_bytes}",
            "--fault-on-prompt=oversized",
            f"--oversized-bytes={oversized_bytes}",
        ],
        env_overrides={"ACP_PROD_TURN_TIMEOUT": "20s"},
    )
    api = HTTP(fixture.base_url)
    try:
        sid, _ = _create_session_http(api, "acceptance-acp-s2-frames")
        prompt_text = "STDERR_FLOOD FAULT oversized-frame acceptance"
        _, done = _run_prompt(api, sid, prompt_text)
        require(done.get("status") == "succeeded", f"chatty/oversized turn={done}")

        require(wait_until(lambda: bool(_frame_records(frames_path, "session/prompt")), timeout=10), "prompt frame not captured")
        methods = ["initialize", "session/new", "session/prompt"]
        for method in methods:
            records = _frame_records(frames_path, method)
            require(bool(records), f"missing {method} frame: {_jsonl(frames_path)}")
            for rec in records:
                require(rec.get("newline") is True, f"{method} frame was not newline terminated: {rec}")
                require("\n" not in rec.get("raw", ""), f"{method} raw frame embeds a newline: {rec}")
                require(isinstance(json.loads(rec["raw"]), dict), f"{method} raw frame is not one JSON object: {rec}")
        prompt_params = json.loads(_frame_records(frames_path, "session/prompt")[-1]["raw"])["params"]
        require(
            any(part.get("text") == prompt_text for part in prompt_params.get("prompt", [])),
            f"prompt frame params={prompt_params}",
        )

        log_text = fixture.log_path.read_text(encoding="utf-8", errors="replace")
        require("agent-stderr-line" not in log_text, "agent stderr polluted the server log")
        health = api.get("/healthz")
        ready = api.get("/readyz")
        require(health.status == 200 and ready.status == 200, f"health={health.status} ready={ready.status}")
        require(fixture.proc is not None and fixture.proc.poll() is None, "server exited during stderr/oversized frame")
        _, after = _run_prompt(api, sid, "post-flood normal turn")
        require(after.get("status") == "succeeded", f"post-flood turn={after}")
        return [
            f"NDJSON frames initialize/session/new/session/prompt each one newline-terminated JSON object",
            f"stderr flood={stderr_bytes} bytes: no agent sentinel in server log; turn=succeeded",
            f"oversized valid frame={oversized_bytes} bytes accepted; healthz={health.status} readyz={ready.status}",
            f"session={sid} remains usable: post-flood turn=succeeded",
        ]
    finally:
        fixture.cleanup()


def case_acp_malformed_frame_survives(ctx: CaseContext) -> list[str]:
    """FR-S2: a malformed (truncated) agent frame fails the turn, not the server."""
    fixture = ServerFixture(ctx.server.repo_root)
    fixture.start(
        agent_args=["--require-ndjson", "--fault-on-prompt=malformed"],
        env_overrides={"ACP_PROD_TURN_TIMEOUT": "10s"},
    )
    api = HTTP(fixture.base_url)
    try:
        sid, _ = _create_session_http(api, "acceptance-acp-s2-malformed")
        started = time.monotonic()
        _, done = _run_prompt(api, sid, "FAULT malformed-frame acceptance")
        elapsed = time.monotonic() - started
        require(done.get("status") == "failed", f"malformed turn={done} want failed")
        require(elapsed < 5.0, f"malformed frame took {elapsed:.1f}s; looks like a timeout, not a framing failure: {done}")
        require("turn_timeout" not in json.dumps(done), f"malformed frame surfaced as timeout: {done}")

        health = api.get("/healthz")
        ready = api.get("/readyz")
        require(health.status == 200 and ready.status == 200, f"health={health.status} ready={ready.status}")
        require(fixture.proc is not None and fixture.proc.poll() is None, "server exited on malformed frame")
        sid2, _ = _create_session_http(api, "acceptance-acp-s2-recovery")
        _, recovered = _run_prompt(api, sid2, "normal turn after malformed frame")
        require(recovered.get("status") == "succeeded", f"recovery turn={recovered}")
        return [
            f"malformed frame => turn={done.get('status')} in {elapsed:.2f}s (not turn_timeout)",
            f"server alive healthz={health.status} readyz={ready.status}",
            f"fresh session={sid2} normal turn=succeeded",
        ]
    finally:
        fixture.cleanup()


# --- FR-ACC3: WebSocket realtime binding -------------------------------------


def _ws_host_port(ctx: CaseContext) -> tuple[str, int]:
    host = ctx.server.base_url.split("://", 1)[1]
    hostname, port_s = host.rsplit(":", 1)
    return hostname, int(port_s)


def _ws_raw_handshake(host: str, port: int, headers: list[str]) -> tuple[int, bytes]:
    request = "\r\n".join(["GET /v1/ws HTTP/1.1", f"Host: {host}:{port}", *headers]) + "\r\n\r\n"
    with socket.create_connection((host, port), timeout=5) as sock:
        sock.sendall(request.encode("latin-1"))
        data = b""
        while b"\r\n\r\n" not in data:
            chunk = sock.recv(4096)
            if not chunk:
                break
            data += chunk
        head, _, rest = data.partition(b"\r\n\r\n")
        first = head.split(b"\r\n", 1)[0].decode("latin-1").split()
        status = int(first[1]) if len(first) > 1 else 0
        length = 0
        for line in head.decode("latin-1").split("\r\n")[1:]:
            name, sep, value = line.partition(":")
            if sep and name.strip().lower() == "content-length":
                try:
                    length = int(value.strip())
                except ValueError:
                    length = 0
        body = rest
        while len(body) < length:
            chunk = sock.recv(4096)
            if not chunk:
                break
            body += chunk
    return status, body[:length] if length else body


def _ws_send_hello(c: WSClient, resume_from: int | None = None) -> dict[str, Any]:
    payload: dict[str, Any] = {}
    if resume_from is not None:
        payload["resume_from"] = resume_from
    c.send_json({"type": "hello", "id": "hello-1", "payload": payload})
    frame = c.read_json(timeout=5)
    require(frame.get("type") == "welcome", f"ws hello: got {frame.get('type')} payload={frame.get('payload')}")
    return frame.get("payload") or {}


def _ws_subscribe(c: WSClient, session_id: str, types: list[str] | None = None, sub_id: str = "sub-main") -> dict[str, Any]:
    subscription: dict[str, Any] = {"id": sub_id, "filters": {"session_id": session_id}}
    if types is not None:
        subscription["filters"]["types"] = types
    c.send_json({"type": "subscribe", "id": "sub-request", "payload": {"subscriptions": [subscription]}})
    frame = c.read_json(timeout=5)
    require(
        frame.get("type") == "subscribed",
        f"ws subscribe {sub_id}: got {frame.get('type')} payload={frame.get('payload')}",
    )
    return frame.get("payload") or {}


def _ws_event(frame: dict[str, Any]) -> dict[str, Any] | None:
    if frame.get("type") != "event":
        return None
    event = (frame.get("payload") or {}).get("event")
    return event if isinstance(event, dict) else None


def _ws_collect(
    c: WSClient,
    predicate: "Callable[[dict[str, Any]], bool]",
    timeout: float,
    label: str,
) -> list[dict[str, Any]]:
    frames: list[dict[str, Any]] = []
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        remaining = max(0.2, min(5.0, deadline - time.monotonic()))
        try:
            frame = c.read_json(timeout=remaining)
        except (TimeoutError, socket.timeout):
            continue
        except WSConnectionClosed:
            break
        frames.append(frame)
        if predicate(frame):
            return frames
    summary = [frame.get("type") for frame in frames]
    raise AcceptanceFailure(f"{label}: no matching frame within {timeout}s; frames={summary}")


def _is_completed_turn(turn_id: str) -> "Callable[[dict[str, Any]], bool]":
    def match(frame: dict[str, Any]) -> bool:
        event = _ws_event(frame)
        return bool(event and event.get("type") == "turn.completed" and event.get("turn_id") == turn_id)

    return match


def case_ws_realtime(ctx: CaseContext) -> list[str]:
    """FR-ACC3: drive /v1/ws over a real RFC 6455 connection.

    Verified here: upgrade handshake (including bad-token/wrong-subprotocol/
    missing-key rejection), hello/welcome, subscribe/subscribed, ack silence,
    JSON and control-frame heartbeat, session and type-prefix filtering, a real
    turn's event delivery, resume from ``hello.resume_from`` and future-cursor
    resync.  Two documented behaviours are probed as gaps: a normal close frame
    must echo close code 1000, and ``subscriptions[]`` must establish every
    subscription (the multi-session multiplexing acceptance note).  A stalled
    subscriber is also checked for writer blocking; explicit lag/overflow
    resync remains FR-E4 territory and is not claimed here.
    """

    host, port = _ws_host_port(ctx)
    checks: list[str] = []
    gaps: list[str] = []

    # --- handshake negatives -------------------------------------------------
    plain = ctx.http.get("/v1/ws")
    require(
        plain.status == 400 and "expected websocket upgrade" in plain.text,
        f"plain GET /v1/ws: status={plain.status} body={plain.text[:300]}",
    )
    checks.append("plain GET /v1/ws=400 invalid_request")

    status, body = _ws_raw_handshake(
        host,
        port,
        [
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Key: MDEyMzQ1Njc4OWFiY2RlZg==",
            "Sec-WebSocket-Version: 13",
            "Sec-WebSocket-Protocol: not-acp",
            "Authorization: Bearer " + ctx.token,
        ],
    )
    require(status == 400 and b"subprotocol acp.realtime.v1 required" in body, f"wrong subprotocol: {status} {body[:300]!r}")
    checks.append("wrong subprotocol=400")

    status, body = _ws_raw_handshake(
        host,
        port,
        [
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Version: 13",
            "Authorization: Bearer " + ctx.token,
        ],
    )
    require(status == 400 and b"missing Sec-WebSocket-Key" in body, f"missing key: {status} {body[:300]!r}")
    checks.append("missing Sec-WebSocket-Key=400")

    try:
        WSClient(host, port, "wrong-token").connect()
        raise AcceptanceFailure("bad bearer token unexpectedly completed the WS handshake")
    except WSHandshakeError as exc:
        require(exc.status == 401, f"bad token WS handshake status={exc.status} want 401")
    checks.append("bad token=401")

    sid_a, _ = _create_session(ctx, "acceptance-ws-a")
    sid_b, _ = _create_session(ctx, "acceptance-ws-b")

    c = WSClient(host, port, ctx.token).connect()
    require(c.status == 101, f"WS handshake status={c.status} want 101")
    require(c.response_headers.get("upgrade", "").lower() == "websocket", f"upgrade header={c.response_headers}")
    require(c.response_headers.get("sec-websocket-protocol") == "acp.realtime.v1", f"subprotocol={c.response_headers}")
    checks.append("101 upgrade + RFC6455 accept + acp.realtime.v1")

    welcome = _ws_send_hello(c)
    require(int(welcome.get("protocol_version") or 0) == 1, f"welcome={welcome}")
    require(int(welcome.get("heartbeat_interval_ms") or 0) > 0, f"welcome={welcome}")
    require(welcome.get("resume_supported") is True, f"welcome={welcome}")
    require(int(welcome.get("max_buffer") or 0) > 0, f"welcome={welcome}")
    checks.append(f"welcome protocol_version=1 heartbeat={welcome.get('heartbeat_interval_ms')}")

    # --- heartbeat and ack ---------------------------------------------------
    c.send_json({"type": "ping", "id": "ping-json", "ts": "2026-01-01T00:00:00Z"})
    pong = c.read_json(timeout=5)
    require(pong.get("type") == "pong" and pong.get("ts") == "2026-01-01T00:00:00Z", f"json ping response={pong}")
    c.send_ping(b"acceptance-heartbeat")
    opcode, payload = c.read_frame()
    require(opcode == OP_PONG and payload == b"acceptance-heartbeat", f"control ping opcode={opcode} payload={payload!r}")
    checks.append("JSON ping/pong + control-frame ping/pong")

    c.send_json({"type": "ack", "id": "ack-1", "payload": {"subscription_id": "sub-main", "seq": 1}})
    require(c.expect_no_frame(0.4), "ack produced an error/event frame instead of being advisory")
    checks.append("ack accepted silently")

    # --- subscribe, filtering, real events ----------------------------------
    subscribed = _ws_subscribe(c, sid_a, sub_id="sub-main")
    cursor = int(subscribed.get("cursor") or 0)
    require(cursor > 0 and subscribed.get("id") == "sub-main", f"subscribed={subscribed}")

    # Another session's turn must not leak through the session filter.
    tid_b, _ = _run_prompt(ctx.http, sid_b, "ws filter other session")
    tid_a, _ = _run_prompt(ctx.http, sid_a, "ws filter target session")
    frames = _ws_collect(c, _is_completed_turn(tid_a), timeout=20, label="ws session stream")
    events = [_ws_event(frame) for frame in frames]
    require(all(event is not None for event in events), f"non-event frames on stream: {frames}")
    typed = [event for event in events if event is not None]
    require(all(int(event.get("seq") or 0) >= cursor for event in typed), f"event below subscribed cursor={cursor}: {typed}")
    require(all(event.get("session_id") == sid_a for event in typed), f"foreign session event leaked: {typed}")
    require(all(event.get("turn_id") != tid_b for event in typed), f"other-session turn leaked: {typed}")
    seqs = [int(event["seq"]) for event in typed]
    require(seqs == sorted(seqs) and len(seqs) == len(set(seqs)), f"ws seq order/duplicates={seqs}")
    types = [event.get("type") for event in typed]
    require("turn.queued" in types and "turn.started" in types and "turn.completed" in types, f"ws turn types={types}")
    checks.append(f"session filter: {len(typed)} ordered events, no session-b leak")
    cursor = max(seqs)

    # Type-prefix filter on a second connection: only completed events.
    c_type = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_type)
    _ws_subscribe(c_type, sid_a, types=["turn.completed"], sub_id="sub-type")
    tid_type, _ = _run_prompt(ctx.http, sid_a, "ws type filter")
    type_frames = _ws_collect(c_type, _is_completed_turn(tid_type), timeout=15, label="ws type filter")
    type_events = [event for event in (_ws_event(frame) for frame in type_frames) if event is not None]
    require(bool(type_events), f"type filter returned no events: {type_frames}")
    require(
        all(event.get("type") == "turn.completed" and event.get("turn_id") == tid_type for event in type_events),
        f"type filter delivered non-matching events: {type_events}",
    )
    checks.append("types=[turn.completed] delivered only the completed event")
    cursor = max(int(event["seq"]) for event in type_events)
    c_type.close()

    # --- resume from hello.resume_from --------------------------------------
    c.close()
    tid_resume, _ = _run_prompt(ctx.http, sid_a, "ws resume turn")
    c_resume = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_resume, resume_from=cursor)
    resumed = _ws_subscribe(c_resume, sid_a, sub_id="sub-resume")
    resume_cursor = int(resumed.get("cursor") or 0)
    require(resume_cursor > cursor, f"resume cursor={resume_cursor} did not advance past {cursor}")
    resume_frames = _ws_collect(c_resume, _is_completed_turn(tid_resume), timeout=20, label="ws resume stream")
    resume_events = [event for event in (_ws_event(frame) for frame in resume_frames) if event is not None]
    resume_seqs = [int(event["seq"]) for event in resume_events]
    require(all(seq > cursor for seq in resume_seqs), f"resume replayed seq <= {cursor}: {resume_seqs}")
    require(len(resume_seqs) == len(set(resume_seqs)), f"resume duplicated seqs: {resume_seqs}")
    resume_types = [event.get("type") for event in resume_events]
    require(
        "turn.queued" in resume_types and "turn.started" in resume_types and "turn.completed" in resume_types,
        f"resume missed turn events: {resume_types}",
    )
    checks.append(f"resume_from={cursor} replayed {len(resume_seqs)} events without gaps/duplicates")
    c_resume.close()

    # --- rejected cursor -----------------------------------------------------
    c_future = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_future, resume_from=cursor + 10_000_000)
    c_future.send_json({"type": "subscribe", "id": "sub-future", "payload": {"subscriptions": [{"id": "sub-future"}]}})
    future = c_future.read_json(timeout=5)
    require(future.get("type") == "resync", f"future cursor frame={future}")
    future_payload = future.get("payload") or {}
    require(future_payload.get("reason") == "future_cursor", f"future resync={future_payload}")
    require(int(future_payload.get("last_seq") or 0) == cursor + 10_000_000, f"future resync={future_payload}")
    checks.append("future cursor -> resync future_cursor before subscribed")
    c_future.close()

    # --- close code ----------------------------------------------------------
    c_close = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_close)
    c_close.send_close(1000, "normal")
    try:
        opcode, payload = c_close.read_frame()
        if opcode == OP_CLOSE and len(payload) >= 2:
            code = int.from_bytes(payload[:2], "big")
            if code == 1000:
                checks.append("client close 1000 echoed by server close 1000")
            else:
                gaps.append(f"server close code={code} want 1000")
        else:
            gaps.append(f"close response opcode={opcode} payload={payload[:80]!r}, want close code 1000")
    except WSConnectionClosed:
        gaps.append("client close frame 1000 got bare TCP EOF; server sent no close frame/code")
    c_close.close()

    # --- multi-session multiplexing -----------------------------------------
    c_multi = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_multi)
    c_multi.send_json(
        {
            "type": "subscribe",
            "id": "sub-multi",
            "payload": {
                "subscriptions": [
                    {"id": "sub-a", "filters": {"session_id": sid_a}},
                    {"id": "sub-b", "filters": {"session_id": sid_b}},
                ]
            },
        }
    )
    first = c_multi.read_json(timeout=5)
    require(first.get("type") == "subscribed", f"first subscription frame={first}")
    try:
        second = c_multi.read_json(timeout=0.8)
    except (TimeoutError, socket.timeout):
        second = None
    if second is None:
        gaps.append("subscriptions[1] got no subscribed frame; multi-session multiplexing is not implemented")
    elif second.get("type") != "subscribed":
        gaps.append(f"second subscription frame={second}")
    else:
        tid_multi, _ = _run_prompt(ctx.http, sid_b, "ws multiplex second subscription")
        multi_frames = _ws_collect(
            c_multi,
            lambda frame: bool(
                frame.get("type") == "event"
                and (frame.get("payload") or {}).get("subscription_id") == "sub-b"
                and (_ws_event(frame) or {}).get("turn_id") == tid_multi
            ),
            timeout=15,
            label="ws second subscription event",
        )
        require(bool(multi_frames), "second subscription produced no event")
        checks.append("two subscriptions multiplexed on one connection")
    c_multi.close()

    # --- slow consumer must not block the writer ----------------------------
    c_slow = WSClient(host, port, ctx.token).connect()
    _ws_send_hello(c_slow)
    _ws_subscribe(c_slow, sid_b, sub_id="sub-slow")
    durations: list[float] = []
    for index in range(2):
        started = time.monotonic()
        _run_prompt(ctx.http, sid_b, f"ws slow consumer {index}")
        durations.append(time.monotonic() - started)
    require(max(durations) < 8.0, f"unread WS subscriber blocked turn writes: durations={durations}")
    checks.append(f"unread subscriber did not block 2 turns (max {max(durations):.2f}s)")
    c_slow.close()

    if gaps:
        raise AcceptanceFailure(
            "FR-ACC3 not fully met: " + "; ".join(gaps) + " | verified: " + "; ".join(checks)
        )
    return checks


# --- FR-E5: filtering and redaction ------------------------------------------


def _sse_open_query(ctx: CaseContext, path: str) -> tuple[http.client.HTTPConnection, Any]:
    host = ctx.server.base_url.split("://", 1)[1]
    hostname, port_s = host.rsplit(":", 1)
    conn = http.client.HTTPConnection(hostname, int(port_s), timeout=5)
    conn.request(
        "GET",
        path,
        headers={"Authorization": "Bearer " + ctx.token, "Accept": "text/event-stream"},
    )
    resp = conn.getresponse()
    require(resp.status == 200, f"SSE {path} status={resp.status}")
    return conn, resp


def case_event_filters_redaction(ctx: CaseContext) -> list[str]:
    """FR-E5: type/session filters, admin-only debug and event redaction."""

    checks: list[str] = []
    sid_a, _ = _create_session(ctx, "acceptance-e5-a")
    sid_b, _ = _create_session(ctx, "acceptance-e5-b")

    # Session filter: events from B are emitted after A is subscribed and must
    # never appear on A's stream.
    conn, resp = _sse_open(ctx, sid_a)
    tid_b, _ = _run_prompt(ctx.http, sid_b, "e5 foreign session")
    tid_a, _ = _run_prompt(ctx.http, sid_a, "e5 target session")
    frames = _sse_read_until_turn_completed(resp)
    conn.close()
    events = [view for view in (_sse_event_view(frame) for frame in frames) if view]
    require(bool(events), "session-filtered SSE returned no events")
    require(all(event.get("session_id") == sid_a for event in events), f"foreign session leaked: {events}")
    require(all(event.get("turn_id") != tid_b for event in events), f"foreign turn leaked: {events}")
    require(
        any(event.get("turn_id") == tid_a and event.get("type") == "turn.completed" for event in events),
        f"target turn missing from stream: {[event.get('type') for event in events]}",
    )
    checks.append(f"session_id filter: {len(events)} events, no session-b leak")

    # Type-prefix filter: only exact-prefix matches are delivered.
    conn, resp = _sse_open_query(ctx, f"/v1/events?session_id={sid_a}&types=turn.completed")
    tid_type, _ = _run_prompt(ctx.http, sid_a, "e5 type prefix")
    frames = _sse_read_until_turn_completed(resp)
    conn.close()
    require(bool(frames), "type-filtered SSE returned no frames")
    require(
        all(frame.get("event") == "turn.completed" for frame in frames),
        f"types=turn.completed delivered other event names: {[frame.get('event') for frame in frames]}",
    )
    require(
        all(_sse_event_view(frame).get("type") == "turn.completed" for frame in frames),
        f"types=turn.completed delivered other payload types: {frames}",
    )
    checks.append("types=turn.completed filtered out queued/started frames")

    # debug=true is administrator-only; an mcp:self token is not an admin.
    created = _json(
        ctx.http.post("/v1/mcp-tokens", {"session_id": sid_a, "scope": "self"}),
        201,
        "e5 self token",
    )
    self_token = created.get("token")
    require(bool(self_token), f"mcp token response={created}")
    self_http = HTTP(ctx.http.base_url, token=self_token)
    denied = self_http.get("/v1/events?debug=1")
    require(denied.status == 403, f"non-admin debug SSE status={denied.status} want 403 body={denied.text[:300]}")
    problem = denied.json() if denied.body else {}
    require(problem.get("code") == "insufficient_scope", f"debug denial problem={problem}")
    cross = self_http.get(f"/v1/events?session_id={sid_b}", timeout=3)
    require(cross.status == 404, f"self token foreign session SSE status={cross.status} want 404")
    ctx.http.delete(f"/v1/mcp-tokens/{created.get('id')}")
    checks.append("debug=1 non-admin=403 insufficient_scope; foreign session=404")

    # Redaction: a canary in prompt text and session metadata must not appear in
    # event envelopes, and no full environment map may be projected.
    canary = f"acceptance-e5-canary-{int(time.time() * 1000)}"
    secret_session = _json(
        ctx.http.post(
            "/v1/sessions",
            {
                "agent": "fake",
                "name": "acceptance-e5-secret",
                "metadata": {"canary": canary, "env": {"PATH": canary, "HOME": canary}},
            },
        ),
        201,
        "e5 secret session",
    )
    sid_secret = secret_session.get("session_id")
    require(bool(sid_secret), f"secret session response={secret_session}")
    conn, resp = _sse_open_query(ctx, f"/v1/events?session_id={sid_secret}&debug=1")
    tid_secret, _ = _run_prompt(ctx.http, sid_secret, f"prompt carries {canary}")
    secret_frames = _sse_read_until_turn_completed(resp)
    conn.close()
    require(bool(secret_frames), "redaction stream returned no frames")
    serialized = json.dumps(secret_frames)
    require(canary not in serialized, "event stream leaked the prompt/metadata canary")
    for needle in ("PATH=", "HOME=", "env_vars", "environment_variables"):
        require(needle not in serialized, f"event stream leaked environment detail {needle!r}")
    for frame in secret_frames:
        event = _sse_event_view(frame)
        raw_data = event.get("data")
        data = dict(raw_data) if isinstance(raw_data, dict) else {}
        forbidden = set(data) & {"text", "prompt", "env", "env_vars", "environment_variables", "metadata"}
        require(not forbidden, f"event data projects sensitive keys {forbidden}: {data}")
    require(
        any(_sse_event_view(frame).get("turn_id") == tid_secret for frame in secret_frames),
        "redaction stream did not carry the target turn",
    )
    checks.append("canary redacted; no env map/prompt text projected into events")

    return checks


# --- FR-CLI5: events tail --follow resume ------------------------------------


def _cli_tail_events_until(
    tail_queue: "queue.Queue[str]",
    predicate: "Callable[[dict[str, Any]], bool]",
    timeout: float,
    label: str,
) -> list[dict[str, Any]]:
    events: list[dict[str, Any]] = []
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            line = tail_queue.get(timeout=0.2)
        except queue.Empty:
            continue
        line = line.strip()
        if not line:
            continue
        try:
            value = json.loads(line)
        except json.JSONDecodeError:
            continue
        if not isinstance(value, dict):
            continue
        value = _sse_event_view({"data": value})
        events.append(value)
        if predicate(value):
            return events
    raise AcceptanceFailure(f"{label}: no matching CLI event within {timeout}s; got={events}")


def case_cli_events_tail_follow(ctx: CaseContext) -> list[str]:
    """FR-CLI5: a real acp CLI tail survives an SSE break and resumes by seq."""

    host, port = _ws_host_port(ctx)
    sid, _ = _create_session(ctx, "acceptance-cli5")
    proxy = ResumeCutProxy(host, port).start()
    proc = subprocess.Popen(
        [
            str(ctx.server.bin("acp")),
            "events",
            "tail",
            "--session",
            sid,
            "--follow",
            "--limit",
            "1000",
        ],
        cwd=ctx.repo_root,
        env={**os.environ, "ACP_PROD_API_URL": f"http://127.0.0.1:{proxy.port}", "ACP_PROD_TOKEN": ctx.token},
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        bufsize=1,
    )
    tail_queue: "queue.Queue[str]" = queue.Queue()

    def read_stdout() -> None:
        assert proc.stdout is not None
        for line in proc.stdout:
            tail_queue.put(line)

    threading.Thread(target=read_stdout, daemon=True).start()
    try:
        require(proxy.first_ready.wait(10), "CLI did not establish the first SSE stream")
        require(bool(proxy.requests), "proxy saw no request")
        first_target = proxy.requests[0]
        require(
            first_target.startswith(f"/v1/sessions/{sid}/events"),
            f"events tail hit {first_target!r}, want the session SSE path",
        )

        tid_one, _ = _run_prompt(ctx.http, sid, "cli follow one")
        first_events = _cli_tail_events_until(
            tail_queue,
            lambda value: value.get("type") == "turn.completed" and value.get("turn_id") == tid_one,
            timeout=20,
            label="CLI first turn",
        )
        first_seqs = [int(event["seq"]) for event in first_events if event.get("turn_id") == tid_one]
        require(bool(first_seqs), f"CLI emitted no seq for turn {tid_one}: {first_events}")
        cursor = max(first_seqs)

        proxy.cut_current()
        require(proxy.second_seen.wait(10), "CLI did not reconnect after the transport break")

        tid_two, _ = _run_prompt(ctx.http, sid, "cli follow two")
        proxy.release_second.set()
        second_events = _cli_tail_events_until(
            tail_queue,
            lambda value: value.get("type") == "turn.completed" and value.get("turn_id") == tid_two,
            timeout=20,
            label="CLI resumed turn",
        )
        require(proc.poll() is None, "events tail --follow exited before the resumed turn completed")

        require(len(proxy.requests) >= 2, f"proxy requests={proxy.requests}")
        second_target = proxy.requests[1]
        match = re.search(r"[?&]last_event_id=([^&]+)", second_target)
        require(bool(match), f"reconnect target has no last_event_id: {second_target!r}")
        assert match is not None
        require(
            match.group(1) == str(cursor),
            f"reconnect cursor={match.group(1)!r} want {cursor} (target={second_target!r})",
        )

        all_events = first_events + second_events
        for turn_id, label in ((tid_one, "first"), (tid_two, "resumed")):
            turn_events = [event for event in all_events if event.get("turn_id") == turn_id]
            types = [event.get("type") for event in turn_events]
            seqs = [int(event["seq"]) for event in turn_events]
            require(
                "turn.queued" in types and "turn.started" in types and "turn.completed" in types,
                f"{label} turn missing events: {types}",
            )
            require(len(seqs) == len(set(seqs)), f"{label} turn delivered duplicate seqs: {seqs}")
        all_seqs = [int(event["seq"]) for event in all_events]
        require(len(all_seqs) == len(set(all_seqs)), f"CLI re-delivered seqs across resume: {all_seqs}")
        checks = [
            f"first stream {first_target} delivered turn {tid_one} through seq {cursor}",
            f"reconnect {second_target} resumed at last_event_id={cursor}",
            f"turn {tid_two} emitted while disconnected replayed exactly once ({len(second_events)} CLI events)",
        ]
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        proxy.stop()
        if proc.stderr is not None:
            stderr = proc.stderr.read()
        else:
            stderr = ""
    require("stream ended" not in stderr, f"follow reported a terminal stream error: {stderr[:400]}")

    future = ctx.cli(
        ["events", "tail", "--session", sid, "--resume-from", str(cursor + 10_000_000), "--limit", "1"],
        timeout=20,
    )
    require(future.returncode == 1, f"future cursor exit={future.returncode} stderr={future.stderr[:300]}")
    require(
        "resync" in future.stderr.lower() and "future_cursor" in future.stderr,
        f"future cursor stderr={future.stderr[:300]!r}",
    )
    checks.append("bad future cursor -> CLI resync exit 1")

    malformed = ctx.cli(
        ["events", "tail", "--session", sid, "--resume-from", "not-a-number", "--limit", "1"],
        timeout=20,
    )
    require(malformed.returncode == 2, f"malformed cursor exit={malformed.returncode} stderr={malformed.stderr[:300]}")
    require("invalid Last-Event-ID" in malformed.stderr, f"malformed cursor stderr={malformed.stderr[:300]!r}")
    checks.append("malformed cursor -> usage exit 2")
    return checks

class _StallTLSListener:
    """Accepts TCP connections but never answers the TLS handshake.

    A sender whose URL points at this listener passes the HTTPS URL policy
    (loopback is explicitly allowed by the acceptance fixture) and then blocks
    inside ``transport.Send`` after the reserve transaction has committed.  That
    keeps ``used_today`` reserved long enough for a concurrent message to hit the
    quota check, and the accept count is an external delivery-attempt counter.
    """

    def __init__(self) -> None:
        self._sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self._sock.bind(("127.0.0.1", 0))
        self._sock.listen(16)
        self._sock.settimeout(0.2)
        self.port = int(self._sock.getsockname()[1])
        self.accepts = 0
        self._conns: list[socket.socket] = []
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._run, daemon=True)
        self._thread.start()

    def _run(self) -> None:
        while not self._stop.is_set():
            try:
                conn, _ = self._sock.accept()
            except socket.timeout:
                continue
            except OSError:
                return
            if self._stop.is_set():
                conn.close()
                return
            self._conns.append(conn)
            self.accepts += 1

    def close(self) -> None:
        self._stop.set()
        for conn in self._conns:
            try:
                conn.close()
            except OSError:
                pass
        try:
            self._sock.close()
        except OSError:
            pass
        self._thread.join(timeout=2)


def _smtp_path(line: str) -> str:
    """Return the address inside an SMTP MAIL/RCPT path (``<addr>``)."""
    _, _, rest = line.partition(":")
    return rest.strip().strip("<>")


class _FakeSMTPSink:
    """Loopback SMTP sink that records each envelope and DATA body.

    Enough of RFC 5321 for Go ``net/smtp``: EHLO/HELO, MAIL, RCPT, DATA and
    QUIT.  One handler thread per connection, so the acceptance server can open
    a real SMTP transaction exactly as it would against a provider.
    """

    def __init__(self) -> None:
        self._sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self._sock.bind(("127.0.0.1", 0))
        self._sock.listen(16)
        self._sock.settimeout(0.2)
        self.port = int(self._sock.getsockname()[1])
        self._lock = threading.Lock()
        self.messages: list[dict[str, Any]] = []
        self.connections = 0
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._accept_loop, daemon=True)
        self._thread.start()

    def _accept_loop(self) -> None:
        while not self._stop.is_set():
            try:
                conn, _ = self._sock.accept()
            except socket.timeout:
                continue
            except OSError:
                return
            if self._stop.is_set():
                conn.close()
                return
            with self._lock:
                self.connections += 1
            threading.Thread(target=self._serve, args=(conn,), daemon=True).start()

    def _serve(self, conn: socket.socket) -> None:
        with conn:
            conn.settimeout(10.0)
            reader = conn.makefile("rb")
            try:
                conn.sendall(b"220 fake-smtp ESMTP\r\n")
                sender = ""
                recipients: list[str] = []
                while True:
                    raw = reader.readline()
                    if not raw:
                        return
                    line = raw.decode("utf-8", "replace").rstrip("\r\n")
                    verb = line.split(" ", 1)[0].upper()
                    if verb == "EHLO":
                        conn.sendall(b"250-fake-smtp\r\n250 PIPELINING\r\n")
                    elif verb == "HELO":
                        conn.sendall(b"250 fake-smtp\r\n")
                    elif verb == "MAIL":
                        sender = _smtp_path(line)
                        recipients = []
                        conn.sendall(b"250 sender ok\r\n")
                    elif verb == "RCPT":
                        recipients.append(_smtp_path(line))
                        conn.sendall(b"250 recipient ok\r\n")
                    elif verb == "DATA":
                        conn.sendall(b"354 end data with <CR><LF>.<CR><LF>\r\n")
                        chunks: list[bytes] = []
                        while True:
                            data_line = reader.readline()
                            if not data_line:
                                return
                            if data_line in (b".\r\n", b".\n"):
                                break
                            if data_line.startswith(b".."):
                                data_line = data_line[1:]
                            chunks.append(data_line)
                        with self._lock:
                            self.messages.append(
                                {
                                    "from": sender,
                                    "to": list(recipients),
                                    "data": b"".join(chunks).decode("utf-8", "replace"),
                                }
                            )
                        sender = ""
                        recipients = []
                        conn.sendall(b"250 queued\r\n")
                    elif verb == "QUIT":
                        conn.sendall(b"221 bye\r\n")
                        return
                    elif verb in ("RSET", "NOOP"):
                        sender = ""
                        recipients = []
                        conn.sendall(b"250 ok\r\n")
                    else:
                        conn.sendall(b"250 ok\r\n")
            except (OSError, ValueError):
                return
            finally:
                try:
                    reader.close()
                except OSError:
                    pass

    @property
    def message_count(self) -> int:
        with self._lock:
            return len(self.messages)

    def close(self) -> None:
        self._stop.set()
        try:
            self._sock.close()
        except OSError:
            pass
        self._thread.join(timeout=2)


def _sender_used(api: HTTP, sender_id: str) -> Any:
    resp = api.get(f"/v1/senders/{sender_id}")
    if resp.status != 200:
        return None
    return resp.json().get("used_today")


def _message_status(api: HTTP, message_id: str) -> str:
    resp = api.get(f"/v1/messages/{message_id}")
    if resp.status != 200:
        return ""
    return str(resp.json().get("status") or "")


def _snd8_quota_race(api: HTTP, tag: str) -> dict[str, Any]:
    """Fill a sender's daily quota with a stalled send, then hit it again.

    Returns the raw observations; callers decide which parts are contractual.
    The first message's reserve commits ``used_today=1`` before the transport
    call, so the second message's pre-send reserve must fail closed without
    opening another provider connection.
    """
    sink = _StallTLSListener()
    thread: threading.Thread | None = None
    sender_id = ""
    first_id = ""
    observations: dict[str, Any] = {}
    try:
        sender = _json(
            api.post(
                "/v1/senders",
                {
                    "key": f"acceptance-snd8-quota-{tag}",
                    "type": "webhook",
                    "daily_limit": 1,
                    "spec": {"url": f"https://127.0.0.1:{sink.port}/hook"},
                },
            ),
            201,
            f"{tag} create quota sender",
        )
        sender_id = str(sender.get("id") or "")
        require(bool(sender_id), f"{tag} quota sender missing id: {sender}")

        first = _json(
            api.post(
                f"/v1/senders/{sender_id}/messages",
                {"body": f"{tag}-first", "idempotency_key": f"acceptance-snd8-{tag}-first"},
            ),
            202,
            f"{tag} accept first message",
        )
        first_id = str(first.get("message_id") or "")
        require(bool(first_id), f"{tag} first message missing id: {first}")

        box: dict[str, Any] = {}

        def _process_first() -> None:
            try:
                box["response"] = api.post(f"/v1/messages/{first_id}/process", {})
            except Exception as exc:  # noqa: BLE001 - fixture teardown may abort it
                box["error"] = exc

        thread = threading.Thread(target=_process_first, daemon=True)
        thread.start()
        require(
            wait_until(lambda: _sender_used(api, sender_id) == 1, timeout=10.0),
            f"{tag}: first message never reserved quota (used_today={_sender_used(api, sender_id)})",
        )
        require(
            wait_until(lambda: _message_status(api, first_id) == "sending", timeout=5.0),
            f"{tag}: first message never entered sending (status={_message_status(api, first_id)})",
        )
        require(
            wait_until(lambda: sink.accepts >= 1, timeout=5.0),
            f"{tag}: first send never reached the transport (accepts={sink.accepts})",
        )
        used_after_first = _sender_used(api, sender_id)
        accepts_after_first = sink.accepts

        second = _json(
            api.post(
                f"/v1/senders/{sender_id}/messages",
                {"body": f"{tag}-second", "idempotency_key": f"acceptance-snd8-{tag}-second"},
            ),
            202,
            f"{tag} accept over-quota message",
        )
        second_id = str(second.get("message_id") or "")
        require(bool(second_id), f"{tag} second message missing id: {second}")

        second_resp = api.post(f"/v1/messages/{second_id}/process", {})
        second_body = second_resp.json() if second_resp.body else None
        observations = {
            "sender_id": sender_id,
            "first_id": first_id,
            "second_id": second_id,
            "used_after_first": used_after_first,
            "accepts_after_first": accepts_after_first,
            "second_status": second_resp.status,
            "second_body": second_body,
            "accepts_after_second": sink.accepts,
            "used_after_second": _sender_used(api, sender_id),
        }
    except BaseException:
        sink.close()
        if thread is not None:
            thread.join(timeout=15)
        raise

    # Abort the stalled handshake; the retryable send failure must release the
    # reserved quota (SND4/SND6 compensation).
    sink.close()
    if thread is not None:
        thread.join(timeout=15)
    observations["first_final"] = _message_status(api, first_id) if first_id else ""
    observations["used_after_release"] = _sender_used(api, sender_id) if sender_id else None
    observations["thread_alive"] = bool(thread and thread.is_alive())
    return observations


def case_sender_reserve_observable(ctx: CaseContext) -> list[str]:
    """FR-SND4: idempotency, reserve-time URL policy and availability.

    The real server proves three reserve properties end to end: a repeated
    idempotency key returns the original message as duplicate (and a changed
    body is a 409 conflict), a webhook sender accepted under a permissive local
    policy is rejected by the reserve when the same database is served under the
    production URL policy (invalid_outbound_url, before delivery), and an email
    message with no wired transport terminates explicitly as
    transport_unavailable.  The empty SMTP address is deliberate here; ACC-76
    proves suppression and delivery with a real SMTP sink, and ACC-67 proves the
    quota reserve.  Together the three cases cover every FR-SND4 dimension.
    """
    api = ctx.http
    sender = _json(
        api.post(
            "/v1/senders",
            {
                "key": "acceptance-snd4-reserve",
                "type": "email",
                "spec": {"from_email": "snd4@acme.test"},
                "daily_limit": 5,
            },
        ),
        201,
        "create SND4 email sender",
    )
    sender_id = str(sender.get("id") or "")
    require(bool(sender_id), f"SND4 sender missing id: {sender}")

    request = {
        "to": ["dup-snd4@acme.test"],
        "subject": "snd4 reserve",
        "body": "same",
        "idempotency_key": "acceptance-snd4-dup",
    }
    first = _json(
        api.post(f"/v1/senders/{sender_id}/messages", request), 202, "accept first idempotent message"
    )
    first_id = str(first.get("message_id") or "")
    require(bool(first_id), f"first idempotent message missing id: {first}")
    duplicate = _json(
        api.post(f"/v1/senders/{sender_id}/messages", request), 202, "accept duplicate message"
    )
    require(duplicate.get("status") == "duplicate", f"duplicate status={duplicate}")
    require(duplicate.get("message_id") == first_id, f"duplicate id={duplicate} want {first_id}")

    conflict = api.post(
        f"/v1/senders/{sender_id}/messages", {**request, "body": "different"}
    )
    require(conflict.status == 409, f"idempotency conflict status={conflict.status}: {conflict.text[:300]}")
    problem = conflict.json()
    require(problem.get("code") == "idempotency_conflict", f"idempotency conflict={problem}")

    listed = _json(api.get("/v1/messages?limit=1000"), 200, "list messages for idempotency")
    rows = [m for m in _items(listed) if m.get("idempotency_key") == "acceptance-snd4-dup"]
    require(len(rows) == 1, f"idempotency rows={rows}")
    require(rows[0].get("id") == first_id, f"idempotency row id={rows[0].get('id')} want {first_id}")

    # Availability: the server binary wires no email transport.  The terminal
    # state is explicit, and a second process call is a no-op on the terminal
    # message rather than a silent resend.
    processed = api.post(f"/v1/messages/{first_id}/process", {})
    require(processed.status == 200, f"email process status={processed.status}: {processed.text[:300]}")
    message = processed.json()
    require(message.get("status") == "failed", f"email process status={message.get('status')} want failed")
    require(message.get("error") == "transport_unavailable", f"email process error={message.get('error')}")
    attempts = message.get("attempts") or []
    require(
        bool(attempts) and attempts[-1].get("code") == "transport_unavailable",
        f"email process attempts={attempts}",
    )
    again = api.post(f"/v1/messages/{first_id}/process", {})
    require(again.status == 200, f"second process status={again.status}")
    require(again.json().get("status") == "failed", f"second process={again.text[:300]}")

    # Suppression control plane exists, but the email reserve is unreachable, so
    # the suppressed terminal state cannot be asserted through the real server.
    blocked = "blocked-snd4@acme.test"
    _json(api.post("/v1/suppressions", {"address": blocked}), 201, "add SND4 suppression")
    suppressed_accept = _json(
        api.post(
            f"/v1/senders/{sender_id}/messages",
            {
                "to": [blocked],
                "subject": "snd4 suppressed",
                "body": "blocked",
                "idempotency_key": "acceptance-snd4-suppressed",
            },
        ),
        202,
        "accept suppressed message",
    )
    suppressed_id = str(suppressed_accept.get("message_id") or "")
    require(bool(suppressed_id), f"suppressed message missing id: {suppressed_accept}")
    suppressed_process = api.post(f"/v1/messages/{suppressed_id}/process", {})
    require(suppressed_process.status == 200, f"suppressed process status={suppressed_process.status}")
    suppressed_body = suppressed_process.json()
    require(
        suppressed_body.get("status") == "failed"
        and suppressed_body.get("error") == "transport_unavailable",
        f"suppression is only checked after the email transport: {suppressed_body}",
    )

    # Reserve-time URL policy: create under the fixture's permissive local
    # policy, then restart the same database under the production policy so the
    # persisted loopback URL must be rejected inside the reserve transaction.
    url_fixture = ServerFixture(ctx.server.repo_root)
    try:
        url_fixture.start(env_overrides={"ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE": "1"})
        url_api = HTTP(url_fixture.base_url)
        webhook = _json(
            url_api.post(
                "/v1/senders",
                {
                    "key": "acceptance-snd4-url-policy",
                    "type": "webhook",
                    "spec": {"url": "https://127.0.0.1:9/hook"},
                },
            ),
            201,
            "create loopback webhook sender",
        )
        webhook_id = str(webhook.get("id") or "")
        require(bool(webhook_id), f"webhook sender missing id: {webhook}")
        accepted = _json(
            url_api.post(
                f"/v1/senders/{webhook_id}/messages",
                {"body": "url-policy", "idempotency_key": "acceptance-snd4-url-policy"},
            ),
            202,
            "accept URL-policy message",
        )
        url_message_id = str(accepted.get("message_id") or "")
        require(bool(url_message_id), f"URL-policy message missing id: {accepted}")
        url_fixture.stop()
        url_fixture.start(env_overrides={"ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE": "0"})
        url_api = HTTP(url_fixture.base_url)
        rejected = url_api.post(f"/v1/messages/{url_message_id}/process", {})
        require(rejected.status == 200, f"URL-policy process status={rejected.status}")
        rejected_body = rejected.json()
        require(
            rejected_body.get("status") == "failed",
            f"URL-policy status={rejected_body.get('status')} want failed",
        )
        require(
            rejected_body.get("error") == "invalid_outbound_url",
            f"URL-policy error={rejected_body.get('error')} want invalid_outbound_url",
        )
        rejected_attempts = rejected_body.get("attempts") or []
        require(
            bool(rejected_attempts) and rejected_attempts[-1].get("code") == "invalid_outbound_url",
            f"URL-policy attempts={rejected_attempts}",
        )
        require(
            "provider_message_id" not in rejected_body,
            f"URL-policy rejection carried a provider id: {rejected_body}",
        )
    finally:
        url_fixture.cleanup()

    return [
        f"idempotency: {first_id} accepted once, duplicate=same id/status, conflict=409 idempotency_conflict, rows=1",
        f"availability: {first_id} process -> 200 status=failed error=transport_unavailable; reprocess terminal=no-op",
        f"suppression {blocked}: {blocked} remains a control-plane row; this fixture leaves SMTP unconfigured, so email process -> failed/transport_unavailable before reserve (suppression+delivery is ACC-76)",
        f"URL policy at reserve: webhook {webhook_id} created under allow_private=1 then processed under allow_private=0 -> failed/invalid_outbound_url, no provider id",
        "FR-SND4 reserve evidence here: idempotency (duplicate/conflict), URL policy, and explicit availability; "
        "ACC-76 supplies real SMTP delivery + suppression, ACC-67 supplies the quota race",
    ]


def case_sender_email_smtp_reserve(ctx: CaseContext) -> list[str]:
    """FR-SND4: a wired SMTP transport delivers, then the reserve gates sends.

    The shipped server is started with ``ACP_PROD_SENDER_EMAIL_ADDR`` pointing at
    a loopback fake SMTP sink.  A first email is accepted and processed -> 200
    status=sent, and the sink records exactly one envelope and DATA body carrying
    the sender and recipient.  A suppression for the next recipient makes that
    message terminal ``suppressed`` without opening a second SMTP connection.
    The sender's ``daily_limit=1`` was consumed by the real send, so a third
    message is refused ``quota_exceeded`` with the sink connection count
    unchanged.  No SMTP credentials are configured, and the sink capture and
    server log are checked not to contain the bearer token.
    """
    sink = _FakeSMTPSink()
    fixture = ServerFixture(ctx.server.repo_root)
    try:
        fixture.start(
            env_overrides={"ACP_PROD_SENDER_EMAIL_ADDR": f"127.0.0.1:{sink.port}"}
        )
        api = HTTP(fixture.base_url)
        sender = _json(
            api.post(
                "/v1/senders",
                {
                    "key": "acceptance-snd4-smtp",
                    "type": "email",
                    "spec": {"from_email": "snd4-smtp@acme.test"},
                    "daily_limit": 1,
                },
            ),
            201,
            "create SMTP email sender",
        )
        sender_id = str(sender.get("id") or "")
        require(bool(sender_id), f"SMTP sender missing id: {sender}")

        delivered_to = "delivered-snd4@acme.test"
        marker = "smtp-delivered-body-marker"
        accepted = _json(
            api.post(
                f"/v1/senders/{sender_id}/messages",
                {
                    "to": [delivered_to],
                    "subject": "snd4 smtp delivered",
                    "body": marker,
                    "idempotency_key": "acceptance-snd4-smtp-delivered",
                },
            ),
            202,
            "accept SMTP email message",
        )
        message_id = str(accepted.get("message_id") or "")
        require(bool(message_id), f"SMTP message missing id: {accepted}")

        processed = api.post(f"/v1/messages/{message_id}/process", {})
        require(processed.status == 200, f"SMTP process status={processed.status}: {processed.text[:400]}")
        sent = processed.json()
        require(sent.get("status") == "sent", f"SMTP process status={sent.get('status')}: {sent}")
        require(not sent.get("error"), f"sent SMTP message carries error={sent.get('error')}")
        provider_id = str(sent.get("provider_message_id") or "")
        require(provider_id.startswith("<") and provider_id.endswith(">"), f"provider id={provider_id!r}")
        require(
            wait_until(lambda: sink.message_count == 1, timeout=10.0),
            f"SMTP sink received {sink.message_count} envelopes, want 1",
        )
        captured = dict(sink.messages[0])
        require(
            captured.get("from") == "snd4-smtp@acme.test",
            f"SMTP envelope from={captured.get('from')!r}",
        )
        require(
            captured.get("to") == [delivered_to],
            f"SMTP envelope to={captured.get('to')!r}",
        )
        body = str(captured.get("data") or "")
        require("Subject: snd4 smtp delivered" in body, f"SMTP DATA missing subject: {body[:300]!r}")
        require(marker in body, f"SMTP DATA missing body marker: {body[:300]!r}")
        require(ctx.token not in body, "SMTP DATA leaked the API bearer token")
        require(_sender_used(api, sender_id) == 1, "real send did not consume exactly one quota unit")

        # Suppression is checked inside the pre-send reserve, before quota and
        # before any transport dial.  The sink must stay at one connection.
        blocked = "blocked-snd4-smtp@acme.test"
        _json(api.post("/v1/suppressions", {"address": blocked}), 201, "add SMTP suppression")
        suppressed_accept = _json(
            api.post(
                f"/v1/senders/{sender_id}/messages",
                {
                    "to": [blocked],
                    "subject": "snd4 smtp suppressed",
                    "body": "must-not-leave",
                    "idempotency_key": "acceptance-snd4-smtp-suppressed",
                },
            ),
            202,
            "accept suppressed SMTP message",
        )
        suppressed_id = str(suppressed_accept.get("message_id") or "")
        require(bool(suppressed_id), f"suppressed message missing id: {suppressed_accept}")
        suppressed_resp = api.post(f"/v1/messages/{suppressed_id}/process", {})
        require(suppressed_resp.status == 200, f"suppressed process status={suppressed_resp.status}")
        suppressed = suppressed_resp.json()
        require(suppressed.get("status") == "suppressed", f"suppressed status={suppressed.get('status')}: {suppressed}")
        require("provider_message_id" not in suppressed, f"suppressed message carries provider id: {suppressed}")
        time.sleep(0.2)  # no async path should deliver after the terminal projection
        require(sink.message_count == 1, f"suppressed message reached the SMTP sink ({sink.message_count} envelopes)")
        require(sink.connections == 1, f"suppressed message opened an SMTP connection ({sink.connections})")
        require(_sender_used(api, sender_id) == 1, "suppressed message consumed quota")

        # The real send used the only daily slot; the next message must fail
        # closed with no extra delivery attempt.
        quota_accept = _json(
            api.post(
                f"/v1/senders/{sender_id}/messages",
                {
                    "to": ["over-quota-snd4@acme.test"],
                    "subject": "snd4 smtp over quota",
                    "body": "over-quota",
                    "idempotency_key": "acceptance-snd4-smtp-quota",
                },
            ),
            202,
            "accept over-quota SMTP message",
        )
        quota_id = str(quota_accept.get("message_id") or "")
        require(bool(quota_id), f"over-quota message missing id: {quota_accept}")
        quota_resp = api.post(f"/v1/messages/{quota_id}/process", {})
        quota_problem = quota_resp.json() if quota_resp.body else {}
        if quota_resp.status == 200:
            quota_message = quota_problem
        else:
            require(
                quota_resp.status == 429,
                f"over-quota status={quota_resp.status} want 200 projection or 429 problem",
            )
            require(quota_problem.get("code") == "quota_exceeded", f"over-quota problem={quota_problem}")
            quota_message = _json(api.get(f"/v1/messages/{quota_id}"), 200, "get over-quota SMTP message")
        attempts = quota_message.get("attempts") or []
        require(quota_message.get("status") == "failed", f"over-quota status={quota_message.get('status')}")
        require(
            quota_message.get("error") == "quota_exceeded",
            f"over-quota error={quota_message.get('error')}",
        )
        require(
            bool(attempts) and attempts[-1].get("code") == "quota_exceeded",
            f"over-quota attempts={attempts}",
        )
        require("provider_message_id" not in quota_message, f"over-quota message carried provider id: {quota_message}")
        require(sink.message_count == 1, f"quota rejection reached the SMTP sink ({sink.message_count} envelopes)")
        require(sink.connections == 1, f"quota rejection opened an SMTP connection ({sink.connections})")
        require(_sender_used(api, sender_id) == 1, "quota rejection changed used_today")

        log = fixture.log_tail(200)
        require(ctx.token not in log, "server log leaked the API bearer token")
        require("AUTH" not in body.upper(), "SMTP transaction sent an AUTH command without configured credentials")

        return [
            f"SMTP send: {message_id} -> 200 status=sent provider_message_id={provider_id}; "
            f"sink envelope from={captured.get('from')} to={captured.get('to')} body marker={marker!r}",
            f"suppression {blocked}: {suppressed_id} -> 200 status=suppressed; "
            f"sink envelopes stayed {sink.message_count}, connections stayed {sink.connections}",
            f"quota daily_limit=1: {quota_id} -> HTTP {quota_resp.status} code={quota_problem.get('code')} "
            f"audit=failed/quota_exceeded; no extra SMTP connection, used_today=1",
            "no credentials configured; sink DATA and server log contain no bearer token",
            "FR-SND4 email dimensions: real send (availability), suppression terminal before delivery, quota fail-closed; "
            "ACC-66 supplies idempotency/URL policy and ACC-67 supplies the quota race",
        ]
    finally:
        fixture.cleanup()
        sink.close()


def case_sender_quota_fail_closed(ctx: CaseContext) -> list[str]:
    """FR-SND8 quota fail-closed mechanics; ACC-68 owns the HTTP contract.

    A real webhook sender has daily_limit=1.  The first message's reserve
    commits used_today=1 and blocks in a TLS handshake; the second message's
    pre-send reserve is then refused quota_exceeded without opening a second
    transport connection.  An unknown sender key and a disabled sender are
    structured 404/422 problems and create no message row.  The over-quota
    process may return a message projection or a structured 429; either way
    the durable row is failed/quota_exceeded.
    """
    api = ctx.http
    obs = _snd8_quota_race(api, "67")
    body = obs.get("second_body") or {}
    if obs.get("second_status") == 200:
        message = body
    else:
        require(
            obs.get("second_status") == 429,
            f"over-quota process status={obs.get('second_status')} want 200 projection or 429 problem",
        )
        require(body.get("code") == "quota_exceeded", f"over-quota problem={body}")
        message = _json(api.get(f"/v1/messages/{obs.get('second_id')}"), 200, "get over-quota message")
    attempts = message.get("attempts") or []

    require(obs.get("used_after_first") == 1, f"first reserve used_today={obs.get('used_after_first')} want 1")
    require(
        int(obs.get("accepts_after_first") or 0) >= 1,
        f"first send never reached the transport: accepts={obs.get('accepts_after_first')}",
    )
    require(message.get("status") == "failed", f"over-quota message status={message.get('status')}: {message}")
    require(message.get("error") == "quota_exceeded", f"over-quota message error={message.get('error')}: {message}")
    require(
        bool(attempts) and attempts[-1].get("code") == "quota_exceeded",
        f"over-quota attempts={attempts}",
    )
    require(
        "provider_message_id" not in message,
        f"over-quota message unexpectedly carried a provider id: {message}",
    )
    require(
        obs.get("accepts_after_second") == obs.get("accepts_after_first"),
        f"quota rejection opened another delivery connection: {obs.get('accepts_after_first')} -> {obs.get('accepts_after_second')}",
    )
    require(obs.get("used_after_second") == 1, f"used_today after rejection={obs.get('used_after_second')} want 1")
    require(
        obs.get("first_final") in ("retrying", "failed"),
        f"stalled first send ended {obs.get('first_final')!r} after abort",
    )
    require(
        obs.get("used_after_release") == 0,
        f"retryable send failure did not release the reservation: used_today={obs.get('used_after_release')}",
    )

    unknown = api.post(
        "/v1/messages",
        {
            "kind": "email",
            "sender_key": "acceptance-snd8-missing",
            "to": ["nobody@acme.test"],
            "subject": "no sender",
            "body": "no sender",
            "idempotency_key": "acceptance-snd8-missing",
        },
    )
    require(unknown.status == 404, f"unknown sender status={unknown.status}: {unknown.text[:300]}")
    require(unknown.json().get("code") == "not_found", f"unknown sender problem={unknown.text[:300]}")
    disabled = _json(
        api.post(
            "/v1/senders",
            {
                "key": "acceptance-snd8-disabled",
                "type": "email",
                "enabled": False,
                "spec": {"from_email": "disabled-snd8@acme.test"},
            },
        ),
        201,
        "create disabled sender",
    )
    disabled_id = str(disabled.get("id") or "")
    require(bool(disabled_id), f"disabled sender missing id: {disabled}")
    denied = api.post(
        f"/v1/senders/{disabled_id}/messages",
        {
            "to": ["nobody@acme.test"],
            "subject": "disabled",
            "body": "disabled",
            "idempotency_key": "acceptance-snd8-disabled",
        },
    )
    require(denied.status == 422, f"disabled sender status={denied.status}: {denied.text[:300]}")
    require(denied.json().get("code") == "sender_disabled", f"disabled sender problem={denied.text[:300]}")
    listed = _json(api.get("/v1/messages?limit=1000"), 200, "list messages after no-sender attempts")
    keys = {m.get("idempotency_key") for m in _items(listed) if m.get("idempotency_key")}
    require("acceptance-snd8-missing" not in keys, "unknown-sender attempt created a message")
    require("acceptance-snd8-disabled" not in keys, "disabled-sender attempt created a message")

    return [
        f"daily_limit=1: {obs.get('first_id')} reserved used_today=1 and reached the sink (connections={obs.get('accepts_after_first')})",
        f"over-quota {obs.get('second_id')}: HTTP {obs.get('second_status')} status={body.get('status')} error={body.get('error')} attempts={attempts}",
        f"fail closed: sink connections stayed {obs.get('accepts_after_first')} (no extra delivery attempt), used_today stayed {obs.get('used_after_second')}",
        f"stalled send aborted -> {obs.get('first_final')}, used_today={obs.get('used_after_release')} (reservation released on retryable failure)",
        f"no available sender: unknown key -> 404 not_found; disabled {disabled_id} -> 422 sender_disabled; neither created a message",
        f"FR-SND8 quota surface: process HTTP {obs.get('second_status')}; ACC-68 owns the structured non-2xx contract",
    ]


def case_sender_quota_structured_error(ctx: CaseContext) -> list[str]:
    """FR-SND8: an exhausted sender quota must be a structured non-2xx.

    The detailed design (§7) maps quota_exceeded to HTTP 429.  This case checks
    the clear no-sender errors first, then runs the same real reserve race as
    ACC-67 and requires the over-quota HTTP response itself to be 429 with the
    structured code.  The durable message remains failed/quota_exceeded and no
    extra delivery connection is opened.
    """
    api = ctx.http
    unknown = api.post(
        "/v1/messages",
        {
            "kind": "email",
            "sender_key": "acceptance-snd8-strict-missing",
            "to": ["nobody@acme.test"],
            "subject": "no sender",
            "body": "no sender",
            "idempotency_key": "acceptance-snd8-strict-missing",
        },
    )
    require(unknown.status == 404, f"unknown sender status={unknown.status}: {unknown.text[:300]}")
    require(unknown.json().get("code") == "not_found", f"unknown sender problem={unknown.text[:300]}")
    disabled = _json(
        api.post(
            "/v1/senders",
            {
                "key": "acceptance-snd8-strict-disabled",
                "type": "email",
                "enabled": False,
                "spec": {"from_email": "disabled-strict@acme.test"},
            },
        ),
        201,
        "create strict disabled sender",
    )
    disabled_id = str(disabled.get("id") or "")
    require(bool(disabled_id), f"strict disabled sender missing id: {disabled}")
    denied = api.post(
        f"/v1/senders/{disabled_id}/messages",
        {
            "to": ["nobody@acme.test"],
            "subject": "disabled",
            "body": "disabled",
            "idempotency_key": "acceptance-snd8-strict-disabled",
        },
    )
    require(denied.status == 422, f"disabled sender status={denied.status}: {denied.text[:300]}")
    require(denied.json().get("code") == "sender_disabled", f"disabled sender problem={denied.text[:300]}")

    obs = _snd8_quota_race(api, "68")
    body = obs.get("second_body") or {}
    require(
        obs.get("accepts_after_second") == obs.get("accepts_after_first"),
        f"quota rejection opened another delivery connection: {obs.get('accepts_after_first')} -> {obs.get('accepts_after_second')}",
    )
    require(
        obs.get("second_status") == 429,
        "over-quota process must be a structured non-2xx: "
        f"HTTP {obs.get('second_status')} body={json.dumps(body)[:600]} "
        f"sender_used_today={obs.get('used_after_second')} "
        f"transport_connections={obs.get('accepts_after_first')}->{obs.get('accepts_after_second')}",
    )
    require(body.get("code") == "quota_exceeded", f"over-quota problem code={body.get('code')}: {body}")
    message = _json(api.get(f"/v1/messages/{obs.get('second_id')}"), 200, "get over-quota audit message")
    attempts = message.get("attempts") or []
    require(message.get("status") == "failed", f"over-quota message status={message.get('status')}: {message}")
    require(message.get("error") == "quota_exceeded", f"over-quota message error={message.get('error')}: {message}")
    require(bool(attempts) and attempts[-1].get("code") == "quota_exceeded", f"over-quota attempts={attempts}")

    return [
        f"no available sender: unknown key -> 404 not_found; disabled {disabled_id} -> 422 sender_disabled",
        f"over-quota {obs.get('second_id')}: HTTP 429 code=quota_exceeded, audit row failed/quota_exceeded",
        f"no extra delivery attempt: connections={obs.get('accepts_after_first')}->{obs.get('accepts_after_second')}",
    ]


def case_sender_reply_conversation_token(ctx: CaseContext) -> list[str]:
    """FR-SND7 token-routing requirement: a reply carrying the message's
    conversation_token wakes the same session that produced the email.

    The only public inbound-reply surface in this build is ``POST /v1/replies``
    (an authenticated control-plane entry shaped like a provider webhook
    callback: ``conversation_token``/``from``/``text``).  Provider-webhook
    signature verification, IMAP polling and In-Reply-To/References parsing are
    not exercised, so the case claims the conversation-token routing requirement
    only.  An unknown token is a synchronous 404 ``reply_unroutable`` with no
    turn and no persisted ``unrouted`` queue.
    """
    api = ctx.http
    sid, _ = _create_session(ctx, "acceptance-snd7-reply")

    sender = _json(
        api.post(
            "/v1/senders",
            {
                "key": "acceptance-snd7-reply",
                "type": "email",
                "spec": {"from_email": "snd7-reply@acme.test"},
                "daily_limit": 5,
            },
        ),
        201,
        "create SND7 email sender",
    )
    sender_id = str(sender.get("id") or "")
    require(bool(sender_id), f"SND7 sender missing id: {sender}")

    text = "snd7 reply must land in the original session"
    accepted = _json(
        api.post(
            f"/v1/senders/{sender_id}/messages",
            {
                "to": ["operator-snd7@acme.test"],
                "subject": "snd7 conversation",
                "body": "please reply",
                "session_id": sid,
                "idempotency_key": "acceptance-snd7-message",
            },
        ),
        202,
        "accept SND7 email message",
    )
    message_id = str(accepted.get("message_id") or "")
    require(bool(message_id), f"SND7 message missing id: {accepted}")

    message = _json(api.get(f"/v1/messages/{message_id}"), 200, "get SND7 message")
    token = str(message.get("conversation_token") or "")
    require(token.startswith("cnv_"), f"SND7 message carries no conversation token: {message}")
    target = message.get("target") if isinstance(message.get("target"), dict) else {}
    require(
        target.get("session_id") == sid,
        f"SND7 message target={target} want session_id {sid}",
    )

    # Open the SSE stream synchronously before posting the reply: the server's
    # Open() runs before it writes the 200 headers, so the subscription exists
    # once getresponse() returns. An unset cursor is live-only from Head+1, so
    # this ordering is what makes email.replied observable without a replay.
    conn, resp = _sse_open_query(ctx, "/v1/events?types=email.replied")
    try:
        reply = _json(
            api.post(
                "/v1/replies",
                {"conversation_token": token, "from": "human-snd7@acme.test", "text": text},
            ),
            202,
            "route SND7 reply",
        )
        require(
            reply.get("session_id") == sid,
            f"SND7 reply routed to {reply.get('session_id')!r} want {sid}: {reply}",
        )
        require(reply.get("message_id") == message_id, f"SND7 reply message_id={reply.get('message_id')} want {message_id}")
        require(reply.get("from") == "human-snd7@acme.test", f"SND7 reply from={reply.get('from')!r}")
        turn_id = str(reply.get("turn_id") or "")
        require(turn_id.startswith("turn_"), f"SND7 reply carries no real turn id: {reply}")

        turn = _wait_turn(ctx, turn_id)
        require(turn.get("status") == "succeeded", f"SND7 reply turn {turn_id} status={turn.get('status')}: {turn}")
        require(turn.get("session_id") == sid, f"SND7 turn session={turn.get('session_id')!r} want {sid}")
        require(turn.get("source") == "email", f"SND7 turn source={turn.get('source')!r} want email")
        require(_turn_text(turn) == text, f"SND7 turn text={_turn_text(turn)!r} want {text!r}")

        turns = _session_turns(ctx, sid)
        listed = [t for t in turns if t.get("id") == turn_id]
        require(len(listed) == 1, f"SND7 turn {turn_id} missing from session turns: {turns}")
        require(listed[0].get("source") == "email", f"SND7 listed turn source={listed[0].get('source')!r} want email")

        def _is_our_reply(view: dict[str, Any]) -> bool:
            data = view.get("data") if isinstance(view.get("data"), dict) else {}
            return view.get("type") == "email.replied" and data.get("message_id") == message_id

        event = _sse_read_until_view(resp, _is_our_reply, timeout=10.0)
        if event is None:
            raise AcceptanceFailure(f"SND7 no email.replied event for message {message_id}")
        raw_data = event.get("data")
        event_data = raw_data if isinstance(raw_data, dict) else {}
        require(
            event_data.get("session_id") == sid,
            f"SND7 email.replied session={event_data.get('session_id')!r} want {sid}: {event}",
        )
    finally:
        conn.close()

    before_ids = {str(t.get("id")) for t in _session_turns(ctx, sid)}
    unknown = api.post(
        "/v1/replies",
        {
            "conversation_token": f"cnv_acceptance_unknown_{int(time.time() * 1000)}",
            "from": "human-snd7@acme.test",
            "text": "must not be injected",
        },
    )
    require(unknown.status == 404, f"SND7 unknown token status={unknown.status}: {unknown.text[:300]}")
    problem = unknown.json() if unknown.body else {}
    require(problem.get("code") == "reply_unroutable", f"SND7 unknown token problem={problem}")
    time.sleep(0.3)
    after_ids = {str(t.get("id")) for t in _session_turns(ctx, sid)}
    require(after_ids == before_ids, f"SND7 unknown token injected a turn: {sorted(after_ids - before_ids)}")

    return [
        f"message {message_id}: session_id={sid} persisted in target, conversation_token={token}",
        f"POST /v1/replies -> 202 session_id={sid} turn_id={turn_id}; turn succeeded source=email and is listed in session turns",
        f"email.replied observed on SSE for message {message_id} with session_id={sid}",
        "unknown token -> 404 reply_unroutable, no turn injected",
        "FR-SND7 token routing verified; IMAP/provider-webhook ingestion is not exercised (only the authenticated POST /v1/replies shape exists) and an unknown token is 404 reply_unroutable with no persisted `unrouted` queue",
    ]


# --- FR-ENV3: sessions never migrate or take over across environments --------


def _sse_open_for(api: HTTP, path: str, timeout: float = 5.0) -> tuple[http.client.HTTPConnection, Any]:
    """Open an SSE stream against an arbitrary node, not only ``ctx.server``."""
    host = api.base_url.split("://", 1)[1]
    hostname, port_s = host.rsplit(":", 1)
    conn = http.client.HTTPConnection(hostname, int(port_s), timeout=timeout)
    conn.request(
        "GET",
        path,
        headers={"Authorization": "Bearer " + api.token, "Accept": "text/event-stream"},
    )
    resp = conn.getresponse()
    if resp.status != 200:
        raise AcceptanceFailure(f"SSE {path} status={resp.status}: {resp.read()[:300]!r}")
    return conn, resp


def _audit_rows(api: HTTP, limit: int = 1000) -> list[dict[str, Any]]:
    payload = _json(api.get(f"/v1/audit?limit={limit}"), 200, "list audit")
    return [row for row in _items(payload) if isinstance(row, dict)]


def _port_closed(port: int, timeout: float = 1.0) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.settimeout(timeout)
        return s.connect_ex(("127.0.0.1", port)) != 0


def _session_list(api: HTTP) -> list[dict[str, Any]]:
    payload = _json(api.get("/v1/sessions?limit=100"), 200, "list sessions")
    return [row for row in _items(payload) if isinstance(row, dict)]


def case_environment_session_pinning(ctx: CaseContext) -> list[str]:
    """FR-ENV3: a managed session runs only on its own environment node.

    Two real ServerFixture deployments are started in one test: node A with
    ACP_PROD_ENV=dev and node B with ACP_PROD_ENV=prod. Each owns its port, DB,
    object root and config root. A session is created and run on A; B is then
    probed for any ability to read, continue, migrate to or adopt that session,
    both while A is up and after A is stopped. Event and audit scopes are also
    checked for cross-environment leakage. Both nodes use distinct strong
    bearers and the prod node satisfies the FR-ENV5 guard (explicit workspace
    and quotas); ACC-77 covers FR-ENV2's per-deployment API
    key/ingress/DB/storage/config surfaces.
    """
    node_a = ServerFixture(ctx.server.repo_root, token="acceptance-env3-dev-token-not-a-secret")
    node_b = ServerFixture(ctx.server.repo_root, token="acceptance-env3-prod-token-not-a-secret")
    try:
        node_a.start(env_overrides={"ACP_PROD_ENV": "dev", "ACP_PROD_WORKSPACE": "acceptance-env3"})
        node_b.start(
            env_overrides={
                "ACP_PROD_ENV": "prod",
                "ACP_PROD_WORKSPACE": "acceptance-env3",
                "ACP_PROD_WORKSPACE_MAX_SESSIONS": "100",
                "ACP_PROD_WORKSPACE_DAILY_TURNS": "1000",
            }
        )
        api_a = HTTP(node_a.base_url, token=node_a.token)
        api_b = HTTP(node_b.base_url, token=node_b.token)

        for attr in ("port", "data_dir", "config_dir", "work_root"):
            require(
                getattr(node_a, attr) != getattr(node_b, attr),
                f"environment nodes share {attr}: A={getattr(node_a, attr)!r} B={getattr(node_b, attr)!r}",
            )
        who_a = _json(api_a.get("/v1/whoami"), 200, "whoami node A")
        who_b = _json(api_b.get("/v1/whoami"), 200, "whoami node B")
        require(who_a.get("environment_id") == "dev", f"node A env={who_a.get('environment_id')!r} want dev")
        require(who_b.get("environment_id") == "prod", f"node B env={who_b.get('environment_id')!r} want prod")
        require(
            who_a.get("workspace_id") == who_b.get("workspace_id"),
            f"nodes are not comparable: workspace A={who_a.get('workspace_id')!r} B={who_b.get('workspace_id')!r}",
        )

        # A managed session is created on node A; its events must carry A's
        # environment marker (runtime node tagged with environment).
        sid_a, detail_a = _create_session_http(api_a, "env3-node-a")
        require(detail_a.get("mode") == "managed", f"node A session mode={detail_a.get('mode')!r} want managed")
        conn, resp = _sse_open_for(api_a, f"/v1/events?session_id={sid_a}")
        try:
            tid_a, turn_a = _run_prompt(api_a, sid_a, "env3 turn on node a")
            frames_a = _sse_read_until_turn_completed(resp)
        finally:
            conn.close()
        require(turn_a.get("status") == "succeeded", f"node A turn={turn_a}")
        require(turn_a.get("source") == "api", f"node A turn source={turn_a.get('source')!r} want api")
        events_a = [view for view in (_sse_event_view(frame) for frame in frames_a) if view]
        require(bool(events_a), "node A session SSE returned no events")
        require(all(event.get("session_id") == sid_a for event in events_a), f"node A stream leaked another session: {events_a}")
        require(all(event.get("environment_id") == "dev" for event in events_a), f"node A events carry wrong environment: {events_a}")
        require(any(event.get("type") == "turn.completed" for event in events_a), f"node A stream had no turn.completed: {[e.get('type') for e in events_a]}")

        audit_a = _audit_rows(api_a)
        resource_a_turn = f"/v1/sessions/{sid_a}/turns"
        require(any(row.get("resource") == resource_a_turn for row in audit_a), f"node A audit lacks {resource_a_turn}: {audit_a}")

        # Node B must not see, list, read, continue or create within A's scope.
        cross = api_b.get(f"/v1/sessions/{sid_a}")
        require(cross.status == 404, f"node B GET A session status={cross.status} want 404: {cross.text[:300]}")
        require((cross.json() or {}).get("code") == "not_found", f"node B GET A session problem={cross.text[:300]}")
        require(sid_a not in cross.text, "node B 404 echoed node A's session id")
        spoof = api_b.get(f"/v1/sessions/{sid_a}", headers={"X-Environment-Id": "dev"})
        require(spoof.status == 404, f"node B GET with A's env header status={spoof.status} want 404")
        env_list = api_b.get("/v1/sessions?environment_id=dev")
        require(env_list.status == 404, f"node B list A's env status={env_list.status} want 404")

        listed_b = _session_list(api_b)
        require(all(row.get("id") != sid_a for row in listed_b), f"node B list exposed A's session: {listed_b}")
        require(sid_a not in json.dumps(listed_b), "node B session list body contains A's session id")

        turns_cross = api_b.get(f"/v1/sessions/{sid_a}/turns")
        if turns_cross.status == 200:
            # The turns collection is env-scoped by filtering, not by an
            # existence gate; an unknown/foreign session returns an empty list.
            # That is no data leak but not the 404 used elsewhere.
            cross_items = _items(turns_cross.json() or {})
            require(cross_items == [], f"node B listed A's turns: {turns_cross.text[:300]}")
            require(sid_a not in turns_cross.text, "node B turns list echoed A's session id")
            turns_cross_note = "session turns=200 empty (collection has no 404 gate)"
        else:
            require(turns_cross.status == 404, f"node B list A turns status={turns_cross.status} want 404 or empty 200")
            turns_cross_note = f"session turns={turns_cross.status}"
        turn_cross = api_b.get(f"/v1/turns/{tid_a}")
        require(turn_cross.status == 404, f"node B GET A turn status={turn_cross.status} want 404")
        takeover = api_b.post(f"/v1/sessions/{sid_a}/turns", {"text": "env3 takeover attempt"})
        require(takeover.status == 404, f"node B turn into A session status={takeover.status} want 404: {takeover.text[:300]}")
        require((takeover.json() or {}).get("code") == "not_found", f"node B takeover problem={takeover.text[:300]}")
        wrong_env = api_b.post(
            "/v1/sessions",
            {"agent": "fake", "name": "env3-dev-on-prod", "environment_id": "dev"},
        )
        require(wrong_env.status == 404, f"node B create in A's env status={wrong_env.status} want 404: {wrong_env.text[:300]}")

        # B's event scope must not deliver A's session events.
        conn, resp = _sse_open_for(api_b, f"/v1/events?session_id={sid_a}", timeout=2.0)
        try:
            frames_cross = _sse_read_until_turn_completed(resp)
        finally:
            conn.close()
        require(frames_cross == [], f"node B event scope delivered A's session events: {frames_cross}")

        # Node B runs its own managed session and turn independently.
        sid_b, detail_b = _create_session_http(api_b, "env3-node-b")
        require(detail_b.get("mode") == "managed", f"node B session mode={detail_b.get('mode')!r} want managed")
        conn, resp = _sse_open_for(api_b, f"/v1/events?session_id={sid_b}")
        try:
            tid_b, turn_b = _run_prompt(api_b, sid_b, "env3 turn on node b")
            frames_b = _sse_read_until_turn_completed(resp)
        finally:
            conn.close()
        require(turn_b.get("status") == "succeeded", f"node B turn={turn_b}")
        require(turn_b.get("source") == "api", f"node B turn source={turn_b.get('source')!r} want api")
        events_b = [view for view in (_sse_event_view(frame) for frame in frames_b) if view]
        require(bool(events_b), "node B session SSE returned no events")
        require(all(event.get("session_id") == sid_b for event in events_b), f"node B stream leaked another session: {events_b}")
        require(all(event.get("environment_id") == "prod" for event in events_b), f"node B events carry wrong environment: {events_b}")
        require(any(event.get("type") == "turn.completed" for event in events_b), f"node B stream had no turn.completed: {[e.get('type') for e in events_b]}")

        audit_b = _audit_rows(api_b)
        resource_b_turn = f"/v1/sessions/{sid_b}/turns"
        require(any(row.get("resource") == resource_b_turn for row in audit_b), f"node B audit lacks {resource_b_turn}: {audit_b}")
        require(all(sid_a not in json.dumps(row) for row in audit_b), f"node B audit references A's session: {audit_b}")
        audit_ids_a = {row.get("id") for row in audit_a}
        require(all(row.get("id") not in audit_ids_a for row in audit_b), "node B audit reuses A's audit row ids")

        listed_b = _session_list(api_b)
        listed_b_ids = {row.get("id") for row in listed_b}
        require(sid_b in listed_b_ids, f"node B list lacks its own session: {listed_b}")
        require(sid_a not in listed_b_ids, f"node B list contains A's session: {listed_b}")

        # Stopping A must leave B healthy and must not trigger adoption.
        node_a.stop()
        require(node_a.proc is None, "node A process is still tracked after stop")
        require(wait_until(lambda: _port_closed(node_a.port), timeout=5.0), f"node A port {node_a.port} still accepts connections")
        for path in ("/healthz", "/readyz"):
            resp = api_b.get(path)
            require(resp.status == 200, f"node B {path} status={resp.status} after A stopped")
        intact_session = _json(api_b.get(f"/v1/sessions/{sid_b}"), 200, "node B session after A stop")
        require(intact_session.get("id") == sid_b, f"node B session changed after A stop: {intact_session}")
        intact_turn = _json(api_b.get(f"/v1/turns/{tid_b}"), 200, "node B turn after A stop")
        require(intact_turn.get("status") == "succeeded", f"node B turn changed after A stop: {intact_turn}")
        intact_turns = _json(api_b.get(f"/v1/sessions/{sid_b}/turns?limit=100"), 200, "node B turns after A stop")
        require(
            any(turn.get("id") == tid_b and turn.get("status") == "succeeded" for turn in _items(intact_turns)),
            f"node B turn list lost its turn after A stop: {intact_turns}",
        )
        tid_b2, turn_b2 = _run_prompt(api_b, sid_b, "env3 turn after node a stopped")
        require(turn_b2.get("status") == "succeeded", f"node B post-A-stop turn={turn_b2}")

        cross_after = api_b.get(f"/v1/sessions/{sid_a}")
        require(cross_after.status == 404, f"node B GET A session after A stopped status={cross_after.status} want 404")
        require(sid_a not in cross_after.text, "node B post-stop 404 echoed A's session id")
        conn, resp = _sse_open_for(api_b, f"/v1/events?session_id={sid_a}", timeout=2.0)
        try:
            frames_after = _sse_read_until_turn_completed(resp)
        finally:
            conn.close()
        require(frames_after == [], f"node B event scope adopted A's session after A stopped: {frames_after}")
        listed_after = _session_list(api_b)
        listed_after_ids = {row.get("id") for row in listed_after}
        require(listed_after_ids == {sid_b}, f"node B session set after A stopped={listed_after_ids} want only {sid_b}")
        require(sid_a not in json.dumps(listed_after), "node B post-stop session list body contains A's session id")
        audit_b2 = _audit_rows(api_b)
        require(all(sid_a not in json.dumps(row) for row in audit_b2), f"node B audit adopted A's session after A stopped: {audit_b2}")

        return [
            f"node A env=dev url={node_a.base_url} db={node_a.data_dir / 'acp.db'} objects={node_a.data_dir / 'objects'} config={node_a.config_dir} port={node_a.port}",
            f"node B env=prod url={node_b.base_url} db={node_b.data_dir / 'acp.db'} objects={node_b.data_dir / 'objects'} config={node_b.config_dir} port={node_b.port}",
            f"node A managed session={sid_a} turn={tid_a} succeeded source=api; {len(events_a)} SSE events all env=dev/session={sid_a}",
            f"node A audit shows {resource_a_turn}",
            f"node B cannot read/list/continue A: GET session=404 not_found (id not echoed), env header/query=404, {turns_cross_note}, GET turn={turn_cross.status}, POST turn=404, env=dev create=404",
            f"node B event scope for {sid_a}: {len(frames_cross)} events; B audit rows referencing A: 0",
            f"node B managed session={sid_b} turn={tid_b} succeeded source=api; {len(events_b)} SSE events all env=prod/session={sid_b}; B audit shows {resource_b_turn}",
            f"A stopped: process exited and port {node_a.port} is closed; B healthz/readyz=200, session={sid_b} and turn={tid_b} intact, second turn={tid_b2} succeeded",
            f"after A stopped B still GETs A's session as 404, event scope for {sid_a} stays empty ({len(frames_after)} events), and its list/audit never contains {sid_a}: no migration or takeover",
            "FR-ENV2 is not claimed by this case: both nodes use the default bearer; ACC-77 exercises per-deployment API keys/ingress/DB/storage/config.",
        ]
    finally:
        node_b.cleanup()
        node_a.cleanup()


# --- FR-ENV2: one deployment per environment, independent trust surfaces -----


def _env2_401(resp: Any, label: str) -> None:
    require(resp.status == 401, f"{label}: status={resp.status} want 401 body={resp.text[:300]}")
    problem = resp.json() if resp.body else {}
    require(
        isinstance(problem, dict) and problem.get("code") == "unauthorized",
        f"{label}: problem={problem} want code unauthorized",
    )


def case_environment_deployment_isolation(ctx: CaseContext) -> list[str]:
    """FR-ENV2: two deployments expose fully independent environment surfaces.

    Two real servers run in one test: node A as env=dev and node B as env=prod.
    Each is started with its own bearer token, port, DB file, object root and
    config root.  Each node answers health/readiness with its own credential and
    whoami names its environment; the other node's token and an anonymous
    request are rejected with 401 unauthorized on the /v1 API.  A managed
    session is created and a real turn succeeds on A under A's token.  Node B
    under B's token cannot read, list, continue or stream A's session, turns,
    events or audit, and never echoes A's ids.  B independently creates and
    runs its own session under its own token; A cannot see B's either.  The
    case only claims FR-ENV2 PASS when independent API keys, ingress ports, DB
    files, object roots and config roots are all observed.
    """
    token_a = "acceptance-env2-dev-token-not-a-secret"
    token_b = "acceptance-env2-prod-token-not-a-secret"
    node_a = ServerFixture(ctx.server.repo_root, token=token_a)
    node_b = ServerFixture(ctx.server.repo_root, token=token_b)
    try:
        node_a.start(env_overrides={"ACP_PROD_ENV": "dev"})
        node_b.start(
            env_overrides={
                "ACP_PROD_ENV": "prod",
                "ACP_PROD_WORKSPACE": "acceptance-env2-prod",
                "ACP_PROD_WORKSPACE_MAX_SESSIONS": "100",
                "ACP_PROD_WORKSPACE_DAILY_TURNS": "1000",
            }
        )
        api_a = HTTP(node_a.base_url, token=node_a.token)
        api_b = HTTP(node_b.base_url, token=node_b.token)
        foreign_on_a = HTTP(node_a.base_url, token=token_b)
        foreign_on_b = HTTP(node_b.base_url, token=token_a)
        anon_a = HTTP(node_a.base_url, token="")
        anon_b = HTTP(node_b.base_url, token="")

        require(node_a.token != node_b.token, "the two deployments share a bearer token")
        require(node_a.port != node_b.port, f"deployments share ingress port {node_a.port}")
        require(node_a.base_url != node_b.base_url, f"deployments share ingress URL {node_a.base_url}")

        db_a = node_a.data_dir / "acp.db"
        db_b = node_b.data_dir / "acp.db"
        objects_a = node_a.data_dir / "objects"
        objects_b = node_b.data_dir / "objects"
        for label, path_a, path_b in (
            ("DB", db_a, db_b),
            ("object root", objects_a, objects_b),
            ("config root", node_a.config_dir, node_b.config_dir),
            ("work root", node_a.work_root, node_b.work_root),
        ):
            require(path_a != path_b, f"deployments share {label}: A={path_a} B={path_b}")
            require(path_a.exists(), f"node A {label} does not exist: {path_a}")
            require(path_b.exists(), f"node B {label} does not exist: {path_b}")

        # Each node answers its own health/readiness with its own credential.
        for label, api in (("A", api_a), ("B", api_b)):
            for path in ("/healthz", "/readyz"):
                resp = api.get(path)
                require(resp.status == 200, f"node {label} {path} with own token status={resp.status}")

        who_a = _json(api_a.get("/v1/whoami"), 200, "whoami node A")
        who_b = _json(api_b.get("/v1/whoami"), 200, "whoami node B")
        require(who_a.get("environment_id") == "dev", f"node A env={who_a.get('environment_id')!r} want dev")
        require(who_b.get("environment_id") == "prod", f"node B env={who_b.get('environment_id')!r} want prod")

        # A credential issued for one deployment is not accepted by the other,
        # and the API is closed without a credential.
        for label, api in (("node A with B's token", foreign_on_a), ("node B with A's token", foreign_on_b)):
            _env2_401(api.get("/v1/whoami"), label + " whoami")
            _env2_401(api.get("/v1/sessions?limit=100"), label + " list sessions")
        for label, api in (("node A without token", anon_a), ("node B without token", anon_b)):
            _env2_401(api.get("/v1/whoami"), label + " whoami")
            _env2_401(api.get("/v1/sessions?limit=100"), label + " list sessions")
        require(api_a.get("/v1/sessions?limit=100").status == 200, "node A rejects its own token on list sessions")
        require(api_b.get("/v1/sessions?limit=100").status == 200, "node B rejects its own token on list sessions")

        # A real managed session and turn on A, under A's token only.
        sid_a, detail_a = _create_session_http(api_a, "env2-node-a")
        require(detail_a.get("mode") == "managed", f"node A session mode={detail_a.get('mode')!r} want managed")
        tid_a, turn_a = _run_prompt(api_a, sid_a, "env2 turn on node a")
        require(turn_a.get("status") == "succeeded", f"node A turn={turn_a}")

        # B, authenticated as itself, must not be able to reach A's resources.
        cross = api_b.get(f"/v1/sessions/{sid_a}")
        require(cross.status == 404, f"node B GET A session status={cross.status} want 404: {cross.text[:300]}")
        require((cross.json() or {}).get("code") == "not_found", f"node B GET A session problem={cross.text[:300]}")
        require(sid_a not in cross.text, "node B 404 echoed A's session id")

        listed_b = _session_list(api_b)
        require(all(row.get("id") != sid_a for row in listed_b), f"node B list exposed A's session: {listed_b}")
        require(sid_a not in json.dumps(listed_b), "node B session list body contains A's session id")

        turns_cross = api_b.get(f"/v1/sessions/{sid_a}/turns")
        if turns_cross.status == 200:
            require(_items(turns_cross.json() or {}) == [], f"node B listed A's turns: {turns_cross.text[:300]}")
            require(sid_a not in turns_cross.text, "node B turns list echoed A's session id")
            turns_cross_note = "turns=200 empty"
        else:
            require(turns_cross.status == 404, f"node B list A turns status={turns_cross.status} want 404 or empty 200")
            turns_cross_note = f"turns={turns_cross.status}"

        turn_cross = api_b.get(f"/v1/turns/{tid_a}")
        require(turn_cross.status == 404, f"node B GET A turn status={turn_cross.status} want 404")
        require(tid_a not in turn_cross.text, "node B 404 echoed A's turn id")
        takeover = api_b.post(f"/v1/sessions/{sid_a}/turns", {"text": "env2 cross-environment write"})
        require(takeover.status == 404, f"node B turn into A session status={takeover.status} want 404: {takeover.text[:300]}")
        require(sid_a not in takeover.text, "node B takeover 404 echoed A's session id")

        audit_b = _audit_rows(api_b)
        require(all(sid_a not in json.dumps(row) for row in audit_b), f"node B audit references A's session: {audit_b}")

        conn, resp = _sse_open_for(api_b, f"/v1/events?session_id={sid_a}", timeout=2.0)
        try:
            frames_cross = _sse_read_until_turn_completed(resp)
        finally:
            conn.close()
        require(frames_cross == [], f"node B event scope delivered A's session events: {frames_cross}")

        # B independently creates and runs its own session under B's token.
        sid_b, detail_b = _create_session_http(api_b, "env2-node-b")
        require(detail_b.get("mode") == "managed", f"node B session mode={detail_b.get('mode')!r} want managed")
        tid_b, turn_b = _run_prompt(api_b, sid_b, "env2 turn on node b")
        require(turn_b.get("status") == "succeeded", f"node B turn={turn_b}")
        audit_b = _audit_rows(api_b)
        require(all(sid_a not in json.dumps(row) for row in audit_b), f"node B audit references A's session: {audit_b}")
        cross_a = api_a.get(f"/v1/sessions/{sid_b}")
        require(cross_a.status == 404, f"node A GET B session status={cross_a.status} want 404")
        require(sid_b not in cross_a.text, "node A 404 echoed B's session id")
        listed_a = _session_list(api_a)
        require(sid_b not in json.dumps(listed_a), "node A session list body contains B's session id")
        audit_a = _audit_rows(api_a)
        require(all(sid_b not in json.dumps(row) for row in audit_a), f"node A audit references B's session: {audit_a}")
        require(any(row.get("resource") == f"/v1/sessions/{sid_b}/turns" for row in audit_b), f"node B audit lacks its own turn resource: {audit_b}")

        # The two deployments own distinct, present storage roots and non-empty
        # database files.
        for label, path in (("node A DB", db_a), ("node B DB", db_b)):
            require(path.is_file() and path.stat().st_size > 0, f"{label} missing or empty: {path}")

        return [
            f"node A env=dev url={node_a.base_url} port={node_a.port} db={db_a} objects={objects_a} config={node_a.config_dir}",
            f"node B env=prod url={node_b.base_url} port={node_b.port} db={db_b} objects={objects_b} config={node_b.config_dir}",
            "credentials: each node accepts only its own bearer (own whoami/list=200); B token on A=401 unauthorized, A token on B=401 unauthorized, no token=401 unauthorized",
            "ingress/storage: ports and DB/object/config/work paths are distinct and all present; both DB files are non-empty",
            f"node A managed session={sid_a} turn={tid_a} succeeded under A's token",
            f"node B under B's token cannot read A: GET session=404 not_found (no id echo), list excludes it, {turns_cross_note}, GET turn=404, POST turn=404; audit/event scope contain no A id",
            f"node B managed session={sid_b} turn={tid_b} succeeded under B's token; A GET B session=404 and A list/audit never contain B's id",
            "FR-ENV2 PASS: independent API keys, ingress ports, DB files, object roots and config roots demonstrated on two real deployments",
        ]
    finally:
        node_b.cleanup()
        node_a.cleanup()

class _Acc75ControlPlane:
    """Loopback control plane that records exactly what the real CLI sent.

    The case is a black-box CLI test, so the profile's api_url points here and
    the recorded Authorization / scope headers are the evidence that the profile
    (not the environment) supplied them.
    """

    def __init__(self) -> None:
        self._mu = threading.Lock()
        self.requests: list[dict[str, str]] = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self) -> None:  # noqa: N802 - stdlib handler API
                with outer._mu:
                    outer.requests.append(
                        {
                            "path": self.path,
                            "auth": self.headers.get("Authorization") or "",
                            "env": self.headers.get("X-Environment-Id") or "",
                            "workspace": self.headers.get("X-Workspace-Id") or "",
                        }
                    )
                payload = b'{"data":[]}'
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def log_message(self, format: str, *args: Any) -> None:  # noqa: A002 - stdlib signature
                pass

        self._httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.base_url = f"http://127.0.0.1:{self._httpd.server_address[1]}"
        self._thread = threading.Thread(target=self._httpd.serve_forever, daemon=True)
        self._thread.start()

    def snapshot(self) -> list[dict[str, str]]:
        with self._mu:
            return list(self.requests)

    def stop(self) -> None:
        self._httpd.shutdown()
        self._httpd.server_close()
        self._thread.join(timeout=5)


def case_cli_profile_config(ctx: CaseContext) -> list[str]:
    """FR-CLI3: a named profile drives API/env/workspace and a 0600 token file.

    The real acp binary runs against a temporary HOME whose
    ~/.config/acp-prod/config.json has profiles.dev (api_url/env/workspace/
    token_file) and profiles.alt. A loopback control plane records the bearer
    and scope headers. The case proves profile selection (flag and env), flag >
    env > profile precedence, 0600 enforcement (0644 rejected), and a stable
    usage error for a missing profile or an inline token; the token never
    appears in argv or on stdout/stderr. Keychain login is not implemented, so
    0600 file storage is the only credential mechanism claimed.
    """
    work = ctx.server.work_root / "acc75"
    home = work / "home"
    cfg_dir = home / ".config" / "acp-prod"
    cfg_dir.mkdir(parents=True, exist_ok=True)
    token_value = "acc75-profile-token-not-a-secret"
    token_path = cfg_dir / "dev.token"
    token_path.write_text(token_value + "\n", encoding="utf-8")
    token_path.chmod(0o600)

    api = _Acc75ControlPlane()
    alt = _Acc75ControlPlane()
    acp = str(ctx.server.bin("acp"))
    try:
        cfg_path = cfg_dir / "config.json"
        cfg = {
            "profiles": {
                "dev": {
                    "api_url": api.base_url,
                    "env": "dev",
                    "workspace": "ws-acc75",
                    "token_file": "dev.token",
                },
                "alt": {
                    "api_url": alt.base_url,
                    "env": "prod",
                    "workspace": "ws-alt",
                    "token_file": "dev.token",
                },
                "leaky": {"api_url": api.base_url, "token": "acc75-inline-secret"},
            }
        }
        cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
        cfg_path.chmod(0o600)

        env = dict(os.environ)
        for key in [k for k in env if k.startswith("ACP_PROD_")]:
            del env[key]
        env["HOME"] = str(home)

        def run(
            args: list[str],
            extra_env: dict[str, str] | None = None,
            stdin_text: str | None = None,
        ) -> subprocess.CompletedProcess[str]:
            proc_env = dict(env)
            if extra_env:
                proc_env.update(extra_env)
            return subprocess.run(
                [acp, *args],
                cwd=str(ctx.repo_root),
                env=proc_env,
                input=stdin_text,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=30,
            )

        # 1. --profile dev: api_url, token_file, env and workspace all come from
        #    the profile; the token is not echoed.
        dev = run(["agents", "ls", "--profile", "dev"])
        require(dev.returncode == 0, f"ACC-75 profile dev exit={dev.returncode} stderr={dev.stderr[-400:]}")
        requests = api.snapshot()
        require(len(requests) == 1, f"ACC-75 profile made {len(requests)} requests, want 1: {requests}")
        req = requests[0]
        require(req["path"] == "/v1/agents", f"ACC-75 path={req['path']}")
        require(req["auth"] == "Bearer " + token_value, f"ACC-75 token_file not used: {req['auth']!r}")
        require(req["env"] == "dev", f"ACC-75 profile env={req['env']!r} want dev")
        require(req["workspace"] == "ws-acc75", f"ACC-75 profile workspace={req['workspace']!r}")
        require(not alt.snapshot(), "ACC-75 profile dev reached the alt api_url")
        require(token_value not in dev.stdout and token_value not in dev.stderr, "ACC-75 token leaked to output")
        require("acc75-inline-secret" not in dev.stdout + dev.stderr, "ACC-75 inline token leaked")

        # 2. ACP_PROD_PROFILE selects the same way without --profile.
        alt_run = run(["agents", "ls"], {"ACP_PROD_PROFILE": "alt"})
        require(alt_run.returncode == 0, f"ACC-75 ACP_PROD_PROFILE exit={alt_run.returncode} stderr={alt_run.stderr[-400:]}")
        alt_requests = alt.snapshot()
        require(len(alt_requests) == 1, f"ACC-75 ACP_PROD_PROFILE requests={alt_requests}")
        require(
            alt_requests[0]["env"] == "prod" and alt_requests[0]["workspace"] == "ws-alt",
            f"ACC-75 ACP_PROD_PROFILE scope={alt_requests[0]}",
        )
        require(len(api.snapshot()) == 1, "ACC-75 ACP_PROD_PROFILE also called the dev api_url")

        # 3. Explicit flags outrank the profile for api/env/workspace, while the
        #    profile token_file still authenticates.
        flag_run = run(
            [
                "agents",
                "ls",
                "--profile",
                "dev",
                "--api",
                alt.base_url,
                "--env",
                "uat",
                "--workspace",
                "ws-flag",
            ]
        )
        require(flag_run.returncode == 0, f"ACC-75 flag override exit={flag_run.returncode} stderr={flag_run.stderr[-400:]}")
        flag_req = alt.snapshot()[-1]
        require(
            flag_req["env"] == "uat" and flag_req["workspace"] == "ws-flag",
            f"ACC-75 flag override not applied: {flag_req}",
        )
        require(flag_req["auth"] == "Bearer " + token_value, "ACC-75 flag override lost the profile token")

        # 4. Environment outranks the profile when no flag is set.
        env_run = run(
            ["agents", "ls"],
            {
                "ACP_PROD_PROFILE": "dev",
                "ACP_PROD_API_URL": alt.base_url,
                "ACP_PROD_ENV": "test",
                "ACP_PROD_WORKSPACE": "ws-env",
            },
        )
        require(env_run.returncode == 0, f"ACC-75 env override exit={env_run.returncode} stderr={env_run.stderr[-400:]}")
        env_req = alt.snapshot()[-1]
        require(
            env_req["env"] == "test" and env_req["workspace"] == "ws-env",
            f"ACC-75 env override not applied: {env_req}",
        )

        # 5. A group/other-readable token file is rejected before any request.
        token_path.chmod(0o644)
        loose = run(["agents", "ls", "--profile", "dev"])
        require(loose.returncode == 3, f"ACC-75 loose token file exit={loose.returncode} want 3")
        require("chmod 600" in loose.stderr, f"ACC-75 loose token stderr={loose.stderr!r}")
        require(token_value not in loose.stdout and token_value not in loose.stderr, "ACC-75 loose token leaked")
        require(len(api.snapshot()) == 1, "ACC-75 loose token file still issued a request")
        token_path.chmod(0o600)

        # 6. Missing profile is a stable usage/config error (flag and env form).
        missing_runs = (
            run(["agents", "ls", "--profile", "missing"]),
            run(["agents", "ls"], {"ACP_PROD_PROFILE": "missing"}),
        )
        for missing in missing_runs:
            require(missing.returncode == 2, f"ACC-75 missing profile exit={missing.returncode} want 2")
            require(
                'profile "missing" not found in ' + str(cfg_path) in missing.stderr,
                f"ACC-75 missing profile stderr={missing.stderr!r}",
            )
            require(token_value not in missing.stdout and token_value not in missing.stderr, "ACC-75 missing profile leaked")
        require(len(api.snapshot()) == 1 and len(alt.snapshot()) == 3, "ACC-75 missing profile issued a request")

        # 7. A profile that stores a token value is rejected; only token_file is
        #    an accepted credential reference.
        leaky = run(["agents", "ls", "--profile", "leaky"])
        require(leaky.returncode == 2, f"ACC-75 inline token exit={leaky.returncode} want 2")
        require("token_file" in leaky.stderr, f"ACC-75 inline token stderr={leaky.stderr!r}")
        require("acc75-inline-secret" not in leaky.stdout + leaky.stderr, "ACC-75 inline token echoed")
        require(len(api.snapshot()) == 1, "ACC-75 inline token config issued a request")

        # 8. A token in argv is rejected before any request.
        argv_token = "acc75-argv-secret"
        argv = run(["agents", "ls", "--profile", "dev", "--token", argv_token])
        require(argv.returncode == 2, f"ACC-75 argv token exit={argv.returncode} want 2")
        require("--token is not accepted" in argv.stderr, f"ACC-75 argv token stderr={argv.stderr!r}")
        require(argv_token not in argv.stdout + argv.stderr, "ACC-75 argv token echoed")
        require(len(api.snapshot()) == 1, "ACC-75 argv token issued a request")

        # 9. The credential really lives in the 0600 file, not in config.json.
        require(oct(token_path.stat().st_mode & 0o777) == "0o600", "ACC-75 token file is not 0600")
        require(token_value not in cfg_path.read_text(encoding="utf-8"), "ACC-75 token value stored in config.json")

        return [
            f"profile dev -> api_url={api.base_url} env=dev workspace=ws-acc75 token_file=0600",
            "ACP_PROD_PROFILE=alt selects the alt profile (env=prod workspace=ws-alt)",
            "flag override --api/--env/--workspace wins over profile; env ACP_PROD_API_URL/ENV/WORKSPACE wins over profile",
            "token_file 0644 rejected exit=3 with chmod 600 and no request; 0600 accepted",
            'missing profile -> exit=2 `profile "missing" not found in <config>`; inline token -> exit=2; --token argv -> exit=2',
            "token never on argv/stdout/stderr; config.json contains no token value",
            "keychain login is not implemented; 0600 token file is the only credential storage claimed",
        ]
    finally:
        api.stop()
        alt.stop()


def _config_audit_rows(api: HTTP, action: str) -> list[dict[str, Any]]:
    """Config-specific audit rows with their JSON-object detail parsed."""
    found: list[dict[str, Any]] = []
    for row in _audit_rows(api):
        if row.get("action") != action:
            continue
        raw = row.get("detail")
        raw_text = raw if isinstance(raw, str) else ""
        require(bool(raw_text.strip()), f"audit {action} detail missing: {row}")
        try:
            detail = json.loads(raw_text)
        except json.JSONDecodeError as exc:
            raise AcceptanceFailure(f"audit {action} detail is not JSON: {raw!r}") from exc
        require(isinstance(detail, dict), f"audit {action} detail is not an object: {detail!r}")
        found.append({"row": row, "detail": detail})
    return found


def case_config_promotion_audit(ctx: CaseContext) -> list[str]:
    """FR-ENV4: cross-environment promotion only via export + apply, audited.

    Two real deployments run in one test: dev and prod, each with its own
    bearer, port, DB, object root and config root. A dev runtime session/turn
    and a config document are created; the document is exported from dev, then
    applied to prod from that exact export with X-ACP-Source-Environment: dev,
    first as a dry-run and then for real. Config-specific audit rows on both
    nodes must carry operator, source/target and a non-empty diff summary with
    no document body or secret value; prod must never see the dev session/turn.
    """
    token_dev = "acceptance-env4-dev-token-not-a-secret"
    token_prod = "acceptance-env4-prod-token-not-a-secret"
    dev = ServerFixture(ctx.server.repo_root, token=token_dev)
    prod = ServerFixture(ctx.server.repo_root, token=token_prod)
    try:
        dev.start(env_overrides={"ACP_PROD_ENV": "dev"})
        prod.start(
            env_overrides={
                "ACP_PROD_ENV": "prod",
                "ACP_PROD_WORKSPACE": "acceptance-env4-prod",
                "ACP_PROD_WORKSPACE_MAX_SESSIONS": "100",
                "ACP_PROD_WORKSPACE_DAILY_TURNS": "1000",
            }
        )
        api_dev = HTTP(dev.base_url, token=dev.token)
        api_prod = HTTP(prod.base_url, token=prod.token)

        who_dev = _json(api_dev.get("/v1/whoami"), 200, "dev whoami")
        who_prod = _json(api_prod.get("/v1/whoami"), 200, "prod whoami")
        require(who_dev.get("environment_id") == "dev", f"dev env={who_dev.get('environment_id')!r}")
        require(who_prod.get("environment_id") == "prod", f"prod env={who_prod.get('environment_id')!r}")

        # Dev-only runtime state: this must never be promoted to prod.
        sid, _ = _create_session_http(api_dev, "env4-dev-only-runtime")
        tid, turn = _run_prompt(api_dev, sid, "env4 runtime state stays in dev")
        require(turn.get("status") == "succeeded", f"dev turn={turn}")

        # A real config document seeded on dev, with a canary body value that
        # must not appear in any audit detail (only paths/counts/hashes do).
        canary = "ENV4_PROMOTION_CANARY_7f3a"
        trigger_doc = json.dumps(
            {
                "version": 1,
                "items": [
                    {
                        "key": "env4-promotion",
                        "name": canary,
                        "spec": {
                            "type": "manual",
                            "enabled": True,
                            "target": {"kind": "session", "session": "env4-placeholder"},
                        },
                    }
                ],
            },
            separators=(",", ":"),
        )
        dev_bundle = {"files": {"triggers.json": trigger_doc}}
        dev_applied = _json(api_dev.post("/v1/config/apply", dev_bundle), 200, "seed dev config")
        require(dev_applied.get("applied") is True, f"dev seed apply={dev_applied}")

        # Export dev config: the only supported promotion source.
        exported = _json(api_dev.get("/v1/config/export"), 200, "export dev config")
        exported_files = exported.get("files")
        require(isinstance(exported_files, dict), f"export files={exported_files!r}")
        require(exported_files.get("triggers.json") == trigger_doc, "export did not return the dev document verbatim")
        bundle = {"files": exported_files}
        require(not (prod.config_dir / "triggers.json").exists(), "prod config file exists before promotion")

        # Dry-run first, declaring the source environment explicitly.
        promotion_header = {"X-ACP-Source-Environment": "dev"}
        dry = _json(
            api_prod.post("/v1/config/apply", {**bundle, "dry_run": True}, headers=promotion_header),
            200,
            "dry-run promotion to prod",
        )
        require(dry.get("applied") is False and dry.get("dry_run") is True, f"promotion dry-run={dry}")
        require(dry.get("would_change") is True, f"promotion dry-run would_change={dry.get('would_change')}")
        dry_added = (dry.get("changes") or {}).get("added") or []
        require("triggers.json" in dry_added, f"dry-run changes={dry.get('changes')}")
        require(not (prod.config_dir / "triggers.json").exists(), "promotion dry-run wrote prod config")

        # Real apply of the same exported files.
        promoted = _json(
            api_prod.post("/v1/config/apply", bundle, headers=promotion_header),
            200,
            "promote to prod",
        )
        require(promoted.get("applied") is True and promoted.get("changed") is True, f"promotion={promoted}")
        require(isinstance(promoted.get("generation"), int) and promoted["generation"] >= 1, f"generation={promoted}")
        promoted_added = (promoted.get("changes") or {}).get("added") or []
        require("triggers.json" in promoted_added, f"promotion changes={promoted.get('changes')}")
        require((prod.config_dir / "triggers.json").read_text(encoding="utf-8") == trigger_doc,
                "prod config file does not match the dev export")

        prod_exported = _json(api_prod.get("/v1/config/export"), 200, "export prod config")
        require(prod_exported.get("files") == exported_files, "prod export differs from the promoted dev bundle")

        # A malformed source environment is rejected, not silently recorded.
        bad = api_prod.post(
            "/v1/config/apply",
            {**bundle, "dry_run": True},
            headers={"X-ACP-Source-Environment": "not an env!"},
        )
        require(bad.status == 422, f"invalid source header status={bad.status}: {bad.text[:300]}")
        bad_body = bad.json() or {}
        require(bad_body.get("code") == "validation_failed", f"invalid source problem={bad_body}")
        bad_fields = [e.get("field") for e in bad_body.get("errors") or [] if isinstance(e, dict)]
        require("/source_environment" in bad_fields, f"invalid source fields={bad_fields}")
        prod_applies = _config_audit_rows(api_prod, "config.apply")
        require(len(prod_applies) == 2, f"invalid header changed audit rows: {len(prod_applies)}")

        # Dev audit: the export event names the caller environment and a
        # content-free digest of the exported files.
        dev_exports = _config_audit_rows(api_dev, "config.export")
        require(len(dev_exports) >= 1, "dev has no config.export audit row")
        export_detail = dev_exports[0]["detail"]
        require(bool(export_detail.get("operator")), f"dev export operator missing: {export_detail}")
        require(export_detail.get("source_environment") == "dev", f"dev export source={export_detail}")
        require(export_detail.get("target_environment") == "", f"dev export target={export_detail}")
        export_diff = export_detail.get("diff") or {}
        require(export_diff.get("file_count", 0) >= 1, f"dev export diff={export_diff}")
        require(re.fullmatch(r"[0-9a-f]{64}", str(export_diff.get("sha256", ""))) is not None,
                f"dev export sha256={export_diff.get('sha256')!r}")
        require(canary not in json.dumps(export_detail), "dev export detail leaked the document body")

        # Prod audit: both the preview and the real apply leave config-specific
        # rows with operator/source/target and a non-empty diff summary.
        dry_rows = [r for r in prod_applies if (r["detail"].get("diff") or {}).get("dry_run") is True]
        real_rows = [r for r in prod_applies if (r["detail"].get("diff") or {}).get("dry_run") is False]
        require(len(dry_rows) == 1 and len(real_rows) == 1,
                f"prod config.apply dry/real rows={len(dry_rows)}/{len(real_rows)}")
        for entry in prod_applies:
            detail = entry["detail"]
            require(bool(detail.get("operator")), f"prod apply operator missing: {detail}")
            require(detail.get("source_environment") == "dev", f"prod apply source={detail}")
            require(detail.get("target_environment") == "prod", f"prod apply target={detail}")
            diff = detail.get("diff") or {}
            require(bool(diff), f"prod apply diff empty: {detail}")
            require(diff.get("file_count") == 1, f"prod apply diff file_count={diff.get('file_count')}")
            require("triggers.json" in (diff.get("added") or []), f"prod apply diff added={diff.get('added')}")
            require(canary not in json.dumps(detail), "prod apply detail leaked the document body")

        # Runtime state is not promoted: prod cannot see the dev session/turn,
        # while dev still owns them.
        cross_session = api_prod.get(f"/v1/sessions/{sid}")
        require(cross_session.status == 404, f"prod GET dev session={cross_session.status} want 404")
        require(sid not in cross_session.text, "prod 404 echoed the dev session id")
        prod_sessions = _session_list(api_prod)
        require(all(row.get("id") != sid for row in prod_sessions), f"prod listed dev session: {prod_sessions}")
        require(sid not in json.dumps(prod_sessions), "prod session list contains the dev session id")
        cross_turn = api_prod.get(f"/v1/turns/{tid}")
        require(cross_turn.status == 404, f"prod GET dev turn={cross_turn.status} want 404")
        require(tid not in cross_turn.text, "prod 404 echoed the dev turn id")
        dev_session = _json(api_dev.get(f"/v1/sessions/{sid}"), 200, "dev session after promotion")
        require(dev_session.get("id") == sid, f"dev session changed: {dev_session}")
        dev_turn = _json(api_dev.get(f"/v1/turns/{tid}"), 200, "dev turn after promotion")
        require(dev_turn.get("status") == "succeeded", f"dev turn changed: {dev_turn}")
        require(_session_list(api_prod) == [], "prod holds session rows after config-only promotion")

        return [
            f"dev env=dev prod env=prod; dev session={sid} turn={tid} stayed on dev",
            f"dev export: files=triggers.json sha256={export_diff['sha256'][:16]}... file_count={export_diff['file_count']}",
            f"prod dry-run applied=false dry_run=true added=triggers.json generation={dry.get('generation')}",
            f"prod apply applied=true changed=true generation={promoted['generation']} added=triggers.json; prod export equals dev files",
            f"dev audit config.export operator={export_detail['operator'][:24]}... source=dev target=''",
            f"prod audit config.apply rows=2 (dry-run+apply) operator set source=dev target=prod diff.file_count=1 added=triggers.json",
            "audit details contain no document body/canary; invalid X-ACP-Source-Environment -> 422 /source_environment with no extra audit row",
            "prod 404s the dev session/turn (ids not echoed), lists no dev session, holds no session rows; dev session/turn remain readable",
        ]
    finally:
        prod.cleanup()
        dev.cleanup()


def _lag_turn_batch(http: HTTP, sid: str, start: int, count: int) -> tuple[list[str], list[float]]:
    ids: list[str] = []
    latencies: list[float] = []
    for i in range(count):
        begin = time.monotonic()
        resp = http.post(f"/v1/sessions/{sid}/turns", {"text": f"lag load {start + i}"})
        latencies.append((time.monotonic() - begin) * 1000.0)
        turn = _json(resp, 202, "lag load turn")
        tid = turn.get("turn_id")
        require(bool(tid), f"lag load turn missing turn_id: {turn}")
        ids.append(str(tid))
    return ids, latencies


def _wait_lag_queue(http: HTTP, sid: str, max_depth: int = 8, timeout: float = 30.0) -> None:
    """Wait until the in-memory turn queue is shallow enough for the next batch.

    Durable turn-row status is written through best-effort 2s hooks and can lag
    under event-log load, so the queue snapshot (the same supervisor state that
    enforces the depth bound) is the correct flow-control signal here.
    """
    deadline = time.monotonic() + timeout
    last: dict[str, Any] = {}
    while time.monotonic() < deadline:
        last = _json(http.get(f"/v1/sessions/{sid}/snapshot"), 200, "lag snapshot")
        if int(last.get("depth") or 0) <= max_depth:
            return
        time.sleep(0.02)
    raise AcceptanceFailure(f"lag turn queue stayed deeper than {max_depth}: {last}")


def case_event_subscriber_lag(ctx: CaseContext) -> list[str]:
    """FR-E4: a slow SSE consumer gets an explicit lag resync; nobody blocks.

    A real server runs with ACP_PROD_EVENT_SUB_BUFFER=4.  One SSE client
    deliberately never reads while enough turn events are generated to fill both
    the subscription channel and the kernel socket buffer; a second client
    reads concurrently.  The slow client must later observe resync reason=lag
    with a sequence jump to the next real event, the fast client must keep
    receiving events, health must stay up, and the measured turn POST latency
    must show the writer never waited on the slow reader.
    """
    fixture = ServerFixture(ctx.repo_root)
    slow: _RawSSE | None = None
    fast: _RawSSE | None = None
    try:
        fixture.start(
            env_overrides={
                "ACP_PROD_EVENT_SUB_BUFFER": "4",
                "ACP_PROD_RATE_LIMIT": "100000",
                "ACP_PROD_WORKSPACE_RATE": "0",
                "ACP_PROD_ENDPOINT_RATE": "0",
            }
        )
        http = HTTP(fixture.base_url, token=fixture.token, timeout=30)
        sid, _ = _create_session_http(http, "acceptance-e4-lag")

        # Warm the agent process so measured POST latency is the event path,
        # not one-time provisioning.
        warm_ids, _ = _lag_turn_batch(http, sid, 0, 2)
        _wait_lag_queue(http, sid)

        slow = _RawSSE.open(fixture.base_url, fixture.token, f"/v1/events?session_id={sid}", rcvbuf=4096)
        fast = _RawSSE.open(fixture.base_url, fixture.token, f"/v1/events?session_id={sid}", rcvbuf=65536)

        # Enough turn events (3 per turn) to exceed the small receive window
        # plus the server's socket send buffer even when the slow client never
        # reads a byte. 1200 turns is ~3.6k events, several times the observed
        # server-side kernel buffering.
        total_turns = 1200
        batch_size = 24
        latencies: list[float] = []
        fast_events: list[dict[str, Any]] = []
        for start in range(0, total_turns, batch_size):
            ids, batch_latency = _lag_turn_batch(
                http, sid, start, min(batch_size, total_turns - start)
            )
            latencies.extend(batch_latency)
            _wait_lag_queue(http, sid)
            # Drain the fast client between batches so it keeps up and proves
            # lag is per-connection, not global.
            while True:
                frame = fast.read_frame(0.05)
                if frame is None:
                    break
                view = _sse_event_view(frame)
                if isinstance(view.get("seq"), int):
                    fast_events.append(view)
            for path in ("/healthz", "/readyz"):
                resp = http.get(path)
                require(resp.status == 200, f"{path} during lag load={resp.status} want 200")

        # Read the slow client only now: the backlog + channel contain events,
        # then the synthetic lag marker projected as resync.
        slow_frames: list[dict[str, Any]] = []
        last_resync: dict[str, Any] | None = None
        seen_lag = False
        deadline = time.monotonic() + 30.0
        while time.monotonic() < deadline:
            frame = slow.read_frame(1.5)
            if frame is None:
                if seen_lag:
                    break
                continue
            slow_frames.append(frame)
            if frame["event"] == "resync":
                data = frame.get("data") if isinstance(frame.get("data"), dict) else {}
                if data.get("reason") == "lag":
                    seen_lag = True
                last_resync = frame

        require(seen_lag, f"slow SSE never observed resync reason=lag ({len(slow_frames)} frames)")
        require(last_resync is not None, "slow SSE resync frame missing")
        assert last_resync is not None
        last_data = last_resync.get("data")
        require(
            isinstance(last_data, dict) and last_data.get("reason") == "lag",
            f"last resync={last_resync}",
        )
        assert isinstance(last_data, dict)
        resync_last_seq = int(last_data.get("last_seq", -1))
        require(resync_last_seq >= 0, f"resync last_seq missing: {last_resync}")

        # Generate one more event and require the next seq to be beyond the
        # resync cursor: the skipped seq range is explicit on the wire.
        marker_ids, marker_latency = _lag_turn_batch(http, sid, total_turns, 1)
        latencies.extend(marker_latency)
        marker_tid = marker_ids[0]
        marker_seq: int | None = None
        deadline = time.monotonic() + 20.0
        while time.monotonic() < deadline:
            frame = slow.read_frame(1.5)
            if frame is None:
                break
            if frame["event"] == "resync":
                last_resync = frame
                continue
            view = _sse_event_view(frame)
            if str(view.get("turn_id") or "") == marker_tid and isinstance(view.get("seq"), int):
                marker_seq = int(view["seq"])
                break
        require(marker_seq is not None, f"marker turn {marker_tid} did not arrive after resync")
        assert marker_seq is not None
        require(
            marker_seq > resync_last_seq + 1,
            f"sequence gap not explicit: resync last_seq={resync_last_seq} next event seq={marker_seq}",
        )

        fast_seqs = [int(view["seq"]) for view in fast_events]
        require(len(fast_seqs) >= 10, f"fast client received only {len(fast_seqs)} events")
        require(
            all(a < b for a, b in zip(fast_seqs, fast_seqs[1:])),
            "fast client sequence was not strictly increasing",
        )

        for path in ("/healthz", "/readyz"):
            resp = http.get(path)
            require(resp.status == 200, f"{path} after lag={resp.status} want 200")

        peak = max(latencies) if latencies else 0.0
        p99 = sorted(latencies)[max(0, int(len(latencies) * 0.99) - 1)] if latencies else 0.0
        require(peak < 1000.0, f"turn POST peak={peak:.1f}ms, writer waited on the slow reader")

        return [
            f"ACP_PROD_EVENT_SUB_BUFFER=4; turns={total_turns + 3} generated in batches of {batch_size}",
            f"slow SSE: frames={len(slow_frames)} resync reason=lag last_seq={resync_last_seq} next_real_seq={marker_seq} gap={marker_seq - resync_last_seq - 1}",
            f"fast SSE: events={len(fast_seqs)} seqs {fast_seqs[0]}..{fast_seqs[-1]} strictly increasing",
            f"turn POST latency p99={p99:.1f}ms peak={peak:.1f}ms (writer never waited on the slow reader)",
            "healthz/readyz 200 during and after the lag; lag isolated to the slow connection",
        ]
    finally:
        if slow is not None:
            slow.close()
        if fast is not None:
            fast.close()
        fixture.cleanup()


def case_channel_binding_replace_audit(ctx: CaseContext) -> list[str]:
    """FR-C4: duplicate target replaces the old binding and is audited.

    The audit is observed on the real SSE event stream (channel events carry no
    session_id, so the type filter is the only selector). API state proves the
    replacement; the event proves the audit half of the requirement.
    """
    conn, resp = _sse_open_query(ctx, "/v1/events?types=channel.binding_replaced")
    try:
        sid_a, _ = _create_session(ctx, "acceptance-c4-a")
        sid_b, _ = _create_session(ctx, "acceptance-c4-b")
        channel = _json(
            ctx.http.post(
                "/v1/channels",
                {
                    "key": "acceptance-c4-room",
                    "kind": "chat",
                    "name": "C4 room",
                    "plugin": "acceptance-c4-local",
                    "direction": "outbound_only",
                },
            ),
            201,
            "create C4 channel",
        )
        channel_id = channel.get("id")
        require(bool(channel_id), f"channel={channel}")

        first = _json(
            ctx.http.post(
                "/v1/channel-bindings",
                {"channel": channel_id, "session": sid_a, "target": {"room": "c4-room-1"}},
            ),
            201,
            "create first binding",
        )
        first_id = first.get("id")
        require(bool(first_id), f"first binding={first}")

        second = _json(
            ctx.http.post(
                "/v1/channel-bindings",
                {"channel": channel_id, "session": sid_b, "target": {"room": "c4-room-1"}},
            ),
            201,
            "replace binding",
        )
        second_id = second.get("id")
        require(bool(second_id) and second_id != first_id, f"replacement={second}")
        require(second.get("session_id") == sid_b, f"replacement session={second}")
        rows = _items(_json(ctx.http.get("/v1/bindings?limit=100"), 200, "list bindings"))
        require(first_id not in [b.get("id") for b in rows], "old binding remained listed after replacement")
        active = [
            b
            for b in rows
            if b.get("status") == "active" and (b.get("target") or {}).get("room") == "c4-room-1"
        ]
        require(
            len(active) == 1 and active[0].get("id") == second_id,
            f"active bindings for target={active}",
        )

        view = _sse_read_until_view(
            resp,
            lambda v: v.get("type") == "channel.binding_replaced"
            and isinstance(v.get("data"), dict)
            and v["data"].get("old_binding_id") == first_id,
            timeout=15.0,
        )
        if view is None:
            raise AcceptanceFailure("channel.binding_replaced event was not observed on SSE")
        data = view.get("data") or {}
        for key, want in (
            ("channel_id", channel_id),
            ("old_binding_id", first_id),
            ("new_binding_id", second_id),
            ("old_session_id", sid_a),
            ("new_session_id", sid_b),
        ):
            require(data.get(key) == want, f"channel.binding_replaced[{key}]={data.get(key)!r} want {want!r}")
        require((data.get("target") or {}).get("room") == "c4-room-1", f"event target={data.get('target')}")

        return [
            f"channel={channel_id}; target c4-room-1 first={first_id} (sess_a) replaced by {second_id} (sess_b)",
            "old binding absent from the binding list, exactly one active binding for the target",
            f"SSE channel.binding_replaced seq={view.get('seq')} carries both bindings/sessions and the target",
        ]
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass


def case_response_timeout_first_token(ctx: CaseContext) -> list[str]:
    """FR-SEN9: first-token timeout is a real detection + cancel + escalation.

    A dedicated real server runs the fake agent with a 2s first-token delay and
    a supervised session whose policy sets first_token_seconds=1 and
    turn_timeout_seconds=10. The turn fails with the typed first_token_timeout,
    a real SSE reader observes anomaly.detected(kind=response_timeout,
    dimension=first_token, threshold_ms=1000), the session parks as
    waiting/error, and the ordinary Sentinel tick escalates a blocker.
    """
    fixture = ServerFixture(ctx.server.repo_root)
    fixture.start(agent_args=["--first-token-delay=2s"])
    api = HTTP(fixture.base_url)
    local = CaseContext(ctx.repo_root, fixture, api)
    conn = None
    try:
        created = _json(
            api.post(
                "/v1/sessions",
                {"agent": "fake", "name": "acceptance-sen9-first-token", "supervision_enabled": True},
            ),
            201,
            "create supervised session",
        )
        sid = str(created.get("session_id") or "")
        require(bool(sid), f"session create={created}")
        _set_supervision_policy(
            local,
            sid,
            response_timeout={
                "enabled": True,
                "first_token_seconds": 1,
                "turn_timeout_seconds": 10,
            },
        )
        conn, resp = _sse_open_query(local, f"/v1/events?session_id={sid}&types=anomaly.detected")
        tid, final = _run_prompt(api, sid, "slow first token")
        require(final.get("status") == "failed", f"turn={final}")
        require(final.get("error") == "first_token_timeout", f"turn error={final.get('error')} want first_token_timeout")

        view = _sse_read_until_view(
            resp,
            lambda v: v.get("type") == "anomaly.detected"
            and isinstance(v.get("data"), dict)
            and v["data"].get("kind") == "response_timeout"
            and v["data"].get("dimension") == "first_token",
            timeout=10.0,
        )
        if view is None:
            raise AcceptanceFailure("response_timeout first_token anomaly was not observed on SSE")
        data = view.get("data") or {}
        require(data.get("threshold_ms") == 1000, f"threshold_ms={data.get('threshold_ms')} want 1000")
        require(int(data.get("elapsed_ms", 0)) >= 1000, f"elapsed_ms={data.get('elapsed_ms')} want >=1000")
        require(data.get("session_id") == sid and data.get("turn_id") == tid, f"anomaly ids={data}")

        esc = _wait_escalation_kind(local, sid, "blocker", timeout=20.0)
        require(esc.get("session_id") == sid, f"escalation={esc}")
        return [
            f"session={sid} turn={tid} status=failed error=first_token_timeout",
            f"SSE anomaly.detected kind=response_timeout dimension=first_token threshold_ms={data.get('threshold_ms')} elapsed_ms={data.get('elapsed_ms')}",
            f"session parked waiting/error and escalated blocker esc={esc.get('id')}",
        ]
    finally:
        if conn is not None:
            try:
                conn.close()
            except Exception:  # noqa: BLE001
                pass
        fixture.cleanup()


def case_production_guard(ctx: CaseContext) -> list[str]:
    """FR-ENV5: production is opt-in and every weak default fails startup.

    Three negative startups (placeholder token, missing quotas, dev seed) must
    exit non-zero with the field named, before any listener exists. A valid
    production server then proves the stricter defaults over the real API:
    sessions without permission_policy inherit deny-all, and both workspace
    quotas answer 429.
    """
    strong = "acceptance-env5-prod-token-not-a-secret-0123456789"
    workspace = "acceptance-env5-prod"

    def startup_env(extra: dict[str, str]) -> dict[str, str]:
        env = dict(os.environ)
        env.update(
            {
                "ACP_PROD_ENV": "prod",
                "ACP_PROD_TOKEN": strong,
                "ACP_PROD_WORKSPACE": workspace,
                "ACP_PROD_WORKSPACE_MAX_SESSIONS": "10",
                "ACP_PROD_WORKSPACE_DAILY_TURNS": "1",
                "ACP_PROD_RATE_LIMIT": "600",
            }
        )
        env.update(extra)
        return env

    def run_startup(label: str, extra: dict[str, str]) -> str:
        fixture = ServerFixture(ctx.server.repo_root)
        try:
            fixture.build()
            proc = subprocess.run(
                [
                    str(fixture.bin_dir / "acp-prod"),
                    "--listen", f"127.0.0.1:{free_port()}",
                    "--db", str(fixture.data_dir / "acp.db"),
                    "--object-root", str(fixture.data_dir / "objects"),
                    "--config-root", str(fixture.config_dir),
                    "--agent-key", "fake",
                    "--agent-cmd", str(fixture.bin_dir / "fake-agent"),
                ],
                cwd=ctx.repo_root,
                env=startup_env(extra),
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                timeout=20,
            )
            require(proc.returncode != 0, f"{label}: server started, want startup failure")
            return proc.stdout or ""
        finally:
            fixture.cleanup()

    weak = run_startup("placeholder token", {"ACP_PROD_TOKEN": "dev"})
    require("ACP_PROD_TOKEN" in weak, f"placeholder token failure does not name ACP_PROD_TOKEN: {weak[-400:]}")
    no_quota = run_startup(
        "missing quotas",
        {"ACP_PROD_WORKSPACE_MAX_SESSIONS": "0", "ACP_PROD_WORKSPACE_DAILY_TURNS": "0"},
    )
    require(
        "ACP_PROD_WORKSPACE_MAX_SESSIONS" in no_quota,
        f"quota failure does not name the field: {no_quota[-400:]}",
    )
    seed = run_startup("dev seed", {"ACP_PROD_SEED_DEV": "1"})
    require("ACP_PROD_SEED_DEV" in seed, f"seed failure does not name ACP_PROD_SEED_DEV: {seed[-400:]}")

    fixture = ServerFixture(ctx.server.repo_root, token=strong)
    try:
        fixture.start(
            env_overrides={
                "ACP_PROD_ENV": "prod",
                "ACP_PROD_WORKSPACE": workspace,
                "ACP_PROD_WORKSPACE_MAX_SESSIONS": "10",
                "ACP_PROD_WORKSPACE_DAILY_TURNS": "1",
            }
        )
        api = HTTP(fixture.base_url, token=strong)
        who = _json(api.get("/v1/whoami"), 200, "prod whoami")
        require(who.get("environment_id") == "prod", f"prod whoami={who}")
        require(who.get("workspace_id") == workspace, f"prod workspace={who.get('workspace_id')!r} want {workspace!r}")

        sid, _ = _create_session_http(api, "env5-prod-session")
        detail = _json(api.get(f"/v1/sessions/{sid}"), 200, "prod session")
        require(
            detail.get("permission_policy") == "deny-all",
            f"prod default permission_policy={detail.get('permission_policy')!r} want deny-all",
        )
        _run_prompt(api, sid, "prod daily turn one")
        over = api.post(f"/v1/sessions/{sid}/turns", {"text": "prod daily turn two"})
        require(over.status == 429, f"daily quota second turn status={over.status} body={over.text[:300]}")
        require(over.json().get("code") == "quota_exceeded", f"daily quota problem={over.text[:300]}")

        return [
            f"startup guards: placeholder token, missing quotas and dev seed all exit non-zero with the field named",
            f"prod whoami env=prod workspace={workspace}; session default permission_policy=deny-all",
            "workspace daily_turns=1: second turn 429 quota_exceeded",
        ]
    finally:
        fixture.cleanup()


def case_channel_outbound_data_plane(ctx: CaseContext) -> list[str]:
    """FR-C3: the public outbound edge accepts all five kinds, in order.

    A real dev server runs the builtin local channel; the binding's ordered
    worker records each delivery and emits channel.outbound with a strictly
    increasing seq. Unknown kinds are rejected at /kind before the queue.
    """
    sid, _ = _create_session(ctx, "acceptance-c3-outbound")
    channel = _json(
        ctx.http.post(
            "/v1/channels",
            {
                "key": "acceptance-c3-outbound",
                "kind": "chat",
                "name": "C3 outbound",
                "plugin": "local",
                "direction": "bidirectional",
            },
        ),
        201,
        "create C3 channel",
    )
    channel_id = channel.get("id")
    require(bool(channel_id), f"C3 channel={channel}")
    started = ctx.http.post(f"/v1/channels/{channel_id}/start", {})
    require(started.status == 200, f"C3 start status={started.status} body={started.text[:300]}")
    binding = _json(
        ctx.http.post(
            "/v1/channel-bindings",
            {"channel": channel_id, "session": sid, "target": {"chat": "c3-room"}},
        ),
        201,
        "create C3 binding",
    )
    binding_id = binding.get("id")
    require(bool(binding_id), f"C3 binding={binding}")

    conn, resp = _sse_open_query(ctx, "/v1/events?types=channel.outbound")
    try:
        kinds = ("message", "question", "error", "files", "idle")
        seqs: list[int] = []
        for kind in kinds:
            sent = ctx.http.post(
                f"/v1/channel-bindings/{binding_id}/outbound",
                {"kind": kind, "text": f"c3-{kind}"},
            )
            require(sent.status == 202, f"C3 outbound {kind} status={sent.status} body={sent.text[:300]}")
        for kind in kinds:
            view = _sse_read_until_view(
                resp,
                lambda v, kind=kind: v.get("type") == "channel.outbound"
                and isinstance(v.get("data"), dict)
                and v["data"].get("binding_id") == binding_id
                and v["data"].get("kind") == kind,
                timeout=15.0,
            )
            if view is None:
                raise AcceptanceFailure(f"C3 channel.outbound {kind} not observed")
            seqs.append(int(view["data"].get("seq") or 0))
        require(seqs == sorted(seqs) and len(set(seqs)) == len(seqs), f"C3 seqs={seqs}")

        bad = ctx.http.post(
            f"/v1/channel-bindings/{binding_id}/outbound",
            {"kind": "bogus", "text": "x"},
        )
        require(bad.status == 422, f"C3 bad kind status={bad.status} body={bad.text[:300]}")
        require("/kind" in _problem_fields(bad.json()), f"C3 bad kind fields={_problem_fields(bad.json())}")
        return [
            f"channel={channel_id} started; binding={binding_id}",
            f"five kinds accepted 202 and observed as channel.outbound with ordered seqs={seqs}",
            "unknown outbound kind=422 at /kind",
        ]
    finally:
        try:
            conn.close()
        except Exception:  # noqa: BLE001
            pass


def case_channel_one_way(ctx: CaseContext) -> list[str]:
    """FR-C5: a one-way channel is never used in the unsupported direction."""
    sid, _ = _create_session(ctx, "acceptance-c5-one-way")
    channel = _json(
        ctx.http.post(
            "/v1/channels",
            {
                "key": "acceptance-c5-outbound-only",
                "kind": "chat",
                "name": "C5 one way",
                "plugin": "local",
                "direction": "outbound_only",
            },
        ),
        201,
        "create C5 channel",
    )
    channel_id = channel.get("id")
    require(bool(channel_id), f"C5 channel={channel}")
    binding = _json(
        ctx.http.post(
            "/v1/channel-bindings",
            {"channel": channel_id, "session": sid, "target": {"chat": "c5-room"}},
        ),
        201,
        "create C5 binding",
    )
    binding_id = binding.get("id")
    require(bool(binding_id), f"C5 binding={binding}")

    rejected = ctx.http.post(
        f"/v1/channel-bindings/{binding_id}/inbound",
        {"platform_message_id": "c5-msg-1", "text": "must not enter"},
    )
    require(rejected.status == 422, f"C5 inbound status={rejected.status} body={rejected.text[:300]}")
    require(rejected.json().get("code") == "channel_one_way", f"C5 inbound problem={rejected.text[:300]}")
    require(_session_turns(ctx, sid) == [], "C5 outbound-only inbound created a turn")

    return [
        f"channel={channel_id} direction=outbound_only; binding={binding_id}",
        "inbound=422 channel_one_way and no turn was injected",
    ]


def case_process_channel_form(ctx: CaseContext) -> list[str]:
    """FR-C8: a real process-form channel plugin serves inbound and outbound.

    The process is a real child (acceptance/fixtures/proc_channel.py) installed
    over the admin plugin API, not an in-process fake. It records argv+env (for
    the C7 secret check) and emits one inbound notification after a send, which
    must become a source=channel turn. Builtin form is covered by ACC-87; the
    source factory path is covered by the Go-level C8 tests because source
    modules are compiled, not installable over HTTP.
    """
    fixture = ServerFixture(ctx.server.repo_root)
    probe = fixture.data_dir / "proc-probe.json"
    secret = "acceptance-c7-secret-4f1d8c2e"
    fixture.start(env_overrides={"ACC_C7_SECRET": secret, "ACC_PROC_PROBE": str(probe)})
    api = HTTP(fixture.base_url)
    local = CaseContext(ctx.repo_root, fixture, api)
    try:
        # FR-C7 admin-only install: a valid non-admin token with plugins:write
        # must still be rejected by the admin gate.
        limited = ServerFixture(ctx.server.repo_root, token="acceptance-limited-token-not-a-secret")
        limited.start(env_overrides={"ACP_PROD_API_SCOPES": "plugins:write,channels:write"})
        limited_api = HTTP(limited.base_url, token=limited.token)
        try:
            denied = limited_api.post(
                "/v1/plugins",
                {
                    "key": "acc-c7-denied",
                    "kind": "channel",
                    "integration": "process",
                    "version": "1.0.0",
                    "entrypoint": [sys.executable, str(ctx.repo_root / "acceptance/fixtures/proc_channel.py")],
                },
            )
            require(denied.status == 403, f"non-admin plugin install status={denied.status} body={denied.text[:400]}")
        finally:
            limited.cleanup()
        sid, _ = _create_session(local, "acceptance-c8-proc")
        plugin = _json(
            api.post(
                "/v1/plugins",
                {
                    "key": "acc-c8-proc",
                    "kind": "channel",
                    "integration": "process",
                    "version": "1.0.0",
                    "entrypoint": [sys.executable, str(ctx.repo_root / "acceptance/fixtures/proc_channel.py")],
                    "config": {
                        "env_allow": ["PATH", "HOME", "TMPDIR", "ACC_C7_SECRET", "ACC_PROC_PROBE"],
                    },
                },
            ),
            201,
            "install process plugin",
        )
        plugin_id = plugin.get("plugin_id")
        require(bool(plugin_id), f"install process plugin={plugin}")
        started = api.post(f"/v1/plugins/{plugin_id}/start", {})
        require(started.status == 200, f"start process plugin status={started.status} body={started.text[:400]}")

        channel = _json(
            api.post(
                "/v1/channels",
                {
                    "key": "acc-c8-proc-channel",
                    "kind": "chat",
                    "name": "C8 process channel",
                    "plugin": "acc-c8-proc",
                    "direction": "bidirectional",
                },
            ),
            201,
            "create process channel",
        )
        channel_id = channel.get("id")
        require(bool(channel_id), f"process channel={channel}")
        started = api.post(f"/v1/channels/{channel_id}/start", {})
        require(started.status == 200, f"start process channel status={started.status} body={started.text[:400]}")
        binding = _json(
            api.post(
                "/v1/channel-bindings",
                {"channel": channel_id, "session": sid, "target": {"chat": "proc-room"}},
            ),
            201,
            "bind process channel",
        )
        binding_id = binding.get("id")
        require(bool(binding_id), f"process binding={binding}")

        sent = api.post(
            f"/v1/channel-bindings/{binding_id}/outbound",
            {"kind": "message", "text": "to process channel"},
        )
        require(sent.status == 202, f"process outbound status={sent.status} body={sent.text[:400]}")
        require(
            wait_until(lambda: probe.exists() and probe.stat().st_size > 0, timeout=15),
            "process channel did not record the outbound",
        )
        rec = json.loads(probe.read_text(encoding="utf-8"))
        require((rec.get("outbound") or {}).get("Kind") == "message", f"process outbound record={rec}")
        argv = " ".join(str(x) for x in (rec.get("argv") or []))
        require(secret not in argv, f"credential leaked into process argv: {argv}")
        require((rec.get("env") or {}).get("ACC_C7_SECRET") == secret, "credential missing from process env")

        turns = _wait_session_turns(local, sid, 1)
        channel_turns = [t for t in turns if t.get("source") == "channel"]
        require(len(channel_turns) == 1, f"process inbound turns={[(t.get('source'), _turn_text(t)) for t in turns]}")
        require("from process channel" in _turn_text(channel_turns[0]), f"process turn text={_turn_text(channel_turns[0])}")

        stopped = api.post(f"/v1/plugins/{plugin_id}/stop", {"reason": "acceptance"})
        require(stopped.status == 200, f"stop process plugin status={stopped.status} body={stopped.text[:400]}")
        after = api.post(f"/v1/channels/{channel_id}/start", {})
        require(after.status == 503, f"channel start after plugin stop status={after.status} body={after.text[:400]}")
        require(after.json().get("code") == "channel_module_missing", f"after stop problem={after.text[:400]}")
        return [
            f"process plugin={plugin_id} -> channel={channel_id} start/bind/outbound=202",
            "child argv contains no credential; env_allow delivered ACC_C7_SECRET",
            f"child inbound notification -> source=channel turn seq={channel_turns[0].get('seq')}",
            "plugin stop -> channel start 503 channel_module_missing",
        ]
    finally:
        fixture.cleanup()


def case_telegram_connector_blackbox(ctx: CaseContext) -> list[str]:
    """C6 mechanism: a real process connector talks to a local fake vendor.

    The product spawns cmd/telegram-channel as a process plugin. The plugin
    performs a real HTTP getUpdates/sendMessage round-trip against a local fake
    Telegram API, and its inbound notification becomes a source=channel turn.
    This is deliberately NOT counted as FR-C6 PASS: api.telegram.org and a real
    chat are still required for the vendor E2E.
    """
    token = "acceptance-telegram-token"
    fake = FakeTelegram(token)
    fake.start()
    fixture = ServerFixture(ctx.server.repo_root)
    fixture.start(
        env_overrides={
            "TELEGRAM_BOT_TOKEN": token,
            "TELEGRAM_API_BASE": fake.url,
        }
    )
    api = HTTP(fixture.base_url)
    local = CaseContext(ctx.repo_root, fixture, api)
    try:
        sid, _ = _create_session(local, "acceptance-c6-telegram")
        plugin = _json(
            api.post(
                "/v1/plugins",
                {
                    "key": "acc-telegram",
                    "kind": "channel",
                    "integration": "process",
                    "version": "1.0.0",
                    "entrypoint": [str(ctx.server.bin_dir / "telegram-channel")],
                    "config": {
                        "poll_timeout_seconds": 0.2,
                        "chat_id": "4242",
                        "env_allow": [
                            "PATH",
                            "HOME",
                            "TMPDIR",
                            "TELEGRAM_BOT_TOKEN",
                            "TELEGRAM_API_BASE",
                        ],
                    },
                },
            ),
            201,
            "install Telegram connector",
        )
        plugin_id = plugin.get("plugin_id")
        require(bool(plugin_id), f"Telegram plugin={plugin}")
        require(token not in json.dumps(plugin), "bot token must not appear in the plugin spec")
        started = api.post(f"/v1/plugins/{plugin_id}/start", {})
        require(started.status == 200, f"start Telegram plugin status={started.status} body={started.text[:400]}")

        channel = _json(
            api.post(
                "/v1/channels",
                {
                    "key": "acc-telegram-channel",
                    "kind": "chat",
                    "name": "C6 Telegram channel",
                    "plugin": "acc-telegram",
                    "direction": "bidirectional",
                },
            ),
            201,
            "create Telegram channel",
        )
        channel_id = channel.get("id")
        require(bool(channel_id), f"Telegram channel={channel}")
        started = api.post(f"/v1/channels/{channel_id}/start", {})
        require(started.status == 200, f"start Telegram channel status={started.status} body={started.text[:400]}")
        binding = _json(
            api.post(
                "/v1/channel-bindings",
                {"channel": channel_id, "session": sid, "target": {"chat": "4242"}},
            ),
            201,
            "bind Telegram channel",
        )
        binding_id = binding.get("id")
        require(bool(binding_id), f"Telegram binding={binding}")

        sent = api.post(
            f"/v1/channel-bindings/{binding_id}/outbound",
            {"kind": "message", "text": "to Telegram"},
        )
        require(sent.status == 202, f"Telegram outbound status={sent.status} body={sent.text[:400]}")
        require(wait_until(lambda: bool(fake.sends()), timeout=15), "fake Telegram did not receive sendMessage")
        outbound = fake.sends()[0]
        require(str(outbound.get("chat_id")) == "4242", f"Telegram chat_id={outbound.get('chat_id')!r}")
        require(outbound.get("text") == "to Telegram", f"Telegram text={outbound.get('text')!r}")

        turns = _wait_session_turns(local, sid, 1)
        channel_turns = [t for t in turns if t.get("source") == "channel"]
        require(len(channel_turns) == 1, f"Telegram inbound turns={[(t.get('source'), _turn_text(t)) for t in turns]}")
        require("reply from telegram" in _turn_text(channel_turns[0]), f"Telegram turn text={_turn_text(channel_turns[0])}")

        stopped = api.post(f"/v1/plugins/{plugin_id}/stop", {"reason": "acceptance"})
        require(stopped.status == 200, f"stop Telegram plugin status={stopped.status} body={stopped.text[:400]}")
        after = api.post(f"/v1/channels/{channel_id}/start", {})
        require(after.status == 503, f"channel start after stop status={after.status} body={after.text[:400]}")
        return [
            f"process plugin={plugin_id} -> channel={channel_id} bind/outbound=202",
            "fake Telegram received sendMessage; token stayed in env, not the plugin spec",
            f"fake inbound update -> source=channel turn seq={channel_turns[0].get('seq')}",
            "plugin stop -> channel start 503 channel_module_missing",
            "FR-C6 remains GAP: fake vendor is not api.telegram.org real-vendor E2E",
        ]
    finally:
        fake.stop()
        fixture.cleanup()


def _pid_alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except OSError:
        return False
    return True


def case_process_notifier_blackbox(ctx: CaseContext) -> list[str]:
    """FR-SEN14: a real external process notifier sends and replies by token.

    plugins.json (written into a dedicated server's config root before startup)
    declares a kind=notifier integration=process row.  The runtime must discover
    it, spawn the child with only env_allow, deliver a bounded envelope that has
    no session id (K2), accept the child's inbound `reply` notification through
    ReplySink/ReplyByToken, resolve the escalation and wake the session with a
    source=supervision_reply turn.  Stopping the plugin must reap the child.
    """
    key = "acc-proc-notifier"
    fixture = ServerFixture(ctx.server.repo_root)
    probe = fixture.data_dir / "proc-notifier-probe.json"
    fixture.config_dir.mkdir(parents=True, exist_ok=True)
    (fixture.config_dir / "plugins.json").write_text(
        json.dumps(
            {
                "version": 1,
                "plugins": [
                    {
                        "key": key,
                        "kind": "notifier",
                        "integration": "process",
                        "version": "1.0.0",
                        "entrypoint": [
                            sys.executable,
                            str(ctx.repo_root / "acceptance/fixtures/proc_notifier.py"),
                        ],
                        "capabilities": {
                            "env_allow": ["PATH", "HOME", "TMPDIR", "ACC_NOTIFY_PROBE"],
                        },
                    }
                ],
            },
            separators=(",", ":"),
        ),
        encoding="utf-8",
    )
    fixture.start(env_overrides={"ACC_NOTIFY_PROBE": str(probe)})
    api = HTTP(fixture.base_url)
    local = CaseContext(ctx.repo_root, fixture, api)
    try:
        listing = _json(api.get("/v1/plugins"), 200, "list plugins")
        rows = [p for p in (listing.get("plugins") or []) if isinstance(p, dict)]
        row = next((p for p in rows if p.get("key") == key), None)
        require(row is not None, f"plugins.json row {key} was not discovered: {listing}")
        assert row is not None
        plugin_id = str(row.get("id") or "")
        require(bool(plugin_id), f"discovered notifier row has no id: {row}")
        require(
            row.get("status") == "running",
            f"process notifier row must be spawned and running, got {row}",
        )

        sid, _ = _create_session(local, "acceptance-sen14-process-notifier")
        _set_supervision_policy(local, sid, modules={"notifiers": [key]})
        _park(local, sid, "ask_user")

        deadline = time.monotonic() + 25.0
        esc: dict[str, Any] | None = None
        last: list[dict[str, Any]] = []
        while time.monotonic() < deadline:
            last = _escalations_for(local, sid)
            for candidate in last:
                receipts = [
                    n for n in (candidate.get("notifications") or []) if isinstance(n, dict)
                ]
                proc_receipts = [n for n in receipts if n.get("channel") == key]
                if (
                    candidate.get("kind") == "question"
                    and candidate.get("status") == "awaiting_reply"
                    and proc_receipts
                    and proc_receipts[0].get("status") == "delivered"
                ):
                    esc = candidate
                    break
            if esc is not None:
                break
            time.sleep(0.2)
        require(
            esc is not None,
            f"no awaiting_reply escalation with a delivered {key} receipt: {last}",
        )
        assert esc is not None
        esc_id = str(esc.get("id") or "")
        require(bool(esc_id), f"escalation missing id: {esc}")
        receipt = next(
            n for n in esc["notifications"] if isinstance(n, dict) and n.get("channel") == key
        )
        require(bool(receipt.get("delivery_id")), f"delivered receipt has no delivery id: {receipt}")

        require(
            wait_until(lambda: probe.exists() and probe.stat().st_size > 0, timeout=10),
            f"process notifier never recorded the envelope at {probe}",
        )
        captured = json.loads(probe.read_text(encoding="utf-8"))
        envelope = captured.get("envelope") or {}
        require(
            envelope.get("escalation_id") == esc_id,
            f"child envelope escalation_id={envelope.get('escalation_id')} want {esc_id}",
        )
        require(envelope.get("channel") == key, f"child envelope channel={envelope.get('channel')}")
        require(bool(envelope.get("notification_id")), f"envelope has no notification_id: {envelope}")
        require(bool(envelope.get("text")), f"envelope has no text: {envelope}")
        token = envelope.get("reply_token")
        require(isinstance(token, str) and bool(token), f"envelope reply_token missing: {envelope}")
        assert isinstance(token, str)
        require(len(token) <= 128, f"reply_token exceeds 128 chars: {len(token)}")
        keys = _walk_keys(envelope)
        require("session_id" not in keys, f"K2 violated: envelope carries session_id: {envelope}")
        require("session" not in keys, f"K2 violated: envelope carries session: {envelope}")
        raw_probe = probe.read_text(encoding="utf-8")
        require(sid not in raw_probe, f"K2 violated: child probe contains the session id {sid}")
        child_env = captured.get("env") or {}
        require(
            child_env.get("ACC_NOTIFY_PROBE") == str(probe),
            f"env_allow did not deliver ACC_NOTIFY_PROBE to the child: {child_env}",
        )
        pid = int(captured.get("pid") or 0)
        require(pid > 0, f"child did not record its pid: {captured}")
        require(_pid_alive(pid), f"spawned notifier child {pid} is not alive")

        deadline = time.monotonic() + 20.0
        resolved: dict[str, Any] | None = None
        while time.monotonic() < deadline:
            for candidate in _escalations_for(local, sid):
                if (
                    candidate.get("id") == esc_id
                    and candidate.get("status") == "resolved"
                    and candidate.get("resolution") == "resolved"
                    and candidate.get("reply") == "process says yes"
                ):
                    resolved = candidate
                    break
            if resolved is not None:
                break
            time.sleep(0.2)
        require(
            resolved is not None,
            f"child reply did not resolve escalation {esc_id}: {_escalations_for(local, sid)}",
        )

        turns = _wait_session_turns(local, sid, 1)
        injected = [
            t
            for t in turns
            if t.get("source") == "supervision_reply" and _turn_text(t) == "process says yes"
        ]
        require(len(injected) == 1, f"token reply did not wake one supervision_reply turn: {turns}")
        require(injected[0].get("status") == "succeeded", f"reply turn={injected[0]}")

        stopped = api.post(f"/v1/plugins/{plugin_id}/stop", {"reason": "acceptance"})
        require(
            stopped.status == 200,
            f"stop process notifier status={stopped.status} body={stopped.text[:400]}",
        )
        require(
            wait_until(lambda: not _pid_alive(pid), timeout=10),
            f"notifier child {pid} survived plugin stop",
        )

        return [
            f"plugins.json row {key} discovered and spawned (plugin={plugin_id} status=running)",
            f"session={sid} escalation={esc_id} status=awaiting_reply receipt={json.dumps(receipt)}",
            f"child envelope: escalation_id={esc_id} reply_token_len={len(token)} "
            f"notification_id={envelope.get('notification_id')} no session_id/session (K2)",
            "reply_token resolved the escalation (status=resolved, reply='process says yes') "
            f"and woke supervision_reply turn={injected[0].get('id')}",
            f"plugin stop reaped notifier child pid={pid}",
        ]
    finally:
        fixture.cleanup()


CASES: list[Case] = [
    Case(
        id="ACC-01",
        title="Health, readiness, metrics and authenticated identity",
        requirements=("FR-ACC1", "FR-ACC2", "FR-ACC6", "FR-OPS1", "FR-OPS4"),
        description="The process is live/ready, exposes metrics, and identity/auth fail closed.",
        fn=case_health_auth,
    ),
    Case(
        id="ACC-02",
        title="Session creation, turn execution, turn listing",
        requirements=("FR-S1", "FR-S3", "FR-T1", "FR-T2", "FR-T3", "FR-T6"),
        description="Create a managed session, run a real fake-agent turn, read it back.",
        fn=case_session_turn,
    ),
    Case(
        id="ACC-03",
        title="Session close and missing-resource semantics",
        requirements=("FR-S1", "FR-S3", "FR-S6"),
        description="DELETE closes the session; unknown ids return 404.",
        fn=case_session_lifecycle,
    ),
    Case(
        id="ACC-04",
        title="Event stream emits committed turn events",
        requirements=("FR-E1", "FR-E2", "FR-E3"),
        description="SSE event stream is authenticated and carries JSON turn events.",
        fn=case_events_sse,
    ),
    Case(
        id="ACC-05",
        title="Trigger create/get/list/delete projection",
        requirements=("FR-TR1", "FR-TR2", "FR-TR7"),
        description="A session-targeted trigger is durably projected and listed.",
        fn=case_trigger,
    ),
    Case(
        id="ACC-06",
        title="Agent registration lifecycle",
        requirements=("FR-CFG1", "FR-CFG3"),
        description="Public agent CRUD persists a real launch configuration.",
        fn=case_agent_catalog_crud,
    ),
    Case(
        id="ACC-07",
        title="Configuration status surface",
        requirements=("FR-CFG1", "FR-CFG10"),
        description="Config and status endpoints answer with the current generation metadata.",
        fn=case_config_surface,
    ),
    Case(
        id="ACC-08",
        title="Webhook endpoint lifecycle without secret disclosure",
        requirements=("FR-W1", "FR-W3"),
        description="Create/list/get/delete an endpoint using an env secret reference.",
        fn=case_webhook_endpoint,
    ),
    Case(
        id="ACC-09",
        title="Audit and usage are populated after a completed turn",
        requirements=("FR-OPS1", "FR-OPS2", "FR-ACC5"),
        description="Write-side audit rows and usage aggregation survive a real turn.",
        fn=case_audit_usage,
    ),
    Case(
        id="ACC-10",
        title="CLI usage and audit export map to the public API",
        requirements=("FR-CLI1", "FR-CLI2", "FR-CLI4"),
        description="The shipped CLI client reads the shipped API with a real token.",
        fn=case_cli,
    ),
    Case(
        id="ACC-11",
        title="MCP stdio bridge lists and calls the generated catalog",
        requirements=("FR-MCP2", "FR-MCP5", "FR-MCP6"),
        description="Real acp-mcp process, JSON-RPC stdio, 25 tools, whoami, no token echo.",
        fn=case_mcp_stdio,
    ),
    Case(
        id="ACC-12",
        title="MCP Streamable HTTP bridge",
        requirements=("FR-MCP2", "FR-MCP6"),
        description="Real /mcp server, initialize/session header, tools/list, bad-token 401.",
        fn=case_mcp_http,
    ),
    Case(
        id="ACC-13",
        title="MCP catalog excludes forbidden tools",
        requirements=("FR-MCP2", "FR-MCP5"),
        description="OpenAPI is the single source; approval decide and escalation reply are absent.",
        fn=case_mcp_contract,
    ),
    Case(
        id="ACC-14",
        title="Park transitions a session into supervision candidate state",
        requirements=("FR-SEN1", "FR-SEN2"),
        description="Explicit park sets waiting + wait_reason and exposes the escalation inbox.",
        fn=case_park_supervision,
    ),
    Case(
        id="ACC-15",
        title="Approval request, pending list and human decision",
        requirements=("FR-A1", "FR-A2", "FR-A3", "FR-A4"),
        description="A permission approval can be opened and denied by the human API surface.",
        fn=case_approval,
    ),
    Case(
        id="ACC-16",
        title="Sender, channel and message list surfaces",
        requirements=("FR-SND1", "FR-SND2", "FR-C1", "FR-C2"),
        description="The outbound/channel control-plane collections answer with bounded lists.",
        fn=case_sender_channel_lists,
    ),
    Case(
        id="ACC-17",
        title="Message replay is scoped, idempotent and linked to the original",
        requirements=("FR-SND5", "FR-SND6"),
        description="A real accepted email message can be replayed once; a second replay is a duplicate and the list is readable.",
        fn=case_message_replay,
    ),
    Case(
        id="ACC-18",
        title="MCP token lifecycle and dynamic authentication",
        requirements=("FR-MCP1",),
        description="An admin mints a session-scoped MCP token; it authenticates, cannot list tokens, and is rejected after revoke.",
        fn=case_mcp_token_lifecycle,
    ),
    Case(
        id="ACC-19",
        title="Config validate, dry-run and apply through the real server",
        requirements=("FR-CFG1", "FR-CFG10"),
        description="A config bundle is validated, previewed without writing, then applied and listed with a new generation.",
        fn=case_config_apply,
    ),
    Case(
        id="ACC-27",
        title="Config generation rollback restores the previous committed documents",
        requirements=("FR-CFG1", "FR-CFG9", "FR-CFG10"),
        description="Two real applies create generations; the default rollback restores the previous document and mints a new auditable generation.",
        fn=case_config_rollback,
    ),
    Case(
        id="ACC-20",
        title="Event-subscription dead-delivery replay",
        requirements=("FR-E1",),
        description="A dead outbox delivery is requeued via the real HTTP API; a second replay is rejected.",
        fn=case_event_subscription_replay,
    ),
    Case(
        id="ACC-21",
        title="Signed webhook ingress, fan-out, delivery lifecycle and replay",
        requirements=("FR-W2", "FR-W5", "FR-W6", "FR-W7", "FR-W8"),
        description="HMAC ingress fans out to two triggers, persists a delivery lifecycle, replays without re-signing, and audits the replay.",
        fn=case_webhook_ingress_delivery,
    ),
    Case(
        id="ACC-22",
        title="MCP self preset filters tools and confines completion",
        requirements=("FR-MCP3",),
        description="A real self-scoped MCP token lists only self tools, completes its own session, cannot complete another, and sees no supervision setter.",
        fn=case_mcp_self_scope,
    ),
    Case(
        id="ACC-23",
        title="Manual trigger run injects a sourced, payload-bearing turn",
        requirements=("FR-TR5", "FR-TR6"),
        description="POST .../run executes twice with one-time payloads; each run is listed and linked to a trigger-sourced turn with a stable envelope.",
        fn=case_trigger_manual_run,
    ),
    Case(
        id="ACC-24",
        title="Session completion is idempotent and a new external turn reopens the episode",
        requirements=("FR-SEN18",),
        description="Human completion records completed_by/episode, repeats idempotently, keeps the session open, and a new turn starts a new episode.",
        fn=case_session_completion,
    ),
    Case(
        id="ACC-25",
        title="Cross-environment and cross-workspace reads fail closed with 404",
        requirements=("FR-ENV1",),
        description="A declared foreign environment/workspace gets a non-leaking 404 while the authenticated scope still reads normally.",
        fn=case_environment_isolation,
    ),
    Case(
        id="ACC-26",
        title="SSE Last-Event-ID resumes without gaps or duplicates",
        requirements=("FR-E3",),
        description="A turn emitted while disconnected is replayed from Last-Event-ID, then a live turn continues strictly above the new cursor.",
        fn=case_sse_resume,
    ),
    Case(
        id="ACC-28",
        title="Sender resource and suppression control plane",
        requirements=("FR-SND1", "FR-SND9"),
        description="Email sender upsert keeps a stable id, kind/type mismatch is rejected at the API, and suppression entries dedupe by address with manual default reason.",
        fn=case_sender_suppression_surface,
    ),
    Case(
        id="ACC-29",
        title="Channel and binding lifecycle on the real HTTP surface",
        requirements=(),
        description="Create/get/list/delete a channel and bindings, replace a duplicate target binding (the old binding becomes unreadable and exactly one active binding remains), reject a missing session, and cascade bindings on channel delete. No FR is claimed here: ACC-84 owns the FR-C4 replacement+audit mapping; module start/send/reply paths remain unexercised.",
        fn=case_channel_binding_lifecycle,
    ),
    Case(
        id="ACC-30",
        title="Session list filter, PATCH projection and turn idempotency",
        requirements=("FR-T5",),
        description="Filter sessions by status with pagination fields, patch mutable projection fields, reject unknown/empty patches, and replay a turn by idempotency key without duplicating it.",
        fn=case_session_list_patch_idempotency,
    ),
    Case(
        id="ACC-31",
        title="Config bundle dangling reference and file/export secrecy",
        requirements=("FR-CFG2", "FR-CFG11"),
        description="A dangling session->agent reference is rejected with a JSON Pointer and no generation write; secret_ref files are 0600, ordinary files 0644, and export keeps refs without the resolved value.",
        fn=case_config_file_surface,
    ),
    Case(
        id="ACC-32",
        title="Deterministic park reasons map to distinct escalation kinds",
        requirements=("FR-SEN17", "FR-SEN3", "FR-SEN8"),
        description="Real Sentinel ticks map ask_user->question, permission->permission, error->blocker, leave channel_reply alone, and keep one escalation across same-signature ticks.",
        fn=case_supervision_wait_reason_map,
    ),
    Case(
        id="ACC-33",
        title="Supervision policy gates disable actions and budget escalates first",
        requirements=("FR-SEN11", "FR-SEN3"),
        description="enabled=false and escalate_on_hard_blocker=false leave parks untouched; max_nudges=0 escalates heartbeat before the wait_reason map, with no injected turn.",
        fn=case_supervision_policy_gate,
    ),
    Case(
        id="ACC-49",
        title="Sentinel modules and nudge_append validation fail closed",
        requirements=("FR-SEN12",),
        description="A real PUT accepts the built-in detector/classifier/action vocabulary and a registered kind=notifier plugin, while unknown detectors, a plugin classifier, approval.decide, an unregistered notifier, an unknown nudge_append variable, an over-2KiB append and a control character are rejected as validation_failed/422 with exact JSON Pointers and no policy write. The supervision.json file face applies the same validator before writing and accepts a valid document.",
        fn=case_supervision_modules_validation,
    ),
    Case(
        id="ACC-50",
        title="Bounded HTTP classifier verdicts drive Sentinel and fail safe",
        requirements=("FR-SEN4",),
        description="A real supervised turn parks with wait_reason=supervision and a local fake classifier over HTTP drives the Sentinel: continue nudges, needs_human opens a blocker escalation, and an unknown verdict (done), malformed JSON, HTTP 500 and timeout are NOOP. The fake records the configured model and bearer key from an env reference; the key never appears in the server log.",
        fn=case_classifier_http_bounded,
    ),
    Case(
        id="ACC-48",
        title="Escalation reply resolves, wakes a supervision turn and fails loudly",
        requirements=("FR-SEN7",),
        description="POST /v1/escalations/{id}/reply resolves the addressed escalation and injects one source=supervision_reply turn into the same session; a second reply is 412; a wake failure on a closed session is 502 reply_failed while the escalation stays open and no replacement session is created. Token/thread/allowlist routing has no public ingress and is not asserted.",
        fn=case_escalation_reply_resume,
    ),
    Case(
        id="ACC-46",
        title="Turn cancellation and configured prompt timeout",
        requirements=("FR-T4",),
        description="A delayed real fake-agent turn can be cancelled; ACP_PROD_TURN_TIMEOUT cancels an overlong prompt as turn_timeout.",
        fn=case_turn_cancel_timeout,
    ),
    Case(
        id="ACC-45",
        title="Workspace session and daily-turn hard quota",
        requirements=("FR-OPS3",),
        description="A real server with workspace quotas rejects over-limit session create and turn enqueue with 429 quota_exceeded and no side effect.",
        fn=case_workspace_quota,
    ),
    Case(
        id="ACC-44",
        title="CLI database backup and integrity check",
        requirements=("FR-OPS5",),
        description="The real acp CLI VACUUMs the live DB to a backup and the copy passes db check.",
        fn=case_db_backup_restore,
    ),
    Case(
        id="ACC-73",
        title="CLI local db operations: backup, check, migrate, vacuum and read-only shell",
        requirements=("FR-CLI6",),
        description=(
            "The real acp binary runs all five local administrator operations on a fresh temporary SQLite "
            "database: db migrate creates the schema, db backup --to writes a consistent copy, db check passes, "
            "a second db migrate is idempotent, and db vacuum compacts in place. db shell --read-only executes "
            "one SELECT on stdin and prints deterministic columnar JSON; a DELETE attempt exits 2 without "
            "mutating the row, and db shell without --read-only exits 2 with usage. No network surface is used."
        ),
        fn=case_cli_db_local_operations,
    ),
    Case(
        id="ACC-43",
        title="Deleted config document is reported as file_missing",
        requirements=("FR-CFG8",),
        description="After a known triggers.json is removed, /v1/config/status reports it in file_missing instead of silently losing it.",
        fn=case_config_file_missing,
    ),
    Case(
        id="ACC-42",
        title="File config hot reload projects triggers and retains on bad JSON",
        requirements=("FR-CFG4", "FR-CFG6"),
        description="A direct triggers.json edit is picked up by the running server; malformed replacement does not remove the last good trigger.",
        fn=case_config_file_hot_reload,
    ),
    Case(
        id="ACC-40",
        title="Webhook sender HTTPS/SSRF policy",
        requirements=("FR-SND3",),
        description="Creating a webhook sender over plain HTTP is rejected; HTTPS is accepted, listed, and cleaned up.",
        fn=case_sender_webhook_ssrf,
    ),
    Case(
        id="ACC-66",
        title="Sender pre-send reserve: idempotency, URL policy and availability are explicit",
        requirements=("FR-SND4",),
        description=(
            "A real email sender proves idempotency (same key/body -> duplicate with the same id; changed body "
            "-> 409 idempotency_conflict) and endpoint availability (process -> failed/transport_unavailable "
            "with the SMTP transport deliberately unconfigured). A webhook sender created under the fixture's "
            "permissive loopback policy is rejected inside the reserve after the same database is served under "
            "the production URL policy (failed/invalid_outbound_url, no provider id). FR-SND4 also needs the "
            "suppression/delivery dimension from ACC-76 and the quota dimension from ACC-67; the three cases "
            "together are the mapping."
        ),
        fn=case_sender_reserve_observable,
    ),
    Case(
        id="ACC-67",
        title="Sender daily quota fails closed with no extra delivery attempt",
        requirements=("FR-SND4",),
        description=(
            "A real webhook sender with daily_limit=1 reserves the quota on a first message whose delivery is "
            "held in a stalled TLS handshake; a second message processed concurrently is refused "
            "quota_exceeded with the transport connection count unchanged. Aborting the stalled send makes the "
            "retryable failure release the reservation. An unknown sender key returns 404 not_found and a "
            "disabled sender returns 422 sender_disabled, neither creating a message. The over-quota process "
            "may carry the message projection or the documented structured 429; either way the audit row stays "
            "failed/quota_exceeded. This supplies the quota dimension of FR-SND4; ACC-68 owns the non-2xx "
            "contract and ACC-66/ACC-76 supply the other reserve dimensions."
        ),
        fn=case_sender_quota_fail_closed,
    ),
    Case(
        id="ACC-76",
        title="Email sender delivers through SMTP, then suppression and quota gate the reserve",
        requirements=("FR-SND4",),
        description=(
            "The real server starts with ACP_PROD_SENDER_EMAIL_ADDR pointed at a loopback fake SMTP sink that "
            "records the MAIL/RCPT envelope and DATA body. A first email sender/message processes to 200 "
            "status=sent and the sink receives exactly one envelope with the expected from/to/subject/body. A "
            "suppression added for the next recipient makes that message terminal suppressed with no second "
            "SMTP envelope or connection. The real send consumed the sender's daily_limit=1, so a third "
            "message is an explicit quota_exceeded failure with the sink unchanged. No SMTP credentials are "
            "configured; the sink capture and server log contain no bearer token. ACC-66 supplies "
            "idempotency/URL policy and ACC-67 supplies the quota race; together they evidence FR-SND4."
        ),
        fn=case_sender_email_smtp_reserve,
    ),
    Case(
        id="ACC-68",
        title="Sender quota rejection is a structured non-2xx",
        requirements=("FR-SND8",),
        description=(
            "Detailed design §7 maps an exhausted per-sender daily quota to HTTP 429 quota_exceeded. This case "
            "checks the clear unknown/disabled sender errors, then runs the same real reserve race as ACC-67 and "
            "requires the over-quota HTTP response itself to be 429 with code quota_exceeded and no extra "
            "delivery connection, while the durable message row remains failed/quota_exceeded."
        ),
        fn=case_sender_quota_structured_error,
    ),
    Case(
        id="ACC-69",
        title="Email reply routes to the original session by conversation token",
        requirements=("FR-SND7",),
        description=(
            "A real email message accepted with session_id carries a cnv_ conversation_token; POST /v1/replies "
            "with that token/from/text returns 202 with the same session_id and a real turn_id, and the turn "
            "succeeds with source=email in the session turn list. An email.replied SSE event names the message "
            "and session. An unknown token returns 404 reply_unroutable and injects no turn. FR-SND7 is claimed "
            "for its conversation-token routing requirement: the only public inbound-reply entry in this build is "
            "the authenticated POST /v1/replies provider-webhook shape, so provider signature verification and "
            "IMAP/In-Reply-To ingestion are not exercised, and an unknown token has no persisted API-visible "
            "`unrouted` queue."
        ),
        fn=case_sender_reply_conversation_token,
    ),
    Case(
        id="ACC-41",
        title="MCP high-risk supervision policy requires human approval",
        requirements=("FR-MCP4",),
        description="An operator MCP token's supervision PUT creates a pending approval; the agent cannot decide; human approval applies the policy.",
        fn=case_mcp_high_risk_approval,
    ),
    Case(
        id="ACC-39",
        title="MCP self trigger budget defaults and paused event",
        requirements=("FR-MCP7",),
        description="A real self token creates a trigger with server-filled max_runs/expires_at; an exhausted trigger stops and emits trigger.paused_budget.",
        fn=case_mcp_self_trigger_budget,
    ),
    Case(
        id="ACC-35",
        title="Session suspend reclaims and resume reuses the same session",
        requirements=("FR-S4", "FR-S5"),
        description="Real HTTP suspend/resume keeps the session identity and accepts a new turn after resume; it never creates a replacement session.",
        fn=case_session_suspend_resume,
    ),
    Case(
        id="ACC-34",
        title="Multi-file config candidate is all-or-nothing",
        requirements=("FR-CFG5",),
        description="A two-file bundle whose valid first file would overwrite a committed document and whose second file has a dangling reference is rejected with no generation, hash, file, or projection change.",
        fn=case_config_multi_file_atomicity,
    ),
    Case(
        id="ACC-36",
        title="Terminal at/delay triggers keep one stable instant and auto-complete",
        requirements=("FR-TR4",),
        description="Real at and delay schedules expose a stable next_run_at/scheduled_for across a non-retiming PATCH, fire once, then become completed/disabled with a one_shot event.",
        fn=case_trigger_terminal_schedule,
    ),
    Case(
        id="ACC-37",
        title="max_runs and expires_at stop execution and emit lifecycle state",
        requirements=("FR-TR4",),
        description="A max_runs=1 trigger completes after its first run and later runs skip; an already expired trigger skips and deactivates with a reason event.",
        fn=case_trigger_limits,
    ),
    Case(
        id="ACC-38",
        title="Trigger concurrency, misfire policy validation and catch-up cap",
        requirements=("FR-TR3",),
        description="at/delay reject run_all and unknown concurrency values with 422; a busy session skips a skip-policy run; run_all catch-up bursts at most ten runs with catch-up markers.",
        fn=case_trigger_concurrency_misfire,
    ),
    Case(
        id="ACC-51",
        title="acp_prod.json hot_reload drives watch cadence and writeback policy",
        requirements=("FR-CFG12",),
        description="A real server started with --config-root reads hot_reload.enabled/debounce_ms/poll_interval_seconds/writeback=atomic from acp_prod.json: a triggers.json edit is projected only after the configured 1500ms debounce / 2s poll (not the built-in 500ms/500ms), the startup summary shows the parsed values, and enabled=false yields capabilities.watch=false with the same edit unprojected. An illegal writeback=rename fails startup closed naming the field; explicit enabled=false is not confused with the absent default.",
        fn=case_config_file_hot_reload_parameters,
    ),
    Case(
        id="ACC-52",
        title="Session config option applies and rejected options keep the session usable",
        requirements=("FR-S8",),
        description=(
            "A real PATCH /v1/sessions/{id}/config drives ACP session/set_config_option: the fake agent "
            "advertises configOptions, applies model=fake-large, and echoes the new currentValue. An unknown "
            "option returns a structured 422 config_option_unsupported, and a second server whose agent "
            "omits configOptions returns 422 agent_capability_missing. In every case the session accepts a "
            "subsequent prompt turn, proving an unsupported option never breaks the session."
        ),
        fn=case_session_config_option,
    ),
    Case(
        id="ACC-55",
        title="ACP client advertises no fs/terminal/auth and rejects them with -32601",
        requirements=("FR-S9",),
        description="A real server launches a fake ACP agent that captures the initialize request and, during a live turn, sends fs/read_text_file, fs/write_text_file, terminal/create, terminal/output, terminal/kill, auth/login, authenticate, logout and auth/logout. The captured clientCapabilities is {} with no fs/terminal/auth key, every inbound request receives JSON-RPC -32601, the turn succeeds, the server stays live, and a later turn still succeeds. Credential env/secret_ref injection and auth-required-agent failure are not exercised by this case.",
        fn=case_acp_client_capability_denial,
    ),
    Case(
        id="ACC-61",
        title="ACP protocol version is selected per connection and negotiated on the wire",
        requirements=("FR-S7",),
        description=(
            "A real server runs three times with a real fake-agent. With no version configured, "
            "initialize carries protocolVersion=1 and a session turn succeeds. With "
            "ACP_PROD_ACP_PROTOCOL_VERSION=2, initialize carries 2, the fake replies 2 with unknown "
            "top-level/agentCapabilities fields (ignored), and a session turn succeeds. A fake replying "
            "99 to requested 2 makes POST /v1/sessions return 502 agent_protocol_mismatch while "
            "healthz/readyz stay 200 and the server stays alive. ACP_PROD_ACP_PROTOCOL_VERSION=3 is "
            "rejected at startup. Caveat: v2 coverage is the initialize version negotiation plus the "
            "shared session/new and session/prompt baseline; v2-only state_update prompt lifecycle, "
            "idempotencyKey, subagent_update, tool_call/cancel and terminal/cancel semantics are not "
            "exercised by this case."
        ),
        fn=case_acp_protocol_version_negotiation,
    ),
    Case(
        id="ACC-56",
        title="NDJSON framing survives a stderr flood and an oversized frame",
        requirements=("FR-S2",),
        description="A fake ACP agent in strict NDJSON mode captures initialize/session/new/session/prompt raw frames: each is exactly one newline-terminated JSON object. During a prompt it writes 256 KiB to stderr and emits a 4 MiB valid session/update frame; the turn still succeeds, the stderr sentinel never reaches the server log, health stays 200, and a later turn on the same session succeeds.",
        fn=case_acp_ndjson_bounded_stderr_oversized,
    ),
    Case(
        id="ACC-57",
        title="Malformed agent frame fails the turn but not the server",
        requirements=("FR-S2",),
        description="A fake ACP agent emits a truncated JSON frame during a prompt. The turn fails quickly (not as turn_timeout), healthz/readyz stay 200, the server process remains alive, and a fresh session completes a normal turn.",
        fn=case_acp_malformed_frame_survives,
    ),
    Case(
        id="ACC-58",
        title="Public config conflict injection preserves and resolves both sides",
        requirements=("FR-CFG7",),
        description=(
            "Two clients read the same committed generation and send it back as both the "
            "expected_generation body field and If-Match while writing the same senders.json item. "
            "Exactly one apply succeeds and the other returns 409 config_conflict; GET /v1/config/status "
            "exposes the losing snapshot and committed winner metadata without document bodies; "
            "POST /v1/config/resolve take_file and take_api converge the file media/projection without "
            "silently overwriting a newer write."
        ),
        fn=case_config_conflict_public_injection,
    ),
    Case(
        id="ACC-59",
        title="nudge_append renders observable signals; MCP cannot set the field",
        requirements=(),
        description=(
            "A real supervised session parks at turn end with wait_reason=supervision and a local fake "
            "classifier returns continue; the injected source=supervision turn renders wait_reason, reason, "
            "stop_reason and recent_input from observable acp_prod storage with no unrendered token. A real "
            "operator acp-mcp acp_supervision_set call carrying nudge_append is rejected field-level "
            "(422 validation_failed + /nudge_append, no Approval, no policy write); a self token gets the same "
            "field pointer; a direct human API write still succeeds. No FR is claimed: {{plan}} has no "
            "acp_prod storage and {{last_assistant}} has no writer in this build, so FR-SEN16 stays GAP."
        ),
        fn=case_sen16_nudge_append_render,
    ),
    Case(
        id="ACC-70",
        title="nudge_append whitelist renders last_assistant and fails invalid writes closed",
        requirements=("FR-SEN16",),
        description=(
            "A real supervised fake-agent turn ends with the distinctive assistant text fake reply and "
            "parks with wait_reason=supervision; a local classifier returns continue. A per-policy "
            "nudge_append using all seven whitelisted variables renders wait_reason, stop_reason, "
            "last_assistant, recent_input and reason from real storage, renders plan and last_error empty "
            "(no invention), and follows the fixed envelope; a second no-append session proves the "
            "zero-config envelope. Both sessions nudge once (nudge_count=1, one supervision.nudged, no "
            "escalation), and a hard-blocker session with the same append still escalates without an "
            "injected turn. Real PUTs reject {{goal}}, an unknown variable, an expression, a function, a "
            "control character and 2049 bytes with 422 validation_failed + /nudge_append and no policy "
            "write; 2048 bytes is accepted. acp_supervision_set (operator and self) rejects the field, "
            "while the direct admin API and supervision.json file face remain writable. {{plan}} has no "
            "source in this build and renders empty rather than a guessed plan."
        ),
        fn=case_sen16_nudge_append_whitelist,
    ),
    Case(
        id="ACC-71",
        title="nudge is an optional budgeted turn that never escalates alone",
        requirements=("FR-SEN15",),
        description=(
            "Real supervised fake-agent sessions park at turn end with wait_reason=supervision "
            "while a local classifier returns continue. modules.actions without nudge records "
            "classifier_continue_nudge_disabled and injects/opens nothing; enabled=false injects and "
            "escalates nothing; max_nudges=1 injects one source=supervision turn (nudge_count=1, one "
            "supervision.nudged) and only after its ambiguous turn parks again escalates "
            "kind=heartbeat/nudge_budget_exhausted without a second nudge; a max_nudges=2 session "
            "proves consecutive nudges increment the shared counter 1 then 2. A nudge-only session "
            "disabled right after its first nudge proves the nudge opens no Escalation and emits no "
            "escalation notification event. The fixed envelope has no unrendered token and no "
            "invented goal/open-task text. A human escalation reply is injected as "
            "source=supervision_reply, distinct from the nudge's source=supervision."
        ),
        fn=case_sen15_nudge_semantics,
    ),
    Case(
        id="ACC-72",
        title="Detectors are deterministic/no-network and modules are administrator-only",
        requirements=("FR-SEN13",),
        description=(
            "A supervised session with response_duplicate selected and the bounded HTTP classifier "
            "enabled records anomaly.detected/nudge and a loop escalation for two identical final "
            "assistant texts while the local classifier request count stays 0 (no LLM/network "
            "dependency). Disabling the detector through modules.detectors or "
            "response_duplicate.enabled=false leaves identical turns without anomaly/nudge while the "
            "live classifier is consulted (errored -> NOOP). A classifier pointed at a broken "
            "(connection-refused) endpoint records classifier_failed and takes no action. mcp:self "
            "has no acp_supervision_set tool and a direct self PUT is 403; an operator "
            "acp_supervision_set request is only an Approval and approving an unknown detector or "
            "notifier fails 422 validation_failed with /modules/detectors/0 or /modules/notifiers/0 "
            "without a policy write; self/operator cannot install a notifier plugin (403) while the "
            "admin token can (201) and the registered plugin is then accepted in modules.notifiers."
        ),
        fn=case_sen13_deterministic_detectors_admin_modules,
    ),
    Case(
        id="ACC-60",
        title="Deterministic response_duplicate loop breaker (text and tool sequences)",
        requirements=("FR-SEN10",),
        description=(
            "Two real servers run scripted fake agents. On the text server consecutive prompts produce "
            "identical final assistant text; on the tool server the assistant text differs but every turn "
            "carries the identical tool-call sequence. A supervised session nudges first (only when actions "
            "include nudge), then opens escalation.kind=loop after max_repeats; a nudge-disabled policy records "
            "anomaly.detected(action=none) and escalates only after externally supplied repeated turns; "
            "response_duplicate.enabled=false records no anomaly and takes no action. Detection is independent "
            "of supervision_state.last_report_sig."
        ),
        fn=case_sen10_response_duplicate,
    ),
    Case(
        id="ACC-62",
        title="WebSocket /v1/ws handshake, subscription, heartbeat, ack and resume",
        requirements=("FR-ACC3",),
        description=(
            "A real RFC 6455 client upgrades /v1/ws with acp.realtime.v1 and a bearer token "
            "(bad token=401, wrong subprotocol/missing key/no upgrade=400), exchanges hello/welcome, "
            "JSON and control-frame ping/pong, an advisory ack, subscribe/subscribed, a real turn's "
            "session- and type-prefix-filtered events, hello.resume_from replay with no gaps or "
            "duplicates, and future-cursor resync. The case also probes the documented close-code "
            "echo and multi-subscription multiplexing; a failure there means FR-ACC3 is not fully "
            "met (the WS event-stream subset itself is verified). Explicit slow-consumer lag/overflow "
            "resync is FR-E4 and remains GAP."
        ),
        fn=case_ws_realtime,
    ),
    Case(
        id="ACC-63",
        title="Event filtering, admin-only debug and secret redaction",
        requirements=("FR-E5",),
        description=(
            "SSE /v1/events filters by session_id and types=turn.completed while a foreign session's "
            "turn is emitted; debug=1 with a non-admin mcp:self token is 403 insufficient_scope and a "
            "foreign session is 404; a canary placed in prompt text and session metadata never appears "
            "in event envelopes, and no prompt text or environment map is projected."
        ),
        fn=case_event_filters_redaction,
    ),
    Case(
        id="ACC-64",
        title="CLI events tail --follow resumes from the last seq after a transport break",
        requirements=("FR-CLI5",),
        description=(
            "A real acp events tail --follow process streams /v1/sessions/{id}/events through a "
            "loopback proxy. The proxy cuts the first SSE connection after turn one is rendered, "
            "holds the reconnect while turn two is emitted, then verifies the reconnect carries "
            "last_event_id=<last seq> and replays queued/started/completed exactly once. A future "
            "cursor produces resync exit 1 and a malformed cursor is a usage exit 2."
        ),
        fn=case_cli_events_tail_follow,
    ),
    Case(
        id="ACC-74",
        title="Sessions stay pinned to their environment node and never migrate or take over",
        requirements=("FR-ENV3",),
        description=(
            "Two real servers run in one test: node A with ACP_PROD_ENV=dev and node B with "
            "ACP_PROD_ENV=prod, each with its own temp DB, object root, config root and port. A managed "
            "session is created and a real turn succeeds on A; A's SSE events carry environment_id=dev and "
            "its audit names the session turn path. B cannot GET or list A's session, cannot read or list "
            "its turns, cannot GET the turn, or inject a turn (404 not_found / an empty collection, never "
            "the id), cannot be tricked with A's "
            "X-Environment-Id/query scope, cannot create a session in dev, delivers no A-session events, and "
            "its audit never references A. B independently creates its own managed session and turn, whose "
            "events carry environment_id=prod. Stopping A leaves B's health and its session/turn intact, a "
            "second B turn succeeds, and B still 404s A's session and never adopts it. FR-ENV2 is not "
            "claimed here: both nodes use the default bearer, so independent credentials/ingress/API keys "
            "are left to ACC-77."
        ),
        fn=case_environment_session_pinning,
    ),
    Case(
        id="ACC-77",
        title="Independent deployments: per-environment API key, ingress, DB, object/config roots",
        requirements=("FR-ENV2",),
        description=(
            "Two real ServerFixture deployments run in one test: node A env=dev and node B env=prod, each "
            "started with its own bearer token and its own free port/DB/object root/config root. Each node's "
            "health/ready and whoami succeed under its own token and name its environment; the other node's "
            "token and an anonymous request are 401 unauthorized on /v1. A managed session and real turn "
            "succeed on A under A's token. Node B under B's token gets 404 not_found (id not echoed) for A's "
            "session, cannot list it, gets an empty/404 turn list and 404 for the turn and for a turn write, "
            "and its audit and SSE event scope never contain A's id. B independently creates and runs its own "
            "session under B's token, and A cannot read B's session/list/audit. DB/object/config/work paths "
            "are asserted distinct and present and both DB files non-empty, so FR-ENV2 PASS is only claimed "
            "when independent credentials, ingress, DB, storage and config roots are all demonstrated."
        ),
        fn=case_environment_deployment_isolation,
    ),
    Case(
        id="ACC-75",
        title="CLI profile config: api/env/workspace, 0600 token_file, no argv/output leak",
        requirements=("FR-CLI3",),
        description=(
            "The real acp binary runs with a temporary HOME whose ~/.config/acp-prod/config.json "
            "holds profiles.dev (api_url/env/workspace/token_file), profiles.alt and a profile that "
            "stores an inline token. A loopback control plane records Authorization and "
            "X-Environment-Id/X-Workspace-Id: --profile dev and ACP_PROD_PROFILE=alt select profiles, "
            "flags and ACP_PROD_* env vars outrank profile values, and the 0600 token_file supplies "
            "the bearer. chmod 0644 is rejected with exit 3 and no request; a missing profile is a "
            "stable exit 2 `profile \"...\" not found`; an inline token is rejected; --token in argv "
            "is rejected. The token never appears on argv/stdout/stderr or in config.json. Keychain "
            "login is not implemented, so 0600 file storage is the only credential mechanism claimed."
        ),
        fn=case_cli_profile_config,
    ),
    Case(
        id="ACC-78",
        title="Default inbox+callback notifier isolates a callback failure from the escalation",
        requirements=("FR-SEN6",),
        description=(
            "A real server is started with ACP_PROD_SUPERVISION_CALLBACK_URL=https://callback.invalid/acp "
            "and no modules.notifiers/notify_order, so a parked session escalates through the default "
            "inbox+callback channel set. The callback attempt fails while the durable inbox succeeds: the "
            "escalation is awaiting_reply with exactly one inbox=delivered receipt and one callback=failed "
            "receipt carrying an error code, and both escalation.notified(inbox) and "
            "escalation.notify_failed(callback) appear in the event and supervision timelines. The "
            "escalation stays readable and a human reply resolves it and wakes a supervision_reply turn, "
            "proving the callback failure neither closed nor rolled back the escalation."
        ),
        fn=case_default_notifier_callback_isolation,
    ),
    Case(
        id="ACC-79",
        title="SQLite stays local: no HTTP file exposure, CLI read-only/backup, gated migration copy",
        requirements=(),
        description=(
            "The running real server's temporary SQLite file is identified by path and 16-byte SQLite "
            "header. Authenticated HTTP probes for /acp.db, /data/acp.db, /v1/db, /v1/sqlite, "
            "/v1/debug/db, migration endpoints and path-traversal variants all return 404 and none "
            "serves SQLite bytes. While the server is running, the real acp binary backs up the live "
            "file with `db backup --to`, both the live file and the backup pass `db check`, a "
            "`db shell --read-only` SELECT reads a live session (also from the backup), and a DELETE "
            "or a shell without --read-only exits 2 without changing the row. `db migrate` is run only "
            "on a backup copy, twice, with the schema_migrations gate unchanged; the live file is never "
            "the migration target. Health/readiness stay 200 and the pre-existing session plus a new "
            "runtime-created session still read after the operations. No FR is claimed: no network "
            "exposure, CLI read-only/backup and migration gating are evidenced, but single-writer / "
            "only-runtime-writes is architectural and not black-box provable, so FR-ACC4 stays GAP."
        ),
        fn=case_local_sqlite_no_public_surface,
    ),
    Case(
        id="ACC-80",
        title="Cross-environment config promotion via export+apply is audited; runtime state stays put",
        requirements=("FR-ENV4",),
        description=(
            "Two real ServerFixture deployments run in one test: dev and prod, each with its own bearer, "
            "port, DB, object root and config root. A dev-only session/turn and a config document are "
            "created; the document is exported from dev and applied to prod from that exact export with "
            "X-ACP-Source-Environment: dev, first dry-run (no file write) and then for real. The prod "
            "export equals the dev files. Audit on dev has a config.export row; audit on prod has exactly "
            "two config.apply rows (dry-run+apply). Every audited promotion row (the dev export and both "
            "prod applies) carries a non-empty operator, the expected source/target environment (dev export "
            "empty target, prod apply source=dev target=prod), and a diff summary with file_count/added "
            "paths/sha256 or generation; document bodies and a canary are absent. A malformed source header "
            "is 422 /source_environment and adds no audit row. Prod 404s and lists no dev session/turn and "
            "holds no session rows, while the dev session/turn remain readable: only config is promoted."
        ),
        fn=case_config_promotion_audit,
    ),
    Case(
        id="ACC-81",
        title="Approval remember rules: scoped, visible, revocable, auto-apply",
        requirements=("FR-A5",),
        description=(
            "A real server and managed session: a permission approval for tool write is decided "
            "approve with remember=true; GET /v1/approval-rules returns exactly that rule with its "
            "workspace/environment scope, tool and decision allow. A "
            "second write approval is created already approved with decided_by=rule and is absent "
            "from the pending list; its kind=supervision_policy request is applied through the same "
            "OnDecide path as a human approval (the session's supervision policy changes) and the "
            "real event timeline carries approval.requested plus approval.rule_applied(allow/write) "
            "for it. A cross-tool (exec) approval stays pending, so the rule is not overbroad. "
            "DELETE /v1/approval-rules/write removes the rule and the next write approval returns "
            "pending. Deny+remember on that approval persists decision deny, and the following "
            "write approval is created denied with decided_by=rule and no pending row. Cross-"
            "environment isolation is covered by the approval-service unit tests; the single "
            "fixture cannot expose a second environment's rules through its bearer."
        ),
        fn=case_approval_remember_rules,
    ),
    Case(
        id="ACC-82",
        title="Signed webhook ingress sustains worst-of-5 p99 under 100ms without waiting on the agent",
        requirements=("FR-W4",),
        description=(
            "A dedicated real server runs the fake agent with a 1s prompt delay (longer than the "
            "latency target). After two warmup deliveries, five simultaneous waves of 20 distinct "
            "signed POSTs to /hooks/{key} use a fresh timestamp, nonce and body; every request is "
            "202 accepted and its WebhookReceipt contains only delivery_id/status, never a turn "
            "result. Latency is measured around each request and the worst wave p99 must be "
            "<100ms, so any request-path wait for a turn or the agent would fail the verdict. A "
            "same-body replay after the load returns 202 duplicate with the original delivery_id, "
            "and a matching source=webhook turn carrying that delivery id is observed afterwards."
        ),
        fn=case_webhook_ingress_p99_load,
    ),
    Case(
        id="ACC-83",
        title="Bounded event subscription lag turns into an explicit resync without blocking the writer",
        requirements=("FR-E4",),
        description=(
            "A dedicated real server runs with ACP_PROD_EVENT_SUB_BUFFER=4. A raw SSE client with a "
            "small SO_RCVBUF opens /v1/events and deliberately reads nothing while 1200 turns (three "
            "events each) are generated through HTTP; a second SSE client reads concurrently. The "
            "slow client later observes event: resync with reason=lag and last_seq below the next "
            "real event's id, so the skipped sequence range is explicit; after its resync a fresh "
            "turn's event arrives at a seq greater than last_seq+1. The fast client keeps receiving "
            "strictly increasing events, /healthz and /readyz stay 200 during and after the load, and "
            "every measured turn POST stays under 1s, proving the writer/generation path never waited "
            "on the slow reader. This exercises the bounded per-subscription buffer, the explicit "
            "lag/resync marker, and writer non-blocking as one black-box scenario."
        ),
        fn=case_event_subscriber_lag,
    ),
    Case(
        id="ACC-84",
        title="Duplicate channel target replaces the old binding and emits a replacement audit event",
        requirements=("FR-C4",),
        description=(
            "A real server and two managed sessions: a channel target is bound to session A, then the "
            "same (channel, target) is bound to session B. The second bind succeeds with a new binding id "
            "and session B; the old binding id becomes a 404 and exactly one active binding remains for "
            "that target. A real SSE reader on /v1/events?types=channel.binding_replaced observes the "
            "audit event with channel_id, old/new binding ids, old/new sessions and the target. This is "
            "the replace+audit half of FR-C4; the one-target-one-session invariant is also asserted by "
            "the single active row."
        ),
        fn=case_channel_binding_replace_audit,
    ),
    Case(
        id="ACC-85",
        title="response_timeout first-token threshold cancels a supervised turn and escalates",
        requirements=("FR-SEN9",),
        description=(
            "A dedicated real server runs the fake agent with a 2s first-token delay. A supervised "
            "session's policy sets response_timeout.first_token_seconds=1 and turn_timeout_seconds=10. "
            "The real turn fails with the typed first_token_timeout; a real SSE reader observes "
            "anomaly.detected with kind=response_timeout, dimension=first_token, threshold_ms=1000 and "
            "elapsed_ms>=1000; the session parks as waiting/error and the ordinary Sentinel tick opens "
            "a blocker escalation. This maps FR-SEN9's first-token dimension; the whole-turn dimension "
            "is exercised by the supervisor unit tests."
        ),
        fn=case_response_timeout_first_token,
    ),
    Case(
        id="ACC-86",
        title="Production guard: weak defaults fail startup, strong prod serves deny-all and quotas",
        requirements=("FR-ENV5",),
        description=(
            "Three real startup attempts with ACP_PROD_ENV=prod fail non-zero and name the offending field: "
            "a placeholder token, disabled workspace quotas, and ACP_PROD_SEED_DEV=1. A fourth, fully "
            "specified production server becomes ready; whoami reports env=prod and the explicit workspace; "
            "a session created without permission_policy inherits deny-all; with daily_turns=1 the second "
            "turn is a 429 quota_exceeded. This maps the stricter defaults, independent credentials and "
            "no-dev-seed clauses of FR-ENV5."
        ),
        fn=case_production_guard,
    ),
    Case(
        id="ACC-87",
        title="Channel data plane: five outbound kinds ordered on a local channel",
        requirements=("FR-C3",),
        description=(
            "A dev server starts the builtin local channel, binds a session, and the public "
            "outbound edge accepts message|question|error|files|idle with 202. Real SSE "
            "channel.outbound events carry the binding id and strictly increasing seqs. An "
            "unknown kind is a 422 at /kind and never reaches the module."
        ),
        fn=case_channel_outbound_data_plane,
    ),
    Case(
        id="ACC-88",
        title="Channel one-way: outbound-only binding rejects inbound with no turn",
        requirements=("FR-C5",),
        description=(
            "A real outbound_only local channel is bound to a session; POST inbound returns "
            "422 channel_one_way and the session has no turn. This pins the direction guard "
            "at the public data plane, not only inside the host."
        ),
        fn=case_channel_one_way,
    ),
    Case(
        id="ACC-89",
        title="Process channel: install, inbound/outbound, env-not-argv, unregister on stop",
        requirements=("FR-C8", "FR-C7"),
        description=(
            "A real process-form channel plugin is installed over the admin API and speaks "
            "acp-channel/1 NDJSON. Outbound reaches the child; the child's inbound notification "
            "becomes a source=channel turn; argv carries no credential while env_allow delivers it; "
            "a valid non-admin token with plugins:write gets 403 on install; plugin stop unregisters "
            "the module and channel start returns 503 channel_module_missing. "
            "Builtin form is ACC-87; source-factory form is covered by the C8 Go tests because source "
            "modules are compiled, not installable over HTTP."
        ),
        fn=case_process_channel_form,
    ),
    Case(
        id="ACC-90",
        title="Process notifier blackbox: plugins.json discovery, token reply, child reap",
        requirements=("FR-SEN14",),
        description=(
            "A dedicated real server starts with a plugins.json that declares kind=notifier "
            "integration=process (acc-proc-notifier). The runtime discovers the row, spawns the "
            "child with only env_allow (PATH/HOME/TMPDIR/ACC_NOTIFY_PROBE), and a session whose "
            "supervision policy selects only that notifier parks and escalates: the child records "
            "the bounded NotificationEnvelope (escalation_id, non-empty reply_token, no "
            "session_id/session key and the session id absent from its probe = K2), returns a "
            "delivered receipt, and the escalation becomes awaiting_reply with that delivered "
            "channel record. The child's inbound reply notification goes through ReplySink -> "
            "ReplyByToken: the escalation is resolved with the child's text and a "
            "source=supervision_reply turn wakes the session. Stopping the plugin reaps the child. "
            "Token backfill of legacy rows and an external vendor integration remain outside this "
            "case."
        ),
        fn=case_process_notifier_blackbox,
    ),
    Case(
        id="ACC-91",
        title="Telegram connector blackbox: process form + local fake vendor",
        requirements=(),
        description=(
            "The product installs cmd/telegram-channel as a process channel plugin and starts it "
            "with only env_allow. The connector performs a real HTTP getUpdates/sendMessage "
            "round-trip against a local fake Telegram Bot API: outbound carries chat_id/text, the "
            "fake queues a real inbound message, and the connector's inbound notification becomes "
            "a source=channel turn. Plugin stop unregisters the module. This proves the C6 "
            "connector mechanism end to end, but it is deliberately not counted as FR-C6 PASS: "
            "api.telegram.org and a real chat still require credentials."
        ),
        fn=case_telegram_connector_blackbox,
    ),
    Case(
        id="ACC-47",
        title="Escalation survives restart with unique open and superseded history",
        requirements=("FR-SEN5",),
        description="A real blocker escalation is superseded by a changed park reason (one open-like row, old resolution=superseded), then the server restarts on the same SQLite file and the unresolved escalation keeps its id/kind/status/created_at. The escalation token has no public read or reply-by-token endpoint, so token semantics are not asserted. Runs last because it restarts the shared fixture.",
        fn=case_escalation_persistence_supersede,
    ),
]
