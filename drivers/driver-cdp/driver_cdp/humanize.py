"""拟人输入原语的执行（tasks 3.3 / 3.4）。

消费 behavior.BehaviorSynthesizer 采样出的轨迹/时序，经 CDP Input.* 注入。
本 change 用 CDP 输入作为**保底路径**；行为合成接口可注入，未来（M3
behavior-synthesis）替换为 OS 级/CDP-Patches 注入时，本文件对上层不变。

I-5：HumanType 的 secretRef 分支在本地经 vault 解引用为明文，仅驻内存、仅经
Input 注入；明文绝不写日志、不回流 response、不落盘。
"""

from __future__ import annotations

import time

from .behavior import BehaviorParams, BehaviorSynthesizer
from .session import Page, Session
from .vault import SecretResolver, is_secret_ref

# dt_ms 到真实 sleep 的缩放：保留"非零、有序"节奏但避免单动作过慢拖垮回放。
# 值 <1 表示按比例压缩；仍保证每段 sleep>0（守"非零时延"的可观测性）。
_TIME_SCALE = 0.2


def _sleep_ms(ms: float) -> None:
    time.sleep(max(0.0005, ms * _TIME_SCALE / 1000.0))


def _target_center(session: Session, page: Page, element_ref: int) -> tuple[float, float]:
    """元素中心；重解析失败时保底回落到视口中心（不因缺元素使 RPC 失败）。"""
    center = session.element_center(element_ref)
    if center is not None:
        return center
    w, h = session.viewport_size(page)
    return (w / 2.0, h / 2.0)


def human_click(
    session: Session,
    page: Page,
    element_ref: int,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
) -> None:
    target = _target_center(session, page, element_ref)
    start = session.last_pointer
    path = synth.sample_pointer_path(start, target, params)
    conn = session.conn
    sid = page.cdp_session_id
    for pt in path:
        conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseMoved", "x": pt.x, "y": pt.y},
            session_id=sid,
        )
        _sleep_ms(pt.dt_ms)
    tx, ty = target
    conn.send(
        "Input.dispatchMouseEvent",
        {"type": "mousePressed", "x": tx, "y": ty, "button": "left", "clickCount": 1},
        session_id=sid,
    )
    _sleep_ms(40.0)
    conn.send(
        "Input.dispatchMouseEvent",
        {"type": "mouseReleased", "x": tx, "y": ty, "button": "left", "clickCount": 1},
        session_id=sid,
    )
    session.last_pointer = target


def human_type(
    session: Session,
    page: Page,
    element_ref: int,
    text_or_ref: str,
    is_secret: bool,
    resolver: SecretResolver,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
) -> None:
    """键入文本或 secretRef。

    is_secret=True 时 text_or_ref 是 `%vault:...%`，本地解引用；resolved 明文
    只存在于本函数局部变量，用后不保留、不记录。
    """
    if is_secret:
        if not is_secret_ref(text_or_ref):
            raise ValueError("secret_ref 分支要求 %vault:...% 占位格式")
        resolved = resolver.resolve(text_or_ref)
    else:
        resolved = text_or_ref

    session.focus_element(page, element_ref)
    keys = synth.sample_typing(resolved, params)
    conn = session.conn
    sid = page.cdp_session_id
    try:
        for k in keys:
            # insertText 直接插入字符，避免 keymap 复杂度；逐字带人类量级时延。
            conn.send("Input.insertText", {"text": k.char}, session_id=sid)
            _sleep_ms(k.dt_ms)
    finally:
        # 显式清除本地明文引用（防御性；Python 无法强制擦除，但缩短驻留）。
        resolved = ""
        del keys


def human_scroll(
    session: Session,
    page: Page,
    element_ref: int,
    synth: BehaviorSynthesizer,
    params: BehaviorParams,
) -> None:
    tx, ty = _target_center(session, page, element_ref)
    # 默认向下滚一屏量级；具体由采样器分段（惯性减速）。
    samples = synth.sample_scroll(600.0, params)
    conn = session.conn
    sid = page.cdp_session_id
    for s in samples:
        conn.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseWheel", "x": tx, "y": ty, "deltaX": s.dx, "deltaY": s.dy},
            session_id=sid,
        )
        _sleep_ms(s.dt_ms)
