"""headful channel=chrome 的 pipe 模式启动与受控生命周期（tasks 2.1 / 2.3）。

Chrome 的 `--remote-debugging-pipe`（POSIX）固定用 fd 3 读命令、fd 4 写响应。
本模块创建两条 os.pipe，将驱动侧的两端在子进程 preexec 中 dup2 到 3/4，
从而 CDP 帧只走 pipe、不经任何 TCP 端口（守 spec："无 TCP 调试端口"）。

生命周期：launch() 起进程并建立 CDPConnection；close() 连带终止 Chrome、
回收 pipe fd、reap 子进程，不留孤儿进程与残留端口（tasks 2.3）。
"""

from __future__ import annotations

import os
import subprocess
import tempfile
import time
from typing import Optional

from .cdp import CDPConnection
from .chrome import ChromeLaunchSpec, build_launch_spec
from .errors import CDPError


class Browser:
    """一个受控的 headful Chrome 进程及其 CDP-over-pipe 连接。"""

    def __init__(self, spec: ChromeLaunchSpec, owns_user_data_dir: bool = False) -> None:
        self._spec = spec
        self._owns_user_data_dir = owns_user_data_dir
        self._proc: Optional[subprocess.Popen] = None
        self._conn: Optional[CDPConnection] = None
        self._read_fd: Optional[int] = None
        self._write_fd: Optional[int] = None

    @property
    def connection(self) -> CDPConnection:
        if self._conn is None:
            raise CDPError("Browser 尚未 launch")
        return self._conn

    @property
    def argv(self) -> list[str]:
        return self._spec.argv()

    @property
    def pid(self) -> int | None:
        return self._proc.pid if self._proc else None

    def launch(self) -> CDPConnection:
        """起 Chrome 进程并返回其 CDP 连接。"""
        # pipe1：Chrome 写响应（其 fd4）→ 驱动读。
        driver_read_fd, chrome_write_fd = os.pipe()
        # pipe2：驱动写命令 → Chrome 读（其 fd3）。
        chrome_read_fd, driver_write_fd = os.pipe()

        def _child_setup() -> None:
            # 先把源 fd 抬到 >4，避免与目标 3/4 碰撞后自我覆盖；再 dup2 到 3/4。
            r = chrome_read_fd
            w = chrome_write_fd
            while r <= 4:
                r = os.dup(r)
            while w <= 4:
                w = os.dup(w)
            os.dup2(r, 3)
            os.dup2(w, 4)

        argv = self._spec.argv()
        # close_fds=False + 默认非继承(CLOEXEC) fd：只有 dup2 出的 3/4（无 CLOEXEC）
        # 会传给 Chrome，其它 fd（grpc socket 等）不泄漏到子进程。
        self._proc = subprocess.Popen(
            argv,
            preexec_fn=_child_setup,
            close_fds=False,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        # 关闭驱动进程内不再需要的 Chrome 侧 fd。
        os.close(chrome_read_fd)
        os.close(chrome_write_fd)

        self._read_fd = driver_read_fd
        self._write_fd = driver_write_fd
        reader = os.fdopen(driver_read_fd, "rb", buffering=0)
        writer = os.fdopen(driver_write_fd, "wb", buffering=0)
        self._conn = CDPConnection(reader, writer)
        return self._conn

    def wait_ready(self, timeout: float = 20.0) -> None:
        """等待 CDP 就绪：用一个不触发 Runtime.enable 的轻量命令探活。"""
        deadline = time.monotonic() + timeout
        last_exc: Exception | None = None
        while time.monotonic() < deadline:
            if self._proc and self._proc.poll() is not None:
                raise CDPError(
                    f"Chrome 进程在就绪前退出，code={self._proc.returncode}"
                )
            try:
                # Browser.getVersion 不需要任何 domain enable，是安全探活命令。
                self.connection.send("Browser.getVersion", timeout=2.0)
                return
            except CDPError as exc:
                last_exc = exc
                time.sleep(0.1)
        raise CDPError(f"Chrome CDP 就绪超时：{last_exc}")

    def close(self, timeout: float = 5.0) -> None:
        """连带关闭 Chrome、回收 pipe、reap 子进程（tasks 2.3 / 7.8）。"""
        if self._conn is not None:
            self._conn.close()
            self._conn = None
        proc = self._proc
        if proc is not None and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=timeout)
        self._proc = None
        # fdopen 已接管 read/write fd，close 由 CDPConnection.close 完成；
        # 若 launch 半途失败，这里兜底关闭。
        for fd in (self._read_fd, self._write_fd):
            if fd is not None:
                try:
                    os.close(fd)
                except OSError:
                    pass
        self._read_fd = None
        self._write_fd = None
        if self._owns_user_data_dir:
            _rmtree_quiet(self._spec.user_data_dir)


def _rmtree_quiet(path: str) -> None:
    import shutil

    try:
        shutil.rmtree(path, ignore_errors=True)
    except OSError:
        pass


def launch_browser(proxy_url: str | None = None) -> Browser:
    """便捷入口：为一个新会话创建临时 user-data-dir 并启动 headful Chrome。"""
    user_data_dir = tempfile.mkdtemp(prefix="praxis-cdp-")
    spec = build_launch_spec(user_data_dir, proxy_url=proxy_url)
    browser = Browser(spec, owns_user_data_dir=True)
    browser.launch()
    return browser
