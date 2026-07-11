"""裸 CDP over pipe 客户端（传输核心，对应 tasks 2.1/2.2）。

设计要点（守 spec `driver-cdp`）：
- 帧走 pipe 文件描述符，JSON 消息以 `\\0` 分隔，与 Chrome `--remote-debugging-pipe` 一致；
- **SHALL NOT 调用 `Runtime.enable`**：`send()` 硬性拦截该方法并抛 CDPProtocolViolation，
  把不变量前移到传输层而非仅靠测试（对应 design "以方法记录 + 断言防回归"）；
- 全程记录已发出的 CDP 方法（`method_log`），供 SelfCheck 与回归断言消费；
- 传输 reader/writer 可注入：真实 Chrome 用 pipe fd，单测用内存/os.pipe，无需真实浏览器。
"""

from __future__ import annotations

import json
import threading
from concurrent.futures import Future
from typing import BinaryIO, Callable

from .errors import CDPError, CDPProtocolViolation

# 传输层禁用清单：这些方法的握手形状是第③层自动化协议层强信号（design §Decisions D-脚本执行）。
# 需要执行脚本时走带显式 contextId 的 Runtime.evaluate 或 addScriptToEvaluateOnNewDocument。
_FORBIDDEN_METHODS = frozenset({"Runtime.enable"})

_MESSAGE_DELIMITER = b"\x00"


class CDPConnection:
    """一条 CDP 管道连接：JSON-over-pipe 编解码 + 命令/事件多路复用。

    reader/writer 为二进制流；真实场景是 Chrome 的 pipe fd，测试可注入 os.pipe 对端。
    """

    def __init__(self, reader: BinaryIO, writer: BinaryIO) -> None:
        self._reader = reader
        self._writer = writer
        self._write_lock = threading.Lock()
        self._id_lock = threading.Lock()
        self._next_id = 0
        self._pending: dict[int, Future] = {}
        self._event_subscribers: list[Callable[[dict], None]] = []
        self._closed = threading.Event()
        # method_log 记录本连接生命周期内发出的全部 CDP 方法，供"无 Runtime.enable"断言。
        self.method_log: list[str] = []
        self._reader_thread = threading.Thread(
            target=self._read_loop, name="cdp-reader", daemon=True
        )
        self._reader_thread.start()

    def subscribe(self, handler: Callable[[dict], None]) -> None:
        """订阅 CDP 事件（无 id 的消息）。"""
        self._event_subscribers.append(handler)

    def _allocate_id(self) -> int:
        with self._id_lock:
            self._next_id += 1
            return self._next_id

    def send(
        self,
        method: str,
        params: dict | None = None,
        session_id: str | None = None,
        timeout: float = 30.0,
    ) -> dict:
        """发送一条 CDP 命令并等待结果。

        method 命中禁用清单时抛 CDPProtocolViolation（守"无 Runtime.enable"）。
        """
        if method in _FORBIDDEN_METHODS:
            raise CDPProtocolViolation(
                f"CDP 方法 {method!r} 被 T2 传输禁用：其握手形状是第③层强信号"
            )
        if self._closed.is_set():
            raise CDPError("CDP 连接已关闭")

        cmd_id = self._allocate_id()
        message: dict = {"id": cmd_id, "method": method}
        if params is not None:
            message["params"] = params
        if session_id is not None:
            message["sessionId"] = session_id

        future: Future = Future()
        self._pending[cmd_id] = future
        self.method_log.append(method)

        payload = json.dumps(message, separators=(",", ":")).encode("utf-8") + _MESSAGE_DELIMITER
        with self._write_lock:
            self._writer.write(payload)
            self._writer.flush()

        try:
            result = future.result(timeout=timeout)
        except TimeoutError as exc:
            self._pending.pop(cmd_id, None)
            raise CDPError(f"CDP 命令 {method!r} 超时（{timeout}s）") from exc
        return result

    def _read_loop(self) -> None:
        buffer = bytearray()
        while not self._closed.is_set():
            try:
                chunk = self._reader.read(65536)
            except (ValueError, OSError):
                break
            if not chunk:
                break
            buffer.extend(chunk)
            while True:
                idx = buffer.find(_MESSAGE_DELIMITER)
                if idx < 0:
                    break
                raw = bytes(buffer[:idx])
                del buffer[: idx + 1]
                if raw:
                    self._dispatch(raw)
        self._fail_pending(CDPError("CDP 连接读循环结束"))

    def _dispatch(self, raw: bytes) -> None:
        try:
            message = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError):
            return
        msg_id = message.get("id")
        if msg_id is not None:
            future = self._pending.pop(msg_id, None)
            if future is None or future.done():
                return
            if "error" in message:
                err = message["error"]
                future.set_exception(
                    CDPError(f"CDP 错误 {err.get('code')}: {err.get('message')}")
                )
            else:
                future.set_result(message.get("result", {}))
            return
        # 无 id → 事件
        for handler in list(self._event_subscribers):
            try:
                handler(message)
            except Exception:
                # 事件订阅者不得拖垮读循环。
                pass

    def _fail_pending(self, exc: Exception) -> None:
        for cmd_id, future in list(self._pending.items()):
            if not future.done():
                future.set_exception(exc)
            self._pending.pop(cmd_id, None)

    def close(self) -> None:
        if self._closed.is_set():
            return
        self._closed.set()
        for stream in (self._reader, self._writer):
            try:
                stream.close()
            except OSError:
                pass
        self._fail_pending(CDPError("CDP 连接已关闭"))

    def called_runtime_enable(self) -> bool:
        """会话生命周期内是否出现过 Runtime.enable（应恒为 False）。"""
        return "Runtime.enable" in self.method_log
