"""导航与感知原语（tasks 3.2 + multimodal-sensing tasks 5.2/5.3）。

全部经 session 的"无 Runtime.enable"求值路径实现。Snapshot 在单次 JS 求值
（渲染进程单线程 = 布局不会中途变化的稳定窗口）内同时取 AX 子树、DOM 摘要
与 devicePixelRatio，紧随其后截图，保证多模态同一时刻、同一 DPR 对齐。

通道选择（SnapshotRequest.channels）：未设置 = 既有语义（AX+截图）；设置时
AX 恒必含，截图/DOM 摘要/OCR/网络按请求裁剪。OCR 只对 ocr_regions 局部执行
（禁止整页，蓝图 12 §6）；OCR 需要像素但未请求截图通道时，内部截图仅用于
识别、不进返回（"只返回所请求的通道"）。

dom_summary 展平约定（与控制面融合原语、fake 驱动共享的格式契约）：
- 可交互元素行：缩进 + `[ref=N] tag="button" id="submit" ...`（key="value" 对，
  绝不含 value 属性——输入框值可能是机密，结构上排除而非过滤，I-5）；
- shadow 边界：`#shadow-root host="<tag#id>" frame="<chain>"` / `#end-shadow-root`；
- iframe 边界：`#iframe src="..." frame="<chain>"` / `#end-iframe`，
  受限（跨源）iframe 标注 ` UNREACHABLE` 而非静默省略；
- frame 归属链形如 `main>iframe#pay`，随嵌套加深。
"""

from __future__ import annotations

import base64
import hashlib
import json
import math
import os
import re
import tempfile
import threading
import time
from dataclasses import dataclass, field
from typing import Any

from . import ocr as ocr_mod
from .netmon import NetworkSignalData
from .session import Page, Session


@dataclass
class AxNodeData:
    ref_id: int
    role: str
    name: str
    box: tuple[float, float, float, float]  # x, y, width, height
    snapshot_id: str = ""
    epoch: int = 0
    visible: bool = False
    occluded: bool = False
    in_viewport: bool = False
    disabled: bool = False
    actionable: bool = False
    modal_depth: int = 0
    source_channels: list[int] = field(default_factory=lambda: [1])


@dataclass(frozen=True)
class ChannelStatusData:
    channel: int
    availability: str
    error_code: str = ""
    payload_hash: str = ""
    snapshot_id: str = ""
    epoch: int = 0


@dataclass(frozen=True)
class ModalSignalData:
    signal_id: str
    box: tuple[float, float, float, float]
    depth: int
    visible: bool
    global_modal: bool
    login: bool
    challenge: bool


@dataclass(frozen=True)
class RawPageSignalData:
    """Driver 只产出可复核原始信号；是否阻断由 sensing 聚合决定。"""

    kind: str
    reason: str
    box: tuple[float, float, float, float] = (0.0, 0.0, 0.0, 0.0)
    evidence_channels: tuple[int, ...] = (1, 3)


@dataclass
class PageStateData:
    status: str = "unknown"
    snapshot_id: str = ""
    epoch: int = 0
    url: str = ""
    title: str = ""
    document_identity: str = ""
    captured_at_ms: int = 0
    channels: list[ChannelStatusData] = field(default_factory=list)
    modals: list[ModalSignalData] = field(default_factory=list)
    raw_signals: list[RawPageSignalData] = field(default_factory=list)
    degraded: bool = False


@dataclass
class SnapshotData:
    nodes: list[AxNodeData] = field(default_factory=list)
    screenshot_png: bytes = b""
    dpr: float = 1.0
    dom_summary: str | None = None
    ocr: list[ocr_mod.OcrSpanData] = field(default_factory=list)
    network: list[NetworkSignalData] = field(default_factory=list)
    page_state: PageStateData = field(default_factory=PageStateData)


@dataclass(frozen=True)
class ExtractionDiagnosticData:
    code: str
    field_path: str
    message: str


@dataclass(frozen=True)
class FieldProvenanceData:
    field_path: str
    source_locator: str
    ref_id: int
    source_channel: int
    source_kind: str
    attribute: str
    conversion: str
    snapshot_id: str
    epoch: int


@dataclass
class ExtractionResult:
    data: Any = None
    status: str = "failed"
    diagnostics: list[ExtractionDiagnosticData] = field(default_factory=list)
    provenance: list[FieldProvenanceData] = field(default_factory=list)
    page_state: PageStateData = field(default_factory=PageStateData)

    def data_json(self) -> str:
        """返回实际结果；失败时是 JSON null，绝不回显输入 schema。"""
        return json.dumps(self.data, ensure_ascii=False, separators=(",", ":"))


# waitPolicy.until 枚举（proto WaitPolicy.Until）。
_UNTIL_UNSPECIFIED = 0
_UNTIL_LOAD = 1
_UNTIL_DOMCONTENTLOADED = 2
_UNTIL_NETWORKIDLE = 3

# SnapshotChannel 枚举值镜像（proto SnapshotChannel）。
CH_AX_TREE = 1
CH_SCREENSHOT = 2
CH_DOM_SUMMARY = 3
CH_OCR = 4
CH_NETWORK = 5

# Python 内部稳定状态码；server.py 只负责映射到冻结 proto 枚举。
CHANNEL_AVAILABLE = "available"
CHANNEL_NOT_REQUESTED = "not_requested"
CHANNEL_UNSUPPORTED = "unsupported"
CHANNEL_ERROR = "error"
CHANNEL_UNSTABLE = "unstable"

PAGE_READY = "ready"
PAGE_DEGRADED = "degraded"
PAGE_UNSTABLE = "unstable"

EXTRACTION_SUCCEEDED = "succeeded"
EXTRACTION_PARTIAL = "partial"
EXTRACTION_FAILED = "failed"

DIAG_REQUIRED_FIELD_MISSING = "required_field_missing"
DIAG_TYPE_CONVERSION_FAILED = "type_conversion_failed"
DIAG_SCHEMA_UNSUPPORTED = "schema_unsupported"
DIAG_DOM_MISSING = "dom_missing"
DIAG_SNAPSHOT_UNSTABLE = "snapshot_unstable"
DIAG_STALE_SNAPSHOT = "stale_snapshot"
DIAG_SIZE_LIMIT = "size_limit"

SOURCE_TEXT = "text"
SOURCE_ATTRIBUTE = "attribute"

_KNOWN_CHANNELS = (CH_AX_TREE, CH_SCREENSHOT, CH_DOM_SUMMARY, CH_OCR, CH_NETWORK)
_MAX_CAPTURE_ATTEMPTS = 2
_MAX_SCHEMA_BYTES = 64 * 1024
_MAX_SCHEMA_DEPTH = 8
_MAX_SCHEMA_FIELDS = 128
_MAX_SELECTOR_LENGTH = 1024
_MAX_REGEX_LENGTH = 256
_STATE_INIT_LOCK = threading.Lock()


@dataclass
class _PageEpochState:
    epoch: int = 0
    document_identity: str = ""
    navigation_pending: bool = False
    capture_seq: int = 0
    last_snapshot_id: str = ""


def _session_lock(session: Session) -> threading.RLock:
    lock = getattr(session, "_praxis_perception_lock", None)
    if lock is not None:
        return lock
    with _STATE_INIT_LOCK:
        lock = getattr(session, "_praxis_perception_lock", None)
        if lock is None:
            lock = threading.RLock()
            setattr(session, "_praxis_perception_lock", lock)
    return lock


def _page_epoch_state(session: Session, page: Page) -> _PageEpochState:
    states = getattr(session, "_praxis_perception_states", None)
    if states is None:
        states = {}
        setattr(session, "_praxis_perception_states", states)
    state = states.get(page.id)
    if state is None:
        state = _PageEpochState()
        states[page.id] = state
    return state


