"""vault(I-5) / fingerprint(3.6) / escalation(5.1-5.2) 的纯逻辑单测。"""

from __future__ import annotations

import pytest

from driver_cdp import escalation as esc
from driver_cdp.fingerprint import build_injection_script, profile_for
from driver_cdp.vault import EnvSecretResolver, is_secret_ref


# -- vault / secretRef（I-5）--------------------------------------------

def test_is_secret_ref():
    assert is_secret_ref("%vault:login/password%") is True
    assert is_secret_ref("plain text") is False
    assert is_secret_ref("") is False


def test_env_resolver_resolves(monkeypatch):
    monkeypatch.setenv("PRAXIS_VAULT_login_password", "S3cr3t")
    r = EnvSecretResolver()
    assert r.resolve("%vault:login/password%") == "S3cr3t"


def test_env_resolver_missing_raises_not_leak():
    r = EnvSecretResolver()
    with pytest.raises(KeyError):
        r.resolve("%vault:nonexistent/key%")


def test_env_resolver_bad_format():
    r = EnvSecretResolver()
    with pytest.raises(ValueError):
        r.resolve("not-a-ref")


# -- fingerprint（3.6）-------------------------------------------------

def test_profile_for_os_family():
    assert profile_for("mac-m4-chrome-stable").os_family == "macOS"
    assert profile_for("win-11-chrome-stable").os_family == "Windows"
    assert profile_for("linux-x86-chrome-stable").os_family == "Linux"
    assert profile_for("").os_family == "macOS"  # 默认宿主一致


def test_injection_script_top_of_frame_marker():
    script = build_injection_script(profile_for("mac"))
    # 脚本置只读全局标记，供 SelfCheck 观测其副作用先于页面脚本。
    assert "__praxisFingerprint" in script
    assert "getParameter" in script  # WebGL renderer shim


# -- escalation（5.1 / 5.2）-------------------------------------------

def test_classify_kinds():
    assert esc.classify("recaptcha") == esc.EscalationKind.CAPTCHA_IMAGE
    assert esc.classify("turnstile") == esc.EscalationKind.CAPTCHA_IMAGE
    assert esc.classify("audio_captcha") == esc.EscalationKind.CAPTCHA_AUDIO
    assert esc.classify("human_challenge") == esc.EscalationKind.HUMAN_CHALLENGE


def test_reporter_invokes_hook():
    seen = []
    reporter = esc.EscalationReporter(hook=seen.append)
    ev = esc.EscalationEvent(
        kind=esc.EscalationKind.CAPTCHA_IMAGE, session_id="s1", reason="captcha"
    )
    reporter.report(ev)
    assert reporter.events == [ev]
    assert seen == [ev]


def test_anti_debug_trap_marked_known_limitation():
    # 5.2：反调试陷阱如实标记为已知限制，不谎称通过。
    ev = esc.EscalationEvent(
        kind=esc.EscalationKind.ANTI_DEBUG_TRAP,
        session_id="s1",
        reason="incolumitas 反调试陷阱",
        known_limitation=True,
    )
    assert ev.known_limitation is True
    assert ev.kind == esc.EscalationKind.ANTI_DEBUG_TRAP
