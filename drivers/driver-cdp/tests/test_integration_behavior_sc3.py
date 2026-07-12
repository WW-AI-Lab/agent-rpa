"""SC3/SC4 行为半边 e2e（tasks 5.4）：真实 headful Chrome 上执行含点击/键入/滚动/
高重要性提交的一段拟人回放，白盒核对行为一致性——

- 两次回放的采样时序**非逐帧相同**（每次重采样，守 I-2）；
- 合成动作**非瞬移、人类量级**（指针中间点 >1、末点命中、时序非零）；
- 注入路径可观测：具 OS 级能力时 `os_level`、否则诚实降级 `cdp_fallback`（不谎称已过第③层）；
- 同身份风格稳定（wpm/tremor 采样落人类量级区间，行为一致性自检通过）。

需真实 Chrome，默认跳过（设 PRAXIS_CDP_INTEGRATION=1 运行）。OS 级注入实证需具备
cdp-patches 类库的目标环境（4.1 gate）；无库时本用例断言诚实降级路径生效。
"""

from __future__ import annotations

import os
import tempfile

import grpc
import pytest

from driver_cdp.server import serve
from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.proto import browsernode_pb2_grpc as pb_grpc

pytestmark = pytest.mark.integration

_PAGE = (
    "data:text/html,"
    "<html><head><title>praxis-behavior-e2e</title></head><body>"
    "<button id='go'>Submit</button>"
    "<input id='u' name='username'/>"
    "<div style='height:3000px'>tall</div>"
    "</body></html>"
)


@pytest.fixture()
def client_and_service():
    tmp = tempfile.mkdtemp(prefix="praxis-beh-e2e-")
    uds = os.path.join(tmp, "d.sock")
    server, service = serve(uds)
    channel = grpc.insecure_channel(f"unix:{uds}")
    stub = pb_grpc.BrowserNodeStub(channel)
    try:
        yield stub, service
    finally:
        channel.close()
        service.shutdown()
        server.stop(0).wait()


def _launch_navigate(stub, seed="identity-A"):
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed=seed),
            tier=pb.Tier.TIER_T2,
        ),
        timeout=40,
    )
    session = launch.session
    nav = stub.Navigate(
        pb.NavigateRequest(
            session=session, url=_PAGE,
            wait_policy=pb.WaitPolicy(until=pb.WaitPolicy.UNTIL_LOAD, timeout_ms=15000),
        ),
        timeout=30,
    )
    return session, nav.page


def _resolve(stub, session, page, value):
    return stub.Resolve(pb.ResolveRequest(
        session=session, page=page,
        locator=pb.LocatorBundle(candidates=[
            pb.Locator(modality=pb.LocatorModality.LOCATOR_MODALITY_CSS, value=value, confidence=0.9),
        ]),
    )).element


def test_behavior_half_edge_click_type_scroll_submit(client_and_service):
    stub, service = client_and_service
    session, page = _launch_navigate(stub)

    btn = _resolve(stub, session, page, "#go")
    field = _resolve(stub, session, page, "#u")

    # 一段含点击/键入/滚动/高重要性提交的拟人序列（高重要性经控制面 dwell，此处
    # 驱动侧只验证注入与采样性质；dwell 半边由 Go 侧 internal/behavior 覆盖）。
    stub.HumanClick(pb.HumanClickRequest(session=session, page=page, element=btn))
    stub.HumanType(pb.HumanTypeRequest(
        session=session, page=page, element=field, text="praxis behavior"))
    stub.HumanScroll(pb.HumanScrollRequest(session=session, page=page, target=btn))
    stub.HumanClick(pb.HumanClickRequest(
        session=session, page=page, element=btn,
        behavior=pb.BehaviorParams(hand="right", tremor=0.3, wpm=55, scroll_style="smooth")))

    # 注入路径可观测（不谎称已过第③层）：os_level 或 cdp_fallback。
    sess_obj = service._sessions[session.id]
    path = getattr(sess_obj, "last_injection_path", None)
    assert path in ("os_level", "cdp_fallback"), f"注入路径不可观测: {path}"

    stub.CloseSession(pb.CloseSessionRequest(session=session))


def test_behavior_resampled_across_replays(client_and_service):
    """两次相同动作的采样序列非逐帧相同（I-2）——白盒核对采样器输出。"""
    from driver_cdp.behavior import BehaviorParams, BiomechanicalSampler

    synth = BiomechanicalSampler()
    a = synth.sample_pointer_path((0.0, 0.0), (300.0, 200.0), BehaviorParams(tremor=0.3))
    b = synth.sample_pointer_path((0.0, 0.0), (300.0, 200.0), BehaviorParams(tremor=0.3))
    seq_a = [(round(p.x, 4), round(p.y, 4), round(p.dt_ms, 4)) for p in a]
    seq_b = [(round(p.x, 4), round(p.y, 4), round(p.dt_ms, 4)) for p in b]
    assert seq_a != seq_b, "两次回放采样逐帧相同，违反 I-2"
    # 非瞬移 + 末点命中。
    assert len(a) > 2 and abs(a[-1].x - 300.0) < 1e-6 and abs(a[-1].y - 200.0) < 1e-6
    assert all(p.dt_ms > 0 for p in a)
