"""A minimal NATS client: enough of the protocol for CAP adapters.

Supports CONNECT with user/password or token, PUB/HPUB with headers,
SUB/UNSUB, request/reply with a per-connection inbox, server PINGs and TLS
(``tls://`` URLs or servers that require it). It has no dependencies beyond
the standard library. Message callbacks run on the reader thread, one at a
time, in arrival order.
"""

from __future__ import annotations

import itertools
import json
import os
import socket
import ssl
import threading
import urllib.parse
from dataclasses import dataclass, field
from typing import Callable, Dict, Optional


class NatsError(Exception):
    pass


class NoResponders(NatsError):
    pass


class Timeout(NatsError):
    pass


@dataclass
class Msg:
    subject: str
    reply: str
    data: bytes
    headers: Dict[str, str] = field(default_factory=dict)
    status: str = ""
    _conn: Optional["Connection"] = None

    def respond(self, data: bytes) -> None:
        if self.reply and self._conn is not None:
            self._conn.publish(self.reply, data)


def _encode_headers(headers: Dict[str, str]) -> bytes:
    lines = ["NATS/1.0"] + [f"{k}: {v}" for k, v in headers.items()]
    return ("\r\n".join(lines) + "\r\n\r\n").encode()


def _decode_headers(raw: bytes) -> tuple:
    text = raw.decode(errors="replace")
    lines = text.split("\r\n")
    status = lines[0][len("NATS/1.0"):].strip() if lines and lines[0].startswith("NATS/1.0") else ""
    headers = {}
    for line in lines[1:]:
        if ":" in line:
            k, v = line.split(":", 1)
            headers[k.strip()] = v.strip()
    return status, headers


