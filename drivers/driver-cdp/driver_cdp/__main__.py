"""driver-cdp 进程入口：`python -m driver_cdp --uds <path>`。

作为受控子进程由 Go 控制面按需拉起，经 gRPC over UDS 暴露 BrowserNode 服务。
"""

from __future__ import annotations

import argparse
import logging
import sys

from .server import run


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="driver_cdp", description="Praxis T2 CDP 传输驱动")
    parser.add_argument(
        "--uds",
        required=True,
        help="gRPC 监听的 Unix Domain Socket 路径",
    )
    parser.add_argument(
        "--log-level",
        default="INFO",
        help="日志级别（默认 INFO）",
    )
    args = parser.parse_args(argv)

    logging.basicConfig(
        level=getattr(logging, args.log_level.upper(), logging.INFO),
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
    )
    run(args.uds)
    return 0


if __name__ == "__main__":
    sys.exit(main())