def navigate(
    session: Session,
    page: Page | None,
    url: str,
    until: int = _UNTIL_LOAD,
    timeout_ms: int = 30000,
) -> Page:
    """导航到 url；page 为空时新建标签页。返回目标 Page。"""
    if page is None:
        page = session.create_page(url="about:blank")
    # 与 snapshot 串行：导航提交后先递增 driver 权威 epoch，再等待新文档就绪。
    # snapshot 因而不会在导航中途把旧/新文档拼在一起。
    with _session_lock(session):
        response = session.conn.send(
            "Page.navigate", {"url": url}, session_id=page.cdp_session_id
        )
        if response.get("errorText"):
            from .errors import DriverError

            raise DriverError(f"导航失败: {response['errorText']}")
        state = _page_epoch_state(session, page)
        state.epoch = max(1, state.epoch + 1)
        state.navigation_pending = True
        state.last_snapshot_id = ""
        _wait_ready(session, page, until, timeout_ms)
    return page


def _wait_ready(session: Session, page: Page, until: int, timeout_ms: int) -> None:
    """轮询 document.readyState 达成 waitPolicy（不启用 Page 事件域，避免噪声）。"""
    if until == _UNTIL_DOMCONTENTLOADED:
        wanted = {"interactive", "complete"}
    else:
        wanted = {"complete"}
    deadline = time.monotonic() + max(0.1, timeout_ms / 1000.0)
    while time.monotonic() < deadline:
        try:
            state = session.eval_value(page, "document.readyState")
        except Exception:
            state = None
        if state in wanted:
            break
        time.sleep(0.05)
    # NETWORKIDLE：无事件域时用短暂静默近似（保底）。
    if until == _UNTIL_NETWORKIDLE:
        time.sleep(0.3)


def _ensure_netmon(session: Session):
    """惰性挂载会话级网络监视器（只在 network 通道被请求时创建）。"""
    mon = getattr(session, "praxis_netmon", None)
    if mon is None:
        from .netmon import NetworkMonitor

        mon = NetworkMonitor(session.conn)
        session.praxis_netmon = mon  # type: ignore[attr-defined]
    return mon


def _stable_json(value: Any) -> bytes:
    return json.dumps(
        value, ensure_ascii=False, sort_keys=True, separators=(",", ":"), default=str
    ).encode("utf-8")


def _payload_hash(value: Any) -> str:
    payload = value if isinstance(value, bytes) else _stable_json(value)
    return hashlib.sha256(payload).hexdigest()


def _document_identity(session: Session, page: Page, token: str) -> str:
    """将浏览器文档 token 变成不透明、非机密 identity。"""
    raw = f"{getattr(session, 'id', 'session')}\0{page.id}\0{token}"
    return "doc-" + hashlib.sha256(raw.encode("utf-8")).hexdigest()[:24]


def _identity_from_raw(session: Session, page: Page, raw: Any) -> str:
    if not isinstance(raw, dict):
        return ""
    token = str(raw.get("documentToken") or raw.get("document_identity") or "")
    # 老的离线 fixture 没有 token；page id 仅用于兼容测试，真实 JS 总会返回 token。
    if not token and ("nodes" in raw or "dom" in raw):
        token = f"legacy-fixture:{page.id}"
    return _document_identity(session, page, token) if token else ""


def _align_epoch(state: _PageEpochState, identity: str) -> int:
    if not identity:
        state.epoch = max(1, state.epoch)
        return state.epoch
    replaced = bool(state.document_identity and identity != state.document_identity)
    if not state.document_identity:
        state.epoch = max(1, state.epoch)
    elif replaced and not state.navigation_pending:
        state.epoch += 1
    if replaced:
        state.last_snapshot_id = ""
    state.document_identity = identity
    state.navigation_pending = False
    return state.epoch


def _new_snapshot_id(
    session: Session, page: Page, state: _PageEpochState, captured_at_ms: int
) -> str:
    state.capture_seq += 1
    raw = (
        f"{getattr(session, 'id', 'session')}\0{page.id}\0{state.epoch}\0"
        f"{state.capture_seq}\0{captured_at_ms}"
    )
    return "snap-" + hashlib.sha256(raw.encode("utf-8")).hexdigest()[:24]


def _box(value: Any) -> tuple[float, float, float, float]:
    if not isinstance(value, dict):
        return (0.0, 0.0, 0.0, 0.0)
    return (
        float(value.get("x", 0.0) or 0.0),
        float(value.get("y", 0.0) or 0.0),
        float(value.get("width", 0.0) or 0.0),
        float(value.get("height", 0.0) or 0.0),
    )


def _channel_statuses(
    requested: set[int],
    results: dict[int, tuple[str, str, str]],
    snapshot_id: str,
    epoch: int,
) -> list[ChannelStatusData]:
    channels = list(_KNOWN_CHANNELS)
    channels.extend(sorted(ch for ch in requested if ch not in _KNOWN_CHANNELS))
    statuses: list[ChannelStatusData] = []
    for channel in channels:
        if channel in results:
            availability, error_code, payload_hash = results[channel]
        elif channel in requested:
            availability, error_code, payload_hash = (
                CHANNEL_UNSUPPORTED,
                "channel_unsupported",
                "",
            )
        else:
            availability, error_code, payload_hash = CHANNEL_NOT_REQUESTED, "", ""
        statuses.append(
            ChannelStatusData(
                channel=channel,
                availability=availability,
                error_code=error_code,
                payload_hash=payload_hash,
                snapshot_id=snapshot_id,
                epoch=epoch,
            )
        )
    return statuses


def _raw_page_facts(raw: dict) -> tuple[list[ModalSignalData], list[RawPageSignalData]]:
    modals: list[ModalSignalData] = []
    for item in raw.get("modals", []):
        if not isinstance(item, dict):
            continue
        modals.append(
            ModalSignalData(
                signal_id=str(item.get("id", "")),
                box=_box(item),
                depth=max(0, int(item.get("depth", 0) or 0)),
                visible=bool(item.get("visible", False)),
                global_modal=bool(item.get("global", False)),
                login=bool(item.get("login", False)),
                challenge=bool(item.get("challenge", False)),
            )
        )
    signals: list[RawPageSignalData] = []
    for item in raw.get("signals", []):
        if not isinstance(item, dict):
            continue
        channels = item.get("channels", [CH_AX_TREE, CH_DOM_SUMMARY])
        signals.append(
            RawPageSignalData(
                kind=str(item.get("kind", "unknown")),
                reason=str(item.get("reason", "generic_marker")),
                box=_box(item),
                evidence_channels=tuple(int(ch) for ch in channels),
            )
        )
    return modals, signals


def _unstable_snapshot(
    session: Session,
    page: Page,
    state: _PageEpochState,
    requested: set[int],
    raw: Any,
    reason: str,
) -> SnapshotData:
    captured_at_ms = int(time.time() * 1000)
    snapshot_id = _new_snapshot_id(session, page, state, captured_at_ms)
    results = {
        channel: (CHANNEL_UNSTABLE, "snapshot_unstable", "") for channel in requested
    }
    page_state = PageStateData(
        status=PAGE_UNSTABLE,
        snapshot_id=snapshot_id,
        epoch=max(1, state.epoch),
        url=str(raw.get("url", "")) if isinstance(raw, dict) else "",
        title=str(raw.get("title", "")) if isinstance(raw, dict) else "",
        document_identity=state.document_identity,
        captured_at_ms=captured_at_ms,
        channels=_channel_statuses(requested, results, snapshot_id, max(1, state.epoch)),
        raw_signals=[
            RawPageSignalData(
                kind="document_replaced",
                reason=reason,
                evidence_channels=tuple(sorted(requested)),
            )
        ],
        degraded=True,
    )
    state.last_snapshot_id = ""
    return SnapshotData(page_state=page_state)


