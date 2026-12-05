"""Loopback TCP proxy used to prove CLI ``events tail --follow`` resume.

The acceptance case needs a real transport break between the CLI and the
server.  This proxy forwards one SSE connection, can deliberately cut it after
the test has observed the rendered event, and holds the next client connection
until the test has generated events while the CLI was disconnected.  It never
inspects or rewrites product payloads beyond finding the ``: connected`` SSE
comment and the request target.
"""

from __future__ import annotations

import select
import socket
import threading
import time


class ResumeCutProxy:
    def __init__(self, upstream_host: str, upstream_port: int, hold_timeout: float = 20.0):
        self.upstream_host = upstream_host
        self.upstream_port = upstream_port
        self.hold_timeout = hold_timeout
        self._listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self._listener.bind(("127.0.0.1", 0))
        self._listener.listen(8)
        self.port = int(self._listener.getsockname()[1])
        self.requests: list[str] = []
        self.errors: list[str] = []
        self.first_ready = threading.Event()
        self.second_seen = threading.Event()
        self.release_second = threading.Event()
        self._stopped = threading.Event()
        self._lock = threading.Lock()
        self._pairs: list[tuple[socket.socket, socket.socket]] = []
        self._accepted = 0
        self._thread = threading.Thread(target=self._serve, daemon=True)

    def start(self) -> "ResumeCutProxy":
        self._thread.start()
        return self

    def _serve(self) -> None:
        while not self._stopped.is_set():
            try:
                client, _ = self._listener.accept()
            except OSError:
                return
            with self._lock:
                self._accepted += 1
                index = self._accepted
            threading.Thread(target=self._handle, args=(client, index), daemon=True).start()

    @staticmethod
    def _read_headers(sock: socket.socket) -> bytes:
        sock.settimeout(10)
        data = b""
        while b"\r\n\r\n" not in data:
            chunk = sock.recv(4096)
            if not chunk:
                return b""
            data += chunk
        return data

    def _handle(self, client: socket.socket, index: int) -> None:
        upstream: socket.socket | None = None
        try:
            header = self._read_headers(client)
            if not header:
                return
            first = header.split(b"\r\n", 1)[0].decode("latin-1", "replace").split()
            target = first[1] if len(first) > 1 else ""
            with self._lock:
                self.requests.append(target)
            if index >= 2:
                self.second_seen.set()
                if not self.release_second.wait(self.hold_timeout):
                    self.errors.append(f"connection {index}: release_second timed out")
                    return
            upstream = socket.create_connection((self.upstream_host, self.upstream_port), timeout=10)
            upstream.sendall(header)
            with self._lock:
                self._pairs.append((client, upstream))
            while not self._stopped.is_set():
                try:
                    ready, _, _ = select.select([client, upstream], [], [], 0.2)
                except (OSError, ValueError):
                    return
                for source in ready:
                    data = source.recv(65536)
                    if not data:
                        return
                    destination = upstream if source is client else client
                    destination.sendall(data)
                    if index == 1 and source is upstream and b": connected" in data:
                        self.first_ready.set()
        except OSError as exc:
            if not self._stopped.is_set():
                self.errors.append(f"connection {index}: {type(exc).__name__}: {exc}")
        finally:
            self._close_socket(client)
            if upstream is not None:
                self._close_socket(upstream)
            with self._lock:
                self._pairs = [(c, u) for (c, u) in self._pairs if c is not client]

    @staticmethod
    def _close_socket(sock: socket.socket) -> None:
        try:
            sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            sock.close()
        except OSError:
            pass

    def cut_current(self) -> None:
        with self._lock:
            pairs = list(self._pairs)
        for client, upstream in pairs:
            self._close_socket(client)
            self._close_socket(upstream)

    def stop(self) -> None:
        self._stopped.set()
        try:
            self._listener.close()
        except OSError:
            pass
        self.cut_current()
        self._thread.join(timeout=2)
        time.sleep(0.05)
