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

# --- 生物力学标定常量（design D8：集中单处定义，M4 配置治理前包内保守冻结）---------
# 指针（Fitts 定律 time ≈ a + b·log2(distance/W + 1)，单位 ms）。
_DEFAULT_TARGET_SIZE = 24.0        # px：Protocol 无 target_size 入参时的默认可命中宽度
_FITTS_A = 80.0                    # ms：Fitts 截距（反应/起动）
_FITTS_B = 130.0                   # ms/bit：Fitts 斜率（难度→时长）
_POINTER_MAIN_TIME_FRAC = 0.8      # 主运动占总时长比例，其余给 overshoot 回正
_POINTER_MIN_MAIN_STEPS = 6        # 主运动最小采样点（保证"非瞬移"中间点数 > 1）
_POINTER_MS_PER_STEP = 20.0        # 主运动每采样点目标时长，用于由总时长推步数
_POINTER_CORR_STEPS = (2, 4)       # 回正段采样点数范围
_POINTER_STEP_MS_JITTER = 0.15     # 每段时延抖动比例（零均值，不改总时长期望）
_OVERSHOOT_FRAC = (0.05, 0.12)     # overshoot 幅度占距离比例（越过目标再回正）
_BOW_FRAC = (0.05, 0.15)           # Bezier 控制点垂直偏移占距离比例（弯曲，非直线）
_TREMOR_BASE_SIGMA = 0.4           # px：基线生理性抖动（tremor=0 时仍非零 Gaussian）
_TREMOR_SCALE_SIGMA = 2.6          # px/unit：由 params.tremor 缩放的抖动幅度

# 键入（lognormal 逐键延迟，中位数由 wpm 反相关定标）。
_DEFAULT_WPM = 45
_TYPE_LOGN_SIGMA = 0.34            # lognormal 形状参数（人类击键方差量级）
_SPACE_PAUSE_MS = (80.0, 200.0)    # 空格后一键追加的额外停顿区间
_TYPO_PROB = 0.05                  # 单字符错字概率（低概率）
_BACKSPACE_MS = (90.0, 180.0)      # 回删键相对上一键的时延
_RETYPE_MS = (70.0, 150.0)         # 纠正重打相对上一键的时延

# 滚动（分段惯性减速 + 依内容长度插入阅读停顿；风格由 scroll_style 选择）。
_SCROLL_MOTION_SEGMENTS = {"flick": (3, 5), "stepped": (8, 12), "smooth": (6, 10)}
_SCROLL_DECAY_K = {"flick": 0.9, "stepped": 0.25, "smooth": 0.5}
_SCROLL_MOTION_MS = (18.0, 55.0)   # 运动段相对时延
_READ_PAUSE_EVERY_PX = 800.0       # 每滚动约 N px 触发一次阅读停顿
_READ_PAUSE_MS = (350.0, 900.0)    # 阅读停顿段的较长时延

# QWERTY 邻键映射：错字取相邻键更像人类手误（缺项回落任意字母）。
_KEY_NEIGHBORS = {
    "a": "qwsz", "b": "vghn", "c": "xdfv", "d": "serfcx", "e": "wsdr",
    "f": "drtgvc", "g": "ftyhbv", "h": "gyujnb", "i": "ujko", "j": "huikmn",
    "k": "jiolm", "l": "kop", "m": "njk", "n": "bhjm", "o": "iklp",
    "p": "ol", "q": "wa", "r": "edft", "s": "awedxz", "t": "rfgy",
    "u": "yhji", "v": "cfgb", "w": "qase", "x": "zsdc", "y": "tghu", "z": "asx",
}


def _cubic(p0, p1, p2, p3, t):
    """三次 Bezier：给定四控制点与参数 t∈[0,1]，返回曲线上一点。"""
    mt = 1.0 - t
    a = mt * mt * mt
    b = 3.0 * mt * mt * t
    c = 3.0 * mt * t * t
    d = t * t * t
    return (
        a * p0[0] + b * p1[0] + c * p2[0] + d * p3[0],
        a * p0[1] + b * p1[1] + c * p2[1] + d * p3[1],
    )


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


