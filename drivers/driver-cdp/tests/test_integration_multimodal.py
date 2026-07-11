"""多模态采集集成（multimodal-sensing tasks 5.2/5.3）：真实 Chrome 上验证
通道选择、shadow/iframe 展平标注、canvas 局部 OCR 与网络信号加载判定。

页面经本地 HTTP server 提供（iframe 的同源/受限语义在 data: URL 下不可靠，
http 源才能稳定构造"同源可达 + sandbox 受限"两种边界）。
需真实 Chrome，默认跳过（设 PRAXIS_CDP_INTEGRATION=1 运行）。
"""

from __future__ import annotations

import http.server
import os
import tempfile
import threading
import time

import grpc
import pytest

from driver_cdp import ocr as ocr_mod
from driver_cdp.server import serve
from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.proto import browsernode_pb2_grpc as pb_grpc

pytestmark = pytest.mark.integration

_CH_AX = pb.SnapshotChannel.SNAPSHOT_CHANNEL_AX_TREE
_CH_SHOT = pb.SnapshotChannel.SNAPSHOT_CHANNEL_SCREENSHOT
_CH_DOM = pb.SnapshotChannel.SNAPSHOT_CHANNEL_DOM_SUMMARY
_CH_OCR = pb.SnapshotChannel.SNAPSHOT_CHANNEL_OCR
_CH_NET = pb.SnapshotChannel.SNAPSHOT_CHANNEL_NETWORK

_COMPLEX_PAGE = """<!doctype html>
<html><head><title>praxis-multimodal</title></head><body>
<button id="plain">PlainButton</button>
<div id="host"></div>
<iframe id="inner" srcdoc="<button id='inside'>InsideFrame</button>"></iframe>
<iframe id="blocked" sandbox src="/blocked.html"></iframe>
<canvas id="cv" width="400" height="120" style="display:block"></canvas>
<script>
  const root = document.getElementById('host').attachShadow({mode: 'open'});
  root.innerHTML = "<button id='shadow-btn'>ShadowButton</button>";
  const ctx = document.getElementById('cv').getContext('2d');
  ctx.fillStyle = '#fff'; ctx.fillRect(0, 0, 400, 120);
  ctx.fillStyle = '#000'; ctx.font = '28px Arial';
  ctx.fillText('CANVAS TEXT 42', 20, 60);
</script>
</body></html>"""


class _Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):  # noqa: N802（http.server 命名约定）
        if self.path == "/api/data":
            body = b'{"ok": true}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
        elif self.path == "/blocked.html":
            body = b"<html><body>blocked</body></html>"
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
        else:
            body = _COMPLEX_PAGE.encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


@pytest.fixture(scope="module")
def http_base():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}"
    finally:
        server.shutdown()


@pytest.fixture()
def stub_session_page(http_base):
    tmp = tempfile.mkdtemp(prefix="praxis-mm-")
    uds = os.path.join(tmp, "d.sock")
    server, service = serve(uds)
    channel = grpc.insecure_channel(f"unix:{uds}")
    stub = pb_grpc.BrowserNodeStub(channel)
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="mm"),
            tier=pb.Tier.TIER_T2,
        ),
        timeout=40,
    )
    session = launch.session
    nav = stub.Navigate(
        pb.NavigateRequest(
            session=session, url=http_base + "/",
            wait_policy=pb.WaitPolicy(until=pb.WaitPolicy.UNTIL_LOAD, timeout_ms=15000),
        ),
        timeout=30,
    )
    try:
        yield stub, session, nav.page
    finally:
        stub.CloseSession(pb.CloseSessionRequest(session=session))
        channel.close()
        service.shutdown()
        server.stop(0).wait()


def test_caps_declare_ocr_and_network(stub_session_page):
    stub, _, _ = stub_session_page
    caps = stub.Capabilities(pb.CapabilitiesRequest()).caps
    assert caps.multimodal_network is True
    assert caps.multimodal_ocr == ocr_mod.available(), "OCR 能力必须如实声明"


