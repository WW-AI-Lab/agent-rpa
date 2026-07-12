"""生物力学采样单测（tasks 3.1/3.2/3.3；对齐 spec 鼠标/键入/滚动 Requirement 的 Scenario）。

统计性质在 `_TIME_SCALE` 缩放前、直接对采样序列断言（tasks 7.7）。所有断言用
无固定种子的 BiomechanicalSampler，守 I-2「回放期重采样、绝不复刻固定轨迹/节奏」。
"""

from __future__ import annotations

import math
import statistics

from driver_cdp.behavior import BehaviorParams, BiomechanicalSampler


# ------------------------- 鼠标运动生物力学（3.1）-------------------------


def _proj_and_perp(start, end, pt):
    """返回 pt 相对 start→end 直线的 (沿线投影, 垂直偏移绝对值)。"""
    sx, sy = start
    ex, ey = end
    dx, dy = ex - sx, ey - sy
    dist = math.hypot(dx, dy)
    ux, uy = dx / dist, dy / dist
    rx, ry = pt.x - sx, pt.y - sy
    proj = rx * ux + ry * uy
    perp = abs(rx * (-uy) + ry * ux)
    return proj, perp


def test_pointer_bezier_structure_overshoot_and_hit():
    s = BiomechanicalSampler()
    start, end = (0.0, 0.0), (300.0, 200.0)
    path = s.sample_pointer_path(start, end, BehaviorParams(tremor=0.3))
    assert len(path) > 2, "中间点数 > 1（非瞬移）"
    # 末点精确落于目标。
    assert abs(path[-1].x - end[0]) < 1e-6 and abs(path[-1].y - end[1]) < 1e-6
    # 每段时延非零、人类量级。
    assert all(p.dt_ms > 0 for p in path)
    dist = math.hypot(300.0, 200.0)
    projs = [_proj_and_perp(start, end, p)[0] for p in path]
    perps = [_proj_and_perp(start, end, p)[1] for p in path]
    # overshoot：存在越过目标（投影 > 距离）的点，随后回正到末点（投影 ≈ 距离）。
    assert max(projs) > dist + 2.0, "存在 overshoot（越过目标）"
    assert abs(projs[-1] - dist) < 1e-6, "末点回正落在目标"
    # 非直线：存在明显偏离首末连线的弯曲点。
    assert max(perps) > 2.0, "Bezier 弯曲（非直线）"


def test_pointer_resampled_each_call():
    s = BiomechanicalSampler()
    a = s.sample_pointer_path((0, 0), (250, 150), BehaviorParams())
    b = s.sample_pointer_path((0, 0), (250, 150), BehaviorParams())
    seq_a = [(round(p.x, 4), round(p.y, 4), round(p.dt_ms, 4)) for p in a]
    seq_b = [(round(p.x, 4), round(p.y, 4), round(p.dt_ms, 4)) for p in b]
    assert seq_a != seq_b, "同参两次采样应不同（守 I-2）"


def _mean_total_ms(s, start, end, width, n=25):
    return statistics.mean(
        sum(p.dt_ms for p in s.sample_pointer_path(start, end, BehaviorParams(), target_size=width))
        for _ in range(n)
    )


def test_pointer_fitts_monotonicity_far_small_vs_near_large():
    s = BiomechanicalSampler()
    far_small = _mean_total_ms(s, (0, 0), (600, 0), 12.0)
    near_large = _mean_total_ms(s, (0, 0), (40, 0), 120.0)
    assert far_small > near_large, "更远且更小目标总时长应更大（Fitts 单调性）"


def test_pointer_fitts_monotonic_in_distance_and_size():
    s = BiomechanicalSampler()
    # 距离↑ → 时长↑（目标尺寸固定）。
    assert _mean_total_ms(s, (0, 0), (500, 0), 24.0) > _mean_total_ms(s, (0, 0), (80, 0), 24.0)
    # 目标尺寸↓ → 时长↑（距离固定）。
    assert _mean_total_ms(s, (0, 0), (300, 0), 8.0) > _mean_total_ms(s, (0, 0), (300, 0), 160.0)


def _mean_roughness(s, tremor, n=40):
    """逐点二阶差分幅度（局部粗糙度）：隔离 tremor 抖动（平滑 Bezier 二阶差分小）。"""
    vals = []
    for _ in range(n):
        path = s.sample_pointer_path((0, 0), (400, 0), BehaviorParams(tremor=tremor))
        for i in range(1, len(path) - 1):
            mx = (path[i - 1].x + path[i + 1].x) / 2.0
            my = (path[i - 1].y + path[i + 1].y) / 2.0
            vals.append(math.hypot(path[i].x - mx, path[i].y - my))
    return statistics.mean(vals)


def test_pointer_tremor_scales_jitter():
    s = BiomechanicalSampler()
    low = _mean_roughness(s, 0.1)
    high = _mean_roughness(s, 2.5)
    assert low > 0, "抖动非零（含基线生理性抖动）"
    assert high > low * 2, "较高 tremor 抖动统计上显著更大"


# ------------------------- 键入生物力学（3.2）-------------------------


def _apply_backspaces(keys):
    buf = []
    for k in keys:
        if k.char == "\b":
            if buf:
                buf.pop()
        else:
            buf.append(k.char)
    return "".join(buf)


