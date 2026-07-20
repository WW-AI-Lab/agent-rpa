"""通道选择 / OCR 局部化 / 网络信号的离线单测（multimodal-sensing tasks 5.2/5.3）。

用假 Session（可编程 eval_value / conn.send）验证 perception.snapshot 的分级
裁剪语义，不依赖真实 Chrome；对齐与真实页面行为由 integration 用例覆盖。
"""

from __future__ import annotations

import base64
import io

from driver_cdp import ocr as ocr_mod
from driver_cdp import perception
from driver_cdp.netmon import (
    PHASE_LOADING_FINISHED,
    PHASE_REQUEST_SENT,
    NetworkMonitor,
)
from driver_cdp.perception import CH_AX_TREE, CH_DOM_SUMMARY, CH_NETWORK, CH_OCR, CH_SCREENSHOT


def _tiny_png() -> bytes:
    from PIL import Image

    buf = io.BytesIO()
    Image.new("RGB", (100, 60), "white").save(buf, format="PNG")
    return buf.getvalue()


class _FakeConn:
    """记录 send 调用；captureScreenshot 返回可解码的最小 PNG。"""

    def __init__(self) -> None:
        self.sent: list[str] = []
        self._subscribers = []

    def send(self, method, params=None, session_id=None, timeout=30.0):
        self.sent.append(method)
        if method == "Page.captureScreenshot":
            return {"data": base64.b64encode(_tiny_png()).decode("ascii")}
        return {}

    def subscribe(self, handler):
        self._subscribers.append(handler)

    def emit(self, message):
        for h in self._subscribers:
            h(message)


class _FakeSession:
    """最小 Session 桩：eval_value 回放固定采集结果，register_element 递增 ref。"""

    def __init__(self, raw: dict) -> None:
        self.conn = _FakeConn()
        self._raw = raw
        self._next_ref = 0

    def eval_value(self, page, expression, **kw):
        return self._raw

    def register_element(self, candidates, page_id):
        self._next_ref += 1
        return self._next_ref


class _FakePage:
    id = "page-1"
    cdp_session_id = "cdp-sess-1"


_RAW = {
    "dpr": 2.0,
    "nodes": [
        {"role": "button", "name": "提交", "css": "#submit",
         "x": 10.0, "y": 20.0, "width": 100.0, "height": 40.0},
    ],
    "dom": '[ref=@0] tag="button" id="submit"',
}


def test_unset_channels_keeps_legacy_semantics():
    sess = _FakeSession(_RAW)
    data = perception.snapshot(sess, _FakePage())
    assert data.nodes and data.nodes[0].ref_id == 1
    assert data.screenshot_png, "未设置 channels 必须保持既有语义：含截图"
    assert data.dom_summary is None and not data.ocr and not data.network
    assert "Page.captureScreenshot" in sess.conn.sent


def test_light_channels_skip_screenshot_and_ocr():
    sess = _FakeSession(_RAW)
    data = perception.snapshot(sess, _FakePage(), channels=[CH_AX_TREE, CH_DOM_SUMMARY])
    assert data.nodes, "AX 恒必含"
    assert not data.screenshot_png, "轻通道不得截图"
    assert "Page.captureScreenshot" not in sess.conn.sent, "轻通道不得产生截图开销"
    assert data.dom_summary == '[ref=1] tag="button" id="submit"', "ref 占位应回填真实 ElementRef"


def test_ocr_requires_regions_never_full_page():
    sess = _FakeSession(_RAW)
    data = perception.snapshot(sess, _FakePage(), channels=[CH_AX_TREE, CH_OCR], ocr_regions=[])
    assert not data.ocr, "无 regions 时禁止整页 OCR"
    assert "Page.captureScreenshot" not in sess.conn.sent, "无 regions 时连截图都不应发生"


def test_ocr_internal_screenshot_not_leaked(monkeypatch):
    # OCR 需要像素但未请求截图通道：内部截图只喂 OCR，不进返回。
    captured = {}

    def _fake_recognize(png, regions, dpr):
        captured["png"] = png
        captured["regions"] = regions
        captured["dpr"] = dpr
        return [ocr_mod.OcrSpanData(text="hi", box=(1.0, 2.0, 3.0, 4.0))]

    monkeypatch.setattr(ocr_mod, "recognize_regions", _fake_recognize)
    monkeypatch.setattr(perception.ocr_mod, "recognize_regions", _fake_recognize)
    monkeypatch.setattr(ocr_mod, "available", lambda: True)
    monkeypatch.setattr(perception.ocr_mod, "available", lambda: True)
    sess = _FakeSession(_RAW)
    data = perception.snapshot(
        sess, _FakePage(), channels=[CH_AX_TREE, CH_OCR], ocr_regions=[(0, 0, 50, 30)]
    )
    assert captured["png"], "OCR 应收到内部截图字节"
    assert captured["dpr"] == 2.0
    assert data.ocr and data.ocr[0].text == "hi"
    assert not data.screenshot_png, "未请求截图通道时截图不得外泄"