class BiomechanicalSampler:
    """生物力学采样（tasks 3.1/3.2/3.3）：真实动作动力学，替换 FallbackSampler 成为生产路径。

    - 鼠标：三次 Bezier + overshoot/correction 回正 + Fitts 定律时长 + tremor 缩放 Gaussian 抖动；
    - 键入：lognormal 逐键延迟（wpm 反相关中位数）+ 低概率错字→回删→纠正 + 空格后停顿；
    - 滚动：分段惯性减速 + 阅读停顿，风格由 scroll_style 选择。

    守 I-2：无固定种子的 random.Random 实例，同参每次采样结果不同（回放期重采样，绝不复刻
    固定节奏/轨迹）。与 FallbackSampler 并存——后者保留供回滚（tasks 7.8）。
    """

    def __init__(self, rng: Optional[random.Random] = None) -> None:
        # 无种子 → 每实例/进程从系统熵初始化，调用间持续推进，天然重采样（守 I-2）。
        self._rng = rng or random.Random()

    # -- 鼠标运动生物力学（3.1）----------------------------------------
    def sample_pointer_path(
        self,
        start: tuple[float, float],
        end: tuple[float, float],
        params: BehaviorParams,
        *,
        target_size: Optional[float] = None,
    ) -> list[PointerSample]:
        """三次 Bezier + overshoot 回正 + Fitts 时长 + tremor 抖动。

        Protocol 只声明三参；`target_size` 为可选 kwarg（默认模块常量），便于测试
        以目标尺寸维度验证 Fitts 单调性，不改变 Protocol 契约（humanize 仍只传三参）。
        """
        rng = self._rng
        sx, sy = float(start[0]), float(start[1])
        ex, ey = float(end[0]), float(end[1])
        dist = math.hypot(ex - sx, ey - sy)
        width = max(1.0, float(target_size) if target_size is not None else _DEFAULT_TARGET_SIZE)
        # Fitts 定律：距离↑ 或 目标尺寸↓ → 难度↑ → 总时长↑（单调）。
        total_ms = _FITTS_A + _FITTS_B * math.log2(dist / width + 1.0)
        tremor = params.tremor if params.tremor is not None else 0.0
        sigma = _TREMOR_BASE_SIGMA + max(0.0, tremor) * _TREMOR_SCALE_SIGMA

        if dist < 1e-6:
            # 退化（起止重合）：原地微动，仍产生 >1 中间点并精确落点。
            samples = [
                PointerSample(x=ex + rng.gauss(0.0, sigma), y=ey + rng.gauss(0.0, sigma),
                              dt_ms=max(1.0, total_ms / 3.0))
                for _ in range(2)
            ]
            samples.append(PointerSample(x=ex, y=ey, dt_ms=max(1.0, total_ms / 3.0)))
            return samples

        ux, uy = (ex - sx) / dist, (ey - sy) / dist        # 行进单位向量
        perp_x, perp_y = -uy, ux                            # 垂直方向（弓形偏移）

        # overshoot 落点：沿行进方向越过目标一段。
        overshoot = dist * rng.uniform(*_OVERSHOOT_FRAC)
        ox, oy = ex + ux * overshoot, ey + uy * overshoot

        # 主运动 Bezier 控制点：沿途插值 + 垂直弓形偏移 → 曲线弯曲（非直线瞬移）。
        bow = dist * rng.uniform(*_BOW_FRAC) * rng.choice((-1.0, 1.0))
        c1 = (sx + (ox - sx) * 0.33 + perp_x * bow, sy + (oy - sy) * 0.33 + perp_y * bow)
        c2 = (sx + (ox - sx) * 0.66 + perp_x * bow * 0.5, sy + (oy - sy) * 0.66 + perp_y * bow * 0.5)

        main_steps = max(_POINTER_MIN_MAIN_STEPS, int(total_ms / _POINTER_MS_PER_STEP))
        corr_steps = rng.randint(*_POINTER_CORR_STEPS)
        main_ms = total_ms * _POINTER_MAIN_TIME_FRAC
        corr_ms = total_ms - main_ms

        samples: list[PointerSample] = []
        # 主运动：start → overshoot，ease-in-out 参数化 + 逐点 Gaussian 抖动。
        for i in range(1, main_steps + 1):
            t = i / main_steps
            eased = 0.5 - 0.5 * math.cos(math.pi * t)
            bx, by = _cubic((sx, sy), c1, c2, (ox, oy), eased)
            dt = (main_ms / main_steps) * (
                1.0 + rng.uniform(-_POINTER_STEP_MS_JITTER, _POINTER_STEP_MS_JITTER)
            )
            samples.append(PointerSample(
                x=bx + rng.gauss(0.0, sigma), y=by + rng.gauss(0.0, sigma), dt_ms=max(1.0, dt)))
        # 回正：overshoot → end，末点精确落于目标（无抖动，保证命中）。
        for i in range(1, corr_steps + 1):
            t = i / corr_steps
            eased = 0.5 - 0.5 * math.cos(math.pi * t)
            cx = ox + (ex - ox) * eased
            cy = oy + (ey - oy) * eased
            dt = (corr_ms / corr_steps) * (
                1.0 + rng.uniform(-_POINTER_STEP_MS_JITTER, _POINTER_STEP_MS_JITTER)
            )
            if i == corr_steps:
                samples.append(PointerSample(x=ex, y=ey, dt_ms=max(1.0, dt)))
            else:
                samples.append(PointerSample(
                    x=cx + rng.gauss(0.0, sigma), y=cy + rng.gauss(0.0, sigma), dt_ms=max(1.0, dt)))
        return samples

    # -- 键入生物力学（3.2）--------------------------------------------
    def sample_typing(self, text: str, params: BehaviorParams) -> list[KeySample]:
        """lognormal 逐键延迟 + 偶发错字回删纠正 + 空格后停顿。

        错字子序列以 KeySample.char == "\\b"（退格标记）表达回删，humanize 侧据此
        发 Backspace 键；消去退格后净输入字符序列与目标文本一致。
        I-5：secret 明文由 humanize 解引用后作为 text 传入，仅逐字符采样、不被本类
        保留（无 self 缓存）、不记录日志。
        """
        rng = self._rng
        if not text:
            return []
        wpm = params.wpm if params.wpm else _DEFAULT_WPM
        base = 60000.0 / max(1.0, wpm * 5.0)          # 每字符基准时延（ms）
        mu = math.log(base)                            # lognormal 中位数 = exp(mu) = base
        samples: list[KeySample] = []
        prev = ""
        for ch in text:
            dt = rng.lognormvariate(mu, _TYPE_LOGN_SIGMA)
            if prev == " ":
                dt += rng.uniform(*_SPACE_PAUSE_MS)    # 空格后一键的额外停顿
            if ch not in (" ", "\n", "\t") and rng.random() < _TYPO_PROB:
                wrong = self._typo_char(ch)
                samples.append(KeySample(char=wrong, dt_ms=max(1.0, dt)))
                samples.append(KeySample(char="\b", dt_ms=rng.uniform(*_BACKSPACE_MS)))
                samples.append(KeySample(char=ch, dt_ms=rng.uniform(*_RETYPE_MS)))
            else:
                samples.append(KeySample(char=ch, dt_ms=max(1.0, dt)))
            prev = ch
        return samples

    def _typo_char(self, target: str) -> str:
        neighbors = _KEY_NEIGHBORS.get(target.lower())
        if neighbors:
            pick = self._rng.choice(neighbors)
            return pick.upper() if target.isupper() else pick
        return self._rng.choice("asdfghjkl")

    # -- 滚动生物力学（3.3）--------------------------------------------
    def sample_scroll(self, dy_total: float, params: BehaviorParams) -> list[ScrollSample]:
        """分段惯性减速（后段步长 < 前段）+ 依内容长度插入阅读停顿。"""
        rng = self._rng
        if dy_total == 0:
            dy_total = 100.0
        style = (params.scroll_style or "smooth").lower()
        if style not in _SCROLL_MOTION_SEGMENTS:
            style = "smooth"
        lo, hi = _SCROLL_MOTION_SEGMENTS[style]
        n_motion = rng.randint(lo, hi)
        decay_k = _SCROLL_DECAY_K[style]

        # 递减权重（惯性减速）：指数衰减 + 轻微抖动但整体保持递减。
        weights = [
            max(1e-3, math.exp(-decay_k * i) * (1.0 + rng.uniform(-0.05, 0.05)))
            for i in range(n_motion)
        ]
        wsum = sum(weights)
        motion_dy = [dy_total * w / wsum for w in weights]  # 累计 = dy_total

        # 阅读停顿：数量随内容长度增长，均匀插在运动段之间。
        n_pause = int(abs(dy_total) / _READ_PAUSE_EVERY_PX)
        pause_after: set[int] = set()
        if n_pause > 0 and n_motion > 1:
            step = max(1, n_motion // (n_pause + 1))
            for k in range(1, n_pause + 1):
                pause_after.add(min(n_motion - 2, k * step - 1))

        samples: list[ScrollSample] = []
        for i, dy in enumerate(motion_dy):
            samples.append(ScrollSample(dx=0.0, dy=dy, dt_ms=rng.uniform(*_SCROLL_MOTION_MS)))
            if i in pause_after:
                samples.append(ScrollSample(dx=0.0, dy=0.0, dt_ms=rng.uniform(*_READ_PAUSE_MS)))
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