def test_typing_lognormal_positive_and_right_skewed():
    s = BiomechanicalSampler()
    text = "abcdefghij" * 30
    dts = [k.dt_ms for k in s.sample_typing(text, BehaviorParams(wpm=45)) if k.char != "\b"]
    assert all(d > 0 for d in dts), "逐键延迟均为正"
    # lognormal 右偏：均值 > 中位数。
    assert statistics.mean(dts) > statistics.median(dts)
    # 方差合理（非退化常数）。
    assert statistics.pstdev(dts) > 0


def test_typing_wpm_inverse_correlation():
    s = BiomechanicalSampler()
    text = "abcdefghij" * 30  # 无空格，避免空格停顿干扰
    slow = [k.dt_ms for k in s.sample_typing(text, BehaviorParams(wpm=30)) if k.char != "\b"]
    fast = [k.dt_ms for k in s.sample_typing(text, BehaviorParams(wpm=120)) if k.char != "\b"]
    assert statistics.median(slow) > statistics.median(fast), "wpm 越高逐键中位延迟越小"


def test_typing_typo_backspace_net_result_matches():
    s = BiomechanicalSampler()
    text = "the quick brown fox jumps over the lazy dog"
    saw_backspace = False
    for _ in range(200):
        keys = s.sample_typing(text, BehaviorParams(wpm=50))
        assert _apply_backspaces(keys) == text, "消去退格后净输入应等于目标文本"
        if any(k.char == "\b" for k in keys):
            saw_backspace = True
    assert saw_backspace, "足够多次采样中应出现低概率错字→回删子序列"


def test_typing_space_followed_by_extra_pause():
    s = BiomechanicalSampler()
    text = "the quick brown fox jumps over lazy dogs"
    after_space, others = [], []
    for _ in range(30):
        keys = s.sample_typing(text, BehaviorParams(wpm=45))
        for i in range(1, len(keys)):
            cur, prev = keys[i], keys[i - 1]
            if cur.char in ("\b", " "):
                continue
            (after_space if prev.char == " " else others).append(cur.dt_ms)
    assert statistics.mean(after_space) > statistics.mean(others), "空格后一键延迟含额外停顿"


def test_typing_resampled_each_call():
    s = BiomechanicalSampler()
    a = s.sample_typing("hello world", BehaviorParams(wpm=50))
    b = s.sample_typing("hello world", BehaviorParams(wpm=50))
    assert [round(k.dt_ms, 4) for k in a] != [round(k.dt_ms, 4) for k in b]


def test_typing_empty_text():
    s = BiomechanicalSampler()
    assert s.sample_typing("", BehaviorParams()) == []


# ------------------------- 滚动生物力学（3.3）-------------------------


def _motion(samples):
    return [x for x in samples if x.dy != 0.0]


def test_scroll_inertial_deceleration():
    s = BiomechanicalSampler()
    first_halves, second_halves = [], []
    for _ in range(40):
        m = _motion(s.sample_scroll(600.0, BehaviorParams(scroll_style="smooth")))
        half = len(m) // 2
        first_halves.append(statistics.mean(abs(x.dy) for x in m[:half]))
        second_halves.append(statistics.mean(abs(x.dy) for x in m[half:]))
        assert abs(m[0].dy) > abs(m[-1].dy), "首段位移 > 末段（惯性减速）"
    assert statistics.mean(first_halves) > statistics.mean(second_halves)


def test_scroll_reading_pause_on_long_content():
    s = BiomechanicalSampler()
    samples = s.sample_scroll(2400.0, BehaviorParams(scroll_style="smooth"))
    pauses = [x for x in samples if x.dy == 0.0 and x.dt_ms > 300.0]
    assert len(pauses) >= 1, "较长内容应插入阅读停顿（较长时延段）"
    assert all(x.dt_ms > 0 for x in samples)


def test_scroll_reaches_total_displacement():
    s = BiomechanicalSampler()
    total = sum(x.dy for x in s.sample_scroll(600.0, BehaviorParams()))
    assert abs(total - 600.0) < 1e-6, "累计位移应达目标位移量级"


def test_scroll_style_affects_segmentation():
    s = BiomechanicalSampler()
    # dy_total<阅读停顿阈值 → 无停顿，可直接比较运动段数：flick 段数 < smooth 段数。
    flick = len(_motion(s.sample_scroll(600.0, BehaviorParams(scroll_style="flick"))))
    smooth = len(_motion(s.sample_scroll(600.0, BehaviorParams(scroll_style="smooth"))))
    assert flick < smooth, "flick 风格分段更少（步长更大）"


def test_scroll_resampled_each_call():
    s = BiomechanicalSampler()
    a = s.sample_scroll(600.0, BehaviorParams(scroll_style="smooth"))
    b = s.sample_scroll(600.0, BehaviorParams(scroll_style="smooth"))
    seq_a = [(round(x.dy, 4), round(x.dt_ms, 4)) for x in a]
    seq_b = [(round(x.dy, 4), round(x.dt_ms, 4)) for x in b]
    assert seq_a != seq_b, "同参两次采样应不同（守 I-2）"
