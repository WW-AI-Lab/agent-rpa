"""拟人输入原语的执行（tasks 3.3 / 3.4 / 4.2）。

消费 behavior.BehaviorSynthesizer 采样出的轨迹/时序，经**可切换的注入器**送入浏览器：
- `CDPInjector`：保底路径，经 CDP `Input.*`（第③层可检测痕迹）；
- `OSLevelInjector`：OS 级/CDP-Patches 路径骨架，避开 CDP 输入指令痕迹。

能力协商与诚实降级（design D6、spec「OS 级输入注入（第③层）」）：proto 冻结、无新增
Caps 字段，OS 级注入能力经**驱动内部探测**（库是否可用 + 平台是否支持）决定。选择函数
优先 OS 级注入器（若 available()），否则**诚实降级**到 CDPInjector；降级对上层可观测
（human_* 返回 injection_path 标记："os_level" 或 "cdp_fallback"，并记于 session），
不谎称已过第③层。注入路径切换**不改采样的生物力学性质**——轨迹/时序仍来自 synth.sample_*。

I-5：HumanType 的 secretRef 分支在本地经 vault 解引用为明文，仅驻内存、仅经注入器送入
浏览器；明文绝不写日志、不回流 response、不落盘，且不被采样器/注入器保留。
"""

from __future__ import annotations

import sys
import time
from typing import Callable, Optional, Protocol

from .behavior import BehaviorParams, BehaviorSynthesizer
from .session import Page, Session
from .vault import SecretResolver, is_secret_ref

# 生产路径严格按行为合成器的人类量级时间执行。单测如需加速，
# 必须由 pytest monkeypatch 显式改写此模块变量；加速结果不得用于生产节奏声明。
_TIME_SCALE = 1.0

# OS 级注入支持的平台（cdp-patches 类库覆盖面；实施期随库选型收敛，design D6/Open Q）。
_OS_LEVEL_SUPPORTED_PLATFORMS = {"linux", "win32", "darwin"}

# 特殊键的 Windows 虚拟键码（CDP dispatchKeyEvent 用）。
_VIRTUAL_KEYS = {"Backspace": 8}

# 探测结果缓存：进程内只探测一次（失败不缓存进 sys.modules，避免每次 RPC 重扫）。
_OS_BACKEND_PROBED = False
_OS_BACKEND = None


def _sleep_ms(ms: float) -> None:
    time.sleep(max(0.0005, ms * _TIME_SCALE / 1000.0))


class TargetNotActionableError(RuntimeError):
    """目标在最后输入前已无法安全解析。"""


def _target_center(session: Session, page: Page, element_ref: int) -> tuple[float, float]:
    """元素中心；重解析失败必须在首个输入事件前拒绝。"""
    center = session.element_center(element_ref)
    if center is not None:
        return center
    raise TargetNotActionableError(
        f"element_ref {element_ref} 不可执行：禁止回落 viewport center"
    )


def _guard_input(input_guard: Optional[Callable[[], None]]) -> None:
    if input_guard is not None:
        input_guard()


def _require_focused(session: Session, page: Page, element_ref: int) -> None:
    """session 支持最终探测时，在每个按键前确认焦点未漂移。"""
    inspect = getattr(session, "inspect_action_target", None)
    if not callable(inspect):
        return
    target = inspect(page, element_ref)
    if not target or not target.get("focused"):
        raise TargetNotActionableError(
            f"element_ref {element_ref} 焦点已丢失，停止剩余输入"
        )


# --- 注入器抽象（4.2）--------------------------------------------------


class Injector(Protocol):
    """输入注入抽象：只负责"如何把采样出的轨迹/时序送进浏览器"，不做采样。"""

    path: str  # 可观测的注入路径标记："os_level" | "cdp_fallback"

    def available(self) -> bool:
        ...

    def move(self, x: float, y: float) -> None:
        ...

    def press(self, x: float, y: float, button: str = "left") -> None:
        ...

    def release(self, x: float, y: float, button: str = "left") -> None:
        ...

    def wheel(self, x: float, y: float, dx: float, dy: float) -> None:
        ...

    def insert_text(self, text: str) -> None:
        ...

    def key(self, key_name: str) -> None:
        ...


