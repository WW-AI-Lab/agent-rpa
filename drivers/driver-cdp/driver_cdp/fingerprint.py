"""一致性指纹注入接口 + 占位画像（tasks 3.6）。

本 change 只落**注入时机与接口**：Warming 阶段经 addScriptToEvaluateOnNewDocument
在 top-of-frame、任何页面脚本之前注入（守 spec "指纹脚本在页面脚本前注入"）。
具体 `(profile, seed)` 派生算法属 M3 `fingerprint-coherence`；此处接受占位画像并原样注入。

占位画像故意最小：从 profile 名推断 OS 家族（mac-* → macOS），据此给 UA-CH 平台
与 WebGL vendor/renderer 一族的占位值，供 SelfCheck 的"指纹面自洽"探针有可核对对象。
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field


@dataclass(frozen=True)
class FingerprintProfile:
    """一个占位指纹画像。字段最小化，仅够 SelfCheck 做跨面自洽核对。"""

    os_family: str  # "macOS" | "Windows" | "Linux"
    platform: str  # navigator.platform，如 "MacIntel"
    ua_platform: str  # UA-CH platform，如 "macOS"
    webgl_vendor: str
    webgl_renderer: str

    def as_dict(self) -> dict:
        return {
            "osFamily": self.os_family,
            "platform": self.platform,
            "uaPlatform": self.ua_platform,
            "webglVendor": self.webgl_vendor,
            "webglRenderer": self.webgl_renderer,
        }


# 各 OS 家族的占位画像（M3 会用 (profile,seed) 派生替换）。
_MACOS = FingerprintProfile(
    os_family="macOS",
    platform="MacIntel",
    ua_platform="macOS",
    webgl_vendor="Google Inc. (Apple)",
    webgl_renderer="ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
)
_WINDOWS = FingerprintProfile(
    os_family="Windows",
    platform="Win32",
    ua_platform="Windows",
    webgl_vendor="Google Inc. (Intel)",
    webgl_renderer="ANGLE (Intel, Intel(R) UHD Graphics Direct3D11 vs_5_0 ps_5_0, D3D11)",
)
_LINUX = FingerprintProfile(
    os_family="Linux",
    platform="Linux x86_64",
    ua_platform="Linux",
    webgl_vendor="Google Inc. (Mesa)",
    webgl_renderer="ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)",
)


def profile_for(profile_name: str) -> FingerprintProfile:
    """从 profile 名推断占位画像；宿主 OS 匹配优先（03 §4：真实即最优）。"""
    name = (profile_name or "").lower()
    if name.startswith("win") or "windows" in name:
        return _WINDOWS
    if name.startswith("linux") or "linux" in name:
        return _LINUX
    # 默认 macOS（本地 Mac 宿主一致；也是最常见开发环境）。
    return _MACOS


def build_injection_script(profile: FingerprintProfile) -> str:
    """构造 top-of-frame 注入脚本。

    脚本置一个 `window.__praxisFingerprint`（供 SelfCheck 观测其副作用先于页面脚本），
    并对 WebGL getParameter 打薄 shim 使 renderer/vendor 与画像一致（占位级，非完整派生）。
    """
    payload = json.dumps(profile.as_dict())
    # runImmediately + addScriptToEvaluateOnNewDocument 保证在 top-of-frame、
    # 页面脚本之前执行；这里只做最小占位注入。
    return _INJECTION_TEMPLATE % payload


_INJECTION_TEMPLATE = """
(() => {
  const fp = %s;
  Object.defineProperty(window, '__praxisFingerprint', {
    value: fp, writable: false, enumerable: false, configurable: false
  });
  try {
    const proto = WebGLRenderingContext && WebGLRenderingContext.prototype;
    if (proto && proto.getParameter) {
      const orig = proto.getParameter;
      proto.getParameter = function(p) {
        // UNMASKED_VENDOR_WEBGL=37445, UNMASKED_RENDERER_WEBGL=37446
        if (p === 37445) return fp.webglVendor;
        if (p === 37446) return fp.webglRenderer;
        return orig.call(this, p);
      };
    }
  } catch (e) {}
})();
"""
