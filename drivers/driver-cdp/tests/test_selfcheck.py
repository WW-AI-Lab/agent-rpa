"""SelfCheck 探针判定逻辑单测（tasks 4.1/4.2/4.3；用假 session 注入探针信号）。"""

from __future__ import annotations

from driver_cdp.fingerprint import profile_for
from driver_cdp.selfcheck import SelfChecker, has_tcp_debug_port


class _FakeConn:
    def __init__(self, runtime_enable=False):
        self._re = runtime_enable

    def called_runtime_enable(self):
        return self._re


class _FakeBrowser:
    pid = None  # None → has_tcp_debug_port 返回 False（无端口）


class _FakeSession:
    """只实现 SelfChecker 需要的最小面：eval_value 回放预设的页面信号。"""

    def __init__(self, page_signals, runtime_enable=False):
        self._signals = page_signals
        self.conn = _FakeConn(runtime_enable)
        self.browser = _FakeBrowser()

    def eval_value(self, page, expr):
        return self._signals


_MAC_OK_SIGNALS = {
    "webdriver": False,
    "ua": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/150.0.0.0 Safari/537.36",
    "platform": "MacIntel",
    "uaPlatform": "macOS",
    "autoGlobals": [],
    "webglRenderer": "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified)",
    "webglVendor": "Google Inc. (Apple)",
    "injectedFingerprint": {"osFamily": "macOS"},
}


def test_all_probes_pass_on_clean_mac_session():
    sess = _FakeSession(_MAC_OK_SIGNALS)
    result = SelfChecker(sess, injected_profile=profile_for("mac-m4-chrome-stable")).run(page=object())
    assert result.usable is True, result.notes()
    assert result.webdriver_trace() is False
    assert result.headless_trace() is False
    assert result.coherent() is True


def test_webdriver_trace_fails_usable():
    sig = dict(_MAC_OK_SIGNALS, webdriver=True)
    sess = _FakeSession(sig)
    result = SelfChecker(sess, injected_profile=profile_for("mac")).run(page=object())
    assert result.usable is False
    assert result.webdriver_trace() is True


def test_headless_trace_fails_usable():
    sig = dict(_MAC_OK_SIGNALS, ua="Mozilla/5.0 HeadlessChrome/150.0.0.0")
    sess = _FakeSession(sig)
    result = SelfChecker(sess).run(page=object())
    assert result.usable is False
    assert result.headless_trace() is True


def test_automation_global_fails_usable():
    sig = dict(_MAC_OK_SIGNALS, autoGlobals=["cdc_adoQpoasnfa76pfcZLmcfl_Array"])
    sess = _FakeSession(sig)
    result = SelfChecker(sess).run(page=object())
    assert result.usable is False


def test_runtime_enable_detected_fails_usable():
    sess = _FakeSession(_MAC_OK_SIGNALS, runtime_enable=True)
    result = SelfChecker(sess).run(page=object())
    assert result.usable is False
    assert any(p.name == "no_runtime_enable" and not p.passed for p in result.probes)


def test_cross_surface_contradiction_fails_usable():
    # Mac UA 配 Linux WebGL → 跨面矛盾。
    sig = dict(_MAC_OK_SIGNALS, webglRenderer="ANGLE (Mesa, llvmpipe (LLVM 15), OpenGL 4.5)")
    sess = _FakeSession(sig)
    result = SelfChecker(sess, injected_profile=profile_for("mac")).run(page=object())
    assert result.usable is False
    assert result.coherent() is False


def test_has_tcp_debug_port_none_pid():
    assert has_tcp_debug_port(None) is False
