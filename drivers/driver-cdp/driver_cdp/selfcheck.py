"""stealth-selfcheck 一致性自检（tasks 4.1 / 4.2 / 4.3；capability stealth-selfcheck）。

会话 Warming 后运行探针集，产出逐项结果 + 整体 usable 判定。任一关键项失败 →
usable=false，会话不得进入 Ready（拒启收口在 server 层 task 4.4）。

探针分三类：
- 无自动化痕迹（4.1）：navigator.webdriver、HeadlessChrome、自动化注入全局；
- 传输形状（4.2）：无 CDP TCP 调试端口、本会话未调用 Runtime.enable；
- 指纹面自洽（4.3）：UA/UA-CH 的 OS 家族与 WebGL renderer/平台字段一致。
"""

from __future__ import annotations

import platform
import re
import subprocess
from dataclasses import dataclass, field
from typing import Optional


@dataclass
class ProbeResult:
    name: str
    passed: bool
    observed: str = ""
    expected: str = ""

    def note(self) -> str:
        status = "PASS" if self.passed else "FAIL"
        base = f"[{status}] {self.name}"
        if not self.passed and (self.observed or self.expected):
            base += f" (observed={self.observed!r} expected={self.expected!r})"
        return base


@dataclass
class CoherenceResult:
    probes: list[ProbeResult] = field(default_factory=list)

    @property
    def usable(self) -> bool:
        return all(p.passed for p in self.probes)

    def add(self, probe: ProbeResult) -> None:
        self.probes.append(probe)

    def failed(self) -> list[ProbeResult]:
        return [p for p in self.probes if not p.passed]

    # -- 映射到 proto CoherenceReport（字段最小化，逐项细节进 notes）--------

    def webdriver_trace(self) -> bool:
        return any(p.name == "navigator.webdriver" and not p.passed for p in self.probes)

    def headless_trace(self) -> bool:
        return any(p.name == "headless_trace" and not p.passed for p in self.probes)

    def coherent(self) -> bool:
        return all(
            p.passed for p in self.probes if p.name in _COHERENCE_PROBE_NAMES
        )

    def notes(self) -> list[str]:
        head = [f"usable={self.usable}"]
        return head + [p.note() for p in self.probes]


_COHERENCE_PROBE_NAMES = {"fingerprint_os_family", "webgl_platform_consistency"}


def _os_family_from_ua(ua: str) -> str:
    u = ua.lower()
    if "windows" in u:
        return "Windows"
    if "mac os" in u or "macintosh" in u:
        return "macOS"
    if "linux" in u or "x11" in u:
        return "Linux"
    return "Unknown"


def _os_family_from_webgl(renderer: str) -> str:
    r = (renderer or "").lower()
    if "apple" in r or "metal" in r:
        return "macOS"
    if "direct3d" in r or "d3d" in r:
        return "Windows"
    if "mesa" in r or "llvmpipe" in r or "opengl" in r:
        return "Linux"
    return "Unknown"


def has_tcp_debug_port(pid: Optional[int]) -> bool:
    """检查给定 Chrome 进程是否有 TCP LISTEN 套接字（应恒为否；pipe 模式）。

    posix 用 lsof 探测；探测不可用时保守返回 False（不制造伪失败），并由
    命令行/启动参数断言兜底（chrome.py 已禁 --remote-debugging-port）。
    """
    if pid is None:
        return False
    if platform.system() == "Windows":
        return False
    try:
        out = subprocess.run(
            ["lsof", "-nP", "-p", str(pid)],
            capture_output=True,
            text=True,
            timeout=5,
        ).stdout
    except (OSError, subprocess.SubprocessError):
        return False
    for line in out.splitlines():
        if "TCP" in line and "LISTEN" in line:
            return True
    return False