def _error_snapshot(
    session: Session,
    page: Page,
    state: _PageEpochState,
    requested: set[int],
    error_code: str,
) -> SnapshotData:
    captured_at_ms = int(time.time() * 1000)
    state.epoch = max(1, state.epoch)
    snapshot_id = _new_snapshot_id(session, page, state, captured_at_ms)
    results = {channel: (CHANNEL_ERROR, error_code, "") for channel in requested}
    page_state = PageStateData(
        status=PAGE_DEGRADED,
        snapshot_id=snapshot_id,
        epoch=state.epoch,
        document_identity=state.document_identity,
        captured_at_ms=captured_at_ms,
        channels=_channel_statuses(requested, results, snapshot_id, state.epoch),
        degraded=True,
    )
    state.last_snapshot_id = snapshot_id
    return SnapshotData(page_state=page_state)


def snapshot(
    session: Session,
    page: Page,
    channels: list[int] | None = None,
    ocr_regions: list[tuple[float, float, float, float]] | None = None,
) -> SnapshotData:
    """采集对齐多模态包，按 channels 分级裁剪（未设置 = 既有语义 AX+截图）。

    对齐保证：AX 子树与 DOM 摘要在同一次 JS 求值内产出（渲染进程单线程，
    求值期间布局不变），截图紧随其后；OCR 直接消费该截图字节，网络信号
    带独立时间戳由上层与快照时刻对照。
    """
    explicit = set(channels or ())
    legacy = not explicit
    requested = set(explicit)
    requested.add(CH_AX_TREE)
    if legacy:
        requested.add(CH_SCREENSHOT)
    want_screenshot = CH_SCREENSHOT in requested
    want_dom = CH_DOM_SUMMARY in requested
    want_ocr = CH_OCR in requested
    want_network = CH_NETWORK in requested

    with _session_lock(session):
        state = _page_epoch_state(session, page)
        network_error = ""
        if want_network:
            try:
                _ensure_netmon(session).enable(page.cdp_session_id)
            except Exception:
                network_error = "network_enable_failed"

        last_raw: Any = {}
        last_error = ""
        for attempt in range(_MAX_CAPTURE_ATTEMPTS):
            try:
                raw = session.eval_value(
                    page, _AX_COLLECT_JS % json.dumps({"wantDom": want_dom})
                )
            except Exception:
                last_error = "document_capture_failed"
                continue
            last_raw = raw
            if not isinstance(raw, dict):
                last_error = "document_capture_invalid"
                continue

            start_identity = _identity_from_raw(session, page, raw)
            if not start_identity:
                last_error = "document_identity_missing"
                continue
            _align_epoch(state, start_identity)

            dpr = float(raw.get("dpr", 1.0) or 1.0)
            png = b""
            screenshot_error = ""
            need_internal_screenshot = (
                want_ocr and bool(ocr_regions) and ocr_mod.available()
            )
            if want_screenshot or need_internal_screenshot:
                try:
                    shot = session.conn.send(
                        "Page.captureScreenshot",
                        {"format": "png"},
                        session_id=page.cdp_session_id,
                    )
                    png = (
                        base64.b64decode(shot.get("data", ""))
                        if shot.get("data")
                        else b""
                    )
                    if not png:
                        screenshot_error = "screenshot_empty"
                except Exception:
                    screenshot_error = "screenshot_capture_failed"

            network: list[NetworkSignalData] = []
            if want_network and not network_error:
                try:
                    network = _ensure_netmon(session).drain(page.cdp_session_id)
                except Exception:
                    network_error = "network_drain_failed"

            try:
                end_raw = session.eval_value(page, _DOCUMENT_META_JS)
                end_identity = _identity_from_raw(session, page, end_raw)
            except Exception:
                end_identity = ""
            if not end_identity or end_identity != start_identity:
                if end_identity:
                    _align_epoch(state, end_identity)
                last_error = "document_replaced_during_capture"
                if attempt + 1 < _MAX_CAPTURE_ATTEMPTS:
                    continue
                return _unstable_snapshot(
                    session, page, state, requested, last_raw, last_error
                )

            captured_at_ms = int(raw.get("capturedAtMs", 0) or time.time() * 1000)
            snapshot_id = _new_snapshot_id(session, page, state, captured_at_ms)
            epoch = state.epoch

            nodes: list[AxNodeData] = []
            ref_ids: list[int] = []
            raw_nodes = raw.get("nodes", [])
            if not isinstance(raw_nodes, list):
                raw_nodes = []
            for item in raw_nodes:
                if not isinstance(item, dict):
                    continue
                candidates = [(3, str(item["css"]))] if item.get("css") else []
                ref_id = session.register_element(candidates, page.id)
                ref_ids.append(ref_id)
                box = _box(item)
                nodes.append(
                    AxNodeData(
                        ref_id=ref_id,
                        role=str(item.get("role", "")),
                        name=str(item.get("name", "")),
                        box=box,
                        snapshot_id=snapshot_id,
                        epoch=epoch,
                        visible=bool(item.get("visible", box[2] > 0 and box[3] > 0)),
                        occluded=bool(item.get("occluded", False)),
                        in_viewport=bool(item.get("inViewport", True)),
                        disabled=bool(item.get("disabled", False)),
                        actionable=bool(item.get("actionable", False)),
                        modal_depth=max(0, int(item.get("modalDepth", 0) or 0)),
                        source_channels=(
                            [CH_AX_TREE, CH_DOM_SUMMARY]
                            if want_dom
                            else [CH_AX_TREE]
                        ),
                    )
                )

            dom_summary: str | None = None
            raw_dom = raw.get("dom")
            if want_dom and isinstance(raw_dom, str) and raw_dom:
                text = raw_dom
                for i, ref_id in enumerate(ref_ids):
                    text = text.replace(f"[ref=@{i}]", f"[ref={ref_id}]")
                dom_summary = text

            ocr_spans: list[ocr_mod.OcrSpanData] = []
            ocr_error = ""
            ocr_availability = CHANNEL_AVAILABLE
            if want_ocr:
                if not ocr_regions:
                    ocr_availability = CHANNEL_ERROR
                    ocr_error = "ocr_regions_required"
                elif not ocr_mod.available():
                    ocr_availability = CHANNEL_UNSUPPORTED
                    ocr_error = "ocr_engine_unavailable"
                elif screenshot_error:
                    ocr_availability = CHANNEL_ERROR
                    ocr_error = "ocr_screenshot_unavailable"
                else:
                    try:
                        ocr_spans = ocr_mod.recognize_regions(
                            png, list(ocr_regions), dpr
                        )
                    except Exception:
                        ocr_availability = CHANNEL_ERROR
                        ocr_error = "ocr_failed"

            results: dict[int, tuple[str, str, str]] = {}
            if nodes:
                results[CH_AX_TREE] = (
                    CHANNEL_AVAILABLE,
                    "",
                    _payload_hash(
                        [
                            {
                                "role": n.role,
                                "name": n.name,
                                "box": n.box,
                                "visible": n.visible,
                                "occluded": n.occluded,
                                "in_viewport": n.in_viewport,
                                "disabled": n.disabled,
                                "actionable": n.actionable,
                                "modal_depth": n.modal_depth,
                            }
                            for n in nodes
                        ]
                    ),
                )
            else:
                results[CH_AX_TREE] = (CHANNEL_ERROR, "ax_empty", "")
            if want_screenshot:
                results[CH_SCREENSHOT] = (
                    (CHANNEL_ERROR, screenshot_error, "")
                    if screenshot_error
                    else (CHANNEL_AVAILABLE, "", _payload_hash(png))
                )
            if want_dom:
                results[CH_DOM_SUMMARY] = (
                    (CHANNEL_AVAILABLE, "", _payload_hash(dom_summary))
                    if dom_summary is not None
                    else (CHANNEL_ERROR, "dom_missing", "")
                )
            if want_ocr:
                results[CH_OCR] = (
                    ocr_availability,
                    ocr_error,
                    _payload_hash([span.__dict__ for span in ocr_spans])
                    if ocr_availability == CHANNEL_AVAILABLE
                    else "",
                )
            if want_network:
                results[CH_NETWORK] = (
                    (CHANNEL_ERROR, network_error, "")
                    if network_error
                    else (
                        CHANNEL_AVAILABLE,
                        "",
                        _payload_hash([sig.__dict__ for sig in network]),
                    )
                )

            statuses = _channel_statuses(requested, results, snapshot_id, epoch)
            degraded = any(
                status.channel in requested
                and status.availability != CHANNEL_AVAILABLE
                for status in statuses
            )
            modals, signals = _raw_page_facts(raw)
            page_state = PageStateData(
                status=PAGE_DEGRADED if degraded else PAGE_READY,
                snapshot_id=snapshot_id,
                epoch=epoch,
                url=str(raw.get("url", "")),
                title=str(raw.get("title", "")),
                document_identity=start_identity,
                captured_at_ms=captured_at_ms,
                channels=statuses,
                modals=modals,
                raw_signals=signals,
                degraded=degraded,
            )
            state.last_snapshot_id = snapshot_id
            return SnapshotData(
                nodes=nodes,
                # OCR 内部截图不外泄：未请求截图通道时返回空。
                screenshot_png=png if want_screenshot and not screenshot_error else b"",
                dpr=dpr,
                dom_summary=dom_summary,
                ocr=ocr_spans,
                network=network,
                page_state=page_state,
            )

        if last_error == "document_replaced_during_capture":
            return _unstable_snapshot(
                session, page, state, requested, last_raw, last_error
            )
        return _error_snapshot(
            session, page, state, requested, last_error or "document_capture_failed"
        )


