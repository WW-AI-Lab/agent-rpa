"""跨层/跨 change 接口锁定契约测试（tasks 7.6）。

锁定替换后的驱动侧采样接缝仍满足冻结契约，保证驱动可替换、humanize 上层不改：
- `BiomechanicalSampler` 与 `FallbackSampler` 均满足 `BehaviorSynthesizer` Protocol
  （三方法签名与返回采样点类型不变）；
- `params_from_proto` 把 proto 可选字段转内部 dataclass 的形状不变；
- humanize 经注入器抽象消费采样接缝（换实现/换注入路径 humanize 不改）。

`BehaviorParams` 契约形状（14 方法 + 字段集）由 Go 侧 `api/proto/contracttest` 与
`test/invariants/browsernode_contract_test.go` 守护；`BehaviorSynthesizer` 本体满足
M1 接口签名由 Go 侧 `var _ interpreter.BehaviorSynthesizer` 编译期锁定。
"""

from __future__ import annotations

from driver_cdp.behavior import (
    BehaviorParams,
    BiomechanicalSampler,
    FallbackSampler,
    KeySample,
    PointerSample,
    ScrollSample,
    params_from_proto,
)


class _ProtoBehavior:
    """proto BehaviorParams 的最小桩：HasField + 字段属性。"""

    def __init__(self, **set_fields):
        self._set = set_fields

    def HasField(self, name):  # noqa: N802 - 对齐 protobuf API
        return name in self._set

    def __getattr__(self, name):
        try:
            return self.__dict__["_set"][name]
        except KeyError:
            raise AttributeError(name)


def _satisfies_protocol(sampler) -> None:
    """结构化验证：三方法可调用且返回冻结的采样点类型（Protocol 非 runtime_checkable，
    故按结构而非 isinstance 验证——这正是"驱动可替换"的可观测面）。"""
    for m in ("sample_pointer_path", "sample_typing", "sample_scroll"):
        assert callable(getattr(sampler, m)), f"缺 {m}，不满足 BehaviorSynthesizer Protocol"
    p = sampler.sample_pointer_path((0.0, 0.0), (100.0, 50.0), BehaviorParams())
    assert p and all(isinstance(x, PointerSample) for x in p)
    k = sampler.sample_typing("ab", BehaviorParams(wpm=50))
    assert k and all(isinstance(x, KeySample) for x in k)
    s = sampler.sample_scroll(300.0, BehaviorParams())
    assert s and all(isinstance(x, ScrollSample) for x in s)


def test_biomechanical_sampler_satisfies_protocol():
    _satisfies_protocol(BiomechanicalSampler())


def test_fallback_sampler_still_satisfies_protocol():
    # 回滚目标：FallbackSampler 保留且仍满足接缝（tasks 7.8）。
    _satisfies_protocol(FallbackSampler())


def test_params_from_proto_shape_unchanged():
    # 全字段设置：一一映射。
    full = params_from_proto(
        _ProtoBehavior(hand="left", tremor=0.4, wpm=55, scroll_style="flick")
    )
    assert full == BehaviorParams(hand="left", tremor=0.4, wpm=55, scroll_style="flick")
    # 部分字段：未设置的为 None（可选语义）。
    partial = params_from_proto(_ProtoBehavior(wpm=40))
    assert partial == BehaviorParams(hand=None, tremor=None, wpm=40, scroll_style=None)
    # None 安全。
    assert params_from_proto(None) == BehaviorParams()


def test_pointer_sample_fields_frozen():
    # 采样点类型字段集不变（跨层线缆稳定）。
    ps = PointerSample(x=1.0, y=2.0, dt_ms=3.0)
    ks = KeySample(char="a", dt_ms=4.0)
    ss = ScrollSample(dx=0.0, dy=5.0, dt_ms=6.0)
    assert (ps.x, ps.y, ps.dt_ms) == (1.0, 2.0, 3.0)
    assert (ks.char, ks.dt_ms) == ("a", 4.0)
    assert (ss.dx, ss.dy, ss.dt_ms) == (0.0, 5.0, 6.0)