class CDPInjector:
    """保底路径：经 CDP `Input.*` 注入（从原 humanize 逻辑提取）。始终可用。"""

    path = "cdp_fallback"

    def __init__(self, session: Session, page: Page) -> None:
        self._conn = session.conn
        self._sid = page.cdp_session_id

    def available(self) -> bool:
        return True

    def move(self, x: float, y: float) -> None:
        self._conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseMoved", "x": x, "y": y},
            session_id=self._sid,
        )

    def press(self, x: float, y: float, button: str = "left") -> None:
        self._conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mousePressed", "x": x, "y": y, "button": button, "clickCount": 1},
            session_id=self._sid,
        )

    def release(self, x: float, y: float, button: str = "left") -> None:
        self._conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseReleased", "x": x, "y": y, "button": button, "clickCount": 1},
            session_id=self._sid,
        )

    def wheel(self, x: float, y: float, dx: float, dy: float) -> None:
        self._conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy},
            session_id=self._sid,
        )

    def insert_text(self, text: str) -> None:
        # insertText 直接插入字符，避免 keymap 复杂度。
        self._conn.send("Input.insertText", {"text": text}, session_id=self._sid)

    def key(self, key_name: str) -> None:
        vk = _VIRTUAL_KEYS.get(key_name, 0)
        for etype in ("rawKeyDown", "keyUp"):
            self._conn.send(
                "Input.dispatchKeyEvent",
                {
                    "type": etype,
                    "windowsVirtualKeyCode": vk,
                    "nativeVirtualKeyCode": vk,
                    "key": key_name,
                },
                session_id=self._sid,
            )


def _probe_os_level_backend():
    """探测 cdp-patches 类 OS 级注入后端是否可用；不可用返回 None（**不抛错**）。

    本环境无 cdp-patches 库也无真实 Chrome，故返回 None，OSLevelInjector.available()
    据此为 False，选择函数诚实降级到 CDPInjector。
    """
    global _OS_BACKEND_PROBED, _OS_BACKEND
    if not _OS_BACKEND_PROBED:
        _OS_BACKEND_PROBED = True
        try:  # pragma: no cover - 依环境是否装库而定
            import cdp_patches as _backend  # type: ignore

            _OS_BACKEND = _backend
        except Exception:
            _OS_BACKEND = None
    return _OS_BACKEND


class OSLevelInjector:
    """OS 级/CDP-Patches 注入路径骨架。

    经后端适配器（暴露 move/press/release/wheel/insert_text/key 的对象）把输入送入
    系统输入队列，避开 CDP `Input.*` 指令痕迹。真实后端由 cdp-patches 类库适配（实施
    gate 4.1，本环境无库故 available()=False，方法体仅在具备后端时被调用）。
    """

    path = "os_level"

    def __init__(
        self,
        session: Session,
        page: Page,
        *,
        backend=None,
        platform: Optional[str] = None,
    ) -> None:
        self._session = session
        self._page = page
        self._backend = backend if backend is not None else _probe_os_level_backend()
        self._platform = platform or sys.platform

    def available(self) -> bool:
        # 探测：库可用 + 平台支持 → 可用；否则不可用（诚实降级，不抛错）。
        return self._backend is not None and self._platform in _OS_LEVEL_SUPPORTED_PLATFORMS

    def move(self, x: float, y: float) -> None:
        self._backend.move(x, y)

    def press(self, x: float, y: float, button: str = "left") -> None:
        self._backend.press(x, y, button)

    def release(self, x: float, y: float, button: str = "left") -> None:
        self._backend.release(x, y, button)

    def wheel(self, x: float, y: float, dx: float, dy: float) -> None:
        self._backend.wheel(x, y, dx, dy)

    def insert_text(self, text: str) -> None:
        self._backend.insert_text(text)

    def key(self, key_name: str) -> None:
        self._backend.key(key_name)


