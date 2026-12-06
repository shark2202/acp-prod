#!/usr/bin/env python3
"""Process-form channel fixture for acceptance ACC-89 (FR-C8).

Speaks the acp-channel/1 NDJSON JSON-RPC subset used by plugin-host:
hello, start, send, health, stop. On every send it records argv/env/outbound
to ACC_PROC_PROBE, then emits one inbound notification addressed to the same
binding so the acceptance case can observe a real source=channel turn.

The script deliberately does not depend on the repo packages.
"""
import json
import os
import sys
import time


def respond(rid, result):
    print(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}), flush=True)


def record(payload):
    path = os.environ.get("ACC_PROC_PROBE", "")
    if not path:
        return
    try:
        with open(path, "w", encoding="utf-8") as fh:
            json.dump(payload, fh, ensure_ascii=False)
    except OSError:
        pass


for line in sys.stdin:
    try:
        msg = json.loads(line)
    except json.JSONDecodeError:
        continue
    method = msg.get("method")
    rid = msg.get("id")
    params = msg.get("params") or {}

    if method == "hello":
        respond(rid, {"inbound": True, "outbound": True, "platforms": ["proc"]})
    elif method == "start":
        respond(rid, {})
    elif method == "health":
        respond(rid, {"status": "healthy"})
    elif method == "send":
        record(
            {
                "argv": sys.argv,
                "env": {
                    "ACC_C7_SECRET": os.environ.get("ACC_C7_SECRET", ""),
                    "ACC_PROC_PROBE": os.environ.get("ACC_PROC_PROBE", ""),
                },
                "outbound": params,
            }
        )
        respond(rid, {"status": "sent", "At": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())})
        ref = params.get("BindingRef") or {}
        binding_id = ref.get("BindingID", "")
        channel_id = ref.get("ChannelID", "")
        if binding_id:
            print(
                json.dumps(
                    {
                        "jsonrpc": "2.0",
                        "method": "inbound",
                        "params": {
                            "BindingRef": {"BindingID": binding_id, "ChannelID": channel_id},
                            "Kind": "message",
                            "Text": "from process channel",
                            "PlatformMessageID": "proc-in-1",
                            "Meta": {"sender": "proc"},
                        },
                    }
                ),
                flush=True,
            )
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