def resolve(session: Session, page: Page, candidates: list[tuple[int, str]]) -> int:
    """登记定位器束，返回稳定 ElementRef id（延迟/可重解析绑定）。"""
    return session.register_element(candidates, page.id)


def assert_expression(session: Session, page: Page, expression: str) -> bool:
    """求值断言表达式为布尔。异常或非真值 → False。"""
    try:
        val = session.eval_value(page, f"!!({expression})")
    except Exception:
        return False
    return bool(val)


class _SchemaError(ValueError):
    def __init__(self, message: str, path: str = "$", code: str = DIAG_SCHEMA_UNSUPPORTED):
        super().__init__(message)
        self.path = path
        self.code = code


def _schema_path(parent: str, field_name: str) -> str:
    if re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", field_name):
        return f"{parent}.{field_name}"
    escaped = field_name.replace("\\", "\\\\").replace("'", "\\'")
    return f"{parent}['{escaped}']"


def _validated_scope(value: Any, path: str) -> str:
    if not isinstance(value, str) or not value.strip():
        raise _SchemaError("scope 必须是非空 CSS selector", path)
    if len(value) > _MAX_SELECTOR_LENGTH:
        raise _SchemaError("scope 超过长度上限", path, DIAG_SIZE_LIMIT)
    return value


def _validated_regex(value: Any, path: str) -> str:
    if not isinstance(value, str) or len(value) > _MAX_REGEX_LENGTH:
        raise _SchemaError("regex 非法或超过长度上限", path, DIAG_SIZE_LIMIT)
    # Python 标准库没有正则超时；拒绝回溯引用、断言和明显嵌套量词，保持受限。
    if re.search(r"\\[1-9]|\(\?[=!<]", value) or re.search(
        r"\([^)]*[+*][^)]*\)[+*{]", value
    ):
        raise _SchemaError("regex 包含不受支持的回溯构造", path)
    try:
        re.compile(value)
    except re.error as exc:
        raise _SchemaError(f"regex 无效: {exc}", path) from exc
    return value


def _normalize_schema(schema: str) -> dict[str, Any]:
    if not isinstance(schema, str):
        raise _SchemaError("schema 必须是 JSON 字符串")
    if len(schema.encode("utf-8")) > _MAX_SCHEMA_BYTES:
        raise _SchemaError("schema 超过大小上限", code=DIAG_SIZE_LIMIT)
    try:
        decoded = json.loads(schema)
    except (TypeError, json.JSONDecodeError) as exc:
        raise _SchemaError("schema 不是有效 JSON") from exc
    if not isinstance(decoded, dict):
        raise _SchemaError("schema 根必须是 object")
    version = decoded.get("version")
    if isinstance(version, bool) or str(version) not in {"1", "1.0"}:
        raise _SchemaError("仅支持 extraction DSL version 1", "$.version")
    root = dict(decoded)
    root.pop("version", None)
    counter = [0]
    return _normalize_node(root, "$", 0, counter, is_root=True)


