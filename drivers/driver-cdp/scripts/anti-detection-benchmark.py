#!/usr/bin/env python3
"""抗检测基准（tasks 7.5；对应蓝图 SC3，"过第③层"）。

把"过第③层"的可复跑判定固化为基准：裸 CDP + 无 `Runtime.enable` + 无 TCP 调试端口
+ `SelfCheck` 通过。可纳入 CI（需真实 headful Chrome）。

用法：
  python scripts/anti-detection-benchmark.py            # 仅跑第③层不变量（离线）
  python scripts/anti-detection-benchmark.py --target https://bot.sannysoft.com
                                                        # 附带对开放检测靶站取证（需联网）

退出码 0=基准通过；非 0=某项第③层不变量未达成。靶站取证仅记录、不作为门槛
（靶站可用性/网络不稳定不应使 CI 失败；门槛是第③层不变量）。
"""

from __future__ import annotations

import argparse
import json
import os
import sys

_HERE = os.path.dirname(os.path.abspath(__file__))
_DRIVER_ROOT = os.path.dirname(_HERE)
if _DRIVER_ROOT not in sys.path:
    sys.path.insert(0, _DRIVER_ROOT)

from driver_cdp.browser import launch_browser  # noqa: E402
from driver_cdp.fingerprint import build_injection_script, profile_for  # noqa: E402
from driver_cdp.perception import navigate, snapshot  # noqa: E402
from driver_cdp.selfcheck import SelfChecker, has_tcp_debug_port  # noqa: E402
from driver_cdp.session import Session  # noqa: E402


def run_benchmark(target: str | None = None) -> dict:
    profile_name = "mac-m4-chrome-stable"
    fp = profile_for(profile_name)
    browser = launch_browser()
    checks: dict[str, object] = {}
    try:
        browser.wait_ready(timeout=25)
        session = Session(
            id="bench", browser=browser, profile=profile_name, seed="bench", tier=3
        )
        session.init_scripts.append(build_injection_script(fp))
        page = session.create_page("about:blank")

        argv = browser.argv
        checks["cmdline_has_pipe"] = "--remote-debugging-pipe" in argv
        checks["cmdline_no_tcp_port"] = all(
            not a.startswith("--remote-debugging-port") for a in argv
        )
        checks["cmdline_no_headless"] = all(
            a != "--headless" and not a.startswith("--headless=") for a in argv
        )
        checks["no_tcp_debug_port_runtime"] = not has_tcp_debug_port(browser.pid)

        if target:
            navigate(session, page, target)
        result = SelfChecker(session, injected_profile=fp).run(page)
        checks["selfcheck_usable"] = result.usable
        checks["no_runtime_enable"] = not browser.connection.called_runtime_enable()
        checks["probes"] = [p.note() for p in result.probes]

        if target:
            snap = snapshot(session, page)
            checks["target"] = target
            checks["target_ax_nodes"] = len(snap.nodes)
            checks["target_screenshot_bytes"] = len(snap.screenshot_png)
    finally:
        browser.close()
    return checks


# 第③层门槛：这些必须全部为真，基准才算"过第③层"。
_GATE_KEYS = [
    "cmdline_has_pipe",
    "cmdline_no_tcp_port",
    "cmdline_no_headless",
    "no_tcp_debug_port_runtime",
    "no_runtime_enable",
    "selfcheck_usable",
]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--target", default=None, help="可选：开放检测靶站 URL（取证，非门槛）")
    args = ap.parse_args()

    checks = run_benchmark(args.target)
    print(json.dumps(checks, ensure_ascii=False, indent=2))

    failed = [k for k in _GATE_KEYS if not checks.get(k)]
    if failed:
        print(f"\nANTI-DETECTION BENCHMARK: FAILED（未达成第③层不变量: {failed}）", file=sys.stderr)
        return 1
    print("\nANTI-DETECTION BENCHMARK: PASS（裸 CDP + 无 Runtime.enable + 无 TCP 端口 + SelfCheck 通过）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
