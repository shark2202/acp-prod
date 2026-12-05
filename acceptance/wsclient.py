"""Minimal RFC 6455 client used by the black-box WebSocket acceptance cases.

Standard library only: this module never imports ``internal/`` product code, so
a passing case is evidence about the shipped binary's wire behaviour.  It
implements only what the acceptance harness needs: an HTTP Upgrade handshake
with a bearer token and subprotocol, masked client text/ping/close frames, and
unmasked server frame decoding (including close frames).
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import socket
import struct
from typing import Any

GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
OP_TEXT = 0x1
OP_BINARY = 0x2
OP_CLOSE = 0x8
OP_PING = 0x9
OP_PONG = 0xA


class WSError(Exception):
    pass


class WSHandshakeError(WSError):
    def __init__(self, status: int, headers: dict[str, str], body: bytes):
        self.status = status
        self.headers = headers
        self.body = body
        super().__init__(f"ws handshake status={status} body={body[:300]!r}")


class WSConnectionClosed(WSError):
    def __init__(self, message: str = "connection closed"):
        super().__init__(message)


def accept_value(key: str) -> str:
    digest = hashlib.sha1((key + GUID).encode("ascii")).digest()
    return base64.b64encode(digest).decode("ascii")


class WSClient:
    def __init__(
        self,
        host: str,
        port: int,
        token: str,
        path: str = "/v1/ws",
        subprotocol: str | None = "acp.realtime.v1",
        timeout: float = 5.0,
        extra_headers: dict[str, str] | None = None,
    ):
        self.host = host
        self.port = port
        self.token = token
        self.path = path
        self.subprotocol = subprotocol
        self.timeout = timeout
        self.extra_headers = extra_headers or {}
        self.key = base64.b64encode(os.urandom(16)).decode("ascii")
        self.sock: socket.socket | None = None
        self.buf = b""
        self.status = 0
        self.response_headers: dict[str, str] = {}
        self.response_body = b""

    def connect(self) -> "WSClient":
        self.sock = socket.create_connection((self.host, self.port), timeout=self.timeout)
        self.sock.settimeout(self.timeout)
        lines = [
            f"GET {self.path} HTTP/1.1",
            f"Host: {self.host}:{self.port}",
            "Upgrade: websocket",
            "Connection: Upgrade",
            f"Sec-WebSocket-Key: {self.key}",
            "Sec-WebSocket-Version: 13",
        ]
        if self.subprotocol:
            lines.append(f"Sec-WebSocket-Protocol: {self.subprotocol}")
        if self.token:
            lines.append(f"Authorization: Bearer {self.token}")
        for name, value in self.extra_headers.items():
            lines.append(f"{name}: {value}")
        request = "\r\n".join(lines) + "\r\n\r\n"
        self.sock.sendall(request.encode("latin-1"))

        raw = self._read_until(b"\r\n\r\n")
        head, _, rest = raw.partition(b"\r\n\r\n")
        self.buf = rest
        head_lines = head.decode("latin-1").split("\r\n")
        status_parts = head_lines[0].split()
        self.status = int(status_parts[1]) if len(status_parts) > 1 else 0
        self.response_headers = {}
        for line in head_lines[1:]:
            name, sep, value = line.partition(":")
            if sep:
                self.response_headers[name.strip().lower()] = value.strip()
        if self.status != 101:
            # Error responses may be chunked or close-delimited; the status is
            # the contract, so collect whatever body is immediately available
            # instead of assuming a Content-Length.
            body = b""
            length = int(self.response_headers.get("content-length") or 0)
            if length:
                try:
                    body = self._recv_exact(length)
                except (socket.timeout, TimeoutError, WSConnectionClosed):
                    body = b""
            elif not self.response_headers.get("transfer-encoding"):
                try:
                    self.sock.settimeout(0.5)
                    while True:
                        chunk = self.sock.recv(4096)
                        if not chunk:
                            break
                        body += chunk
                except (socket.timeout, TimeoutError):
                    pass
            self.response_body = body
            raise WSHandshakeError(self.status, self.response_headers, body)
        if self.response_headers.get("sec-websocket-accept") != accept_value(self.key):
            raise WSError(
                "bad Sec-WebSocket-Accept: "
                f"{self.response_headers.get('sec-websocket-accept')!r} != {accept_value(self.key)!r}"
            )
        return self

    def _read_until(self, marker: bytes) -> bytes:
        assert self.sock is not None
        while marker not in self.buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise WSConnectionClosed("eof during handshake")
            self.buf += chunk
        idx = self.buf.index(marker) + len(marker)
        out, self.buf = self.buf[:idx], self.buf[idx:]
        return out

    def _recv_exact(self, n: int) -> bytes:
        assert self.sock is not None
        while len(self.buf) < n:
            chunk = self.sock.recv(max(4096, n - len(self.buf)))
            if not chunk:
                raise WSConnectionClosed("eof")
            self.buf += chunk
        out, self.buf = self.buf[:n], self.buf[n:]
        return out

    def send_frame(self, opcode: int, payload: bytes = b"") -> None:
        assert self.sock is not None
        header = bytearray([0x80 | opcode])
        n = len(payload)
        if n < 126:
            header.append(0x80 | n)
        elif n <= 0xFFFF:
            header.append(0x80 | 126)
            header += struct.pack(">H", n)
        else:
            header.append(0x80 | 127)
            header += struct.pack(">Q", n)
        key = os.urandom(4)
        header += key
        masked = bytes(b ^ key[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes(header) + masked)

    def send_json(self, value: Any) -> None:
        self.send_frame(OP_TEXT, json.dumps(value, separators=(",", ":")).encode("utf-8"))

    def send_ping(self, payload: bytes = b"probe") -> None:
        self.send_frame(OP_PING, payload)

    def send_close(self, code: int = 1000, reason: str = "") -> None:
        self.send_frame(OP_CLOSE, struct.pack(">H", code) + reason.encode("utf-8"))

    def read_frame(self) -> tuple[int, bytes]:
        assert self.sock is not None
        hdr = self._recv_exact(2)
        fin = hdr[0] & 0x80 != 0
        opcode = hdr[0] & 0x0F
        masked = hdr[1] & 0x80 != 0
        n = hdr[1] & 0x7F
        if n == 126:
            n = struct.unpack(">H", self._recv_exact(2))[0]
        elif n == 127:
            n = struct.unpack(">Q", self._recv_exact(8))[0]
        key = self._recv_exact(4) if masked else b""
        payload = self._recv_exact(n) if n else b""
        if masked:
            payload = bytes(b ^ key[i % 4] for i, b in enumerate(payload))
        if not fin:
            raise WSError("server sent a fragmented frame")
        return opcode, payload

    def read_json(self, timeout: float | None = None) -> dict[str, Any]:
        if timeout is not None and self.sock is not None:
            self.sock.settimeout(timeout)
        opcode, payload = self.read_frame()
        if opcode != OP_TEXT:
            raise WSError(f"expected text frame, got opcode={opcode} payload={payload[:200]!r}")
        try:
            return json.loads(payload.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise WSError(f"invalid JSON frame: {payload[:300]!r}") from exc

    def expect_no_frame(self, timeout: float = 0.5) -> bool:
        """Return True when no frame arrives within timeout (silence)."""
        assert self.sock is not None
        old = self.sock.gettimeout()
        self.sock.settimeout(timeout)
        try:
            opcode, payload = self.read_frame()
        except (socket.timeout, TimeoutError):
            return True
        except WSConnectionClosed:
            return True
        finally:
            self.sock.settimeout(old)
        raise WSError(f"unexpected frame opcode={opcode} payload={payload[:300]!r}")

    def close(self) -> None:
        if self.sock is not None:
            try:
                self.sock.close()
            finally:
                self.sock = None