def _normalize_node(
    node: Any,
    path: str,
    depth: int,
    counter: list[int],
    *,
    is_root: bool = False,
) -> dict[str, Any]:
    if depth > _MAX_SCHEMA_DEPTH:
        raise _SchemaError("schema 嵌套超过上限", path, DIAG_SIZE_LIMIT)
    if not isinstance(node, dict):
        raise _SchemaError("schema node 必须是 object", path)
    # 兼容 BrowserNode 既有受限定位形状：`locator:{kind:"css",value:"..."}`
    # 只是 `scope` 的显式写法，不开放任意 selector engine 或 JavaScript。
    # scalar 的 legacy locator 缺省读取 text，保持早期 contract client 可用。
    node = dict(node)
    if "locator" in node:
        if "scope" in node:
            raise _SchemaError("locator 与 scope 只能二选一", path)
        locator = node.pop("locator")
        if not isinstance(locator, dict) or set(locator) != {"kind", "value"}:
            raise _SchemaError("locator 必须只含 kind/value", f"{path}.locator")
        if locator.get("kind") != "css":
            raise _SchemaError("locator.kind 仅支持 css", f"{path}.locator.kind")
        node["scope"] = _validated_scope(locator.get("value"), f"{path}.locator.value")
        if (
            node.get("type") not in {"object", "list"}
            and "text" not in node
            and "attribute" not in node
        ):
            node["text"] = True
    counter[0] += 1
    if counter[0] > _MAX_SCHEMA_FIELDS:
        raise _SchemaError("schema 字段数量超过上限", path, DIAG_SIZE_LIMIT)
    kind = node.get("type")
    if kind not in {"object", "list", "string", "integer", "number", "boolean"}:
        raise _SchemaError("type 不受支持", f"{path}.type")
    required = node.get("required", is_root)
    if not isinstance(required, bool):
        raise _SchemaError("required 必须是 boolean", f"{path}.required")

    if kind == "object":
        allowed = {"type", "scope", "fields", "required"}
        unknown = sorted(set(node) - allowed)
        if unknown:
            raise _SchemaError(f"未知 operator: {unknown[0]}", path)
        fields = node.get("fields")
        if not isinstance(fields, dict) or not fields:
            raise _SchemaError("object.fields 必须是非空 object", f"{path}.fields")
        normalized: dict[str, Any] = {
            "type": "object",
            "required": required,
            "fields": {},
        }
        if "scope" in node:
            normalized["scope"] = _validated_scope(node["scope"], f"{path}.scope")
        for name in sorted(fields):
            if not isinstance(name, str) or not name:
                raise _SchemaError("field name 必须是非空字符串", f"{path}.fields")
            field_path = _schema_path(path, name)
            normalized["fields"][name] = _normalize_node(
                fields[name], field_path, depth + 1, counter
            )
        return normalized

    if kind == "list":
        allowed = {"type", "scope", "items", "item", "required"}
        unknown = sorted(set(node) - allowed)
        if unknown:
            raise _SchemaError(f"未知 operator: {unknown[0]}", path)
        if "scope" not in node:
            raise _SchemaError("list.scope 必填", f"{path}.scope")
        has_items = "items" in node
        has_item = "item" in node
        if has_items == has_item:
            raise _SchemaError("list 必须且只能声明 items 或 item", path)
        item = node["items"] if has_items else node["item"]
        return {
            "type": "list",
            "scope": _validated_scope(node["scope"], f"{path}.scope"),
            "required": required,
            "items": _normalize_node(item, f"{path}[]", depth + 1, counter),
        }

    allowed = {"type", "scope", "text", "attribute", "regex", "required"}
    unknown = sorted(set(node) - allowed)
    if unknown:
        raise _SchemaError(f"未知 operator: {unknown[0]}", path)
    has_text = "text" in node
    has_attribute = "attribute" in node
    if has_text == has_attribute:
        raise _SchemaError("scalar 必须且只能声明 text 或 attribute", path)
    normalized = {"type": kind, "required": required}
    if "scope" in node:
        normalized["scope"] = _validated_scope(node["scope"], f"{path}.scope")
    if has_text:
        if node["text"] is not True:
            raise _SchemaError("text operator 只接受 true", f"{path}.text")
        normalized["text"] = True
    else:
        attribute = node["attribute"]
        if not isinstance(attribute, str) or not re.fullmatch(
            r"[A-Za-z_:][A-Za-z0-9:._-]*", attribute
        ):
            raise _SchemaError("attribute name 无效", f"{path}.attribute")
        if re.search(r"(^|[-_:])(value|password|secret|token|cookie|authorization)($|[-_:])", attribute, re.I):
            raise _SchemaError("attribute 可能包含机密，拒绝抽取", f"{path}.attribute")
        normalized["attribute"] = attribute
    if "regex" in node:
        normalized["regex"] = _validated_regex(node["regex"], f"{path}.regex")
    return normalized


def _convert_scalar(raw_value: Any, plan: dict[str, Any]) -> Any:
    value = "" if raw_value is None else str(raw_value)
    if "regex" in plan:
        match = re.search(plan["regex"], value)
        if match is None:
            raise ValueError("regex_no_match")
        value = match.group(1) if match.lastindex else match.group(0)
    value = value.strip()
    kind = plan["type"]
    if kind == "string":
        return value
    if kind == "integer":
        candidate = value.replace(",", "")
        if not re.fullmatch(r"[+-]?\d+", candidate):
            raise ValueError("invalid_integer")
        return int(candidate)
    if kind == "number":
        candidate = value.replace(",", "")
        number = float(candidate)
        if not math.isfinite(number):
            raise ValueError("non_finite_number")
        return number
    lowered = value.casefold()
    if lowered in {"true", "1", "yes", "on"}:
        return True
    if lowered in {"false", "0", "no", "off"}:
        return False
    raise ValueError("invalid_boolean")


_MISSING = object()


def _materialize_extraction(
    session: Session,
    page: Page,
    plan: dict[str, Any],
    raw: Any,
    path: str,
    snapshot_id: str,
    epoch: int,
    diagnostics: list[ExtractionDiagnosticData],
    provenance: list[FieldProvenanceData],
    ref_cache: dict[str, int],
) -> Any:
    present = isinstance(raw, dict) and bool(raw.get("present", False))
    if not present:
        if plan.get("required", False):
            diagnostics.append(
                ExtractionDiagnosticData(
                    DIAG_REQUIRED_FIELD_MISSING, path, "required field missing"
                )
            )
        return _MISSING

    kind = plan["type"]
    if kind == "object":
        raw_fields = raw.get("fields", {}) if isinstance(raw, dict) else {}
        result: dict[str, Any] = {}
        for name, child_plan in plan["fields"].items():
            child_path = _schema_path(path, name)
            child = _materialize_extraction(
                session,
                page,
                child_plan,
                raw_fields.get(name),
                child_path,
                snapshot_id,
                epoch,
                diagnostics,
                provenance,
                ref_cache,
            )
            if child is not _MISSING:
                result[name] = child
        return result

    if kind == "list":
        raw_items = raw.get("items", []) if isinstance(raw, dict) else []
        if not isinstance(raw_items, list):
            raw_items = []
        result = []
        for index, item_raw in enumerate(raw_items):
            item = _materialize_extraction(
                session,
                page,
                plan["items"],
                item_raw,
                f"{path}[{index}]",
                snapshot_id,
                epoch,
                diagnostics,
                provenance,
                ref_cache,
            )
            if item is not _MISSING:
                result.append(item)
        return result

    value = raw.get("value") if isinstance(raw, dict) else None
    if value is None or (isinstance(value, str) and not value.strip()):
        if plan.get("required", False):
            diagnostics.append(
                ExtractionDiagnosticData(
                    DIAG_REQUIRED_FIELD_MISSING, path, "required field missing"
                )
            )
        return _MISSING
    try:
        converted = _convert_scalar(value, plan)
    except (TypeError, ValueError, OverflowError):
        diagnostics.append(
            ExtractionDiagnosticData(
                DIAG_TYPE_CONVERSION_FAILED, path, f"cannot convert to {kind}"
            )
        )
        return _MISSING

    locator = str(raw.get("locator", ""))
    ref_id = 0
    if locator:
        ref_id = ref_cache.get(locator, 0)
        if not ref_id:
            ref_id = session.register_element([(3, locator)], page.id)
            ref_cache[locator] = ref_id
    source_kind = SOURCE_ATTRIBUTE if "attribute" in plan else SOURCE_TEXT
    conversion = kind
    if "regex" in plan:
        conversion = f"regex->{kind}"
    provenance.append(
        FieldProvenanceData(
            field_path=path,
            source_locator=locator,
            ref_id=ref_id,
            source_channel=CH_DOM_SUMMARY,
            source_kind=source_kind,
            attribute=str(plan.get("attribute", "")),
            conversion=conversion,
            snapshot_id=snapshot_id,
            epoch=epoch,
        )
    )
    return converted


def _extraction_page_state(
    state: _PageEpochState,
    snapshot_id: str,
    identity: str,
    raw: Any,
    availability: str,
    error_code: str = "",
) -> PageStateData:
    captured_at_ms = int(time.time() * 1000)
    statuses = _channel_statuses(
        {CH_DOM_SUMMARY},
        {CH_DOM_SUMMARY: (availability, error_code, "")},
        snapshot_id,
        max(1, state.epoch),
    )
    degraded = availability != CHANNEL_AVAILABLE
    return PageStateData(
        status=PAGE_DEGRADED if degraded else PAGE_READY,
        snapshot_id=snapshot_id,
        epoch=max(1, state.epoch),
        url=str(raw.get("url", "")) if isinstance(raw, dict) else "",
        title=str(raw.get("title", "")) if isinstance(raw, dict) else "",
        document_identity=identity,
        captured_at_ms=captured_at_ms,
        channels=statuses,
        degraded=degraded,
    )


