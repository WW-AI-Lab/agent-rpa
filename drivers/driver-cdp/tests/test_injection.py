"""OS 级/CDP 输入注入抽象单测（tasks 4.2；对齐 spec「OS 级输入注入（第③层）」）。

用 fake CDP connection / session / synth 离线验证，不需真实 Chrome：
- CDPInjector 正确发 CDP 命令（fake conn 记录调用）、退格走 dispatchKeyEvent；
- OSLevelInjector.available() 无库时 False；具备 fake 后端时被优先选用；
- humanize 无 OS 能力时诚实降级 CDP，injection_path 可观测；
- 机密键入明文不入日志/会话/采样器 repr（守 I-5）。
"""

from __future__ import annotations

import inspect
import logging

import pytest

from driver_cdp import humanize
from driver_cdp.behavior import BehaviorParams, BiomechanicalSampler, KeySample
from driver_cdp.humanize import (
    CDPInjector,
    OSLevelInjector,
    TargetNotActionableError,
    human_click,
    human_scroll,
    human_type,
    select_injector,
)


@pytest.fixture(autouse=True)
def _explicit_test_only_no_sleep(monkeypatch):
    """离线注入单测不验收人类节奏，显式替换 sleep；生产缩放仍为 1.0。"""
    monkeypatch.setattr(humanize, "_sleep_ms", lambda _ms: None)


class _FakeConn:
    def __init__(self) -> None:
        self.calls: list[tuple[str, dict, str]] = []

    def send(self, method, params=None, session_id=None, timeout=30.0):
        self.calls.append((method, params or {}, session_id))
        return {}


class _FakePage:
    id = "page-1"
    cdp_session_id = "sess-1"


class _FakeSession:
    """最小 Session 桩：注入器/humanize 所需面。"""

    def __init__(self) -> None:
        self._conn = _FakeConn()
        self.last_pointer = (0.0, 0.0)
        self.report_notes: list[str] = []

    @property
    def conn(self):
        return self._conn

    def element_center(self, element_ref):
        return (120.0, 80.0)

    def viewport_size(self, page):
        return (1280.0, 800.0)

    def focus_element(self, page, element_ref):
        return None


class _FakeResolver:
    def __init__(self, value):
        self._value = value

    def resolve(self, secret_ref):
        return self._value


class _StubSynth:
    """确定性采样，用于验证注入路由（不引入随机）。"""

    def __init__(self, keys):
        self._keys = keys

    def sample_pointer_path(self, start, end, params):
        from driver_cdp.behavior import PointerSample

        return [PointerSample(x=end[0], y=end[1], dt_ms=1.0)]

    def sample_typing(self, text, params):
        return list(self._keys)

    def sample_scroll(self, dy_total, params):
        from driver_cdp.behavior import ScrollSample

        return [ScrollSample(dx=0.0, dy=dy_total, dt_ms=1.0)]


class _FakeOSBackend:
    """可用的 OS 级后端桩：记录被送入系统输入队列的操作。"""

    def __init__(self):
        self.ops: list[tuple] = []

    def move(self, x, y):
        self.ops.append(("move", x, y))

    def press(self, x, y, button="left"):
        self.ops.append(("press", x, y, button))

    def release(self, x, y, button="left"):
        self.ops.append(("release", x, y, button))

    def wheel(self, x, y, dx, dy):
        self.ops.append(("wheel", x, y, dx, dy))

    def insert_text(self, text):
        self.ops.append(("insert_text", text))

    def key(self, key_name):
        self.ops.append(("key", key_name))


# ------------------------- CDPInjector 发正确 CDP 命令 -------------------------