def test_screenshot_channel_included_when_requested():
    sess = _FakeSession(_RAW)
    data = perception.snapshot(sess, _FakePage(), channels=[CH_AX_TREE, CH_SCREENSHOT])
    assert data.screenshot_png and data.dpr == 2.0


def test_network_channel_enables_and_drains():
    sess = _FakeSession(_RAW)
    data = perception.snapshot(sess, _FakePage(), channels=[CH_AX_TREE, CH_NETWORK])
    assert "Network.enable" in sess.conn.sent
    assert data.network == [], "尚无事件时信号为空"

    # 模拟同一请求的 request→finished 相位对，再次快照应能观察到。
    sess.conn.emit({
        "method": "Network.requestWillBeSent",
        "sessionId": "cdp-sess-1",
        "params": {
            "requestId": "req-1",
            "type": "XHR",
            "request": {"url": "https://api.example.com/data", "method": "GET"},
        },
    })
    sess.conn.emit({
        "method": "Network.responseReceived",
        "sessionId": "cdp-sess-1",
        "params": {"requestId": "req-1", "type": "XHR", "response": {"status": 200}},
    })
    sess.conn.emit({
        "method": "Network.loadingFinished",
        "sessionId": "cdp-sess-1",
        "params": {"requestId": "req-1"},
    })
    data2 = perception.snapshot(sess, _FakePage(), channels=[CH_AX_TREE, CH_NETWORK])
    phases = [(s.request_id, s.phase) for s in data2.network]
    assert ("req-1", PHASE_REQUEST_SENT) in phases
    assert ("req-1", PHASE_LOADING_FINISHED) in phases
    finished = [s for s in data2.network if s.phase == PHASE_LOADING_FINISHED][0]
    assert finished.status == 200, "finished 相位应沿用 responseReceived 的状态码"
    assert finished.kind == "xhr" and finished.url == "https://api.example.com/data"
    assert all(s.timestamp_ms > 0 for s in data2.network)


def test_netmon_ignores_unmonitored_sessions():
    conn = _FakeConn()
    mon = NetworkMonitor(conn)
    mon.enable("watched")
    conn.emit({
        "method": "Network.requestWillBeSent",
        "sessionId": "other",
        "params": {"requestId": "r", "type": "XHR",
                   "request": {"url": "https://x", "method": "GET"}},
    })
    assert mon.drain("watched") == []
    assert mon.drain("other") == []


def test_netmon_never_records_bodies_or_headers():
    """I-5 结构性守护：即使 CDP 事件携带 headers/postData，信号里也不存在。"""
    conn = _FakeConn()
    mon = NetworkMonitor(conn)
    mon.enable("s")
    conn.emit({
        "method": "Network.requestWillBeSent",
        "sessionId": "s",
        "params": {
            "requestId": "r1",
            "type": "Fetch",
            "request": {
                "url": "https://api.example.com/login",
                "method": "POST",
                "headers": {"Authorization": "Bearer S3cr3t-T0ken"},
                "postData": "password=hunter2",
            },
        },
    })
    signals = mon.drain("s")
    assert signals, "应记录信号元数据"
    dumped = repr([s.__dict__ for s in signals])
    assert "S3cr3t-T0ken" not in dumped and "hunter2" not in dumped


def test_ocr_recognize_regions_real_engine():
    """真实 RapidOCR 推理：合成图上给定区域识别出文本且 box 落在区域内。"""
    if not ocr_mod.available():
        import pytest

        pytest.skip("OCR 引擎不可用")
    from PIL import Image, ImageDraw

    img = Image.new("RGB", (400, 120), "white")
    d = ImageDraw.Draw(img)
    d.text((20, 40), "Praxis 2026", fill="black")
    buf = io.BytesIO()
    img.save(buf, format="PNG")

    region = (0.0, 0.0, 200.0, 120.0)
    spans = ocr_mod.recognize_regions(buf.getvalue(), [region], dpr=1.0)
    assert spans, "区域内应识别出文本"
    joined = " ".join(s.text for s in spans)
    assert "Praxis" in joined or "2026" in joined
    for s in spans:
        x, y, w, h = s.box
        assert x >= region[0] - 1 and y >= region[1] - 1
        assert x + w <= region[0] + region[2] + 1 and y + h <= region[1] + region[3] + 1

    # 区域外的文字不应被识别（局部化验证）。
    spans_empty = ocr_mod.recognize_regions(buf.getvalue(), [(300.0, 0.0, 100.0, 120.0)], dpr=1.0)
    assert all("Praxis" not in s.text for s in spans_empty)