def extract(
    session: Session,
    page: Page,
    schema: str,
    snapshot_id: str = "",
    epoch: int = 0,
) -> ExtractionResult:
    """执行 version 1 受限 DSL；只读 DOM，不执行调用方脚本。"""
    try:
        plan = _normalize_schema(schema)
    except _SchemaError as exc:
        return ExtractionResult(
            data=None,
            status=EXTRACTION_FAILED,
            diagnostics=[ExtractionDiagnosticData(exc.code, exc.path, str(exc))],
        )

    with _session_lock(session):
        state = _page_epoch_state(session, page)
        if snapshot_id and (
            state.last_snapshot_id != snapshot_id or not epoch or state.epoch != epoch
        ):
            return ExtractionResult(
                data=None,
                status=EXTRACTION_FAILED,
                diagnostics=[
                    ExtractionDiagnosticData(
                        DIAG_STALE_SNAPSHOT, "$", "requested snapshot is not current"
                    )
                ],
                page_state=_extraction_page_state(
                    state,
                    state.last_snapshot_id,
                    state.document_identity,
                    {},
                    CHANNEL_ERROR,
                    "stale_snapshot",
                ),
            )

        last_raw: Any = {}
        saw_replacement = False
        for attempt in range(_MAX_CAPTURE_ATTEMPTS):
            try:
                raw = session.eval_value(
                    page, _EXTRACT_JS % json.dumps(plan, ensure_ascii=False)
                )
            except Exception:
                return ExtractionResult(
                    data=None,
                    status=EXTRACTION_FAILED,
                    diagnostics=[
                        ExtractionDiagnosticData(
                            DIAG_DOM_MISSING, "$", "DOM evaluation failed"
                        )
                    ],
                    page_state=_extraction_page_state(
                        state,
                        state.last_snapshot_id,
                        state.document_identity,
                        {},
                        CHANNEL_ERROR,
                        "dom_missing",
                    ),
                )
            last_raw = raw
            if not isinstance(raw, dict) or not raw.get("domAvailable", False):
                return ExtractionResult(
                    data=None,
                    status=EXTRACTION_FAILED,
                    diagnostics=[
                        ExtractionDiagnosticData(DIAG_DOM_MISSING, "$", "DOM missing")
                    ],
                    page_state=_extraction_page_state(
                        state,
                        state.last_snapshot_id,
                        state.document_identity,
                        raw,
                        CHANNEL_ERROR,
                        "dom_missing",
                    ),
                )
            start_identity = _identity_from_raw(session, page, raw)
            if not start_identity:
                continue
            _align_epoch(state, start_identity)
            try:
                end_raw = session.eval_value(page, _DOCUMENT_META_JS)
                end_identity = _identity_from_raw(session, page, end_raw)
            except Exception:
                end_identity = ""
            if not end_identity or end_identity != start_identity:
                saw_replacement = True
                if end_identity:
                    _align_epoch(state, end_identity)
                if snapshot_id:
                    break
                if attempt + 1 < _MAX_CAPTURE_ATTEMPTS:
                    continue
                break

            if snapshot_id and (
                state.last_snapshot_id != snapshot_id or state.epoch != epoch
            ):
                return ExtractionResult(
                    data=None,
                    status=EXTRACTION_FAILED,
                    diagnostics=[
                        ExtractionDiagnosticData(
                            DIAG_STALE_SNAPSHOT, "$", "document changed after snapshot"
                        )
                    ],
                    page_state=_extraction_page_state(
                        state,
                        state.last_snapshot_id,
                        start_identity,
                        raw,
                        CHANNEL_ERROR,
                        "stale_snapshot",
                    ),
                )

            if raw.get("schemaError"):
                return ExtractionResult(
                    data=None,
                    status=EXTRACTION_FAILED,
                    diagnostics=[
                        ExtractionDiagnosticData(
                            DIAG_SCHEMA_UNSUPPORTED,
                            str(raw.get("schemaErrorPath", "$")),
                            "scope is not a valid CSS selector",
                        )
                    ],
                    page_state=_extraction_page_state(
                        state,
                        state.last_snapshot_id,
                        start_identity,
                        raw,
                        CHANNEL_ERROR,
                        "schema_unsupported",
                    ),
                )

            capture_id = snapshot_id or _new_snapshot_id(
                session, page, state, int(time.time() * 1000)
            )
            if not snapshot_id:
                state.last_snapshot_id = capture_id
            diagnostics: list[ExtractionDiagnosticData] = []
            provenance: list[FieldProvenanceData] = []
            data = _materialize_extraction(
                session,
                page,
                plan,
                raw.get("result"),
                "$",
                capture_id,
                state.epoch,
                diagnostics,
                provenance,
                {},
            )
            if data is _MISSING:
                data = None
            if diagnostics:
                status = EXTRACTION_PARTIAL if provenance else EXTRACTION_FAILED
            else:
                status = EXTRACTION_SUCCEEDED
            return ExtractionResult(
                data=data,
                status=status,
                diagnostics=diagnostics,
                provenance=provenance,
                page_state=_extraction_page_state(
                    state,
                    capture_id,
                    start_identity,
                    raw,
                    CHANNEL_AVAILABLE,
                ),
            )

        code = DIAG_SNAPSHOT_UNSTABLE if saw_replacement else DIAG_DOM_MISSING
        message = "document replaced during extraction" if saw_replacement else "DOM missing"
        return ExtractionResult(
            data=None,
            status=EXTRACTION_FAILED,
            diagnostics=[ExtractionDiagnosticData(code, "$", message)],
            page_state=_extraction_page_state(
                state,
                "",
                state.document_identity,
                last_raw,
                CHANNEL_UNSTABLE if saw_replacement else CHANNEL_ERROR,
                code,
            ),
        )


def save_state(session: Session, page: Page | None, store_dir: str | None = None) -> str:
    """持久化 cookies + localStorage，返回状态引用路径（不含明文机密）。

    机密（如登录态）以浏览器管理的 cookie 形式存在，本身不是我们注入的明文；
    返回的是文件路径引用，绝不把 secretRef 明文写入（守 I-5）。
    """
    store_dir = store_dir or tempfile.mkdtemp(prefix="praxis-state-")
    os.makedirs(store_dir, exist_ok=True)
    state: dict = {"session": session.id, "profile": session.profile}
    try:
        cookies = session.conn.send("Storage.getCookies", {})
        state["cookies"] = cookies.get("cookies", [])
    except Exception:
        state["cookies"] = []
    if page is not None:
        try:
            ls = session.eval_value(page, _LOCALSTORAGE_JS)
            state["localStorage"] = ls or {}
        except Exception:
            state["localStorage"] = {}
    path = os.path.join(store_dir, f"{session.id}.state.json")
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(state, fh, ensure_ascii=False)
    return f"state://{path}"


