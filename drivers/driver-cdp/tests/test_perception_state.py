"""PageState/epoch 与 driver 原始安全信号的离线契约测试。"""

from __future__ import annotations

from copy import deepcopy

from driver_cdp import perception
from driver_cdp.perception import CH_AX_TREE, CH_DOM_SUMMARY


class _Page:
    id = "page-state"
    cdp_session_id = "cdp-state"


class _Conn:
    def __init__(self) -> None:
        self.calls: list[tuple[str, dict]] = []

    def send(self, method, params=None, session_id=None, timeout=30.0):
        self.calls.append((method, dict(params or {})))
        return {}


class _ScriptedSession:
    id = "session-state"

    def __init__(self, results: list[object]) -> None:
        self.conn = _Conn()
        self._results = list(results)
        self.eval_calls: list[str] = []
        self.registered: list[tuple[list[tuple[int, str]], str]] = []

    def eval_value(self, page, expression, **kw):
        self.eval_calls.append(expression)
        if expression == "document.readyState":
            return "complete"
        if not self._results:
            raise AssertionError("fixture 没有剩余 eval_value 结果")
        value = self._results.pop(0)
        if isinstance(value, BaseException):
            raise value
        return deepcopy(value)

    def register_element(self, candidates, page_id):
        self.registered.append((list(candidates), page_id))
        return len(self.registered)


def _node(name: str, *, modal_depth: int = 0, occluded: bool = False) -> dict:
    return {
        "role": "button",
        "name": name,
        "css": f"#{name}",
        "x": 10,
        "y": 20,
        "width": 120,
        "height": 36,
        "visible": True,
        "occluded": occluded,
        "inViewport": True,
        "disabled": False,
        "actionable": True,
        "modalDepth": modal_depth,
    }


def _capture(token: str, name: str = "submit", *, dom: str | None = None) -> dict:
    return {
        "dpr": 1.0,
        "nodes": [_node(name)],
        "dom": dom if dom is not None else f'[ref=@0] tag="button" id="{name}"',
        "url": f"https://example.test/{token}",
        "title": token,
        "documentToken": token,
        "capturedAtMs": 1_720_000_000_000,
        "modals": [],
        "signals": [],
    }


def _meta(token: str) -> dict:
    return {
        "url": f"https://example.test/{token}",
        "title": token,
        "documentToken": token,
        "capturedAtMs": 1_720_000_000_001,
    }


def _availability(data, channel: int) -> tuple[str, str]:
    for status in data.page_state.channels:
        if status.channel == channel:
            return status.availability, status.error_code
    raise AssertionError(f"缺少 channel status: {channel}")


def test_snapshot_aligns_channels_epoch_and_modal_safety_signals():
    raw = _capture("doc-a", "background")
    raw["nodes"] = [
        _node("background", occluded=True),
        _node("login", modal_depth=1),
    ]
    raw["dom"] = (
        '[ref=@0] tag="button" id="background"\n'
        '[ref=@1] tag="button" id="login"'
    )
    raw["modals"] = [{
        "id": "#login-modal", "x": 0, "y": 0, "width": 1000, "height": 700,
        "depth": 1, "visible": True, "global": True, "login": True,
        "challenge": False,
    }]
    raw["signals"] = [
        {"kind": "login", "reason": "password_field", "x": 100, "y": 100,
         "width": 200, "height": 40, "channels": [CH_AX_TREE, CH_DOM_SUMMARY]},
        {"kind": "page_error", "reason": "generic_error_marker", "channels": [CH_DOM_SUMMARY]},
    ]
    session = _ScriptedSession([raw, _meta("doc-a")])

    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY]
    )

    state = data.page_state
    assert state.status == perception.PAGE_READY
    assert state.snapshot_id and state.epoch == 1 and state.document_identity
    assert state.url.endswith("/doc-a") and state.title == "doc-a"
    assert _availability(data, CH_AX_TREE) == (perception.CHANNEL_AVAILABLE, "")
    assert _availability(data, CH_DOM_SUMMARY) == (perception.CHANNEL_AVAILABLE, "")
    assert all(
        status.snapshot_id == state.snapshot_id and status.epoch == state.epoch
        for status in state.channels
    )
    assert all(
        node.snapshot_id == state.snapshot_id and node.epoch == state.epoch
        for node in data.nodes
    )
    assert data.dom_summary == (
        '[ref=1] tag="button" id="background"\n'
        '[ref=2] tag="button" id="login"'
    )
    assert data.nodes[0].occluded is True and data.nodes[0].modal_depth == 0
    assert data.nodes[1].actionable is True and data.nodes[1].modal_depth == 1
    assert len(state.modals) == 1
    assert state.modals[0].global_modal and state.modals[0].login
    assert [(signal.kind, signal.reason) for signal in state.raw_signals] == [
        ("login", "password_field"),
        ("page_error", "generic_error_marker"),
    ]


def test_snapshot_retries_document_replacement_and_returns_only_stable_document():
    session = _ScriptedSession([
        _capture("doc-a", "old"),
        _meta("doc-b"),
        _capture("doc-b", "new"),
        _meta("doc-b"),
    ])

    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY]
    )

    assert data.page_state.status == perception.PAGE_READY
    assert data.page_state.epoch == 2
    assert [node.name for node in data.nodes] == ["new"]
    assert "old" not in (data.dom_summary or "")
    assert len(session.registered) == 1, "不稳定尝试不得登记旧文档元素"
    assert len(session.eval_calls) == 4, "document replacement 只允许一次受限重试"


def test_snapshot_fails_closed_after_repeated_document_replacement():
    session = _ScriptedSession([
        _capture("doc-a", "old-a"),
        _meta("doc-b"),
        _capture("doc-b", "old-b"),
        _meta("doc-c"),
    ])

    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY]
    )

    assert data.page_state.status == perception.PAGE_UNSTABLE
    assert data.page_state.degraded is True
    assert data.nodes == [] and data.dom_summary is None and not data.screenshot_png
    assert _availability(data, CH_AX_TREE) == (
        perception.CHANNEL_UNSTABLE,
        "snapshot_unstable",
    )
    assert _availability(data, CH_DOM_SUMMARY) == (
        perception.CHANNEL_UNSTABLE,
        "snapshot_unstable",
    )
    assert [(signal.kind, signal.reason) for signal in data.page_state.raw_signals] == [
        ("document_replaced", "document_replaced_during_capture")
    ]
    assert session.registered == [], "不稳定快照不得泄漏任何旧文档 ref"
    assert len(session.eval_calls) == 4


def test_navigation_commit_increments_epoch_exactly_once():
    session = _ScriptedSession([
        _capture("doc-a"), _meta("doc-a"),
        _capture("doc-b"), _meta("doc-b"),
    ])
    page = _Page()
    first = perception.snapshot(session, page, channels=[CH_AX_TREE])

    perception.navigate(session, page, "https://example.test/doc-b", timeout_ms=100)
    second = perception.snapshot(session, page, channels=[CH_AX_TREE])

    assert second.page_state.epoch == first.page_state.epoch + 1
    assert second.page_state.document_identity != first.page_state.document_identity
    assert [method for method, _ in session.conn.calls] == ["Page.navigate"]


def test_requested_dom_missing_has_explicit_channel_error():
    raw = _capture("doc-a")
    raw["dom"] = None
    session = _ScriptedSession([raw, _meta("doc-a")])

    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY]
    )

    assert data.page_state.status == perception.PAGE_DEGRADED
    assert data.dom_summary is None
    assert _availability(data, CH_DOM_SUMMARY) == (
        perception.CHANNEL_ERROR,
        "dom_missing",
    )
