"""行为合成接口 + 保底采样（tasks 3.3 的可注入 seam；主 agent 冻结）。

守 I-2：契约只承载采样约束（BehaviorParams），绝不承载轨迹/时序。具体生物力学
算法属 M3 `behavior-synthesis`；本 change 只落 **可注入接口** 与一个 **保底采样**：
- 轨迹含非零位移（多段插值，非瞬移）；
- 时序含非零、人类量级时延；
- **每次调用重新采样**（回放期不复刻固定节奏）——用无固定种子的 RNG。

humanize 原语执行（HumanClick/Type/Scroll）消费本接口，不感知具体算法，
未来替换为 behavior-synthesis 实现时 humanize 不改。
"""

from __future__ import annotations

import math
import random
from dataclasses import dataclass
from typing import Optional, Protocol


@dataclass(frozen=True)
class BehaviorParams:
    """镜像 proto BehaviorParams 的可选采样约束。"""

    hand: Optional[str] = None
    tremor: Optional[float] = None
    wpm: Optional[int] = None
    scroll_style: Optional[str] = None


@dataclass(frozen=True)
class PointerSample:
    """一个指针轨迹采样点：位置 + 相对上一点的时延（毫秒）。"""

    x: float
    y: float
    dt_ms: float


@dataclass(frozen=True)
class KeySample:
    """一个按键采样：字符 + 相对上一键的时延（毫秒）。"""

    char: str
    dt_ms: float


@dataclass(frozen=True)
class ScrollSample:
    """一段滚动采样：增量位移 + 时延。"""

    dx: float
    dy: float
    dt_ms: float


class BehaviorSynthesizer(Protocol):
    """可注入的行为合成接口。humanize 只依赖本协议（守 I-1 的局部版）。"""

    def sample_pointer_path(
        self, start: tuple[float, float], end: tuple[float, float], params: BehaviorParams
    ) -> list[PointerSample]:
        ...

    def sample_typing(self, text: str, params: BehaviorParams) -> list[KeySample]:
        ...

    def sample_scroll(self, dy_total: float, params: BehaviorParams) -> list[ScrollSample]:
        ...


class FallbackSampler:
    """保底采样实现：满足"非零位移/非零时延/每次重采样"，不追求生物力学精度。

    使用独立的、无固定种子的 random.Random 实例：同参数两次采样结果不同（守 I-2 的
    "回放期重采样、不复刻固定时序"）。
    """

    def __init__(self, rng: Optional[random.Random] = None) -> None:
        # 无种子 → 每个实例/进程从系统熵初始化；调用间也持续推进，天然重采样。
        self._rng = rng or random.Random()

    def sample_pointer_path(
        self, start: tuple[float, float], end: tuple[float, float], params: BehaviorParams
    ) -> list[PointerSample]:
        sx, sy = start
        ex, ey = end
        dist = math.hypot(ex - sx, ey - sy)
        # 步数随距离增长并带抖动；至少 2 步以保证"非瞬移"（多个中间点）。
        base_steps = max(2, int(dist / 40) + self._rng.randint(2, 6))
        tremor = params.tremor if params.tremor is not None else 0.0
        samples: list[PointerSample] = []
        prev_x, prev_y = sx, sy
        for i in range(1, base_steps + 1):
            t = i / base_steps
            # ease-in-out，贴近真人加减速。
            eased = 0.5 - 0.5 * math.cos(math.pi * t)
            jitter = 1.0 + tremor
            nx = sx + (ex - sx) * eased + self._rng.uniform(-jitter, jitter)
            ny = sy + (ey - sy) * eased + self._rng.uniform(-jitter, jitter)
            # 段时延：8–28ms 量级，非零。
            dt = self._rng.uniform(8.0, 28.0)
            samples.append(PointerSample(x=nx, y=ny, dt_ms=dt))
            prev_x, prev_y = nx, ny
        # 收尾精确落点（仍带一次非零时延），保证最终命中目标中心。
        samples.append(PointerSample(x=ex, y=ey, dt_ms=self._rng.uniform(6.0, 15.0)))
        return samples

    def sample_typing(self, text: str, params: BehaviorParams) -> list[KeySample]:
        wpm = params.wpm if params.wpm else 45
        # 每字符基准时延（毫秒）：60000ms/min ÷ (wpm × 5 char/word)。
        base = 60000.0 / max(1, wpm * 5)
        samples: list[KeySample] = []
        for ch in text:
            # lognormal 抖动，保证非零且有人类量级方差。
            dt = base * self._rng.lognormvariate(0.0, 0.35)
            if ch == " ":
                dt += self._rng.uniform(10.0, 40.0)  # 空格后轻微停顿
            samples.append(KeySample(char=ch, dt_ms=max(1.0, dt)))
        return samples

    def sample_scroll(self, dy_total: float, params: BehaviorParams) -> list[ScrollSample]:
        if dy_total == 0:
            dy_total = 100.0  # 非零保底
        steps = max(2, int(abs(dy_total) / 120) + self._rng.randint(1, 3))
        remaining = dy_total
        samples: list[ScrollSample] = []
        for i in range(steps):
            # 惯性减速：每步取剩余的一部分。
            frac = self._rng.uniform(0.3, 0.6) if i < steps - 1 else 1.0
            dy = remaining * frac
            remaining -= dy
            samples.append(ScrollSample(dx=0.0, dy=dy, dt_ms=self._rng.uniform(12.0, 40.0)))
        return samples


def params_from_proto(behavior) -> BehaviorParams:
    """把 proto BehaviorParams（可选字段）转成内部 dataclass；None 安全。"""
    if behavior is None:
        return BehaviorParams()
    return BehaviorParams(
        hand=behavior.hand if behavior.HasField("hand") else None,
        tremor=behavior.tremor if behavior.HasField("tremor") else None,
        wpm=behavior.wpm if behavior.HasField("wpm") else None,
        scroll_style=behavior.scroll_style if behavior.HasField("scroll_style") else None,
    )
