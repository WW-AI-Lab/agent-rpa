"""诚实边界与升级人工（tasks 5.1 / 5.2；对应蓝图 03 §8、SC4）。

责任使用底线：命中图形/音频验证码或风控人机等硬挑战时，经 onEscalation 上报
需人工介入并**停止自动对抗**；反调试陷阱（incolumitas 类，需 C++ 级修改）如实
标记为已知限制、不谎称通过，供上层据策略决定 T0 旁路或人工。
"""

from __future__ import annotations

from dataclasses import dataclass, field
from enum import Enum
from typing import Callable, Optional


class EscalationKind(str, Enum):
    CAPTCHA_IMAGE = "captcha_image"
    CAPTCHA_AUDIO = "captcha_audio"
    HUMAN_CHALLENGE = "human_challenge"  # 风控人机
    ANTI_DEBUG_TRAP = "anti_debug_trap"  # incolumitas 类，已知限制


@dataclass
class EscalationEvent:
    kind: EscalationKind
    session_id: str
    reason: str
    # known_limitation=True 表示这是"诚实标注的已知限制"而非可对抗项（5.2）。
    known_limitation: bool = False
    detail: dict = field(default_factory=dict)


# onEscalation 钩子签名：上层注入以接管人工介入决策。
EscalationHook = Callable[[EscalationEvent], None]


class EscalationReporter:
    """收集升级事件并转发给可注入的 onEscalation 钩子。

    驱动侧不做自动对抗决策；仅如实上报，由上层（策略/人工）决定。
    """

    def __init__(self, hook: Optional[EscalationHook] = None) -> None:
        self._hook = hook
        self.events: list[EscalationEvent] = []

    def report(self, event: EscalationEvent) -> None:
        self.events.append(event)
        if self._hook is not None:
            self._hook(event)


# 页面内启发式探测脚本：粗粒度识别硬挑战特征（iframe/关键词），命中即升级人工。
# 明确：这是"识别以升级"，不是"对抗"。
_CHALLENGE_PROBE_JS = r"""
(() => {
  const html = document.documentElement ? document.documentElement.innerHTML : '';
  const hay = html.toLowerCase();
  const signals = [];
  // reCAPTCHA / hCaptcha / Turnstile 常见挂载点。
  if (document.querySelector('iframe[src*="recaptcha"], .g-recaptcha')) signals.push('recaptcha');
  if (document.querySelector('iframe[src*="hcaptcha"], .h-captcha')) signals.push('hcaptcha');
  if (document.querySelector('iframe[src*="challenges.cloudflare.com"], .cf-turnstile')) signals.push('turnstile');
  // 音频验证码。
  if (hay.includes('audio challenge') || document.querySelector('button[title*="audio" i]')) signals.push('audio_captcha');
  // 通用风控人机关键词（保守，避免误报正常文本）。
  if (hay.includes('are you a human') || hay.includes('verify you are human') || hay.includes('人机验证')) {
    signals.push('human_challenge');
  }
  return signals;
})()
"""


def detect_challenge(session, page) -> list[str]:
    """在页面上跑硬挑战探测，返回命中的信号名列表（空=未命中）。

    走 session.eval_value（无 Runtime.enable）；异常时返回空列表（不因探测失败误报）。
    """
    try:
        signals = session.eval_value(page, _CHALLENGE_PROBE_JS)
    except Exception:
        return []
    if isinstance(signals, list):
        return [str(s) for s in signals]
    return []


def classify(signal: str) -> EscalationKind:
    if signal in ("recaptcha", "hcaptcha", "turnstile"):
        return EscalationKind.CAPTCHA_IMAGE
    if signal == "audio_captcha":
        return EscalationKind.CAPTCHA_AUDIO
    return EscalationKind.HUMAN_CHALLENGE


# 诚实清单（tasks 5.2；对应蓝图 03 §8）：所有 CDP 驱动同样触发、需 C++ 级修改才能
# 绕过的检测。驱动 SHALL 如实标注为已知限制、不谎称通过，供上层据策略决定 T0 旁路/人工。
KNOWN_LIMITATIONS: list[dict] = [
    {
        "id": "anti_debug_trap",
        "kind": EscalationKind.ANTI_DEBUG_TRAP,
        "description": "反调试陷阱（incolumitas / are_you_a_bot 类）：需 C++ 级修改，"
        "所有 CDP 驱动同样触发。",
        "strategy": "标记为已知限制，不声称绕过；据策略选择 T0 旁路或升级人工。",
    },
]


def anti_debug_trap_event(session_id: str, detail: dict | None = None) -> EscalationEvent:
    """构造一个反调试陷阱的已知限制事件（诚实标注，不谎称通过）。"""
    return EscalationEvent(
        kind=EscalationKind.ANTI_DEBUG_TRAP,
        session_id=session_id,
        reason="命中反调试陷阱（已知限制，需 C++ 级修改）",
        known_limitation=True,
        detail=detail or {},
    )
