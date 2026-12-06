#!/usr/bin/env python3
"""Process-form Sentinel notifier fixture for acceptance ACC-90 (FR-SEN14).

Speaks the acp-sentinel-notifier/1 NDJSON JSON-RPC subset used by
internal/notifier.ProcessNotifier: hello, send, health, stop.  On the first
`send` it records the bounded NotificationEnvelope to ACC_NOTIFY_PROBE, returns
a delivered DeliveryReceipt, then (after a short human-like pause) pushes one
`reply` notification carrying the opaque reply token back to the Kernel.

The child deliberately never sees or invents a session id: the only correlation
data it handles is the envelope's escalation_id and reply_token.
"""

import json
import os
import sys
import threading
import time

PROTOCOL = "acp-sentinel-notifier/1"
REPLY_TEXT = "process says yes"
_reply_sent = False
_lock = threading.Lock()


def respond(rid, result):
    print(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}), flush=True)


def record(payload):
    path = os.environ.get("ACC_NOTIFY_PROBE", "")
    if not path:
        return
    try:
        tmp = path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(payload, fh, ensure_ascii=False)
        os.replace(tmp, path)
    except OSError:
        pass


def emit_reply_from(envelope):
    """Push the inbound reply after the host has had time to persist the fan-out.

    A real human does not answer in the same millisecond as the notification;
    the delay also keeps the acceptance assertion deterministic (the escalation
    must first be observable as awaiting_reply with its delivered receipt).
    """
    time.sleep(2.0)
    token = envelope.get("reply_token") or ""
    if not token:
        return
    try:
        print(
            json.dumps(
                {
                    "jsonrpc": "2.0",
                    "method": "reply",
                    "params": {
                        "reply_token": token,
                        "text": REPLY_TEXT,
                        "by": "human",
                        "received_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                    },
                }
            ),
            flush=True,
        )
    except (BrokenPipeError, OSError):
        pass


recorded_env = {
    "PATH": os.environ.get("PATH", ""),
    "HOME": os.environ.get("HOME", ""),
    "TMPDIR": os.environ.get("TMPDIR", ""),
    "ACC_NOTIFY_PROBE": os.environ.get("ACC_NOTIFY_PROBE", ""),
}

for line in sys.stdin:
    try:
        msg = json.loads(line)
    except json.JSONDecodeError:
        continue
    method = msg.get("method")
    rid = msg.get("id")
    params = msg.get("params") or {}

    if method == "hello":
        respond(
            rid,
            {
                "protocol": PROTOCOL,
                "capabilities": {"inbound": True, "outbound": True},
            },
        )
    elif method == "send":
        record(
            {
                "pid": os.getpid(),
                "argv": sys.argv,
                "env": recorded_env,
                "envelope": params,
            }
        )
        respond(
            rid,
            {
                "id": params.get("notification_id") or "proc-notify-1",
                "status": "delivered",
                "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            },
        )
        with _lock:
            first = not _reply_sent
            _reply_sent = True
        if first:
            threading.Thread(target=emit_reply_from, args=(params,), daemon=True).start()
    elif method == "health":
        respond(rid, {"status": "healthy"})
    elif method == "stop":
        respond(rid, {})
        break
    else:
        print(
            json.dumps(
                {
                    "jsonrpc": "2.0",
                    "id": rid,
                    "error": {"code": -32601, "message": "method not found"},
                }
            ),
            flush=True,
        )
