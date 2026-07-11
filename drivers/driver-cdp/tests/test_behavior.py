"""行为合成保底采样单测（tasks 3.3 / 7.7：非零位移+非零时延+每次重采样，守 I-2）。"""

from __future__ import annotations

from driver_cdp.behavior import BehaviorParams, FallbackSampler


def test_pointer_path_non_teleport_and_nonzero_timing():
    s = FallbackSampler()
    path = s.sample_pointer_path((0, 0), (200, 120), BehaviorParams())
    assert len(path) >= 3, "多个中间点，非瞬移"
    assert all(p.dt_ms > 0 for p in path), "每段时延非零"
    # 末点命中目标中心。
    assert abs(path[-1].x - 200) < 1e-6 and abs(path[-1].y - 120) < 1e-6
    # 至少存在一个中间点偏离起点（非零位移轨迹）。
    assert any(abs(p.x) > 1 or abs(p.y) > 1 for p in path[:-1])


def test_pointer_path_resampled_each_call():
    s = FallbackSampler()
    a = s.sample_pointer_path((0, 0), (200, 120), BehaviorParams())
    b = s.sample_pointer_path((0, 0), (200, 120), BehaviorParams())
    seq_a = [(round(p.x, 3), round(p.y, 3), round(p.dt_ms, 3)) for p in a]
    seq_b = [(round(p.x, 3), round(p.y, 3), round(p.dt_ms, 3)) for p in b]
    assert seq_a != seq_b, "同参两次采样应不同（回放期重采样，守 I-2）"


def test_typing_nonzero_and_resampled():
    s = FallbackSampler()
    a = s.sample_typing("hello world", BehaviorParams(wpm=50))
    b = s.sample_typing("hello world", BehaviorParams(wpm=50))
    assert [k.char for k in a] == list("hello world")
    assert all(k.dt_ms > 0 for k in a)
    assert [round(k.dt_ms, 4) for k in a] != [round(k.dt_ms, 4) for k in b]


def test_scroll_nonzero_and_reaches_total():
    s = FallbackSampler()
    samples = s.sample_scroll(600, BehaviorParams())
    assert len(samples) >= 2
    assert all(x.dt_ms > 0 for x in samples)
    total = sum(x.dy for x in samples)
    assert abs(total - 600) < 1e-6, "累计位移应等于目标位移"