def test_cdp_injector_mouse_and_wheel_commands():
    sess, page = _FakeSession(), _FakePage()
    inj = CDPInjector(sess, page)
    inj.move(10, 20)
    inj.press(10, 20)
    inj.release(10, 20)
    inj.wheel(5, 5, 0, 120)
    methods = [c[0] for c in sess.conn.calls]
    assert methods == [
        "Input.dispatchMouseEvent",
        "Input.dispatchMouseEvent",
        "Input.dispatchMouseEvent",
        "Input.dispatchMouseEvent",
    ]
    types = [c[1]["type"] for c in sess.conn.calls]
    assert types == ["mouseMoved", "mousePressed", "mouseReleased", "mouseWheel"]
    assert all(c[2] == "sess-1" for c in sess.conn.calls)
    assert sess.conn.calls[-1][1]["deltaY"] == 120


def test_cdp_injector_backspace_uses_dispatch_key_event():
    sess, page = _FakeSession(), _FakePage()
    inj = CDPInjector(sess, page)
    inj.key("Backspace")
    assert [c[0] for c in sess.conn.calls] == [
        "Input.dispatchKeyEvent",
        "Input.dispatchKeyEvent",
    ]
    assert [c[1]["type"] for c in sess.conn.calls] == ["rawKeyDown", "keyUp"]
    assert all(c[1]["windowsVirtualKeyCode"] == 8 for c in sess.conn.calls)


def test_cdp_injector_insert_text():
    sess, page = _FakeSession(), _FakePage()
    CDPInjector(sess, page).insert_text("x")
    assert sess.conn.calls == [("Input.insertText", {"text": "x"}, "sess-1")]


def test_production_time_scale_is_not_hidden_acceleration():
    assert humanize._TIME_SCALE == 1.0


# ------------------------- OS 级注入能力探测与选择 -------------------------


def test_os_level_unavailable_without_backend():
    sess, page = _FakeSession(), _FakePage()
    # 本环境无 cdp-patches 库 → 探测返回 None → available() False（不抛错）。
    assert OSLevelInjector(sess, page).available() is False


def test_os_level_available_with_fake_backend_on_supported_platform():
    sess, page = _FakeSession(), _FakePage()
    inj = OSLevelInjector(sess, page, backend=_FakeOSBackend(), platform="linux")
    assert inj.available() is True


def test_os_level_unavailable_on_unsupported_platform():
    sess, page = _FakeSession(), _FakePage()
    inj = OSLevelInjector(sess, page, backend=_FakeOSBackend(), platform="sunos")
    assert inj.available() is False


def test_select_injector_downgrades_to_cdp_without_os_backend():
    sess, page = _FakeSession(), _FakePage()
    inj = select_injector(sess, page)
    assert isinstance(inj, CDPInjector)
    assert inj.path == "cdp_fallback"


def test_select_injector_prefers_available_os_backend():
    sess, page = _FakeSession(), _FakePage()
    inj = select_injector(sess, page, os_backend=_FakeOSBackend())
    assert isinstance(inj, OSLevelInjector)
    assert inj.path == "os_level"


# ------------------------- humanize 诚实降级 & 路径可观测 -------------------------


def test_human_click_downgrades_and_reports_path():
    sess, page = _FakeSession(), _FakePage()
    synth = BiomechanicalSampler()
    path = human_click(sess, page, 1, synth, BehaviorParams(), injector=None)
    assert path == "cdp_fallback", "无 OS 能力应诚实降级 CDP"
    assert getattr(sess, "last_injection_path") == "cdp_fallback", "降级对上层可观测"
    # 采样仍经 CDP 注入落地（生物力学性质不因路径切换而改变）。
    assert any(c[1].get("type") == "mousePressed" for c in sess.conn.calls)


def test_human_click_uses_os_level_when_available():
    sess, page = _FakeSession(), _FakePage()
    backend = _FakeOSBackend()
    inj = OSLevelInjector(sess, page, backend=backend, platform="linux")
    synth = BiomechanicalSampler()
    path = human_click(sess, page, 1, synth, BehaviorParams(), injector=inj)
    assert path == "os_level"
    assert getattr(sess, "last_injection_path") == "os_level"
    # 注入经 OS 级后端而非 CDP：无 CDP Input.* 痕迹。
    assert sess.conn.calls == []
    assert any(op[0] == "press" for op in backend.ops)
    assert any(op[0] == "move" for op in backend.ops)