class Connection:
    """One NATS connection. Use :func:`connect` to create it."""

    def __init__(self, url: str, user: str = "", password: str = "", token: str = "",
                 name: str = "traffic-cap", inbox_prefix: str = "_INBOX", timeout: float = 5.0):
        u = urllib.parse.urlparse(url if "://" in url else "nats://" + url)
        self._host = u.hostname or "127.0.0.1"
        self._port = u.port or 4222
        self._tls = u.scheme == "tls"
        self._user = user or urllib.parse.unquote(u.username or "")
        self._password = password or urllib.parse.unquote(u.password or "")
        self._token = token
        self._name = name
        self._timeout = timeout
        self._lock = threading.Lock()
        self._sids = itertools.count(1)
        self._subs: Dict[int, Callable[[Msg], None]] = {}
        self._inbox = f"{inbox_prefix}.{os.urandom(8).hex()}"
        self._pending: Dict[str, list] = {}
        self._pong = threading.Event()
        self._closed = threading.Event()
        self.error: Optional[Exception] = None
        self._open()

    # -- connection -------------------------------------------------------
    def _open(self) -> None:
        sock = socket.create_connection((self._host, self._port), timeout=self._timeout)
        self._sock = sock
        self._buf = b""
        info = json.loads(self._readline()[len("INFO "):])
        if self._tls or info.get("tls_required"):
            ctx = ssl.create_default_context()
            self._sock = ctx.wrap_socket(sock, server_hostname=self._host)
        opts = {"verbose": False, "pedantic": False, "lang": "python", "version": "traffic-cap-1",
                "protocol": 1, "headers": True, "no_responders": True, "name": self._name}
        if self._token:
            opts["auth_token"] = self._token
        elif self._user:
            opts["user"], opts["pass"] = self._user, self._password
        self._send(b"CONNECT " + json.dumps(opts).encode() + b"\r\nPING\r\n")
        while True:
            line = self._readline()
            if line == "PONG":
                break
            if line.startswith("-ERR"):
                raise NatsError(line[5:].strip().strip("'"))
            if line == "PING":
                self._send(b"PONG\r\n")
        self._sock.settimeout(None)
        self.subscribe(self._inbox + ".*", self._on_reply)
        self._reader = threading.Thread(target=self._read_loop, name="nats-reader", daemon=True)
        self._reader.start()

    def close(self) -> None:
        self._closed.set()
        try:
            self._sock.close()
        except OSError:
            pass

    @property
    def closed(self) -> bool:
        return self._closed.is_set()

    def _send(self, data: bytes) -> None:
        with self._lock:
            self._sock.sendall(data)

    def _fill(self) -> None:
        chunk = self._sock.recv(65536)
        if not chunk:
            raise NatsError("connection closed by server")
        self._buf += chunk

    def _readline(self) -> str:
        while b"\r\n" not in self._buf:
            self._fill()
        line, self._buf = self._buf.split(b"\r\n", 1)
        return line.decode()

    def _readn(self, n: int) -> bytes:
        while len(self._buf) < n + 2:
            self._fill()
        data, self._buf = self._buf[:n], self._buf[n + 2:]
        return data

    def _read_loop(self) -> None:
        try:
            while not self._closed.is_set():
                line = self._readline()
                if line.startswith("MSG "):
                    parts = line.split(" ")
                    subject, sid = parts[1], int(parts[2])
                    reply = parts[3] if len(parts) == 5 else ""
                    data = self._readn(int(parts[-1]))
                    self._deliver(sid, Msg(subject, reply, data, _conn=self))
                elif line.startswith("HMSG "):
                    parts = line.split(" ")
                    subject, sid = parts[1], int(parts[2])
                    reply = parts[3] if len(parts) == 6 else ""
                    hlen, total = int(parts[-2]), int(parts[-1])
                    raw = self._readn(total)
                    status, headers = _decode_headers(raw[:hlen])
                    self._deliver(sid, Msg(subject, reply, raw[hlen:], headers, status, _conn=self))
                elif line == "PING":
                    self._send(b"PONG\r\n")
                elif line == "PONG":
                    self._pong.set()
                elif line.startswith("-ERR"):
                    err = line[5:].strip().strip("'")
                    if "permissions violation" not in err.lower():
                        raise NatsError(err)
                    self.error = NatsError(err)
        except (OSError, NatsError) as e:
            if not self._closed.is_set():
                self.error = e
                self._closed.set()

    def _deliver(self, sid: int, msg: Msg) -> None:
        cb = self._subs.get(sid)
        if cb is not None:
            try:
                cb(msg)
            except Exception as e:  # a failing handler must not kill the reader
                self.error = e

    # -- messaging --------------------------------------------------------
    def publish(self, subject: str, data: bytes, reply: str = "", headers: Optional[Dict[str, str]] = None) -> None:
        r = (" " + reply) if reply else ""
        if headers:
            h = _encode_headers(headers)
            self._send(f"HPUB {subject}{r} {len(h)} {len(h) + len(data)}\r\n".encode() + h + data + b"\r\n")
        else:
            self._send(f"PUB {subject}{r} {len(data)}\r\n".encode() + data + b"\r\n")

    def subscribe(self, subject: str, callback: Callable[[Msg], None]) -> int:
        sid = next(self._sids)
        self._subs[sid] = callback
        self._send(f"SUB {subject} {sid}\r\n".encode())
        return sid

    def unsubscribe(self, sid: int) -> None:
        self._subs.pop(sid, None)
        self._send(f"UNSUB {sid}\r\n".encode())

    def _on_reply(self, msg: Msg) -> None:
        slot = self._pending.get(msg.subject)
        if slot is not None:
            slot.append(msg)
            slot[0].set()

    def request(self, subject: str, data: bytes, timeout: float = 5.0,
                headers: Optional[Dict[str, str]] = None) -> Msg:
        reply = f"{self._inbox}.{os.urandom(6).hex()}"
        ev = threading.Event()
        self._pending[reply] = [ev]
        try:
            self.publish(subject, data, reply=reply, headers=headers)
            if not ev.wait(timeout):
                raise Timeout(f"no reply from {subject} within {timeout}s")
            msg = self._pending[reply][1]
        finally:
            self._pending.pop(reply, None)
        if msg.status.startswith("503"):
            raise NoResponders(f"no responders on {subject}")
        return msg

    def flush(self, timeout: float = 5.0) -> None:
        self._pong.clear()
        self._send(b"PING\r\n")
        if not self._pong.wait(timeout):
            raise Timeout("flush timed out")


def connect(url: str = "nats://127.0.0.1:4222", **kwargs) -> Connection:
    return Connection(url, **kwargs)
