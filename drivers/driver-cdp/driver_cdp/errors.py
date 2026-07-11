"""驱动内部错误类型。

统一在 server 层映射为 gRPC status，避免把 Python traceback / 明文泄漏到边界。
"""

from __future__ import annotations


class DriverError(Exception):
    """驱动层可预期错误基类。"""


class ChromeNotFoundError(DriverError):
    """探测不到 channel=chrome 可执行文件。

    对应 design Risks：缺失时明确报错，SHALL NOT 降级伪装成其它浏览器。
    """


class CDPError(DriverError):
    """CDP 命令返回错误或传输异常。"""


class CDPProtocolViolation(DriverError):
    """驱动内部违反了 T2 传输约束（如试图调用 Runtime.enable）。

    这是编程错误的护栏，用于把"无 Runtime.enable"不变量固化在传输层而非仅靠测试。
    """


class SessionNotFoundError(DriverError):
    """引用了不存在的会话句柄。"""


class EscalationRequired(DriverError):
    """命中需人工介入的硬挑战（图形/音频验证码、风控人机）。

    携带原因，供上层经 onEscalation 决策；驱动 SHALL NOT 盲目自动对抗（SC4）。
    """