def test_human_scroll_reports_path_and_injects_wheel():
    sess, page = _FakeSession(), _FakePage()
    synth = BiomechanicalSampler()
    path = human_scroll(sess, page, 1, synth, BehaviorParams(), injector=None)
    assert path == "cdp_fallback"
    assert any(c[1].get("type") == "mouseWheel" for c in sess.conn.calls)


@pytest.mark.parametrize("primitive", ["click", "scroll"])
def test_unresolved_target_never_falls_back_to_viewport_center(primitive):
    sess, page = _FakeSession(), _FakePage()
    sess.element_center = lambda _ref: None
    synth = _StubSynth([])
    with pytest.raises(TargetNotActionableError, match="禁止回落 viewport center"):
        if primitive == "click":
            human_click(sess, page, 404, synth, BehaviorParams())
        else:
            human_scroll(sess, page, 404, synth, BehaviorParams())
    assert sess.conn.calls == [], "解析失败必须为零输入事件"


def test_target_center_static_guard_has_no_viewport_fallback():
    source = inspect.getsource(humanize._target_center)
    assert "viewport_size" not in source
    assert " / 2" not in source


def test_per_input_guard_stops_before_first_event():
    sess, page = _FakeSession(), _FakePage()

    def stop():
        raise RuntimeError("stale lease")

    with pytest.raises(RuntimeError, match="stale lease"):
        human_click(
            sess,
            page,
            1,
            _StubSynth([]),
            BehaviorParams(),
            input_guard=stop,
        )
    assert sess.conn.calls == []


# ------------------------- 退格键路径（human_type）-------------------------


def test_human_type_backspace_routes_to_key_not_insert_text():
    sess, page = _FakeSession(), _FakePage()
    keys = [KeySample("a", 5.0), KeySample("\b", 5.0), KeySample("b", 5.0)]
    synth = _StubSynth(keys)
    human_type(sess, page, 1, "b", False, _FakeResolver(""), synth, BehaviorParams())
    methods = [c[0] for c in sess.conn.calls]
    # 普通字符 insertText，退格 dispatchKeyEvent（rawKeyDown+keyUp）。
    assert methods == [
        "Input.insertText",
        "Input.dispatchKeyEvent",
        "Input.dispatchKeyEvent",
        "Input.insertText",
    ]
    inserted = [c[1]["text"] for c in sess.conn.calls if c[0] == "Input.insertText"]
    assert inserted == ["a", "b"]


# ------------------------- I-5：机密明文不外泄 -------------------------


def _net_typed_from_cdp(calls):
    """从 CDP 调用还原净输入（insertText 追加、Backspace 弹出）。"""
    buf = []
    for method, params, _sid in calls:
        if method == "Input.insertText":
            buf.append(params["text"])
        elif method == "Input.dispatchKeyEvent" and params.get("type") == "rawKeyDown":
            if params.get("windowsVirtualKeyCode") == 8 and buf:
                buf.pop()
    return "".join(buf)


def test_secret_plaintext_not_in_logs_session_or_sampler(caplog):
    secret = "S3cr3t-P@ssw0rd"
    sess, page = _FakeSession(), _FakePage()
    synth = BiomechanicalSampler()
    resolver = _FakeResolver(secret)
    with caplog.at_level(logging.DEBUG, logger="driver_cdp"):
        human_type(sess, page, 1, "%vault:acct/pw%", True, resolver, synth, BehaviorParams(wpm=60))
    # 明文既不入日志、不入会话观测、也不被采样器保留（无 self 缓存）。
    assert secret not in caplog.text
    assert all(secret not in n for n in sess.report_notes)
    assert secret not in repr(synth)
    assert secret not in repr(synth.__dict__)
    # 但明文确经注入器正确送入浏览器（净输入 == 明文），证明纪律不牺牲正确性。
    assert _net_typed_from_cdp(sess.conn.calls) == secret
