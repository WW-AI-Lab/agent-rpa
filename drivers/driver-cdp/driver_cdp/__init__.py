"""driver-cdp (T2) 传输驱动包。

以 `--remote-debugging-pipe` 裸 CDP over pipe 直驱 headful `channel=chrome`，
经 gRPC over UDS 实现 `BrowserNode` 契约（架构不变量 I-1）。
"""

__version__ = "0.1.0"