def select_injector(
    session: Session,
    page: Page,
    *,
    prefer_os_level: bool = True,
    os_backend=None,
) -> Injector:
    """选择注入器：优先 OS 级（若 available()），否则诚实降级到 CDP 保底。

    `os_backend` 供测试/装配注入具体后端；缺省经 `_probe_os_level_backend` 探测。
    """
    if prefer_os_level:
        os_inj = OSLevelInjector(session, page, backend=os_backend)
        if os_inj.available():
            return os_inj
    return CDPInjector(session, page)


def _record_injection_path(session: Session, path: str) -> str:
    """把注入路径记于 session 供上层观测（不谎称已过第③层）；返回该标记。"""
    # Session 为可变 dataclass，动态属性记录最近注入路径，不污染 report_notes。
    setattr(session, "last_injection_path", path)
    return path


# --- 拟人原语（消费采样 + 经注入器落地）--------------------------------


def human_click(
    session: Session,
    page: Page,
    element_ref: int,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
    *,
    injector: Optional[Injector] = None,
    input_guard: Optional[Callable[[], None]] = None,
) -> str:
    """拟人点击。返回 injection_path（"os_level"|"cdp_fallback"）供上层观测降级。"""
    target = _target_center(session, page, element_ref)
    start = session.last_pointer
    path = synth.sample_pointer_path(start, target, params)
    inj = injector or select_injector(session, page)
    for pt in path:
        _guard_input(input_guard)
        inj.move(pt.x, pt.y)
        _sleep_ms(pt.dt_ms)
    tx, ty = target
    _guard_input(input_guard)
    inj.press(tx, ty)
    _sleep_ms(40.0)
    _guard_input(input_guard)
    inj.release(tx, ty)
    session.last_pointer = target
    return _record_injection_path(session, inj.path)


def human_type(
    session: Session,
    page: Page,
    element_ref: int,
    text_or_ref: str,
    is_secret: bool,
    resolver: SecretResolver,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
    *,
    injector: Optional[Injector] = None,
    input_guard: Optional[Callable[[], None]] = None,
) -> str:
    """键入文本或 secretRef。返回 injection_path 供上层观测降级。

    is_secret=True 时 text_or_ref 是 `%vault:...%`，本地解引用；resolved 明文
    只存在于本函数局部变量，用后不保留、不记录。退格标记（KeySample.char=="\\b"）
    经注入器发 Backspace 键而非 insertText。
    """
    if is_secret:
        if not is_secret_ref(text_or_ref):
            raise ValueError("secret_ref 分支要求 %vault:...% 占位格式")
        resolved = resolver.resolve(text_or_ref)
    else:
        resolved = text_or_ref

    session.focus_element(page, element_ref)
    _require_focused(session, page, element_ref)
    keys = synth.sample_typing(resolved, params)
    inj = injector or select_injector(session, page)
    try:
        for k in keys:
            _guard_input(input_guard)
            _require_focused(session, page, element_ref)
            if k.char == "\b":
                inj.key("Backspace")  # 退格：发 Backspace 键，非 insertText
            else:
                inj.insert_text(k.char)  # 普通字符：逐字带人类量级时延
            _sleep_ms(k.dt_ms)
    finally:
        # 显式清除本地明文引用（防御性；Python 无法强制擦除，但缩短驻留）。
        resolved = ""
        del keys
    return _record_injection_path(session, inj.path)


def human_scroll(
    session: Session,
    page: Page,
    element_ref: int,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
    *,
    injector: Optional[Injector] = None,
    input_guard: Optional[Callable[[], None]] = None,
) -> str:
    """拟人滚动。返回 injection_path 供上层观测降级。"""
    tx, ty = _target_center(session, page, element_ref)
    # 默认向下滚一屏量级；具体由采样器分段（惯性减速 + 阅读停顿）。
    samples = synth.sample_scroll(600.0, params)
    inj = injector or select_injector(session, page)
    for s in samples:
        _guard_input(input_guard)
        inj.wheel(tx, ty, s.dx, s.dy)
        _sleep_ms(s.dt_ms)
    return _record_injection_path(session, inj.path)