def test_dom_summary_flattens_shadow_and_marks_iframes(stub_session_page):
    stub, session, page = stub_session_page
    snap = stub.Snapshot(
        pb.SnapshotRequest(session=session, page=page, channels=[_CH_AX, _CH_DOM]),
        timeout=30,
    ).snapshot

    assert len(snap.ax_tree) >= 1
    assert not snap.screenshot.data, "轻通道请求不得返回截图"

    dom = snap.dom_summary
    # shadow 展平：shadow 内按钮内容出现且宿主边界被标注。
    assert '#shadow-root host="div#host"' in dom
    assert "#end-shadow-root" in dom
    assert 'id="shadow-btn"' in dom, "shadow root 内组件应被展平采集"
    # 同源 iframe：边界 + frame 归属链显式标注，内容可达。
    assert 'frame="main>iframe#inner"' in dom
    assert 'id="inside"' in dom, "同源 iframe 内容应被采集"
    # 受限 iframe：标注 UNREACHABLE 而非静默省略。
    blocked_lines = [l for l in dom.splitlines() if "iframe#blocked" in l]
    assert blocked_lines and "UNREACHABLE" in blocked_lines[0]

    # shadow 内可交互元素同样进 AX 树（带 ref 与 box）。
    names = [n.name for n in snap.ax_tree]
    assert any("ShadowButton" in n for n in names)


def test_canvas_region_ocr(stub_session_page):
    if not ocr_mod.available():
        pytest.skip("OCR 引擎不可用")
    stub, session, page = stub_session_page

    # canvas 的包围盒来自 AX 快照（role=canvas 无语义，用 dom 行的坐标不可得，
    # 直接按页面布局给出：canvas 在 iframe 之后，取整页左上区域外扩即可）。
    # 更稳的方式：从截图通道快照里找 canvas 元素——canvas 不是可交互元素，
    # 不进精简 AX 树，故此处用已知构造布局的固定区域。
    region = pb.BoundingBox(x=0, y=0, width=800, height=600)
    snap = stub.Snapshot(
        pb.SnapshotRequest(
            session=session, page=page,
            channels=[_CH_AX, _CH_OCR], ocr_regions=[region],
        ),
        timeout=60,
    ).snapshot

    assert not snap.screenshot.data, "未请求截图通道时截图不得外泄"
    texts = " ".join(t.text for t in snap.ocr)
    assert "CANVAS" in texts.upper(), f"canvas 文字应被区域 OCR 识别，got: {texts!r}"
    for t in snap.ocr:
        assert t.box.x >= region.x - 1 and t.box.y >= region.y - 1
        assert t.box.x + t.box.width <= region.x + region.width + 1
        assert t.box.y + t.box.height <= region.y + region.height + 1

    # 空 regions：即使请求 OCR 通道也不得整页执行。
    snap2 = stub.Snapshot(
        pb.SnapshotRequest(session=session, page=page, channels=[_CH_AX, _CH_OCR]),
        timeout=30,
    ).snapshot
    assert len(snap2.ocr) == 0


def test_network_signals_support_load_determination(stub_session_page, http_base):
    stub, session, page = stub_session_page

    # 第一次带 network 通道的快照开启监听（按需启用，蓝图 12 §6）。
    stub.Snapshot(
        pb.SnapshotRequest(session=session, page=page, channels=[_CH_AX, _CH_NET]),
        timeout=30,
    )
    # 触发一次页面内 fetch（Assert 求值表达式即可发起）。
    stub.Assert(
        pb.AssertRequest(
            session=session, page=page,
            assertion=pb.Assertion(
                expression="(fetch('/api/data').then(()=>{window.__done=true;}), true)"
            ),
        ),
        timeout=15,
    )
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        ok = stub.Assert(
            pb.AssertRequest(session=session, page=page,
                             assertion=pb.Assertion(expression="window.__done === true")),
            timeout=15,
        ).ok
        if ok:
            break
        time.sleep(0.2)

    snap = stub.Snapshot(
        pb.SnapshotRequest(session=session, page=page, channels=[_CH_AX, _CH_NET]),
        timeout=30,
    ).snapshot

    api_signals = [s for s in snap.network if s.url.endswith("/api/data")]
    assert api_signals, f"应观察到 /api/data 的网络信号，got: {[s.url for s in snap.network]}"
    phases = {s.phase for s in api_signals}
    assert pb.NetworkSignal.PHASE_REQUEST_SENT in phases
    assert pb.NetworkSignal.PHASE_LOADING_FINISHED in phases, "加载完成判定依赖 finished 相位"
    finished = [s for s in api_signals if s.phase == pb.NetworkSignal.PHASE_LOADING_FINISHED][0]
    assert finished.status == 200 and finished.kind == "fetch"
    req_ids = {s.request_id for s in api_signals}
    assert len(req_ids) == 1 and "" not in req_ids, "同一请求各相位应经 request_id 关联"
    assert all(s.timestamp_ms > 0 for s in api_signals)

    # I-5：任一信号序列化中不含 body 与凭据 header 痕迹。
    for s in snap.network:
        raw = s.SerializeToString()
        assert b"Authorization" not in raw and b"Cookie" not in raw
