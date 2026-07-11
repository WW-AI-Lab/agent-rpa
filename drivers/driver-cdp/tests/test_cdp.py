"""CDP-over-pipe 客户端单测（tasks 2.2）。

用 os.pipe 搭一个内存 CDP 对端，无需真实 Chrome 即可验证：
- 编解码 / 命令-响应多路复用 / 事件分发 / 错误传播 / 超时；
- **禁止 Runtime.enable**：命中即抛 CDPProtocolViolation 且不进入 method_log。
"""

from __future__ import annotations

import json
import os
import threading

import pytest

from driver_cdp.cdp import CDPConnection
from driver_cdp.errors import CDPError, CDPProtocolViolation


class _FakePeer:
    """模拟 Chrome CDP 端：读驱动命令，按 handler 回响应/事件。"""

    def __init__(self):
        # driver 读 <- peer 写
        self.driver_read_fd, self.peer_write_fd = os.pipe()
        # driver 写 -> peer 读
        self.peer_read_fd, self.driver_write_fd = os.pipe()
        self._reader = os.fdopen(self.peer_read_fd, "rb", buffering=0)
        self._writer = os.fdopen(self.peer_write_fd, "wb", buffering=0)
        self.received: list[dict] = []
        self._responder = None
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._loop, daemon=True)

    def set_responder(self, fn):
        self._responder = fn

    def start(self):
        self._thread.start()

    def _emit(self, message: dict):
        self._writer.write(json.dumps(message).encode("utf-8") + b"\x00")
        self._writer.flush()

    def _loop(self):
        buf = bytearray()
        while not self._stop.is_set():
            try:
                chunk = self._reader.read(65536)
            except (ValueError, OSError):
                break
            if not chunk:
                break
            buf.extend(chunk)
            while True:
                idx = buf.find(b"\x00")
                if idx < 0:
                    break
                raw = bytes(buf[:idx])
                del buf[: idx + 1]
                msg = json.loads(raw.decode("utf-8"))
                self.received.append(msg)
                if self._responder:
                    for out in self._responder(msg):
                        self._emit(out)

    def make_connection(self) -> CDPConnection:
        reader = os.fdopen(self.driver_read_fd, "rb", buffering=0)
        writer = os.fdopen(self.driver_write_fd, "wb", buffering=0)
        return CDPConnection(reader, writer)

    def close(self):
        self._stop.set()
        for s in (self._reader, self._writer):
            try:
                s.close()
            except OSError:
                pass


def test_runtime_enable_forbidden_and_not_logged():
    peer = _FakePeer()
    peer.start()
    conn = peer.make_connection()
    try:
        with pytest.raises(CDPProtocolViolation):
            conn.send("Runtime.enable")
        assert "Runtime.enable" not in conn.method_log
        assert conn.called_runtime_enable() is False
    finally:
        conn.close()
        peer.close()


def test_command_response_roundtrip_and_method_log():
    peer = _FakePeer()

    def responder(msg):
        return [{"id": msg["id"], "result": {"echo": msg["method"]}}]

    peer.set_responder(responder)
    peer.start()
    conn = peer.make_connection()
    try:
        result = conn.send("Page.navigate", {"url": "about:blank"})
        assert result == {"echo": "Page.navigate"}
        assert conn.method_log == ["Page.navigate"]
        # sessionId 可选传递
        result2 = conn.send("Runtime.evaluate", {"expression": "1+1"}, session_id="S1")
        assert result2 == {"echo": "Runtime.evaluate"}
        assert peer.received[-1].get("sessionId") == "S1"
    finally:
        conn.close()
        peer.close()


def test_error_propagation():
    peer = _FakePeer()

    def responder(msg):
        return [{"id": msg["id"], "error": {"code": -32000, "message": "boom"}}]

    peer.set_responder(responder)
    peer.start()
    conn = peer.make_connection()
    try:
        with pytest.raises(CDPError) as ei:
            conn.send("Page.navigate", {"url": "x"})
        assert "boom" in str(ei.value)
    finally:
        conn.close()
        peer.close()


def test_event_dispatch():
    peer = _FakePeer()
    got: list[dict] = []

    def responder(msg):
        # 回响应，并附带一个无 id 的事件。
        return [
            {"method": "Page.loadEventFired", "params": {"timestamp": 1}},
            {"id": msg["id"], "result": {}},
        ]

    peer.set_responder(responder)
    peer.start()
    conn = peer.make_connection()
    conn.subscribe(lambda m: got.append(m))
    try:
        conn.send("Page.enable")
        # 事件在响应前发出，send 返回时事件应已被分发。
        assert any(e.get("method") == "Page.loadEventFired" for e in got)
    finally:
        conn.close()
        peer.close()


def test_timeout_when_no_response():
    peer = _FakePeer()
    peer.set_responder(lambda msg: [])  # 永不回应
    peer.start()
    conn = peer.make_connection()
    try:
        with pytest.raises(CDPError):
            conn.send("Page.navigate", {"url": "x"}, timeout=0.3)
    finally:
        conn.close()
        peer.close()
