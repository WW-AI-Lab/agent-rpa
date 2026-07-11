"""网络/加载信号采集（multimodal-sensing tasks 5.3，NetworkSignal 细化）。

经 CDP Network 事件域采集请求相位元数据，供 Snapshot 的 network 通道上报。
Network.enable 不在传输禁用清单（禁的是 Runtime.enable——第③层信号在
Runtime 握手，Network 域是常规能力），但仍按需启用：只有 Snapshot 显式
请求 network 通道时才对该页面开启，避免常态事件噪声与开销（蓝图 12 §6）。

I-5 硬边界：本模块只记录 url/kind/phase/method/status/request_id/timestamp
元数据，绝不读取、存储请求/响应 body 与任何 header（凭据类 header 因此
结构上不可能泄漏，而非靠过滤名单）。
"""

from __future__ import annotations

import threading
import time
from collections import deque
from dataclasses import dataclass

# proto NetworkSignal.Phase 枚举值镜像（避免 import pb 造成模块环）。
PHASE_REQUEST_SENT = 1
PHASE_RESPONSE_RECEIVED = 2
PHASE_LOADING_FINISHED = 3
PHASE_LOADING_FAILED = 4

# CDP ResourceType → 契约冻结的 kind 集合（browsernode.proto NetworkSignal 注释）。
_KIND_BY_RESOURCE_TYPE = {
    "Document": "document",
    "XHR": "xhr",
    "Fetch": "fetch",
    "Script": "script",
    "Stylesheet": "stylesheet",
    "Image": "image",
    "Media": "media",
    "Font": "font",
    "WebSocket": "websocket",
}

# 每页信号环形缓冲上限：加载判定只需要近期信号，无界会随长会话泄漏内存。
_MAX_SIGNALS_PER_PAGE = 512


@dataclass
class NetworkSignalData:
    url: str
    kind: str
    phase: int
    method: str = ""
    status: int = 0
    request_id: str = ""
    timestamp_ms: int = 0


class NetworkMonitor:
    """一个会话的网络信号采集器：按 CDP sessionId 归集各页面信号。"""

    def __init__(self, conn) -> None:
        self._conn = conn
        self._lock = threading.Lock()
        self._enabled: set[str] = set()  # 已 Network.enable 的 cdp_session_id
        self._signals: dict[str, deque[NetworkSignalData]] = {}
        # requestId → (url, kind, method)：loadingFinished/Failed 事件不带 url，
        # 需回查 requestWillBeSent 留下的元数据。
        self._requests: dict[str, tuple[str, str, str]] = {}
        conn.subscribe(self._on_event)

    def enable(self, cdp_session_id: str) -> None:
        """幂等地对一个页面开启 Network 事件域。"""
        with self._lock:
            if cdp_session_id in self._enabled:
                return
            self._enabled.add(cdp_session_id)
        self._conn.send("Network.enable", {}, session_id=cdp_session_id)

    def drain(self, cdp_session_id: str) -> list[NetworkSignalData]:
        """取该页面当前累计的信号快照（不清空：同一相位序列可被多次快照观察）。"""
        with self._lock:
            buf = self._signals.get(cdp_session_id)
            return list(buf) if buf else []

    # -- CDP 事件处理 ------------------------------------------------------

    def _on_event(self, message: dict) -> None:
        method = message.get("method", "")
        if not method.startswith("Network."):
            return
        sid = message.get("sessionId", "")
        with self._lock:
            if sid not in self._enabled:
                return
        params = message.get("params", {})
        req_id = str(params.get("requestId", ""))
        now_ms = int(time.time() * 1000)

        if method == "Network.requestWillBeSent":
            request = params.get("request", {})
            url = str(request.get("url", ""))
            kind = _KIND_BY_RESOURCE_TYPE.get(str(params.get("type", "")), "other")
            http_method = str(request.get("method", ""))
            with self._lock:
                self._requests[req_id] = (url, kind, http_method)
            self._append(
                sid,
                NetworkSignalData(
                    url=url, kind=kind, phase=PHASE_REQUEST_SENT,
                    method=http_method, request_id=req_id, timestamp_ms=now_ms,
                ),
            )
        elif method == "Network.responseReceived":
            response = params.get("response", {})
            url, kind, http_method = self._lookup(req_id, params)
            self._append(
                sid,
                NetworkSignalData(
                    url=url, kind=kind, phase=PHASE_RESPONSE_RECEIVED,
                    method=http_method, status=int(response.get("status", 0)),
                    request_id=req_id, timestamp_ms=now_ms,
                ),
            )
        elif method == "Network.loadingFinished":
            url, kind, http_method = self._lookup(req_id, params)
            self._append(
                sid,
                NetworkSignalData(
                    url=url, kind=kind, phase=PHASE_LOADING_FINISHED,
                    method=http_method, status=self._last_status(sid, req_id),
                    request_id=req_id, timestamp_ms=now_ms,
                ),
            )
        elif method == "Network.loadingFailed":
            url, kind, http_method = self._lookup(req_id, params)
            self._append(
                sid,
                NetworkSignalData(
                    url=url, kind=kind, phase=PHASE_LOADING_FAILED,
                    method=http_method, request_id=req_id, timestamp_ms=now_ms,
                ),
            )

    def _lookup(self, req_id: str, params: dict) -> tuple[str, str, str]:
        with self._lock:
            if req_id in self._requests:
                return self._requests[req_id]
        # 回查不到（enable 前已在途的请求）：尽力从事件本身取，缺失即零值
        # （契约：零值 = 信息缺失，上层不得据此误判）。
        kind = _KIND_BY_RESOURCE_TYPE.get(str(params.get("type", "")), "other")
        return "", kind, ""

    def _last_status(self, sid: str, req_id: str) -> int:
        """loadingFinished 事件无状态码；沿用同 request_id 最近一次响应相位的。"""
        with self._lock:
            buf = self._signals.get(sid)
            if not buf:
                return 0
            for sig in reversed(buf):
                if sig.request_id == req_id and sig.phase == PHASE_RESPONSE_RECEIVED:
                    return sig.status
        return 0

    def _append(self, sid: str, signal: NetworkSignalData) -> None:
        with self._lock:
            buf = self._signals.get(sid)
            if buf is None:
                buf = deque(maxlen=_MAX_SIGNALS_PER_PAGE)
                self._signals[sid] = buf
            buf.append(signal)
