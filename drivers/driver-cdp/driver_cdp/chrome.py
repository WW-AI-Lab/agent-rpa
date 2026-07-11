"""channel=chrome 探测与启动参数构造。

传输不变量固化在此层（对应 spec `driver-cdp`）：
- SHALL 以 `--remote-debugging-pipe` 走 pipe，不开放 TCP 调试端口；
- SHALL NOT 传入 `--remote-debugging-port`；
- SHALL NOT 传入 `--headless` / `--headless=new`（headful 真实 Chrome）；
- 探测不到 channel=chrome 时明确报错，不降级伪装（design Risks）。
"""

from __future__ import annotations

import os
import platform
import shutil
from dataclasses import dataclass, field

from .errors import ChromeNotFoundError

# 各平台 channel=chrome（stable，非 Chromium）常见安装路径。顺序即优先级。
_MACOS_CANDIDATES = [
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    os.path.expanduser("~/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
]
_LINUX_CANDIDATES = [
    "/opt/google/chrome/chrome",
    "/usr/bin/google-chrome",
    "/usr/bin/google-chrome-stable",
]
_LINUX_PATH_NAMES = ["google-chrome", "google-chrome-stable", "chrome"]
_WINDOWS_CANDIDATES = [
    r"C:\Program Files\Google\Chrome\Application\chrome.exe",
    r"C:\Program Files (x86)\Google\Chrome\Application\chrome.exe",
]

# 环境变量覆盖：允许非标准安装位置显式指定，仍必须是真实 Chrome。
_ENV_OVERRIDE = "PRAXIS_CHROME_PATH"


def find_chrome() -> str:
    """返回系统安装的 channel=chrome 可执行路径。

    探测失败时抛出 ChromeNotFoundError，绝不回退到 Chromium/无头伪装
    （若降级会破坏 T2 的"真实 Chrome 版本+TLS+渲染栈形状"前提）。
    """
    override = os.environ.get(_ENV_OVERRIDE)
    if override:
        if os.path.isfile(override) and os.access(override, os.X_OK):
            return override
        raise ChromeNotFoundError(
            f"{_ENV_OVERRIDE}={override!r} 指向的 Chrome 不存在或不可执行"
        )

    system = platform.system()
    if system == "Darwin":
        candidates = _MACOS_CANDIDATES
    elif system == "Linux":
        candidates = list(_LINUX_CANDIDATES)
        for name in _LINUX_PATH_NAMES:
            found = shutil.which(name)
            if found:
                candidates.append(found)
    elif system == "Windows":
        candidates = _WINDOWS_CANDIDATES
    else:
        candidates = []

    for path in candidates:
        if path and os.path.isfile(path) and os.access(path, os.X_OK):
            return path

    raise ChromeNotFoundError(
        "未找到 channel=chrome 真实 Chrome；请安装 Google Chrome 或设置 "
        f"{_ENV_OVERRIDE}。T2 不降级为 Chromium/无头伪装。"
    )


# 关闭首启噪声与更新弹窗等，只影响可用性、不制造自动化痕迹的稳态基础参数。
# 明确不含 --headless、不含 --remote-debugging-port（不变量见模块 docstring）。
#
# --disable-blink-features=AutomationControlled 是 T2 的关键：调试连接下 Chrome
# 默认置 navigator.webdriver=true 并显示自动化横幅，这是第①层强痕迹；该 flag
# 去除该痕迹（nodriver 一系同样依赖它），使 SelfCheck 的 webdriver 探针可通过。
_BASE_ARGS = [
    "--no-first-run",
    "--no-default-browser-check",
    "--disable-background-networking",
    "--disable-breakpad",
    "--disable-component-update",
    "--disable-blink-features=AutomationControlled",
    "--homepage=about:blank",
    "about:blank",
]


@dataclass(frozen=True)
class ChromeLaunchSpec:
    """一次 Chrome 启动的完整规格（不可变，便于测试与审计命令行）。"""

    executable: str
    user_data_dir: str
    extra_args: tuple[str, ...] = field(default_factory=tuple)

    def argv(self) -> list[str]:
        """构造启动 argv。

        固定包含 `--remote-debugging-pipe`；固定不含 `--remote-debugging-port`
        与 `--headless`。构造后自校验，违反即抛错（把不变量前移到构造期）。
        """
        args = [
            self.executable,
            "--remote-debugging-pipe",
            f"--user-data-dir={self.user_data_dir}",
            *self.extra_args,
            *_BASE_ARGS,
        ]
        _assert_transport_shape(args)
        return args


def _assert_transport_shape(argv: list[str]) -> None:
    """守 T2 传输形状：pipe、无 TCP 端口、headful。"""
    joined = " ".join(argv)
    if "--remote-debugging-pipe" not in argv:
        raise ValueError("Chrome argv 必须包含 --remote-debugging-pipe")
    for arg in argv:
        if arg.startswith("--remote-debugging-port"):
            raise ValueError("Chrome argv 不得包含 --remote-debugging-port（T2 禁 TCP 调试端口）")
        if arg == "--headless" or arg.startswith("--headless="):
            raise ValueError("Chrome argv 不得包含 --headless（T2 headful 真实 Chrome）")
    # about:blank 起始页避免首个真实导航前触发无关网络。
    if "about:blank" not in joined:
        raise ValueError("Chrome argv 应以 about:blank 起始，避免首启噪声")


def build_launch_spec(user_data_dir: str, proxy_url: str | None = None) -> ChromeLaunchSpec:
    """构造启动规格。proxy_url 存在时经 --proxy-server 走浏览器自身出口。"""
    extra: list[str] = []
    if proxy_url:
        extra.append(f"--proxy-server={proxy_url}")
    return ChromeLaunchSpec(
        executable=find_chrome(),
        user_data_dir=user_data_dir,
        extra_args=tuple(extra),
    )
