"""驱动侧消费控制面派生 FingerprintSpec 的离线单测（fingerprint-coherence 5.5）。

验证 driver 从携带的 FingerprintSpec 消费真实派生画像（吃 seed、跨面自洽），而非
从 profile 名猜占位；并验证注入脚本携带派生的 WebGL/platform 值。不需要真实 Chrome。
"""

from __future__ import annotations

from driver_cdp.fingerprint import (
    FingerprintProfile,
    build_injection_script,
    profile_for,
    profile_from_spec,
)
from driver_cdp.proto import browsernode_pb2 as pb


def _mac_spec() -> pb.FingerprintSpec:
    return pb.FingerprintSpec(
        os_family="macOS",
        user_agent="Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/126.0.6478.127 Safari/537.36",
        client_hints=pb.UaClientHints(platform="macOS", navigator_platform="MacIntel"),
        webgl=pb.WebglParams(
            unmasked_vendor="Google Inc. (Apple)",
            unmasked_renderer="ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)",
        ),
        chrome_version="126.0.6478.127",
    )


def test_profile_from_spec_consumes_derived_values():
    fp = profile_from_spec(_mac_spec())
    assert fp.os_family == "macOS"
    assert fp.platform == "MacIntel"
    assert fp.ua_platform == "macOS"
    assert fp.webgl_vendor == "Google Inc. (Apple)"
    assert "Apple M2" in fp.webgl_renderer  # 消费的是派生型号，非占位 M1


def test_profile_from_spec_normalizes_family_case():
    spec = _mac_spec()
    spec.os_family = "MACOS"
    assert profile_from_spec(spec).os_family == "macOS"


def test_profile_from_spec_falls_back_to_masked_webgl():
    spec = _mac_spec()
    spec.webgl.unmasked_vendor = ""
    spec.webgl.unmasked_renderer = ""
    spec.webgl.vendor = "Google Inc. (Apple)"
    spec.webgl.renderer = "ANGLE (Apple, ...)"
    fp = profile_from_spec(spec)
    assert fp.webgl_vendor == "Google Inc. (Apple)"
    assert fp.webgl_renderer == "ANGLE (Apple, ...)"


def test_injection_script_carries_derived_webgl_and_platform():
    fp = profile_from_spec(_mac_spec())
    script = build_injection_script(fp)
    assert "Apple M2" in script  # 注入的 renderer 来自派生
    assert "MacIntel" in script  # navigator.platform 来自派生
    assert "__praxisFingerprint" in script


def test_from_dict_roundtrip_for_selfcheck_reuse():
    fp = profile_from_spec(_mac_spec())
    rebuilt = FingerprintProfile.from_dict(fp.as_dict())
    assert rebuilt == fp


def test_placeholder_fallback_unchanged_when_no_spec():
    # 未携带 spec 时仍走占位画像（向后兼容），mac-* → macOS。
    fp = profile_for("mac-m4-chrome-stable")
    assert fp.os_family == "macOS"