# 采集精简可交互 AX 子树 + 展平 DOM 摘要（同一次求值内完成，保证对齐）。
# 展平语义（tasks 5.2）：穿透 shadow root（open）、进入同源 iframe（坐标平移
# 回主文档系），跨源/受限 iframe 标注 UNREACHABLE 而非静默省略；每个可交互
# 元素在 dom 行携带稳定属性 key="value" 对（不含 value 属性——输入值可能是
# 机密，结构上排除）。[ref=@i] 是节点序号占位，Python 侧回填真实 ElementRef。
_AX_COLLECT_JS = r"""
(() => {
  const config = %s;
  const MAX_NODES = 200;
  const STABLE_ATTRS = ['id','name','type','role','placeholder','aria-label',
                        'data-testid','href','title','alt','for','action'];
  const MODAL_SELECTOR = '[role="dialog"],[aria-modal="true"],dialog[open],.modal';
  const LOGIN_RE = /\b(login|log[ -]?in|sign[ -]?in|password)\b|登录|登陆|密码|账号/i;
  const CHALLENGE_RE = /captcha|verify.{0,12}(human|identity)|challenge|验证码|人机验证|安全验证/i;
  const PAGE_ERROR_RE = /\b(404|410|500|502|503|page not found|something went wrong)\b|页面不存在|页面出错|系统异常/i;
  const docToken = String((performance && performance.timeOrigin) || 0);
  const cssPath = (el) => {
    if (!el || el.nodeType !== 1) return '';
    if (el.id) return '#' + CSS.escape(el.id);
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 8) {
      let sel = node.nodeName.toLowerCase();
      const parent = node.parentNode;
      if (parent && parent.children) {
        const sameTag = Array.from(parent.children).filter(c => c.nodeName === node.nodeName);
        if (sameTag.length > 1) sel += ':nth-of-type(' + (sameTag.indexOf(node) + 1) + ')';
      }
      parts.unshift(sel);
      const root = node.getRootNode ? node.getRootNode() : null;
      node = node.parentElement || (root && root.host) || null;
    }
    return parts.join(' > ');
  };
  const roleOf = (el) => el.getAttribute('role') ||
    ({BUTTON:'button', A:'link', INPUT:'textbox', TEXTAREA:'textbox', SELECT:'combobox'}[el.nodeName] || el.nodeName.toLowerCase());
  const nameOf = (el) => (el.getAttribute('aria-label') || el.innerText ||
    el.getAttribute('name') || el.getAttribute('placeholder') || '').trim().slice(0, 120);
  const safeAttr = (name, raw) => {
    let value = String(raw || '');
    if (name === 'href' || name === 'action') {
      try { const u = new URL(value, location.href); value = u.origin + u.pathname; } catch (e) {}
    }
    return value.slice(0, 80).replace(/"/g, '&quot;');
  };
  const attrsOf = (el) => {
    const parts = ['tag="' + el.nodeName.toLowerCase() + '"'];
    for (const a of STABLE_ATTRS) {
      const v = el.getAttribute(a);
      if (v) parts.push(a + '="' + safeAttr(a, v) + '"');
    }
    return parts.join(' ');
  };
  const isInteractive = (el) => {
    try { return el.matches('a,button,input,textarea,select,[role],[tabindex],[contenteditable]'); }
    catch (e) { return false; }
  };
  const isActionable = (el, role) => {
    const actionableRoles = new Set(['button','link','textbox','combobox','checkbox','radio',
      'switch','menuitem','tab','option','slider','spinbutton','searchbox']);
    try {
      return el.matches('a[href],button,input,textarea,select,[contenteditable],[tabindex]:not([tabindex="-1"])') ||
        actionableRoles.has(String(role || '').toLowerCase());
    } catch (e) { return false; }
  };
  const composedContains = (ancestor, node) => {
    let current = node;
    while (current) {
      if (current === ancestor) return true;
      const root = current.getRootNode ? current.getRootNode() : null;
      current = current.parentElement || (root && root.host) || null;
    }
    return false;
  };
  const geometry = (el) => {
    const r = el.getBoundingClientRect();
    const view = el.ownerDocument && el.ownerDocument.defaultView || window;
    const style = view.getComputedStyle(el);
    const visible = r.width > 0 && r.height > 0 && style.display !== 'none' &&
      style.visibility !== 'hidden' && Number(style.opacity || 1) > 0.01;
    const inViewport = visible && r.bottom > 0 && r.right > 0 &&
      r.top < view.innerHeight && r.left < view.innerWidth;
    let top = null;
    if (visible && inViewport) {
      const x = Math.max(0, Math.min(view.innerWidth - 1, r.left + r.width / 2));
      const y = Math.max(0, Math.min(view.innerHeight - 1, r.top + r.height / 2));
      try { top = el.ownerDocument.elementFromPoint(x, y); } catch (e) { top = null; }
    }
    const occluded = !!(top && !composedContains(el, top) && !composedContains(top, el));
    return {r, visible, inViewport, occluded};
  };
  const modalDepthOf = (el) => {
    let count = 0;
    let current = el;
    while (current) {
      try { if (current.matches && current.matches(MODAL_SELECTOR)) count++; } catch (e) {}
      const root = current.getRootNode ? current.getRootNode() : null;
      current = current.parentElement || (root && root.host) || null;
    }
    return count;
  };

  const nodes = [];
  const lines = [];
  const modalRaw = [];
  const signals = [];
  const seenSignal = new Set();
  const addSignal = (kind, reason, r) => {
    const key = kind + ':' + reason + ':' + Math.round((r && r.x) || 0) + ':' + Math.round((r && r.y) || 0);
    if (seenSignal.has(key)) return;
    seenSignal.add(key);
    signals.push({kind, reason, x:(r&&r.x)||0, y:(r&&r.y)||0,
                  width:(r&&r.width)||0, height:(r&&r.height)||0, channels:[1,3]});
  };
  const inspectModal = (el, g) => {
    let matches = false;
    try { matches = el.matches(MODAL_SELECTOR); } catch (e) {}
    if (!matches || !g.visible) return;
    const text = (el.getAttribute('aria-label') || el.getAttribute('title') || el.innerText || '').slice(0, 2000);
    const login = !!el.querySelector('input[type="password"]') || LOGIN_RE.test(text);
    const challenge = CHALLENGE_RE.test(text) || !!el.querySelector('[class*="captcha" i],[id*="captcha" i]');
    const view = el.ownerDocument && el.ownerDocument.defaultView || window;
    const area = Math.max(0, g.r.width) * Math.max(0, g.r.height);
    const viewportArea = Math.max(1, view.innerWidth * view.innerHeight);
    const style = view.getComputedStyle(el);
    const globalModal = area / viewportArea >= 0.35 ||
      (style.position === 'fixed' && g.r.width >= view.innerWidth * 0.8 && g.r.height >= view.innerHeight * 0.8);
    const z = Number.parseInt(style.zIndex, 10);
    modalRaw.push({id:cssPath(el), x:g.r.x, y:g.r.y, width:g.r.width, height:g.r.height,
                   visible:true, global:globalModal, login, challenge,
                   zIndex:Number.isFinite(z)?z:0});
    if (login) addSignal('login', 'login_marker', g.r);
    if (challenge) addSignal('challenge', 'challenge_marker', g.r);
  };
  const walk = (root, frame, depth, offX, offY) => {
    if (nodes.length >= MAX_NODES) return;
    const kids = root.children ? Array.from(root.children) : [];
    for (const el of kids) {
      if (nodes.length >= MAX_NODES) return;
      const indent = '  '.repeat(depth);
      const g = geometry(el);
      inspectModal(el, g);
      if (el.matches && el.matches('input[type="password"]')) {
        addSignal('login', 'password_field', g.r);
      }
      const marker = (el.id || '') + ' ' + (el.className || '') + ' ' + (el.getAttribute('aria-label') || '');
      if (CHALLENGE_RE.test(String(marker))) addSignal('challenge', 'challenge_marker', g.r);
      if (isInteractive(el) && (g.r.width > 0 || g.r.height > 0)) {
        const idx = nodes.length;
        const role = roleOf(el);
        const disabled = !!el.disabled || el.getAttribute('aria-disabled') === 'true';
        nodes.push({role, name:nameOf(el), css:cssPath(el),
                    x:g.r.x+offX, y:g.r.y+offY, width:g.r.width, height:g.r.height,
                    visible:g.visible, occluded:g.occluded, inViewport:g.inViewport,
                    disabled, actionable:isActionable(el, role) && !disabled,
                    modalDepth:modalDepthOf(el)});
        if (config.wantDom) lines.push(indent + '[ref=@' + idx + '] ' + attrsOf(el));
      }
      if (el.shadowRoot) {
        const host = el.nodeName.toLowerCase() + (el.id ? '#' + el.id : '');
        if (config.wantDom) lines.push(indent + '#shadow-root host="' + host + '" frame="' + frame + '"');
        walk(el.shadowRoot, frame, depth + 1, offX, offY);
        if (config.wantDom) lines.push(indent + '#end-shadow-root');
        continue;
      }
      if (el.nodeName === 'IFRAME' || el.nodeName === 'FRAME') {
        const src = safeAttr('href', el.getAttribute('src') || '');
        const chain = frame + '>iframe' + (el.id ? '#' + el.id : '');
        let doc = null;
        try { doc = el.contentDocument; } catch (e) { doc = null; }
        if (doc && doc.documentElement) {
          if (config.wantDom) lines.push(indent + '#iframe src="' + src + '" frame="' + chain + '"');
          walk(doc, chain, depth + 1, g.r.x + offX, g.r.y + offY);
          if (config.wantDom) lines.push(indent + '#end-iframe');
        } else if (config.wantDom) {
          lines.push(indent + '#iframe src="' + src + '" frame="' + chain + '" UNREACHABLE');
        }
        continue;
      }
      walk(el, frame, depth, offX, offY);
    }
  };
  walk(document, 'main', 0, 0, 0);

  if (nodes.length === 0 && document.body) {
    const g = geometry(document.body);
    nodes.push({role:'document', name:(document.title||'').slice(0,120), css:'body',
                x:g.r.x, y:g.r.y, width:Math.max(1,g.r.width), height:Math.max(1,g.r.height),
                visible:g.visible, occluded:g.occluded, inViewport:g.inViewport,
                disabled:false, actionable:false, modalDepth:0});
    if (config.wantDom) lines.push('[ref=@0] tag="body"');
  }
  const pageText = ((document.title || '') + ' ' + (document.body && document.body.innerText || '')).slice(0, 4000);
  if (PAGE_ERROR_RE.test(pageText)) addSignal('page_error', 'generic_error_marker', document.body && document.body.getBoundingClientRect());
  if (document.readyState === 'loading') addSignal('loading', 'document_loading', document.body && document.body.getBoundingClientRect());
  modalRaw.sort((a,b) => a.zIndex - b.zIndex || a.id.localeCompare(b.id));
  const modals = modalRaw.map((m, index) => ({...m, depth:index+1}));
  return {dpr:window.devicePixelRatio||1, nodes, dom:config.wantDom?lines.join('\n'):null,
          url:location.href, title:document.title||'', documentToken:docToken,
          capturedAtMs:Date.now(), modals, signals};
})()
"""


