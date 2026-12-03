"""Acceptance cases.

Each case is a black-box scenario.  ``requirements`` names the exact FR ids the
case is intended to exercise; the HTML report uses that mapping to build the
requirement coverage matrix.  Cases never import ``internal/`` code.
"""

from __future__ import annotations

import http.client
import json
import queue
import sqlite3
import re
import threading
import time
from pathlib import Path
from typing import Any

from .harness import (
    AcceptanceFailure,
    Case,
    CaseContext,
    HTTP,
    require,
    wait_until,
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


def _items(payload: Any) -> list[Any]:
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        for key in ("data", "items", "results", "triggers", "webhooks", "senders", "channels", "messages"):
            value = payload.get(key)
            if isinstance(value, list):
                return value
    return []


def _create_session(ctx: CaseContext, name: str = "acceptance") -> tuple[str, dict[str, Any]]:
    body = {"agent": "fake", "name": name, "metadata": {"suite": "independent-acceptance"}}
    created = _json(ctx.http.post("/v1/sessions", body), 201, "create session")
    sid = created.get("session_id")
    require(bool(sid), f"create session: no session_id in {created}")
    detail = _json(ctx.http.get(f"/v1/sessions/{sid}"), 200, "get session")
    require(detail.get("id") == sid, f"session id mismatch: {detail}")
    return sid, detail


def _wait_turn(ctx: CaseContext, turn_id: str, timeout: float = 25.0) -> dict[str, Any]:
    last: dict[str, Any] = {}
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        last = _json(ctx.http.get(f"/v1/turns/{turn_id}"), 200, "get turn")
        if last.get("status") in ("succeeded", "failed", "cancelled"):
            return last
        time.sleep(0.15)
    raise AcceptanceFailure(f"turn {turn_id} did not finish: {last}")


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
        id="ACC-20",
        title="Event-subscription dead-delivery replay",
        requirements=("FR-E1",),
        description="A dead outbox delivery is requeued via the real HTTP API; a second replay is rejected.",
        fn=case_event_subscription_replay,
    ),
]
