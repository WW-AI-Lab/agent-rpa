"""端到端集成：真实 headful Chrome 上跑通全部 BrowserNode 原语并白盒核对不变量。

需真实 Chrome，默认跳过（设 PRAXIS_CDP_INTEGRATION=1 运行）。覆盖：
- LaunchSession→SelfCheck→Ready 收口（3.1/4.4）；
- 传输形状：无 TCP 调试端口（7.2）、全程无 Runtime.enable（7.3）；
- SelfCheck usable=true 基准（7.4）；
- 导航/感知/拟人/Fetch/Assert/SaveState（3.2/3.3/3.5）；
- 进程清理：CloseSession 后 Chrome 退出、无孤儿（7.8）。
"""

from __future__ import annotations

import os
import subprocess
import tempfile
import time

import grpc
import pytest

from driver_cdp.selfcheck import has_tcp_debug_port
from driver_cdp.server import serve
from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.proto import browsernode_pb2_grpc as pb_grpc

pytestmark = pytest.mark.integration

_PAGE = (
    "data:text/html,"
    "<html><head><title>praxis-e2e</title></head><body>"
    "<button id='go'>Submit</button>"
    "<input id='u' name='username'/>"
    "<div style='height:2000px'>tall</div>"
    "</body></html>"
)


@pytest.fixture()
def client_and_service():
    tmp = tempfile.mkdtemp(prefix="praxis-e2e-")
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


def test_full_flow_and_invariants(client_and_service):
    stub, service = client_and_service

    # Capabilities：声明 T2。
    caps = stub.Capabilities(pb.CapabilitiesRequest()).caps
    assert pb.Tier.TIER_T2 in caps.supported_tiers
    assert caps.js_execution is True and caps.fetch is True

    # LaunchSession：Warming + SelfCheck 通过才返回（否则 abort）。
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="identity-A"),
            tier=pb.Tier.TIER_T2,
        ),
        timeout=40,
    )
    session = launch.session
    assert session.id
    chrome_pid = service._sessions[session.id].browser.pid
    assert chrome_pid is not None

    # 传输形状（7.2）：该 Chrome 无 TCP LISTEN 调试端口。
    assert has_tcp_debug_port(chrome_pid) is False

    # Navigate。
    nav = stub.Navigate(
        pb.NavigateRequest(session=session, url=_PAGE,
                           wait_policy=pb.WaitPolicy(until=pb.WaitPolicy.UNTIL_LOAD, timeout_ms=15000)),
        timeout=30,
    )
    page = nav.page
    assert page.id

    # Snapshot：AX 树非空 + 至少一个 box + 截图非空 + DPR>0。
    snap = stub.Snapshot(pb.SnapshotRequest(session=session, page=page)).snapshot
    assert len(snap.ax_tree) >= 1
    assert any(n.HasField("box") for n in snap.ax_tree)
    assert len(snap.screenshot.data) > 0
    assert snap.screenshot.device_pixel_ratio > 0

    # Resolve + HumanClick（拟人，非瞬移）。
    resolved = stub.Resolve(pb.ResolveRequest(
        session=session, page=page,
        locator=pb.LocatorBundle(candidates=[
            pb.Locator(modality=pb.LocatorModality.LOCATOR_MODALITY_CSS, value="#go", confidence=0.9),
        ]),
    )).element
    stub.HumanClick(pb.HumanClickRequest(session=session, page=page, element=resolved))

    # HumanType 明文。
    field_ref = stub.Resolve(pb.ResolveRequest(
        session=session, page=page,
        locator=pb.LocatorBundle(candidates=[
            pb.Locator(modality=pb.LocatorModality.LOCATOR_MODALITY_CSS, value="#u", confidence=0.9),
        ]),
    )).element
    stub.HumanType(pb.HumanTypeRequest(
        session=session, page=page, element=field_ref, text="hello praxis"))

    # HumanScroll。
    stub.HumanScroll(pb.HumanScrollRequest(session=session, page=page, target=resolved))

    # Fetch 走浏览器自身（data: URL 可 fetch）。
    fetched = stub.Fetch(pb.FetchRequest(
        session=session, url="data:text/plain,browser-fetch-ok", method="GET"))
    assert fetched.status == 200
    assert b"browser-fetch-ok" in fetched.body

    # Assert。
    asserted = stub.Assert(pb.AssertRequest(
        session=session, page=page,
        assertion=pb.Assertion(expression="document.title === 'praxis-e2e'")))
    assert asserted.ok is True

    # SaveState：返回状态引用。
    saved = stub.SaveState(pb.SaveStateRequest(session=session))
    assert saved.state_path.startswith("state://")

    # SelfCheck RPC：usable（7.4）。
    report = stub.SelfCheck(pb.SelfCheckRequest(session=session)).report
    assert report.webdriver_trace is False
    assert report.headless_trace is False
    assert any("usable=True" in n for n in report.notes)

    # 无 Runtime.enable（7.3）：白盒核对该会话 CDP 方法记录。
    method_log = service._sessions[session.id].browser.connection.method_log
    assert "Runtime.enable" not in method_log, method_log

    # CloseSession → 进程清理（7.8）。
    stub.CloseSession(pb.CloseSessionRequest(session=session))
    time.sleep(1.0)
    alive = subprocess.run(["ps", "-p", str(chrome_pid)], capture_output=True).returncode == 0
    assert alive is False, "CloseSession 后 Chrome 应退出，无孤儿进程"


def test_secretref_typed_without_plaintext_on_boundary(client_and_service, monkeypatch):
    """I-5（7.6）：secretRef 路径下明文不出现在 gRPC 报文与响应。"""
    stub, service = client_and_service
    secret = "S3cr3t-P@ssw0rd-DO-NOT-LEAK"
    monkeypatch.setenv("PRAXIS_VAULT_login_password", secret)

    launch = stub.LaunchSession(pb.LaunchSessionRequest(
        identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="s"),
        tier=pb.Tier.TIER_T2), timeout=40)
    session = launch.session
    stub.Navigate(pb.NavigateRequest(session=session, url=_PAGE), timeout=30)
    page = service._sessions[session.id]
    page_ref = pb.PageRef(id=page.default_page_id)
    field_ref = stub.Resolve(pb.ResolveRequest(
        session=session, page=page_ref,
        locator=pb.LocatorBundle(candidates=[
            pb.Locator(modality=pb.LocatorModality.LOCATOR_MODALITY_CSS, value="#u", confidence=0.9)]))).element

    req = pb.HumanTypeRequest(session=session, page=page_ref, element=field_ref,
                              secret_ref="%vault:login/password%")
    # request 线路字节不得含明文，只含引用占位。
    assert secret.encode() not in req.SerializeToString()
    assert b"%vault:login/password%" in req.SerializeToString()

    resp = stub.HumanType(req)
    # response 不得回流明文。
    assert secret.encode() not in resp.SerializeToString()
    stub.CloseSession(pb.CloseSessionRequest(session=session))