_DOCUMENT_META_JS = r"""
(() => ({
  url: location.href,
  title: document.title || '',
  documentToken: String((performance && performance.timeOrigin) || 0),
  capturedAtMs: Date.now()
}))()
"""


_EXTRACT_JS = r"""
(() => {
  const __praxisExtractionPlan = %s;
  const docToken = String((performance && performance.timeOrigin) || 0);
  let schemaError = '';
  let schemaErrorPath = '$';
  const cssPath = (el) => {
    if (!el || el.nodeType !== 1) return '';
    if (el.id) return '#' + CSS.escape(el.id);
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 10) {
      let sel = node.nodeName.toLowerCase();
      const parent = node.parentElement;
      if (parent) {
        const same = Array.from(parent.children).filter(c => c.nodeName === node.nodeName);
        if (same.length > 1) sel += ':nth-of-type(' + (same.indexOf(node) + 1) + ')';
      }
      parts.unshift(sel);
      node = parent;
    }
    return parts.join(' > ');
  };
  const one = (root, selector, path) => {
    if (!selector) return root;
    try { return root.querySelector(selector); }
    catch (e) { schemaError = String(e && e.name || 'selector_error'); schemaErrorPath = path + '.scope'; return null; }
  };
  const many = (root, selector, path) => {
    try { return Array.from(root.querySelectorAll(selector)); }
    catch (e) { schemaError = String(e && e.name || 'selector_error'); schemaErrorPath = path + '.scope'; return []; }
  };
  const read = (plan, root, path) => {
    if (!root || schemaError) return {present:false};
    if (plan.type === 'object') {
      const scoped = one(root, plan.scope || '', path);
      if (!scoped) return {present:false};
      const fields = {};
      for (const name of Object.keys(plan.fields).sort()) {
        fields[name] = read(plan.fields[name], scoped, path + '.' + name);
      }
      return {present:true, fields};
    }
    if (plan.type === 'list') {
      const roots = many(root, plan.scope, path);
      return {present:roots.length > 0,
              items:roots.map((item,index) => read(plan.items,item,path+'['+index+']'))};
    }
    const source = one(root, plan.scope || '', path);
    if (!source) return {present:false};
    const value = plan.text ? source.textContent : source.getAttribute(plan.attribute);
    return {present:true, value, locator:cssPath(source)};
  };
  const domAvailable = !!document.documentElement;
  const result = domAvailable ? read(__praxisExtractionPlan, document, '$') : {present:false};
  return {domAvailable, result, schemaError, schemaErrorPath,
          url:location.href, title:document.title||'', documentToken:docToken};
})()
"""

_LOCALSTORAGE_JS = r"""
(() => { const o = {}; for (let i=0;i<localStorage.length;i++){const k=localStorage.key(i);o[k]=localStorage.getItem(k);} return o; })()
"""


@dataclass
class FetchResult:
    status: int
    headers: dict[str, str] = field(default_factory=dict)
    body: bytes = b""


def fetch_via_page(
    session: Session,
    page: Page,
    url: str,
    method: str = "GET",
    headers: dict[str, str] | None = None,
    body: bytes | None = None,
    timeout_ms: int = 30000,
) -> FetchResult:
    """经会话所属 Chromium 的 fetch() 发起请求（守 spec "Fetch 走浏览器自身"）。

    在页面上下文用 window.fetch，天然共享该 Chrome 的 TLS/H2 指纹与 cookies，
    不使用驱动侧独立 HTTP 栈。响应体以 base64 回传，避免二进制在 JS 边界损坏。
    """
    request = {
        "url": url,
        "method": (method or "GET").upper(),
        "headers": headers or {},
        "bodyB64": base64.b64encode(body).decode("ascii") if body else None,
    }
    expr = _FETCH_JS % json.dumps(request)
    result = session.evaluate(
        page, expr, return_by_value=True, await_promise=True, timeout=timeout_ms / 1000.0
    )
    val = result.get("value") or {}
    body_b64 = val.get("bodyB64", "")
    return FetchResult(
        status=int(val.get("status", 0)),
        headers={str(k): str(v) for k, v in (val.get("headers") or {}).items()},
        body=base64.b64decode(body_b64) if body_b64 else b"",
    )


_FETCH_JS = r"""
(async () => {
  const req = %s;
  const init = {method: req.method, headers: req.headers};
  if (req.bodyB64) {
    const bin = atob(req.bodyB64);
    const arr = new Uint8Array(bin.length);
    for (let i=0;i<bin.length;i++) arr[i] = bin.charCodeAt(i);
    init.body = arr;
  }
  const resp = await fetch(req.url, init);
  const buf = await resp.arrayBuffer();
  let binary = '';
  const bytes = new Uint8Array(buf);
  for (let i=0;i<bytes.length;i++) binary += String.fromCharCode(bytes[i]);
  const headers = {};
  resp.headers.forEach((v, k) => { headers[k] = v; });
  return {status: resp.status, headers, bodyB64: btoa(binary)};
})()
"""
