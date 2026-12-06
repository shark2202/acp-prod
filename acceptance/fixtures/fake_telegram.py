"""Local fake Telegram Bot API for acceptance ACC-91.

It is a real HTTP server, not an in-process mock of the channel module: the
product spawns cmd/telegram-channel as a process plugin, the connector calls
getUpdates/sendMessage over HTTP, and this server records the outbound body and
queues an inbound message for the connector.  It deliberately does not talk to
api.telegram.org; real-vendor E2E remains a credential-gated gap.
"""

from __future__ import annotations

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class FakeTelegram:
    def __init__(self, token: str) -> None:
        self.token = token
        self._lock = threading.Lock()
        self._sends: list[dict] = []
        self._updates: list[dict] = []
        self._next_update = 1
        self._server: ThreadingHTTPServer | None = None
        self._thread: threading.Thread | None = None

    @property
    def url(self) -> str:
        if self._server is None:
            raise RuntimeError("fake Telegram is not started")
        host, port = self._server.server_address[:2]
        return f"http://{host}:{port}"

    def start(self) -> None:
        owner = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, format: str, *args) -> None:  # noqa: A002
                pass

            def _json(self, status: int, payload: dict) -> None:
                raw = json.dumps(payload).encode("utf-8")
                try:
                    self.send_response(status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(raw)))
                    self.end_headers()
                    self.wfile.write(raw)
                except (BrokenPipeError, ConnectionResetError):
                    pass

            def do_POST(self) -> None:  # noqa: N802
                prefix = f"/bot{owner.token}/"
                if not self.path.startswith(prefix):
                    self._json(404, {"ok": False, "error_code": 404, "description": "unknown bot"})
                    return
                method = self.path[len(prefix) :]
                length = int(self.headers.get("Content-Length") or "0")
                raw = self.rfile.read(length) if length else b"{}"
                try:
                    body = json.loads(raw or b"{}")
                except json.JSONDecodeError:
                    self._json(400, {"ok": False, "error_code": 400, "description": "bad json"})
                    return

                if method == "getUpdates":
                    with owner._lock:
                        updates = owner._updates
                        owner._updates = []
                    self._json(200, {"ok": True, "result": updates})
                    return

                if method == "sendMessage":
                    with owner._lock:
                        owner._sends.append(body)
                        update_id = owner._next_update
                        owner._next_update += 1
                        chat_id = body.get("chat_id")
                        try:
                            chat_id_value = int(chat_id)
                        except (TypeError, ValueError):
                            chat_id_value = chat_id
                        owner._updates.append(
                            {
                                "update_id": update_id,
                                "message": {
                                    "message_id": 900 + update_id,
                                    "date": 1700000000 + update_id,
                                    "text": "reply from telegram",
                                    "chat": {"id": chat_id_value, "type": "private"},
                                    "from": {"id": 7, "username": "alice", "first_name": "Alice"},
                                },
                            }
                        )
                    self._json(
                        200,
                        {
                            "ok": True,
                            "result": {
                                "message_id": 55,
                                "date": 1700000000,
                                "chat": {"id": chat_id_value},
                            },
                        },
                    )
                    return

                self._json(404, {"ok": False, "error_code": 404, "description": "unknown method"})

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._server.daemon_threads = True
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    def stop(self) -> None:
        if self._server is not None:
            self._server.shutdown()
            self._server.server_close()
            self._server = None
        if self._thread is not None:
            self._thread.join(timeout=5)
            self._thread = None

    def sends(self) -> list[dict]:
        with self._lock:
            return [dict(x) for x in self._sends]
