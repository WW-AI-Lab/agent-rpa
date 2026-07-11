"""pytest 公共夹具与路径装配。

把驱动根目录放到 sys.path，使 `driver_cdp` 可作为普通包被导入（无需安装）。
integration 标记的用例需真实 headful Chrome，默认跳过，设 PRAXIS_CDP_INTEGRATION=1 开启。
"""

from __future__ import annotations

import os
import sys

import pytest

_DRIVER_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _DRIVER_ROOT not in sys.path:
    sys.path.insert(0, _DRIVER_ROOT)


def pytest_configure(config):
    config.addinivalue_line(
        "markers", "integration: 需要真实 headful Chrome（设 PRAXIS_CDP_INTEGRATION=1 运行）"
    )


def pytest_collection_modifyitems(config, items):
    if os.environ.get("PRAXIS_CDP_INTEGRATION") == "1":
        return
    skip = pytest.mark.skip(reason="需真实 Chrome：设 PRAXIS_CDP_INTEGRATION=1 运行")
    for item in items:
        if "integration" in item.keywords:
            item.add_marker(skip)
