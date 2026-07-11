"""chrome 探测与启动参数构造的单测（tasks 1.3 / 2.1 传输形状）。"""

from __future__ import annotations

import os

import pytest

from driver_cdp import chrome
from driver_cdp.errors import ChromeNotFoundError


def test_find_chrome_env_override_missing_raises(monkeypatch):
    monkeypatch.setenv(chrome._ENV_OVERRIDE, "/nonexistent/chrome")
    with pytest.raises(ChromeNotFoundError):
        chrome.find_chrome()


def test_find_chrome_env_override_used(monkeypatch, tmp_path):
    fake = tmp_path / "chrome"
    fake.write_text("#!/bin/sh\n")
    os.chmod(fake, 0o755)
    monkeypatch.setenv(chrome._ENV_OVERRIDE, str(fake))
    assert chrome.find_chrome() == str(fake)


def test_launch_spec_argv_has_pipe_not_port_not_headless(tmp_path):
    spec = chrome.ChromeLaunchSpec(
        executable="/bin/true",
        user_data_dir=str(tmp_path),
    )
    argv = spec.argv()
    assert "--remote-debugging-pipe" in argv
    assert all(not a.startswith("--remote-debugging-port") for a in argv)
    assert all(a != "--headless" and not a.startswith("--headless=") for a in argv)


def test_launch_spec_rejects_headless_extra_arg(tmp_path):
    spec = chrome.ChromeLaunchSpec(
        executable="/bin/true",
        user_data_dir=str(tmp_path),
        extra_args=("--headless=new",),
    )
    with pytest.raises(ValueError):
        spec.argv()


def test_launch_spec_rejects_port_extra_arg(tmp_path):
    spec = chrome.ChromeLaunchSpec(
        executable="/bin/true",
        user_data_dir=str(tmp_path),
        extra_args=("--remote-debugging-port=9222",),
    )
    with pytest.raises(ValueError):
        spec.argv()


def test_build_launch_spec_with_proxy(tmp_path, monkeypatch):
    fake = tmp_path / "chrome"
    fake.write_text("#!/bin/sh\n")
    os.chmod(fake, 0o755)
    monkeypatch.setenv(chrome._ENV_OVERRIDE, str(fake))
    spec = chrome.build_launch_spec(str(tmp_path), proxy_url="http://127.0.0.1:8888")
    argv = spec.argv()
    assert "--proxy-server=http://127.0.0.1:8888" in argv
