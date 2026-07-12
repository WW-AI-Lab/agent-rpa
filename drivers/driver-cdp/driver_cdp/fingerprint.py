"""一致性指纹注入接口 + 派生指纹消费（tasks 3.6 / fingerprint-coherence 5.5）。

注入时机与接口：Warming 阶段经 addScriptToEvaluateOnNewDocument 在 top-of-frame、
任何页面脚本之前注入（守 spec "指纹脚本在页面脚本前注入"）。

指纹来源（fingerprint-coherence 落地后）：
- LaunchSessionRequest 携带控制面派生的 FingerprintSpec 时，驱动消费**真实派生结果**
  （`profile_from_spec`）——吃 seed、跨面自洽、字节级稳定，取代旧的"从 profile 名猜占位"。
- 未携带时回退占位画像（`profile_for`，向后兼容）：从 profile 名推断 OS 家族给一族
  占位值，供 SelfCheck 探针有可核对对象。派生本体绝不在驱动侧重造（控制面单源，I-3）。
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field


@dataclass(frozen=True)
class FingerprintProfile:
    """一个指纹画像（占位或消费自控制面派生 FingerprintSpec）。字段够 SelfCheck 做
    跨面自洽核对，并驱动 top-of-frame 注入。"""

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

    @classmethod
    def from_dict(cls, d: dict) -> "FingerprintProfile":
        """从 as_dict 的产物重建画像，供 SelfCheck 复用 Warming 期选定的同一画像
        （不重新猜测，保证注入与核对同源）。"""
        return cls(
            os_family=d.get("osFamily", ""),
            platform=d.get("platform", ""),
            ua_platform=d.get("uaPlatform", ""),
            webgl_vendor=d.get("webglVendor", ""),
            webgl_renderer=d.get("webglRenderer", ""),
        )


def _norm_family(os_family: str) -> str:
    """把控制面族名（macOS/Windows/Linux，任意大小写）归一到驱动侧标准族名。"""
    f = (os_family or "").strip().lower()
    if f == "macos":
        return "macOS"
    if f == "windows":
        return "Windows"
    if f == "linux":
        return "Linux"
    return os_family or "macOS"


def profile_from_spec(spec) -> FingerprintProfile:
    """从控制面派生的 FingerprintSpec（proto message）消费真实指纹画像。

    读取跨面自洽的派生值——os_family 单一家族源、navigator.platform、UA-CH platform、
    WebGL vendor/renderer——驱动只做注入不做派生（守 I-3 控制面单源）。UnmaskedVendor/
    Renderer 为空时回落 Vendor/Renderer。
    """
    ch = spec.client_hints
    webgl = spec.webgl
    return FingerprintProfile(
        os_family=_norm_family(spec.os_family),
        platform=ch.navigator_platform,
        ua_platform=ch.platform,
        webgl_vendor=webgl.unmasked_vendor or webgl.vendor,
        webgl_renderer=webgl.unmasked_renderer or webgl.renderer,
    )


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
    if (fp.platform) {
      Object.defineProperty(navigator, 'platform', {
        get: () => fp.platform, configurable: true
      });
    }
  } catch (e) {}
  try {
    const shim = (proto) => {
      if (!proto || !proto.getParameter) return;
      const orig = proto.getParameter;
      proto.getParameter = function(p) {
        // UNMASKED_VENDOR_WEBGL=37445, UNMASKED_RENDERER_WEBGL=37446
        if (p === 37445) return fp.webglVendor;
        if (p === 37446) return fp.webglRenderer;
        return orig.call(this, p);
      };
    };
    shim(typeof WebGLRenderingContext !== 'undefined' && WebGLRenderingContext.prototype);
    shim(typeof WebGL2RenderingContext !== 'undefined' && WebGL2RenderingContext.prototype);
  } catch (e) {}
})();
"""