# 页面内探针脚本：一次性收集所需上下文信号（无 Runtime.enable）。
_PAGE_PROBE_JS = r"""
(() => {
  const out = {};
  out.webdriver = navigator.webdriver;
  out.ua = navigator.userAgent || '';
  out.platform = navigator.platform || '';
  out.uaPlatform = (navigator.userAgentData && navigator.userAgentData.platform) || '';
  // 自动化注入全局：chromedriver 的 cdc_ 变量、常见自动化框架标记。
  const autoGlobals = [];
  for (const k of Object.getOwnPropertyNames(window)) {
    if (/^cdc_|^\$cdc_|__nightmare|__webdriver|__selenium|_phantom|callPhantom/.test(k)) {
      autoGlobals.push(k);
    }
  }
  for (const k of Object.getOwnPropertyNames(document)) {
    if (/^\$cdc_|^cdc_/.test(k)) autoGlobals.push(k);
  }
  out.autoGlobals = autoGlobals;
  // WebGL renderer（经指纹注入 shim 后应与画像一致）。
  try {
    const c = document.createElement('canvas');
    const gl = c.getContext('webgl') || c.getContext('experimental-webgl');
    if (gl) {
      const dbg = gl.getExtension('WEBGL_debug_renderer_info');
      out.webglRenderer = dbg ? gl.getParameter(dbg.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER);
      out.webglVendor = dbg ? gl.getParameter(dbg.UNMASKED_VENDOR_WEBGL) : gl.getParameter(gl.VENDOR);
    } else { out.webglRenderer = ''; out.webglVendor = ''; }
  } catch (e) { out.webglRenderer = ''; out.webglVendor = ''; }
  out.injectedFingerprint = window.__praxisFingerprint || null;
  return out;
})()
"""


class SelfChecker:
    """对一个会话运行自检探针，产出 CoherenceResult。"""

    def __init__(self, session, injected_profile=None) -> None:
        self._session = session
        self._profile = injected_profile

    def run(self, page) -> CoherenceResult:
        result = CoherenceResult()
        signals = self._collect_page_signals(page)

        self._probe_webdriver(result, signals)
        self._probe_headless(result, signals)
        self._probe_auto_globals(result, signals)
        self._probe_no_runtime_enable(result)
        self._probe_no_tcp_port(result)
        self._probe_fingerprint_coherence(result, signals)
        return result

    def _collect_page_signals(self, page) -> dict:
        try:
            val = self._session.eval_value(page, _PAGE_PROBE_JS)
        except Exception as exc:  # 页面探针失败本身即不可投用信号
            return {"_error": str(exc)}
        return val if isinstance(val, dict) else {"_error": "probe returned non-object"}

    def _probe_webdriver(self, result: CoherenceResult, s: dict) -> None:
        wd = s.get("webdriver")
        passed = wd in (False, None)
        result.add(ProbeResult("navigator.webdriver", passed, observed=str(wd), expected="false/undefined"))

    def _probe_headless(self, result: CoherenceResult, s: dict) -> None:
        ua = s.get("ua", "")
        passed = "HeadlessChrome" not in ua and "Headless" not in ua
        result.add(ProbeResult("headless_trace", passed, observed=ua[:60], expected="no HeadlessChrome"))

    def _probe_auto_globals(self, result: CoherenceResult, s: dict) -> None:
        globals_found = s.get("autoGlobals", []) or []
        passed = len(globals_found) == 0
        result.add(ProbeResult("automation_globals", passed, observed=str(globals_found), expected="[]"))

    def _probe_no_runtime_enable(self, result: CoherenceResult) -> None:
        called = self._session.conn.called_runtime_enable()
        result.add(ProbeResult("no_runtime_enable", not called, observed=str(called), expected="never called"))

    def _probe_no_tcp_port(self, result: CoherenceResult) -> None:
        pid = self._session.browser.pid
        has_port = has_tcp_debug_port(pid)
        result.add(ProbeResult("no_tcp_debug_port", not has_port, observed=str(has_port), expected="no TCP LISTEN"))

    def _probe_fingerprint_coherence(self, result: CoherenceResult, s: dict) -> None:
        ua = s.get("ua", "")
        webgl_renderer = s.get("webglRenderer", "") or ""
        ua_family = _os_family_from_ua(ua)
        webgl_family = _os_family_from_webgl(webgl_renderer)

        # 4.3 主判：UA 家族与 WebGL 家族一致（不出现 "Mac UA 配 Linux WebGL"）。
        consistent = (
            ua_family != "Unknown"
            and webgl_family != "Unknown"
            and ua_family == webgl_family
        )
        result.add(
            ProbeResult(
                "webgl_platform_consistency",
                consistent,
                observed=f"ua={ua_family},webgl={webgl_family}",
                expected="same OS family",
            )
        )

        # 若有注入画像，进一步核对其 osFamily 与两面一致。
        if self._profile is not None:
            expected_family = self._profile.os_family
            aligned = ua_family == expected_family and webgl_family == expected_family
            result.add(
                ProbeResult(
                    "fingerprint_os_family",
                    aligned,
                    observed=f"ua={ua_family},webgl={webgl_family}",
                    expected=expected_family,
                )
            )
